package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/enes-alatas/rulo/internal/loop"
	"github.com/enes-alatas/rulo/internal/store"
)

// onboardingView is the first-run page's read (#580): one fact per pillar,
// each read live, and Completed, which the hub remembers. The page shows
// while Completed is false; a pillar that later reads not done, a revoked
// token say, tells its card so without bringing the page back.
type onboardingView struct {
	Completed bool       `json:"completed"`
	Harness   pillarView `json:"harness"`
	Surface   pillarView `json:"surface"`
	Loops     pillarView `json:"loops"`
}

// pillarView is one pillar: whether it is done, and a short reason saying
// what is missing, or what made it done when there is more than one way.
type pillarView struct {
	Done   bool   `json:"done"`
	Reason string `json:"reason,omitempty"`
	// Checking says a login check is running, so the page can wait on it
	// without keying on the reason's wording. Harness only.
	Checking bool `json:"checking,omitempty"`
	// Progress says what the hub is doing for a pillar, as one of the
	// progress codes; empty when nothing is under way (#662). Only the
	// harness carries one when done, while a re-check runs. The page owns
	// the words for each code, so they do not hang on the reason's.
	// ProgressLoop names the loop a loops or surface code is about.
	Progress     string `json:"progress,omitempty"`
	ProgressLoop string `json:"progress_loop,omitempty"`
	// Failure says how the loop ProgressLoop names failed to run, with the
	// progress code wake_failed and with no other: one of the loop
	// package's WakeFailure kinds (#1198). For workstation, the cause is
	// the loop's down_reason, which a page reads to name it.
	Failure string `json:"failure,omitempty"`
}

// The progress codes (#662).
const (
	progressBuildingWorkstation = "building_workstation"
	progressWaking              = "waking"
	progressFirstTurn           = "first_turn"
	progressAnswering           = "answering"
	progressChecking            = "checking"
	progressWakeFailed          = "wake_failed"
)

// firstWakePhases are the loops codes in the order a first wake passes
// through them: when more than one loop is under way, the furthest on wins.
var firstWakePhases = []string{progressBuildingWorkstation, progressWaking, progressFirstTurn}

// firstWakePhase reads where one loop's wake has got to, or "" when it is
// not under way. A wake ensuring the workstation still reads its pre-wake
// state, so that comes first.
func firstWakePhase(ensuringWorkstation bool, state string) string {
	switch {
	case ensuringWorkstation:
		return progressBuildingWorkstation
	case state == loop.StateWaking:
		return progressWaking
	case state == loop.StateBusy:
		return progressFirstTurn
	}
	return ""
}

// furtherPhase reports whether phase is further on than than.
func furtherPhase(phase, than string) bool {
	return slices.Index(firstWakePhases, phase) > slices.Index(firstWakePhases, than)
}

// furthestWake finds the loop whose wake has got furthest, and its phase;
// both are "" when no loop's wake is under way.
func (server *Server) furthestWake(loops []*store.Loop) (phase, name string) {
	for _, loopRecord := range loops {
		actor, ok := server.Manager.Get(loopRecord.ID)
		if !ok {
			continue
		}
		if this := firstWakePhase(actor.EnsuringWorkstation(), actor.State()); furtherPhase(this, phase) {
			phase, name = this, loopRecord.Name
		}
	}
	return phase, name
}

// codeSurfaceNotSkippable refuses to skip the surface while the harness or
// the loops pillar reads not done (#798).
const codeSurfaceNotSkippable = "surface_not_skippable"

// handleOnboarding reads the three pillars. Cheap enough to poll: a handful
// of EXISTS queries and the loops' in-memory state. The first read that
// finds all three done stores Completed, so it is a write on a GET, but an
// idempotent one row that only ever happens once per empty fleet.
func (server *Server) handleOnboarding(w http.ResponseWriter, r *http.Request) {
	view, err := server.onboarding(r.Context())
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	writeJSON(w, 200, view)
}

// handleSkipSurface stores Completed without a chat surface, for an
// operator who runs the fleet from the control room alone (#798). Only the
// surface may be skipped: without a harness or a loop there is nothing to
// step aside to. The surface pillar keeps reading live, so a surface
// attached later reads done on its own.
func (server *Server) handleSkipSurface(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	view, err := server.onboarding(ctx)
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	if !view.Harness.Done || !view.Loops.Done {
		server.jsonErrCode(w, 409, codeSurfaceNotSkippable,
			"the chat surface can be skipped once Claude is logged in and a loop has woken")
		return
	}
	if !view.Completed {
		if err := server.Store.Settings().Set(ctx, store.SettingOnboardingCompleted, "1"); err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
		view.Completed = true
	}
	writeJSON(w, 200, view)
}

// onboarding reads the three pillars and Completed, storing Completed the
// first time all three read done.
func (server *Server) onboarding(ctx context.Context) (onboardingView, error) {
	var view onboardingView
	loops, err := server.Store.Loops().List(ctx)
	if err != nil {
		return view, err
	}
	if view.Harness, err = server.harnessPillar(ctx, loops); err != nil {
		return view, err
	}
	if view.Surface, err = server.surfacePillar(ctx, loops); err != nil {
		return view, err
	}
	if view.Loops, err = server.loopsPillar(ctx, loops); err != nil {
		return view, err
	}
	_, err = server.Store.Settings().Get(ctx, store.SettingOnboardingCompleted)
	switch {
	case err == nil:
		view.Completed = true
	case !errors.Is(err, store.ErrNotFound):
		return view, err
	}
	if !view.Completed && view.Harness.Done && view.Surface.Done && view.Loops.Done {
		if err := server.Store.Settings().Set(ctx, store.SettingOnboardingCompleted, "1"); err != nil {
			return view, err
		}
		view.Completed = true
	}
	return view, nil
}

// noClaudeToken is a docker hub with neither a Claude login nor a
// setup-token for its loops to run on (ADR-0058). It names only the
// sign-in, which #929 leaves as Settings' one way in.
const noClaudeToken = "no Claude login signed in"

// harnessPillar reads whether claude can log in (ADR-0044). A loop whose
// login is refused now says no, whatever else said yes. Otherwise the newer
// of two pieces of evidence decides: the last login check, and the last turn
// a loop finished, which authenticated too. A change of the hub's Claude
// token starts a check, so a turn from before it says nothing about the
// new token.
func (server *Server) harnessPillar(ctx context.Context, loops []*store.Loop) (pillarView, error) {
	for _, loopRecord := range loops {
		if actor, ok := server.Manager.Get(loopRecord.ID); ok && actor.DownReason() == loop.DownReasonUnauthenticated {
			return pillarView{Reason: "the Claude login was refused on loop " + loopRecord.Name}, nil
		}
	}
	bare := server.defaultRuntime() == store.RuntimeBare
	if !bare {
		token, err := loop.HubClaudeToken(ctx, server.Store)
		if err != nil || token == "" {
			return pillarView{Reason: noClaudeToken}, err
		}
	}
	check, err := loop.LastLoginCheck(ctx, server.Store.Settings())
	if err != nil {
		return pillarView{}, err
	}
	lastTurn, err := server.Store.Turns().LastCompleted(ctx)
	if err != nil {
		return pillarView{}, err
	}
	view := harnessEvidence(bare, check, lastTurn)
	view.Checking = check.Status == store.LoginCheckPending
	if view.Checking {
		view.Progress = progressChecking
	}
	return view, nil
}

// harnessEvidence reads the newer of the last login check and the last
// completed turn.
func harnessEvidence(bare bool, check store.LoginCheckRecord, lastTurn int64) pillarView {
	if lastTurn > check.At {
		return pillarView{Done: true, Reason: "a turn authenticated"}
	}
	switch check.Status {
	case store.LoginCheckOK:
		return pillarView{Done: true, Reason: "the login check authenticated"}
	case store.LoginCheckRefused:
		return pillarView{Reason: "the login check was refused: " + check.Refusal}
	case store.LoginCheckInconclusive:
		return pillarView{Reason: "the login check did not finish; run it again"}
	case store.LoginCheckPending:
		if bare {
			return pillarView{Reason: "the host's claude login is being checked"}
		}
		return pillarView{Reason: "the hub's Claude token is being checked"}
	}
	if bare {
		return pillarView{Reason: "the host's claude login is not checked yet"}
	}
	return pillarView{Reason: "the hub's Claude token is not checked yet"}
}

// handleLoginCheck runs the login check on the operator's request and
// answers at once with the read it started from; the outcome reaches the
// harness pillar when the check ends. Each request spends a haiku answer,
// which is why only the operator asks, never a timer (ADR-0044).
func (server *Server) handleLoginCheck(w http.ResponseWriter, r *http.Request) {
	if server.LoginChecker == nil {
		server.jsonErr(w, 503, "this hub runs no login check")
		return
	}
	if server.defaultRuntime() != store.RuntimeBare {
		if token, err := loop.HubClaudeToken(r.Context(), server.Store); err != nil || token == "" {
			server.jsonErrCode(w, 409, codeNoSetupToken, "%s to check", noClaudeToken)
			return
		}
	}
	if err := server.LoginChecker.Start(r.Context()); err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	server.handleOnboarding(w, r)
}

// surfacePillar reads whether one chat surface has carried a message each
// way. When none has, the reason names the half the closest one is missing,
// and a surface the operator has written in to while a loop's wake is under
// way reads answering, naming the loop whose wake is furthest on: the reply
// is on its way.
func (server *Server) surfacePillar(ctx context.Context, loops []*store.Loop) (pillarView, error) {
	traffic, err := server.Store.Messages().Traffic(ctx)
	if err != nil {
		return pillarView{}, err
	}
	view := pillarView{Reason: "no chat surface has carried a message yet"}
	awaitingReply := false
	for _, surface := range traffic {
		switch {
		case surface.Sent && surface.Received:
			return pillarView{Done: true}, nil
		case surface.Sent:
			view.Reason = "no message received from the operator on " + surface.Surface + " yet"
		case surface.Received:
			view.Reason = "no loop's message has reached " + surface.Surface + " yet"
			awaitingReply = true
		}
	}
	if awaitingReply {
		if phase, name := server.furthestWake(loops); phase != "" {
			view.Progress, view.ProgressLoop = progressAnswering, name
		}
	}
	return view, nil
}

// firstWakeFailure finds the first loop, in the store's order, whose last
// try to run failed, and how; both are "" when none did. A wake under way
// on any loop is read first, by furthestWake: it says the fleet is still
// trying, and the order keeps a polling page on one loop.
func (server *Server) firstWakeFailure(loops []*store.Loop) (name, failure string) {
	for _, loopRecord := range loops {
		actor, ok := server.Manager.Get(loopRecord.ID)
		if !ok {
			continue
		}
		if failure := actor.WakeFailure(); failure != "" {
			return loopRecord.Name, failure
		}
	}
	return "", ""
}

// loopsPillar reads whether a loop has woken and finished a turn, and until
// one has, how far the furthest wake has got, or, with none under way, which
// loop's last try failed and how.
func (server *Server) loopsPillar(ctx context.Context, loops []*store.Loop) (pillarView, error) {
	if len(loops) == 0 {
		return pillarView{Reason: "no loops"}, nil
	}
	lastTurn, err := server.Store.Turns().LastCompleted(ctx)
	if err != nil || lastTurn == 0 {
		view := pillarView{Reason: "no loop has woken"}
		view.Progress, view.ProgressLoop = server.furthestWake(loops)
		if view.Progress == "" {
			view.ProgressLoop, view.Failure = server.firstWakeFailure(loops)
			if view.Failure != "" {
				view.Progress = progressWakeFailed
			}
		}
		return view, err
	}
	return pillarView{Done: true}, nil
}

// loginTokenChanged checks the hub's Claude token when it changes, a
// setup-token saved or a Claude login signed in, so a wrong one shows
// before any loop wakes on it, and forgets the last check when none is
// left (ADR-0044, ADR-0058). A bare hub's loops do not run on the token,
// so saving one there checks nothing.
func (server *Server) loginTokenChanged(ctx context.Context, token string) error {
	if server.LoginChecker == nil || server.defaultRuntime() == store.RuntimeBare {
		return nil
	}
	if token == "" {
		return server.LoginChecker.Clear(ctx)
	}
	return server.LoginChecker.Start(ctx)
}
