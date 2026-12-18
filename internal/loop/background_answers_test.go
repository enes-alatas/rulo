package loop

import (
	"testing"

	"github.com/enes-alatas/rulo/internal/store"
)

// A turn a background command's exit wakes answers a loop as the turn that
// started the command did (ADR-0025, #1971). The CLI reports how many
// commands run, never which one exited, so while a command a loop's turn
// started may be the one that exited, the turn answers.
func TestABackgroundTurnAnswersAsItsCommandsTurnDid(t *testing.T) {
	for _, row := range []struct {
		name string
		// starts is each turn that starts one command: true answers a loop
		starts []bool
		// exits is how many of them exit before the CLI's turn opens
		exits int
		want  bool
	}{
		{"a tick's command", []bool{false}, 1, false},
		{"a loop's answer's command", []bool{true}, 1, true},
		{"one of each, one exited: either may have", []bool{false, true}, 1, true},
		{"a loop's answer's command still running", []bool{true, false}, 0, true},
	} {
		actor := &Actor{}
		for _, answering := range row.starts {
			actor.turn, actor.turnAnswering = &store.Turn{}, answering
			actor.followAnsweringCommands(actor.background + 1)
			actor.background++
			actor.turn = nil
		}
		actor.followAnsweringCommands(actor.background - row.exits)
		actor.background -= row.exits
		if got := actor.backgroundTurnAnswers(); got != row.want {
			t.Errorf("%s: the background turn answers = %v, want %v", row.name, got, row.want)
		}
	}

	// once the commands a loop's answer started are gone, a later exit of
	// a tick's command wakes a turn that answers nobody
	actor := &Actor{}
	actor.turn, actor.turnAnswering = &store.Turn{}, true
	actor.followAnsweringCommands(1)
	actor.background = 1
	actor.turn, actor.turnAnswering = &store.Turn{}, false
	actor.followAnsweringCommands(2)
	actor.background = 2
	actor.turn = nil
	actor.followAnsweringCommands(0)
	actor.background = 0
	if !actor.backgroundTurnAnswers() {
		t.Fatal("the turn both exits woke does not answer")
	}
	actor.turn, actor.turnAnswering = &store.Turn{}, false
	actor.followAnsweringCommands(1)
	actor.background = 1
	actor.turn = nil
	actor.followAnsweringCommands(0)
	actor.background = 0
	if actor.backgroundTurnAnswers() {
		t.Fatal("a tick's command's exit, after the answer's are spent, answers a loop")
	}
}
