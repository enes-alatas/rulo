package loop

import (
	"context"
	"fmt"

	"github.com/enes-alatas/rulo/internal/runtime"
	"github.com/enes-alatas/rulo/internal/store"
)

// containmentPendingDetail is what the control room shows for a workstation
// that is down between a change of containment and the next wake.
const containmentPendingDetail = "stopped because the loop's containment changed; its next wake brings it up"

// ensure is the runtime's Ensure with what the actor remembers of a
// workstation's containment kept in step with it. The workstation is made
// under the containment that is stored: the actor's copy can miss an edit
// made while the loop was being created, before there was an actor to tell.
// No workstation is made when the store can't say.
func (actor *Actor) ensure(ctx context.Context, loopRuntime runtime.Runtime, spec runtime.Spec) error {
	if loopRuntime.Kind() == store.RuntimeDocker {
		stored, err := actor.deps.Store.Loops().Get(ctx, actor.loop.ID)
		if err != nil {
			err = fmt.Errorf("the loop's containment is not read: %w", err)
			actor.ensureRefusal = err.Error() // it may be a loop under gVisor
			return err
		}
		actor.loop.Containment = stored.Containment
		spec.Containment = stored.Containment
	}
	// a move that already failed counts on, since the failed try may have
	// removed the workstation that showed it
	keepsRefusal := spec.Containment == store.ContainmentGVisor || actor.moving() || actor.ensureRefusal != ""
	err := loopRuntime.Ensure(ctx, spec)
	actor.ensureRefusal = ""
	if err != nil {
		if keepsRefusal {
			actor.ensureRefusal = err.Error()
		}
		return err
	}
	actor.haltedForMove = false
	if spec.Containment != actor.WorkstationContainment() {
		actor.readContainment()
		actor.publishWorkstation()
	}
	return nil
}

// storedContainment is the containment an edit leaves the loop with. The
// edit's row may be older than one the actor already has, so the store is
// asked: every edit is stored before the actor hears of it, and the last one
// heard finds the final value. When the store can't say, gVisor wins if
// either row has it, so a loop an admin moved never goes back by mistake.
func (actor *Actor) storedContainment(edited, before string) string {
	stored, err := actor.deps.Store.Loops().Get(context.Background(), actor.loop.ID)
	if err == nil {
		return stored.Containment
	}
	actor.log().Error("the loop's containment is not read after an edit", "err", err)
	if edited == store.ContainmentGVisor {
		return edited
	}
	return before
}

// moving reports whether the loop's workstation is not yet the one its
// containment asks for: stopped for the move, or last seen under another.
func (actor *Actor) moving() bool {
	under := actor.WorkstationContainment()
	return actor.haltedForMove || under != "" && under != actor.loop.Containment
}

// containmentChanged acts on an edit of the loop's containment (ADR-0077).
// A loop moved to gVisor leaves its plain container at once, or after the
// turn in flight: a live process closes at its next quiet boundary, and its
// exit leaves the container. One moved back stays where it is until its
// next wake.
func (actor *Actor) containmentChanged() {
	actor.ensureRefusal = ""
	actor.moveTried = false
	if actor.loop.Containment != store.ContainmentGVisor {
		return
	}
	actor.refreshEnv()
	if actor.proc == nil {
		actor.checkWorkstation()
	}
}

// leavePlainContainer stops the workstation of a loop under gVisor that
// still runs in a plain container, with what was left running in it, when
// no claude runs there. One that can't be stopped is tried again at the
// next check, and no turn runs in it either way (ADR-0077).
func (actor *Actor) leavePlainContainer() {
	if actor.loop.Containment != store.ContainmentGVisor || actor.proc != nil || actor.loop.WorkstationOff {
		return
	}
	loopRuntime := actor.deps.runtimeFor(actor.loop.Runtime)
	if loopRuntime == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), powerTimeout)
	defer cancel()
	health, err := loopRuntime.Health(ctx, actor.loop.ID)
	if err != nil || !health.Up || health.Containment != store.ContainmentStandard {
		return
	}
	if err := loopRuntime.Halt(ctx, actor.loop.ID); err != nil {
		actor.log().Error("a workstation in a plain container is not stopped, though its loop is moved to gVisor", "err", err)
		return
	}
	actor.haltedForMove = true
	actor.storeHubEvent("workstation_halted", `{"reason":"containment"}`)
	if !actor.moveTried {
		actor.setWorkstationDown(DownReasonContainmentPending, containmentPendingDetail)
	}
}

// readContainment reads what the loop's workstation runs under now.
func (actor *Actor) readContainment() {
	loopRuntime := actor.deps.runtimeFor(actor.loop.Runtime)
	if loopRuntime == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), healthCheckTimeout)
	defer cancel()
	if health, err := loopRuntime.Health(ctx, actor.loop.ID); err == nil {
		actor.noteContainment(health)
	}
}

// containmentKnown reports whether health says what the workstation runs
// under, or that there is none. It says neither while the daemon is
// unreachable, which Health reports as down and not as an error.
func containmentKnown(health runtime.Health) bool {
	return health.Containment != "" || health.Missing
}

// noteContainment records what health says the workstation runs under. One
// that doesn't say keeps the last answer.
func (actor *Actor) noteContainment(health runtime.Health) {
	if containmentKnown(health) {
		actor.containmentSnap.Store(health.Containment)
	}
}

// WorkstationContainment is what the loop's workstation runs under as last
// seen, which is not the loop's own containment until a loop that was moved
// has woken, and "" while the hub knows of no workstation (safe from any
// goroutine).
func (actor *Actor) WorkstationContainment() string {
	containment, _ := actor.containmentSnap.Load().(string)
	return containment
}
