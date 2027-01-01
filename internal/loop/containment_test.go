package loop

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/bus"
	"github.com/enes-alatas/rulo/internal/claude"
	"github.com/enes-alatas/rulo/internal/runtime"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite/sqlitetest"
)

// fakeWorkstation is a docker runtime with one workstation, which Ensure
// makes under the containment it is asked for, or refuses with refusal.
type fakeWorkstation struct {
	runtime.Runtime
	mu      sync.Mutex
	health  runtime.Health
	refusal error
	halts   int
	proc    *fakeProc
	// noListener is the hub without a loop listener, which fails a wake
	// before its Ensure
	noListener atomic.Bool
}

func (station *fakeWorkstation) Kind() string         { return store.RuntimeDocker }
func (station *fakeWorkstation) HasWorkstation() bool { return true }

func (station *fakeWorkstation) Ensure(_ context.Context, spec runtime.Spec) error {
	station.mu.Lock()
	defer station.mu.Unlock()
	if station.refusal != nil {
		station.health.Up = false
		return station.refusal
	}
	station.health = runtime.Health{Up: true, Containment: spec.Containment}
	return nil
}

func (station *fakeWorkstation) Start(context.Context, runtime.Spec) (runtime.Proc, error) {
	return station.proc, nil
}

func (station *fakeWorkstation) Halt(context.Context, string) error {
	station.mu.Lock()
	defer station.mu.Unlock()
	station.halts++
	station.health.Up, station.health.Detail = false, "Exited (143)"
	return nil
}

func (station *fakeWorkstation) Health(context.Context, string) (runtime.Health, error) {
	station.mu.Lock()
	defer station.mu.Unlock()
	return station.health, nil
}

func (station *fakeWorkstation) refuse(why error) {
	station.mu.Lock()
	defer station.mu.Unlock()
	station.refusal = why
}

func (station *fakeWorkstation) set(health runtime.Health) {
	station.mu.Lock()
	defer station.mu.Unlock()
	station.health = health
}

func (station *fakeWorkstation) halted() int {
	station.mu.Lock()
	defer station.mu.Unlock()
	return station.halts
}

// fakeProc is a claude that says what the test sends on events, and exits
// once its stdin closes.
type fakeProc struct {
	events chan claude.Event
	sent   chan string
	close  sync.Once
}

func (proc *fakeProc) Send(text string) error      { proc.sent <- text; return nil }
func (proc *fakeProc) Events() <-chan claude.Event { return proc.events }
func (proc *fakeProc) CloseStdin() error           { proc.close.Do(func() { close(proc.events) }); return nil }
func (proc *fakeProc) Kill() error                 { return proc.CloseStdin() }
func (proc *fakeProc) Wait() claude.ExitInfo       { return claude.ExitInfo{} }
func (proc *fakeProc) PID() int                    { return 1 }

func (proc *fakeProc) say(lines ...string) {
	for _, line := range lines {
		proc.events <- claude.DecodeEvent([]byte(line))
	}
}

// startContained starts a sleeping docker loop's actor on a workstation
// that is up in a plain container.
func startContained(t *testing.T, loopRecord store.Loop) (*Actor, *fakeWorkstation, *store.Loop) {
	t.Helper()
	deps, station, stored := storeContained(t, loopRecord)
	actor := NewActor(deps, stored)
	t.Cleanup(actor.Shutdown)
	return actor, station, stored
}

// storeContained is startContained before the actor starts, as a create
// that has stored its loop.
func storeContained(t *testing.T, loopRecord store.Loop) (Deps, *fakeWorkstation, *store.Loop) {
	t.Helper()
	db, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	loopRecord.ID, loopRecord.Name, loopRecord.Mission = "l1", "aster", "m"
	loopRecord.WorkspaceMode, loopRecord.Pacing = store.WorkspaceNone, store.PacingFixed
	loopRecord.Runtime, loopRecord.Status, loopRecord.IdleTimeoutSec = store.RuntimeDocker, store.StatusActive, 3600
	if err := db.Loops().Create(context.Background(), &loopRecord); err != nil {
		t.Fatal(err)
	}
	station := &fakeWorkstation{health: runtime.Health{Up: true, Containment: store.ContainmentStandard},
		proc: &fakeProc{events: make(chan claude.Event), sent: make(chan string, 4)}}
	return Deps{
		Store: db, Bus: bus.New(), Runtimes: map[string]runtime.Runtime{store.RuntimeDocker: station},
		WorkstationHealthInterval: 20 * time.Millisecond,
		MCPEndpoint: func(*store.Loop) string {
			if station.noListener.Load() {
				return ""
			}
			return "http://hub.invalid/mcp"
		},
		ClaudeToken: func(context.Context, string) (string, error) { return "synthetic", nil },
	}, station, &loopRecord
}

// moveTo stores the loop's new containment and sends the actor the row, as
// the API does.
func moveTo(t *testing.T, actor *Actor, containment string) {
	t.Helper()
	edited, err := actor.deps.Store.Loops().Edit(context.Background(), "l1", store.LoopEdit{Containment: &containment})
	if err != nil {
		t.Fatal(err)
	}
	actor.UpdateLoop(edited)
}

func eventually(t *testing.T, what string, holds func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !holds(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
	}
}

// A sleeping loop moved to gVisor has its plain workstation stopped at
// once, calmly: nothing failed, and what it runs under still reads
// standard. Its next wake is under gVisor. A move back before that wake is
// no alert either.
func TestASleepingLoopMovedToGVisorLeavesItsPlainContainer(t *testing.T) {
	actor, station, _ := startContained(t, store.Loop{})
	moveTo(t, actor, store.ContainmentGVisor)
	pending := func() bool { return actor.DownReason() == DownReasonContainmentPending }
	eventually(t, "the workstation stopped for its move", pending)
	moveTo(t, actor, store.ContainmentStandard)
	time.Sleep(100 * time.Millisecond) // a few health checks
	moveTo(t, actor, store.ContainmentGVisor)
	time.Sleep(100 * time.Millisecond)
	if !pending() || actor.State() != StateAsleep || actor.WakeFailure() != "" || station.halted() != 1 {
		t.Errorf("state %s, down for %q, failed %q, halted %d times; want asleep, still pending, and stopped once",
			actor.State(), actor.DownReason(), actor.WakeFailure(), station.halted())
	}
	if got := actor.WorkstationContainment(); got != store.ContainmentStandard {
		t.Errorf("the workstation reads %q before it moved, want standard", got)
	}
	actor.Tick()
	<-station.proc.sent
	eventually(t, "the workstation up under gVisor", func() bool {
		return actor.DownReason() == "" && actor.WorkstationContainment() == store.ContainmentGVisor
	})
}

// A loop moved to gVisor during a turn finishes the turn in its plain
// container, which is stopped when the turn has ended.
func TestALoopMovedToGVisorMidTurnEndsTheTurnFirst(t *testing.T) {
	actor, station, _ := startContained(t, store.Loop{})
	actor.Tick()
	<-station.proc.sent
	station.proc.say(`{"type":"system","subtype":"init","session_id":"s1","model":"claude-sonnet-4-5"}`)
	moveTo(t, actor, store.ContainmentGVisor)
	time.Sleep(100 * time.Millisecond) // a few health checks
	if station.halted() != 0 || actor.State() != StateBusy {
		t.Fatalf("mid-turn the workstation was halted %d times and the loop is %s, want it left busy", station.halted(), actor.State())
	}
	station.proc.say(`{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"s1"}`)
	eventually(t, "the workstation stopped after the turn", func() bool { return actor.DownReason() == DownReasonContainmentPending })
	turn, err := actor.deps.Store.Turns().Latest(context.Background(), "l1")
	if err != nil || turn.IsError || turn.ResultText != "done" {
		t.Errorf("the turn ended as %+v (%v), want it done", turn, err)
	}
}

// A hub that starts with a gVisor loop's workstation running in a plain
// container stops it at its first check.
func TestAHubRestartStillLeavesThePlainContainer(t *testing.T) {
	actor, station, _ := startContained(t, store.Loop{Containment: store.ContainmentGVisor})
	eventually(t, "the workstation stopped", func() bool { return actor.DownReason() == DownReasonContainmentPending })
	if station.halted() != 1 {
		t.Errorf("halted %d times, want once", station.halted())
	}
}

// A gVisor loop whose wake was refused says why until it has a
// workstation, not what docker says of the stopped one.
func TestARefusedGVisorWakeKeepsItsReason(t *testing.T) {
	actor, station, _ := startContained(t, store.Loop{Containment: store.ContainmentGVisor})
	why := errors.New("docker has no runtime named runsc-rulo")
	station.refuse(why)
	actor.Tick()
	refused := func() bool {
		return actor.DownReason() == DownReasonUnreachable && actor.WorkstationHealth().Detail == why.Error()
	}
	eventually(t, "the wake refused", refused)
	time.Sleep(100 * time.Millisecond) // a few health checks
	if !refused() {
		t.Errorf("after the next checks it is down for %q, %q; want the refusal kept", actor.DownReason(), actor.WorkstationHealth().Detail)
	}
	station.refuse(nil)
	moveTo(t, actor, store.ContainmentStandard)
	eventually(t, "the refusal dropped with gVisor", func() bool { return actor.WorkstationHealth().Detail != why.Error() })
}

// An edit whose row was read before the move reaches the actor after it, as
// a team move that is slow to finish does. The loop stays on gVisor.
func TestAnOlderEditDoesNotUndoAMoveToGVisor(t *testing.T) {
	actor, station, older := startContained(t, store.Loop{})
	moveTo(t, actor, store.ContainmentGVisor)
	eventually(t, "the workstation stopped for its move", func() bool { return actor.DownReason() == DownReasonContainmentPending })
	actor.UpdateLoop(older)
	actor.Tick()
	<-station.proc.sent
	eventually(t, "the workstation up", func() bool { return actor.DownReason() == "" })
	if got := actor.WorkstationContainment(); got != store.ContainmentGVisor {
		t.Errorf("the turn runs under %q, want gvisor", got)
	}
}

// A loop moved back to standard whose wake then fails is down for that
// failure, and stays so at the next checks: pending is for a move no wake
// has tried. So is one whose failed wake removed the old workstation.
func TestAFailedWakeAfterAMoveBackIsAnAlert(t *testing.T) {
	for name, left := range map[string]runtime.Health{
		"old workstation stopped": {Containment: store.ContainmentGVisor, Detail: "Exited (143)"},
		"old workstation removed": {Missing: true, Detail: "workstation not found"},
	} {
		t.Run(name, func(t *testing.T) {
			actor, station, _ := startContained(t, store.Loop{})
			moveTo(t, actor, store.ContainmentGVisor)
			eventually(t, "the workstation stopped for its move", func() bool { return actor.DownReason() == DownReasonContainmentPending })
			moveTo(t, actor, store.ContainmentStandard)
			why := errors.New("the wall can't be put up")
			station.refuse(why)
			actor.Tick()
			refused := func() bool {
				return actor.DownReason() == DownReasonUnreachable && actor.WorkstationHealth().Detail == why.Error() &&
					actor.WakeFailure() == WakeFailureWorkstation
			}
			eventually(t, "the wake refused", refused)
			station.set(left)
			time.Sleep(100 * time.Millisecond) // a few health checks
			if !refused() {
				t.Errorf("after the next checks it is down for %q, %q, failed %q; want the refusal kept",
					actor.DownReason(), actor.WorkstationHealth().Detail, actor.WakeFailure())
			}
		})
	}
}

// A wake can fail before it asks for a workstation. That ends the calm of a
// move too.
func TestAWakeThatFailsBeforeItsWorkstationEndsThePending(t *testing.T) {
	actor, station, _ := startContained(t, store.Loop{})
	station.noListener.Store(true)
	moveTo(t, actor, store.ContainmentGVisor)
	eventually(t, "the workstation stopped for its move", func() bool { return actor.DownReason() == DownReasonContainmentPending })
	actor.Tick()
	eventually(t, "the wake failed", func() bool { return actor.DownReason() == DownReasonUnreachable })
	time.Sleep(100 * time.Millisecond) // a few health checks
	if actor.DownReason() != DownReasonUnreachable {
		t.Errorf("after the next checks it is down for %q, want unreachable", actor.DownReason())
	}
}

// Docker not answering doesn't change what the workstation runs under, and
// a move doesn't make an outage calm.
func TestADockerOutageKeepsTheContainment(t *testing.T) {
	actor, station, _ := startContained(t, store.Loop{})
	moveTo(t, actor, store.ContainmentGVisor)
	eventually(t, "the workstation stopped for its move", func() bool { return actor.DownReason() == DownReasonContainmentPending })
	eventually(t, "what it ran under read", func() bool { return actor.WorkstationContainment() == store.ContainmentStandard })
	station.set(runtime.Health{Detail: "docker daemon unreachable"})
	eventually(t, "the outage seen", func() bool { return actor.DownReason() == DownReasonUnreachable })
	if got := actor.WorkstationContainment(); got != store.ContainmentStandard {
		t.Errorf("during the outage the workstation reads %q, want standard", got)
	}
	station.set(runtime.Health{Missing: true, Detail: "workstation not found"})
	eventually(t, "no workstation read as none", func() bool { return actor.WorkstationContainment() == "" })
}

// An edit that lands between a loop's create and its start has no actor to
// tell, and the actor starts with the older row. The loop's first turn is
// under gVisor all the same.
func TestAMoveToGVisorBeforeTheLoopStartsIsNotLost(t *testing.T) {
	deps, station, older := storeContained(t, store.Loop{})
	station.set(runtime.Health{Missing: true, Detail: "workstation not found"})
	gvisor := store.ContainmentGVisor
	if _, err := deps.Store.Loops().Edit(context.Background(), older.ID, store.LoopEdit{Containment: &gvisor}); err != nil {
		t.Fatal(err)
	}
	actor := NewActor(deps, older)
	t.Cleanup(actor.Shutdown)
	actor.Tick()
	<-station.proc.sent
	eventually(t, "the workstation up", func() bool { return actor.WorkstationHealth().Up })
	if got := actor.WorkstationContainment(); got != store.ContainmentGVisor {
		t.Errorf("the turn runs under %q, want gvisor", got)
	}
}

// A wake that can't read which containment the loop has makes no
// workstation, rather than one that may be the wrong kind, and the loop
// keeps saying why.
func TestAWakeThatCannotReadTheContainmentMakesNoWorkstation(t *testing.T) {
	deps, station, loopRecord := storeContained(t, store.Loop{})
	station.set(runtime.Health{Missing: true, Detail: "workstation not found"})
	deps.Store = unreadableLoops{deps.Store}
	actor := NewActor(deps, loopRecord)
	t.Cleanup(actor.Shutdown)
	actor.Tick()
	refused := func() bool {
		return actor.DownReason() == DownReasonUnreachable && strings.Contains(actor.WorkstationHealth().Detail, "disk I/O error")
	}
	eventually(t, "the wake refused", refused)
	time.Sleep(100 * time.Millisecond) // a few health checks
	if !refused() {
		t.Errorf("after the next checks it is down for %q, %q; want the refusal kept", actor.DownReason(), actor.WorkstationHealth().Detail)
	}
	if health, _ := station.Health(context.Background(), loopRecord.ID); !health.Missing {
		t.Errorf("the wake made a workstation: %+v", health)
	}
}

// unreadableLoops is a store that can't read a loop's row.
type unreadableLoops struct{ store.Store }

func (st unreadableLoops) Loops() store.LoopStore { return noLoopRead{st.Store.Loops()} }

type noLoopRead struct{ store.LoopStore }

func (noLoopRead) Get(context.Context, string) (*store.Loop, error) {
	return nil, errors.New("disk I/O error")
}

// When the store can't say what an edit left, the loop is on gVisor if
// either the edit or the loop as it was has it.
func TestAnEditThatCannotBeReadBackKeepsGVisor(t *testing.T) {
	db := openTestStore(t)
	actor := &Actor{deps: Deps{Store: unreadableLoops{db}}}
	for _, row := range []struct{ edited, before, want string }{
		{store.ContainmentStandard, store.ContainmentGVisor, store.ContainmentGVisor},
		{store.ContainmentGVisor, store.ContainmentStandard, store.ContainmentGVisor},
		{store.ContainmentStandard, store.ContainmentStandard, store.ContainmentStandard},
	} {
		if got := actor.storedContainment(row.edited, row.before); got != row.want {
			t.Errorf("an edit to %q of a loop on %q leaves %q, want %q", row.edited, row.before, got, row.want)
		}
	}
}
