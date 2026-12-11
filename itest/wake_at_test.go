//go:build integration

package itest

import (
	"strings"
	"testing"
	"time"
)

// A loop can ask to wake at a time of day in a named zone (#1897): the hub
// sets its next wake to the next time the clock there reads it, past the
// loop's longest wake, and that is the next wake the loop record serves.
func TestALoopAsksToWakeAtATimeOfDay(t *testing.T) {
	t.Parallel()
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	// ten hours out, beyond the 4h longest wake, on a whole minute
	want := time.Now().Add(10 * time.Hour).In(berlin).Truncate(time.Minute)
	ask := want.Format("15:04") + " Europe/Berlin"
	ws := workspaceWithScript(t, "report later [next-wake: "+ask+"]\n")
	hub := startServer(t, t.TempDir())
	hub.createLoop("reporter", map[string]any{"workspace_path": ws, "max_wake_sec": 14400})
	hub.waitTurn("reporter", firstTurnWait, func(tr turn) bool { return strings.Contains(tr.ResultText, "report later") })

	var got time.Time
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if got = time.UnixMilli(hub.loop("reporter").NextTickAt); got.Equal(want) {
			return
		}
	}
	t.Fatalf("asked [next-wake: %s]: next wake %s, want %s", ask, got.In(berlin), want)
}

// An ask the hub cannot wake as written is not silently something else
// (#1897): an unknown zone and a time that is no time of day leave the
// loop's interval, and its next turn, whatever woke it, is told what was
// wrong and what was used, once.
func TestAClockTimeAskTheHubCannotWakeIsTold(t *testing.T) {
	t.Parallel()
	ws := workspaceWithScript(t, "first [next-wake: 07:00 Mars/Olympus]\n"+
		"second [next-wake: 25:00]\n"+
		"third [next-wake: 1h]\n"+
		"fourth\n")
	hub := startServer(t, t.TempDir())
	hub.createLoop("reporter", map[string]any{"workspace_path": ws})
	hub.waitTurn("reporter", firstTurnWait, func(tr turn) bool { return strings.Contains(tr.ResultText, "first") })
	// the harness's interval is an hour, the trailer's zone none
	if next := time.Until(time.UnixMilli(hub.loop("reporter").NextTickAt)); next < 59*time.Minute || next > time.Hour {
		t.Fatalf("an unknown zone set the next wake %s out, want the interval, 1h", next)
	}

	inputs := func(result string) string {
		t.Helper()
		hub.message("reporter", "go on")
		tr := hub.waitTurn("reporter", 15*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, result) })
		return strings.Join(hub.turnInputs("reporter")[tr.ID], "\n---\n")
	}
	if told := inputs("second"); !strings.Contains(told, "[your next-wake ·") ||
		!strings.Contains(told, `[next-wake: 07:00 Mars/Olympus], but the hub knows no time zone called "Mars/Olympus"`) ||
		!strings.Contains(told, "your default interval, 1h after that turn") {
		t.Fatalf("the turn after an unknown zone was told:\n%s", told)
	}
	if told := inputs("third"); !strings.Contains(told, "[next-wake: 25:00], which is no time of day") ||
		strings.Contains(told, "Mars/Olympus") {
		t.Fatalf("the turn after 25:00 was told:\n%s", told)
	}
	if told := inputs("fourth"); strings.Contains(told, "[your next-wake ·") {
		t.Fatalf("a turn after a duration ask was told of a next-wake:\n%s", told)
	}
}
