package loop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/enes-alatas/rulo/internal/bus"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/surface"
)

// The hub's health check (ADR-0053, #764). Each actor watches its own loop
// for its symptoms, a cloud loop for more (ADR-0056), save a missed wake,
// which the scheduler checks from outside every actor (#1143). A loop has
// at most one open problem per symptom in the store. Opening and clearing
// one is told to the owner once each, as a hub notice, and shows on the
// loop record; nothing is said while it stays open.

// DefaultHealthErrorTurns is how many errored turns in a row open a
// turn_errors problem while the setting is unset.
const DefaultHealthErrorTurns = 3

// defaultDownGrace is how long a workstation stays down before it is a
// problem: past the first rungs of the crash ladder, so a blip that heals
// on its own says nothing.
const defaultDownGrace = 5 * time.Minute

// ValidHealthErrorTurns reports whether turns is a usable threshold: 1 to
// 100, or 0 for off.
func ValidHealthErrorTurns(turns int) bool { return turns >= 0 && turns <= 100 }

// HealthErrorTurns reads the turn_errors threshold, the default while unset
// or unusable.
func HealthErrorTurns(ctx context.Context, settings store.SettingsStore, log *slog.Logger) int {
	return healthSetting(ctx, settings, log, store.SettingHealthErrorTurns, DefaultHealthErrorTurns, ValidHealthErrorTurns)
}

// DefaultHealthTurnMinutes is how many minutes a turn runs before it opens
// a turn_stuck problem while the setting is unset (#1142, settled on #754).
const DefaultHealthTurnMinutes = 120

// ValidHealthTurnMinutes reports whether minutes is a usable limit: 1 to a
// day, or 0 for off.
func ValidHealthTurnMinutes(minutes int) bool { return minutes >= 0 && minutes <= 24*60 }

// HealthTurnMinutes reads the turn_stuck limit, the default while unset or
// unusable.
func HealthTurnMinutes(ctx context.Context, settings store.SettingsStore, log *slog.Logger) int {
	return healthSetting(ctx, settings, log, store.SettingHealthTurnMinutes, DefaultHealthTurnMinutes, ValidHealthTurnMinutes)
}

// DefaultHealthWakeGraceMinutes is how many minutes a wake the loop owes
// may go without a turn before it opens a wake_missed problem while the
// setting is unset (#1143, settled on #754).
const DefaultHealthWakeGraceMinutes = 10

// ValidHealthWakeGraceMinutes reports whether minutes is a usable grace: 1
// to a day, or 0 for off.
func ValidHealthWakeGraceMinutes(minutes int) bool { return minutes >= 0 && minutes <= 24*60 }

// HealthWakeGraceMinutes reads the wake_missed grace, the default while
// unset or unusable.
func HealthWakeGraceMinutes(ctx context.Context, settings store.SettingsStore, log *slog.Logger) int {
	return healthSetting(ctx, settings, log, store.SettingHealthWakeGraceMinutes, DefaultHealthWakeGraceMinutes, ValidHealthWakeGraceMinutes)
}

// DefaultHealthSendGraceMinutes is how many minutes a loop's send may stay
// undelivered and unresolved before it opens a send_failed problem while
// the setting is unset (#1144, settled on #754): a send the surface retries
// and lands says nothing.
const DefaultHealthSendGraceMinutes = 2

// ValidHealthSendGraceMinutes reports whether minutes is a usable grace: 1
// to a day, or 0 for off.
func ValidHealthSendGraceMinutes(minutes int) bool { return minutes >= 0 && minutes <= 24*60 }

// HealthSendGraceMinutes reads the send_failed grace, the default while
// unset or unusable.
func HealthSendGraceMinutes(ctx context.Context, settings store.SettingsStore, log *slog.Logger) int {
	return healthSetting(ctx, settings, log, store.SettingHealthSendGraceMinutes, DefaultHealthSendGraceMinutes, ValidHealthSendGraceMinutes)
}

// DefaultHealthSendAckMinutes is how many minutes an acknowledgement of
// send_failed silences the failures unresolved when it was given, while
// the setting is unset (#1588): long enough that "I know" is heard as
// that, short enough that a failure nobody dealt with comes back the same
// day.
const DefaultHealthSendAckMinutes = 60

// ValidHealthSendAckMinutes reports whether minutes is a usable silence: 1
// to a day, or 0 for until each failure is resolved.
func ValidHealthSendAckMinutes(minutes int) bool { return minutes >= 0 && minutes <= 24*60 }

// HealthSendAckMinutes reads the send_failed acknowledgement's silence,
// the default while unset or unusable.
func HealthSendAckMinutes(ctx context.Context, settings store.SettingsStore, log *slog.Logger) int {
	return healthSetting(ctx, settings, log, store.SettingHealthSendAckMinutes, DefaultHealthSendAckMinutes, ValidHealthSendAckMinutes)
}

// healthSetting reads the health check's setting key as a whole number,
// fallback while it is unset or isn't one valid takes.
func healthSetting(ctx context.Context, settings store.SettingsStore, log *slog.Logger, key string, fallback int, valid func(int) bool) int {
	if log == nil {
		log = slog.Default()
	}
	raw, err := settings.Get(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return fallback
	}
	if err != nil {
		log.Warn("health setting unreadable; using default", "setting", key, "default", fallback, "err", err)
		return fallback
	}
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || !valid(value) {
		log.Warn("stored health setting is not a usable number; using default",
			"setting", key, "value", raw, "default", fallback)
		return fallback
	}
	return value
}

// Problems is the loop's open problems, oldest first (safe from any
// goroutine).
func (actor *Actor) Problems() []store.Problem {
	open, _ := actor.problemsSnap.Load().([]store.Problem)
	return open
}

// Acknowledge clears the loop's open problem for symptom as the operator's
// doing, and reports whether there was one. The symptom's watch starts over:
// a workstation still down is a problem again after another grace period,
// and a loop still failing after as many errored turns again. Undelivered
// sends are the exception: those unresolved now are silenced for
// health_send_ack_minutes (#1588). A missed wake and a turn past its limit
// are acknowledged outside the actor, by AcknowledgeMissedWake and
// AcknowledgeStuckTurn.
func (actor *Actor) Acknowledge(symptom string) bool {
	reply := make(chan bool, 1)
	if !actor.send(cmd{kind: "acknowledge", symptom: symptom, cleared: reply}) {
		return false
	}
	select {
	case cleared := <-reply:
		return cleared
	case <-actor.stopped:
		return false
	}
}

func (actor *Actor) acknowledge(symptom string) bool {
	if symptom == store.SymptomSendFailed {
		// the failures still unresolved are silenced for the setting's
		// minutes, or until each is resolved, and a problem whose notice an
		// outage held clears without a word
		until := int64(math.MaxInt64)
		if minutes := HealthSendAckMinutes(context.Background(), actor.deps.Store.Settings(), actor.log()); minutes > 0 {
			until = now() + (time.Duration(minutes) * time.Minute).Milliseconds()
		}
		if err := actor.deps.Store.Messages().AcknowledgeSendFailures(context.Background(), actor.loop.ID, until); err != nil {
			actor.log().Error("acknowledge undelivered sends", "err", err)
		}
		cleared := actor.clearProblemNotice(surface.ProblemNotice{Symptom: symptom, QuietUntil: until}, store.ClearedByOperator, !actor.sendHeld)
		actor.sendWoken, actor.sendHeld = false, false
		actor.watchSends()
		return cleared
	}
	cleared := actor.clearProblem(symptom, store.ClearedByOperator)
	switch symptom {
	case store.SymptomTurnErrors:
		actor.errorTurns, actor.firstErrorAt = 0, 0
	case store.SymptomWorkstationDown:
		if actor.downSince != 0 {
			actor.downSince = now()
			actor.downTimer.Reset(actor.downGrace())
		}
	case store.SymptomUsageLimit:
		actor.usageLimitContinued()
	}
	return cleared
}

// The wake check (#1143). A wake the loop owes, a tick that fired or a
// message delivered, must start a turn within the grace. It is owed from
// the moment it is asked, by a caller that never waits on the actor, until
// the actor has read the command; from then on, for as long as work waits
// in the inbox with no turn running and nothing holding the loop. So an
// actor that stops reading its commands is caught as well as one that
// reads them and can't start a turn. A tick the actor drops, because a
// turn is running or the loop is held, is owed no longer once it is read.
// A turn that starts after a wake was owed answers it.
//
// The problem is opened, acknowledged and cleared at a turn's start under
// wakeMu, from the scheduler's goroutine, the API's and the actor's: the
// open re-checks after it has stored the row, so it either sees the turn
// that started, or the actor's clear sees the row it opened.

// askWake sends the wake command, owed until the actor has handled it.
func (actor *Actor) askWake(command cmd) {
	actor.wakesMu.Lock()
	if actor.wakesAsked == 0 {
		actor.wakesAskedAt = now()
	}
	actor.wakesAsked++
	actor.wakesMu.Unlock()
	if !actor.send(command) {
		actor.wakeHandled()
	}
}

// wakeHandled settles one asked wake. Any still unread are owed from now,
// since when each was asked isn't kept.
func (actor *Actor) wakeHandled() {
	actor.wakesMu.Lock()
	defer actor.wakesMu.Unlock()
	actor.wakesAsked--
	actor.wakesAskedAt = 0
	if actor.wakesAsked > 0 {
		actor.wakesAskedAt = now()
	}
}

// noteOwed keeps since when the inbox has waited for a turn, after every
// command, event or timer the actor handles: work queued, no turn running,
// and nothing holding the loop. A reaction or vote that only wakes it is
// not counted, since a wake may find nothing new in it. Nor is the wait of
// the crash ladder: each of its tries is a turn, and turn_errors watches
// those, so a grace shorter than the ladder's top rung would otherwise open
// and clear the problem at every rung.
func (actor *Actor) noteOwed() {
	owed := actor.turn == nil && !actor.wsDown && actor.backoff == 0 &&
		slices.ContainsFunc(actor.inbox, func(env Envelope) bool { return !env.wakeOnly() }) &&
		!actor.holdsWork()
	switch {
	case !owed:
		actor.owedSnap.Store(0)
	case actor.owedSnap.Load() == 0:
		actor.owedSnap.Store(now())
	}
}

// wakeOwedSince is since when the loop has owed a turn, 0 when it doesn't
// (safe from any goroutine).
func (actor *Actor) wakeOwedSince() int64 {
	actor.wakesMu.Lock()
	since := actor.wakesAskedAt
	actor.wakesMu.Unlock()
	if owed := actor.owedSnap.Load(); owed != 0 && (since == 0 || owed < since) {
		since = owed
	}
	return since
}

// wakeMissed reports whether the loop has owed a wake since since, with no
// turn started from then and nothing holding it (safe from any goroutine).
func (actor *Actor) wakeMissed(since int64) bool {
	return since != 0 && actor.turnStartedAt.Load() < since && !actor.wakeHeld()
}

// wakeHeld reports, from the last published state and problems, that the
// loop is not taking turns for a reason the owner already hears of or
// chose: a running turn, which is turn_stuck's to watch, a pause, a cap, a
// workstation switched off or down, a refused model, or a cloud loop held
// by its address or its setup (safe from any goroutine).
func (actor *Actor) wakeHeld() bool {
	switch actor.State() {
	case StateBusy, StatePaused, StateCapped, StateWorkstationOff, StateWorkstationDown, StateModelUnrecognized:
		return true
	}
	return actor.hasProblem(store.SymptomCloudAddress) || actor.hasProblem(store.SymptomCloudSetup)
}

func (actor *Actor) hasProblem(symptom string) bool {
	return slices.ContainsFunc(actor.Problems(), func(problem store.Problem) bool { return problem.Symptom == symptom })
}

// CheckHealth opens a wake_missed problem for each loop that has owed a
// turn for longer than the grace while free to take one, and a turn_stuck
// problem for each whose turn has run past the limit it took as it
// started (#1260). The scheduler calls it every 30 seconds, outside every
// actor, since an actor that has stopped answering can't report itself.
func (manager *Manager) CheckHealth() {
	ctx := context.Background()
	grace := HealthWakeGraceMinutes(ctx, manager.deps.Store.Settings(), manager.deps.Logger)
	manager.mu.RLock()
	names := make(map[string]string, len(manager.nameToID))
	for name, loopID := range manager.nameToID {
		names[loopID] = name
	}
	actors := maps.Clone(manager.byID)
	manager.mu.RUnlock()
	for loopID, actor := range actors {
		if grace > 0 {
			actor.checkMissedWake(loopID, names[loopID], time.Duration(grace)*time.Minute)
		}
		actor.checkStuckTurn(loopID, names[loopID])
	}
}

// checkMissedWake opens the wake_missed problem from outside the actor, so
// it reads nothing the actor owns: the loop's ID and name come from the
// manager. A turn that starts, or a hold that comes, while the row is
// being stored withdraws it before anyone is told.
func (actor *Actor) checkMissedWake(loopID, loopName string, grace time.Duration) {
	actor.wakeMu.Lock()
	defer actor.wakeMu.Unlock()
	since := actor.wakeOwedSince()
	if !actor.wakeMissed(since) || now()-since < grace.Milliseconds() || actor.hasProblem(store.SymptomWakeMissed) {
		return
	}
	ctx := context.Background()
	log := actor.outsideLog(loopName)
	opened, err := actor.deps.Store.Problems().Open(ctx, loopID, store.SymptomWakeMissed, since)
	if err != nil {
		log.Error("open problem", "symptom", store.SymptomWakeMissed, "err", err)
		return
	}
	if !opened {
		return
	}
	if !actor.wakeMissed(actor.wakeOwedSince()) {
		if _, err := actor.deps.Store.Problems().Clear(ctx, loopID, store.SymptomWakeMissed, now(), store.ClearedByRecovery); err != nil {
			log.Error("clear problem", "symptom", store.SymptomWakeMissed, "err", err)
		}
		actor.loadProblemsOf(loopID)
		return
	}
	log.Warn("problem opened", "symptom", store.SymptomWakeMissed)
	actor.outsideEvent(loopID, "problem_opened", fmt.Sprintf(`{"symptom":%q,"since":%d}`, store.SymptomWakeMissed, since), log)
	actor.loadProblemsOf(loopID)
	actor.tellProblem(loopID, loopName, surface.ProblemNotice{Symptom: store.SymptomWakeMissed, Since: since, Opened: true})
}

// AcknowledgeMissedWake clears the loop's open wake_missed problem as the
// operator's doing, and reports whether there was one. It is done outside
// the actor, as the problem was opened, so an actor that has stopped
// answering doesn't hold the operator's request. A wake still owed is owed
// from now, so its grace starts over.
func (actor *Actor) AcknowledgeMissedWake(loopID, loopName string) bool {
	actor.wakeMu.Lock()
	defer actor.wakeMu.Unlock()
	log := actor.outsideLog(loopName)
	var since int64
	for _, problem := range actor.Problems() {
		if problem.Symptom == store.SymptomWakeMissed {
			since = problem.Since
		}
	}
	cleared, err := actor.deps.Store.Problems().Clear(context.Background(), loopID, store.SymptomWakeMissed, now(), store.ClearedByOperator)
	if err != nil {
		log.Error("clear problem", "symptom", store.SymptomWakeMissed, "err", err)
		return false
	}
	if !cleared {
		return false
	}
	actor.wakesMu.Lock()
	if actor.wakesAsked > 0 {
		actor.wakesAskedAt = now()
	}
	actor.wakesMu.Unlock()
	if owed := actor.owedSnap.Load(); owed != 0 {
		actor.owedSnap.CompareAndSwap(owed, now())
	}
	log.Info("problem cleared", "symptom", store.SymptomWakeMissed, "by", store.ClearedByOperator)
	actor.outsideEvent(loopID, "problem_cleared", fmt.Sprintf(`{"symptom":%q,"by":%q}`, store.SymptomWakeMissed, store.ClearedByOperator), log)
	actor.loadProblemsOf(loopID)
	actor.tellProblem(loopID, loopName, surface.ProblemNotice{Symptom: store.SymptomWakeMissed, Since: since, ByOperator: true})
	return true
}

// clearMissedWake clears the wake_missed problem as a turn starts, after
// turnStartedAt says the turn has.
func (actor *Actor) clearMissedWake() {
	actor.wakeMu.Lock()
	defer actor.wakeMu.Unlock()
	actor.clearProblem(store.SymptomWakeMissed, store.ClearedByRecovery)
}

// outsideLog is the actor's logger for code that runs outside the actor,
// which must not read the loop's name from the actor.
func (actor *Actor) outsideLog(loopName string) *slog.Logger {
	log := slog.Default()
	if actor.deps.Logger != nil {
		log = actor.deps.Logger
	}
	return log.With("loop", loopName)
}

// outsideEvent stores a hub event on the loop's timeline from outside
// the actor, with no session or turn, which only the actor knows.
func (actor *Actor) outsideEvent(loopID, subtype, payload string, log *slog.Logger) {
	event := &store.Event{LoopID: loopID, TS: now(), Type: store.EventTypeHub, Subtype: subtype, Payload: payload}
	if _, err := actor.deps.Store.Events().Insert(context.Background(), event); err != nil {
		log.Error("event insert", "err", err)
	}
	actor.deps.Bus.Publish(bus.Item{Kind: bus.KindAgentEvent, LoopID: loopID, Payload: event})
}

// noteTurnEnd counts errored turns in a row: the threshold's worth opens a
// turn_errors problem, dated from the first of them, and a turn that ends
// well clears it. A refused login is not counted, since the login notice
// already tells the owner of it.
func (actor *Actor) noteTurnEnd(errored bool, at int64) {
	if !errored {
		actor.errorTurns, actor.firstErrorAt = 0, 0
		actor.clearProblem(store.SymptomTurnErrors, store.ClearedByRecovery)
		return
	}
	actor.errorTurns++
	if actor.errorTurns == 1 {
		actor.firstErrorAt = at
	}
	threshold := HealthErrorTurns(context.Background(), actor.deps.Store.Settings(), actor.log())
	if threshold > 0 && actor.errorTurns >= threshold {
		actor.openProblem(surface.ProblemNotice{Symptom: store.SymptomTurnErrors, Since: actor.firstErrorAt, Turns: actor.errorTurns})
	}
}

// watchTurn starts the turn clock for a turn that just started, with the
// limit as it stands now (#1142). The turn is never killed for running
// long: the owner is told, and Kill is theirs to use. The clock is read
// outside the actor, by checkStuckTurn, so a turn the actor stopped
// answering in is caught too (#1260).
func (actor *Actor) watchTurn(turn *store.Turn) {
	minutes := HealthTurnMinutes(context.Background(), actor.deps.Store.Settings(), actor.log())
	actor.stuckMu.Lock()
	defer actor.stuckMu.Unlock()
	if minutes == 0 {
		actor.runningSince = 0
		return
	}
	actor.runningSince, actor.runningLimit = turn.StartedAt, time.Duration(minutes)*time.Minute
}

// unwatchTurn stops the clock when the turn ends, well or not, and clears
// its problem.
func (actor *Actor) unwatchTurn() {
	actor.stuckMu.Lock()
	defer actor.stuckMu.Unlock()
	actor.runningSince = 0
	actor.clearProblem(store.SymptomTurnStuck, store.ClearedByRecovery)
}

// checkStuckTurn opens the turn_stuck problem, dated from the turn's start,
// for a turn that has run past its limit and whose problem the operator
// has not acknowledged. It runs outside the actor, which may be the one
// that stopped answering. It holds stuckMu throughout, so the turn can't
// end, and clear nothing, between the check and the row.
func (actor *Actor) checkStuckTurn(loopID, loopName string) {
	actor.stuckMu.Lock()
	defer actor.stuckMu.Unlock()
	since := actor.runningSince
	if since == 0 || now()-since < actor.runningLimit.Milliseconds() || since == actor.stuckAcked || actor.hasProblem(store.SymptomTurnStuck) {
		return
	}
	log := actor.outsideLog(loopName)
	opened, err := actor.deps.Store.Problems().Open(context.Background(), loopID, store.SymptomTurnStuck, since)
	if err != nil {
		log.Error("open problem", "symptom", store.SymptomTurnStuck, "err", err)
		return
	}
	if !opened {
		return
	}
	minutes := int(time.Duration(now()-since) * time.Millisecond / time.Minute)
	log.Warn("problem opened", "symptom", store.SymptomTurnStuck)
	actor.outsideEvent(loopID, "problem_opened", fmt.Sprintf(`{"symptom":%q,"since":%d}`, store.SymptomTurnStuck, since), log)
	actor.loadProblemsOf(loopID)
	actor.tellProblem(loopID, loopName, surface.ProblemNotice{Symptom: store.SymptomTurnStuck, Since: since, Minutes: minutes, Opened: true})
}

// AcknowledgeStuckTurn clears the loop's open turn_stuck problem as the
// operator's doing, and reports whether there was one. It is done outside
// the actor, as the problem was opened, so an actor that stopped answering
// mid-turn doesn't hold the operator's request. The turn still running
// doesn't open it again; the loop's next turn starts a new limit.
func (actor *Actor) AcknowledgeStuckTurn(loopID, loopName string) bool {
	actor.stuckMu.Lock()
	defer actor.stuckMu.Unlock()
	log := actor.outsideLog(loopName)
	var since int64
	for _, problem := range actor.Problems() {
		if problem.Symptom == store.SymptomTurnStuck {
			since = problem.Since
		}
	}
	cleared, err := actor.deps.Store.Problems().Clear(context.Background(), loopID, store.SymptomTurnStuck, now(), store.ClearedByOperator)
	if err != nil {
		log.Error("clear problem", "symptom", store.SymptomTurnStuck, "err", err)
		return false
	}
	if !cleared {
		return false
	}
	actor.stuckAcked = actor.runningSince
	log.Info("problem cleared", "symptom", store.SymptomTurnStuck, "by", store.ClearedByOperator)
	actor.outsideEvent(loopID, "problem_cleared", fmt.Sprintf(`{"symptom":%q,"by":%q}`, store.SymptomTurnStuck, store.ClearedByOperator), log)
	actor.loadProblemsOf(loopID)
	actor.tellProblem(loopID, loopName, surface.ProblemNotice{Symptom: store.SymptomTurnStuck, Since: since, ByOperator: true})
	return true
}

// watchSends follows the loop's undelivered sends (#1144): failures that no
// retry, resend or dismissal has resolved. The earliest of them, once
// unresolved past the grace, opens send_failed dated from it, and the loop
// gets one wake for the problem, whose turn carries the failures as #154's
// note does. While the surface it last failed on looks down, the problem
// opens all the same but its wake and its owner's notice wait for the
// surface to carry a send again. No failure left unresolved clears it. Run
// at the actor's start, at every turn's end, when a send's outcome or the
// surface's changes, and when sendTimer fires.
func (actor *Actor) watchSends() {
	ctx := context.Background()
	undelivered, err := actor.deps.Store.Messages().Undelivered(ctx, actor.loop.ID)
	if err != nil {
		actor.log().Error("read undelivered sends", "err", err)
		return
	}
	if len(undelivered) == 0 {
		actor.sendTimer.Stop()
		actor.clearProblemTelling(store.SymptomSendFailed, store.ClearedByRecovery, !actor.sendHeld)
		actor.sendWoken, actor.sendHeld = false, false
		return
	}
	minutes := HealthSendGraceMinutes(ctx, actor.deps.Store.Settings(), actor.log())
	if minutes == 0 {
		actor.sendTimer.Stop()
		return
	}
	// a failure is due once past the grace and past any acknowledgement's
	// silence over it; the problem is dated from the earliest due one
	grace := (time.Duration(minutes) * time.Minute).Milliseconds()
	current := now()
	since, next, allSilenced := int64(0), int64(math.MaxInt64), true
	for _, message := range undelivered {
		due := max(message.SendFailedAt+grace, message.SendAckUntil)
		allSilenced = allSilenced && message.SendAckUntil > current
		if due > current {
			next = min(next, due)
		} else if since == 0 || message.SendFailedAt < since {
			since = message.SendFailedAt
		}
	}
	if since == 0 {
		// a problem a later failure opened, now resolved, leaves only
		// silenced ones: it clears without a word, since the owner did
		// hear of these and "none left" would be untrue, and opens again
		// when their silence ends. A failure merely in its grace keeps the
		// problem as it is, as before #1588.
		if allSilenced {
			actor.clearProblemTelling(store.SymptomSendFailed, store.ClearedByRecovery, false)
			actor.sendWoken, actor.sendHeld = false, false
		}
		if next == math.MaxInt64 {
			actor.sendTimer.Stop()
		} else {
			actor.sendTimer.Reset(time.Duration(next-current) * time.Millisecond)
		}
		return
	}
	held := actor.deps.SendOutage != nil && actor.deps.SendOutage(actor.loop.ID)
	if !actor.hasProblem(store.SymptomSendFailed) {
		actor.sendHeld = held
		actor.openProblemTelling(surface.ProblemNotice{Symptom: store.SymptomSendFailed, Since: since}, !held)
	} else if actor.sendHeld && !held {
		actor.sendHeld = false
		actor.tellProblem(actor.loop.ID, actor.loop.Name, surface.ProblemNotice{Symptom: store.SymptomSendFailed, Since: since, Opened: true})
	}
	if !actor.sendHeld && !actor.sendWoken && actor.hasProblem(store.SymptomSendFailed) {
		actor.sendWoken = true
		actor.enqueue(SendFailedWake())
		actor.pump()
	}
}

// watchDown follows the workstation verdict: a workstation down for a
// reason nobody else tells the owner about starts the grace period, and
// one that is up clears its problem. A refused login has its own notice,
// and a switched-off or never-built workstation is not down for anything
// the operator must hear of, so either stops the grace period. Neither is
// up, though, so a problem already open stays open until a verdict is, or
// the operator acts: a hub restart judges a lost workstation never built,
// and the owner must not read that it is up again.
func (actor *Actor) watchDown() {
	if actor.wsDown && actor.wsReason != DownReasonUnauthenticated && actor.wsReason != DownReasonPoweredOff {
		if actor.downSince == 0 {
			actor.downSince = now()
			actor.downTimer.Reset(actor.downGrace())
		}
		return
	}
	actor.downSince = 0
	actor.downTimer.Stop()
	if actor.WorkstationHealth().Up {
		actor.clearProblem(store.SymptomWorkstationDown, store.ClearedByRecovery)
	}
}

// downLasted opens the workstation_down problem when the grace period ends
// with the workstation still down.
func (actor *Actor) downLasted() {
	if actor.downSince != 0 {
		actor.openProblem(surface.ProblemNotice{Symptom: store.SymptomWorkstationDown, Since: actor.downSince})
	}
}

func (actor *Actor) downGrace() time.Duration {
	if actor.deps.ProblemDownGrace > 0 {
		return actor.deps.ProblemDownGrace
	}
	return defaultDownGrace
}

// openProblem records a problem for the notice's symptom, dated from its
// Since, unless one is open for the symptom already, and only then tells
// the owner and the control room.
func (actor *Actor) openProblem(notice surface.ProblemNotice) { actor.openProblemTelling(notice, true) }

// openProblemTelling is openProblem, telling the owner only when tell is
// true: either way the control room refetches the loop record.
func (actor *Actor) openProblemTelling(notice surface.ProblemNotice, tell bool) {
	symptom, since := notice.Symptom, notice.Since
	opened, err := actor.deps.Store.Problems().Open(context.Background(), actor.loop.ID, symptom, since)
	if err != nil {
		actor.log().Error("open problem", "symptom", symptom, "err", err)
		return
	}
	if !opened {
		return
	}
	actor.log().Warn("problem opened", "symptom", symptom, "told", tell)
	actor.storeHubEvent("problem_opened", fmt.Sprintf(`{"symptom":%q,"since":%d}`, symptom, since))
	notice.Opened = true
	actor.problemsChanged(notice, tell)
}

// clearProblem closes the open problem for the symptom, if there is one,
// and tells the owner and the control room; it reports whether there was.
func (actor *Actor) clearProblem(symptom, by string) bool {
	return actor.clearProblemTelling(symptom, by, true)
}

// clearProblemTelling is clearProblem, telling the owner only when tell is
// true: a problem they were never told of clears without a word.
func (actor *Actor) clearProblemTelling(symptom, by string, tell bool) bool {
	return actor.clearProblemNotice(surface.ProblemNotice{Symptom: symptom}, by, tell)
}

// clearProblemNotice is clearProblemTelling for a notice that says more
// than its symptom, as an acknowledged send_failed says how long it is quiet.
func (actor *Actor) clearProblemNotice(notice surface.ProblemNotice, by string, tell bool) bool {
	symptom := notice.Symptom
	var open *store.Problem
	for _, problem := range actor.Problems() {
		if problem.Symptom == symptom {
			open = &problem
		}
	}
	if open == nil {
		return false
	}
	cleared, err := actor.deps.Store.Problems().Clear(context.Background(), actor.loop.ID, symptom, now(), by)
	if err != nil {
		actor.log().Error("clear problem", "symptom", symptom, "err", err)
		return false
	}
	if !cleared {
		return false
	}
	actor.log().Info("problem cleared", "symptom", symptom, "by", by)
	actor.storeHubEvent("problem_cleared", fmt.Sprintf(`{"symptom":%q,"by":%q}`, symptom, by))
	notice.Since, notice.ByOperator = open.Since, by == store.ClearedByOperator
	actor.problemsChanged(notice, tell)
	return true
}

// problemsChanged re-reads the open problems for the loop record, asks the
// control room to refetch it, and when tell is true hands the notice to the
// surfaces.
func (actor *Actor) problemsChanged(notice surface.ProblemNotice, tell bool) {
	actor.loadProblems()
	if !tell {
		actor.refetchProblems(actor.loop.ID, actor.loop.Name)
		return
	}
	actor.tellProblem(actor.loop.ID, actor.loop.Name, notice)
}

// tellProblem asks the control room to refetch the loop record, and hands
// the notice to the surfaces.
func (actor *Actor) tellProblem(loopID, loopName string, notice surface.ProblemNotice) {
	actor.refetchProblems(loopID, loopName)
	notice.LoopID, notice.LoopName = loopID, loopName
	actor.deps.Bus.Publish(bus.Item{Kind: bus.KindLoopProblem, LoopID: loopID, Payload: &notice})
}

// refetchProblems asks the control room to refetch the loop record.
func (actor *Actor) refetchProblems(loopID, loopName string) {
	actor.deps.Bus.Publish(bus.Item{Kind: bus.KindLoopStatus, LoopID: loopID, Payload: map[string]any{
		"loop_id": loopID, "name": loopName, "problems_changed": true,
	}})
}

func (actor *Actor) loadProblems() { actor.loadProblemsOf(actor.loop.ID) }

// loadProblemsOf re-reads the open problems; the wake check opens one from
// outside the actor, so the reads take turns, and the last stored has seen
// every change made before it.
func (actor *Actor) loadProblemsOf(loopID string) {
	actor.problemsMu.Lock()
	defer actor.problemsMu.Unlock()
	open, err := actor.deps.Store.Problems().ListOpen(context.Background(), loopID)
	if err != nil {
		slog.Default().Error("read open problems", "loop_id", loopID, "err", err)
		return
	}
	actor.problemsSnap.Store(open)
}

// The health a loop's open problems add up to, as the Fleet row shows it.
const (
	HealthOK      = "ok"
	HealthWarning = "warning"
	HealthFailing = "failing"
)

// Health sums up open problems: failing while the workstation is down, a
// wake goes without a turn, a cloud loop's address fails its check or its
// setup isn't done, or a usage limit with no known reset holds the loop,
// since the loop is not running at all, warning for errored turns, a long
// one or undelivered sends, and ok with none.
func Health(problems []store.Problem) string {
	health := HealthOK
	for _, problem := range problems {
		if problem.Symptom == store.SymptomWorkstationDown || problem.Symptom == store.SymptomWakeMissed ||
			problem.Symptom == store.SymptomCloudAddress || problem.Symptom == store.SymptomCloudSetup ||
			problem.Symptom == store.SymptomUsageLimit {
			return HealthFailing
		}
		health = HealthWarning
	}
	return health
}
