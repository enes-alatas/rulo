//go:build integration

package itest

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// When a cap lifts, the loops it held with messages waiting are let go one
// after another, an interval apart, and a loop nothing waited for takes no
// turn at the lift: it wakes at its next tick, as if it had slept (#1982).
// Every loop here is on the default login, which the spender's usage
// report caps; raising the threshold lifts the cap for all of them at once.
func TestALiftLetsItsLoopsGoAnIntervalApart(t *testing.T) {
	t.Parallel()
	const interval = 2 * time.Second
	hub := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--release-interval-sec", "2")
	hub.createLoop("spender", map[string]any{"workspace_path": workspaceWithScript(t,
		"first\n!usage 0.95 0.3 over\nspender woke\n")})
	hub.createLoop("idle", map[string]any{"workspace_path": workspaceWithScript(t, "first\nidle woke\n")})
	waiting := []string{"aster", "bloom", "dahlia"}
	for _, name := range waiting {
		hub.createLoop(name, map[string]any{"workspace_path": workspaceWithScript(t, "first\nheard\n")})
	}
	for _, name := range append([]string{"spender", "idle"}, waiting...) {
		hub.waitTurn(name, firstTurnWait, func(done turn) bool { return strings.Contains(done.ResultText, "first") })
	}

	hub.message("spender", "spend")
	hub.waitTurn("spender", 30*time.Second, func(done turn) bool { return done.ResultText == "over" })
	for _, name := range append([]string{"idle"}, waiting...) {
		hub.waitState(name, "capped", 15*time.Second)
	}
	for _, name := range waiting {
		hub.message(name, "while capped")
	}

	hub.mustJSON("PUT", "/api/settings", map[string]any{"plan_cap_five_hour_percent": 96}, nil)
	// one loop at least waits for its slot, still capped until it
	within(t, interval, "a loop waiting for its slot", func() bool {
		for _, name := range waiting {
			view := hub.loop(name)
			if view.ReleasePending && view.State == "capped" && view.CappedUntil > time.Now().UnixMilli() {
				return true
			}
		}
		return false
	})
	var starts []int64
	for _, name := range waiting {
		heard := hub.waitTurn(name, 30*time.Second, func(done turn) bool { return strings.Contains(done.ResultText, "heard") })
		starts = append(starts, heard.StartedAt)
	}
	slices.Sort(starts)
	for i := 1; i < len(starts); i++ {
		// slots are exactly the interval apart; a turn starts a little
		// after its slot, by however long its spawn took
		if gap := time.Duration(starts[i]-starts[i-1]) * time.Millisecond; gap < interval-500*time.Millisecond {
			t.Fatalf("first turns after the lift started %v apart (%v); want at least the %v interval", gap, starts, interval)
		}
	}
	hub.noTurn(interval, map[string]string{"spender": "spender woke", "idle": "idle woke"})
	for _, name := range []string{"spender", "idle"} {
		if view := hub.loop(name); view.State == "capped" {
			t.Fatalf("%s, nothing waiting for it, is still capped after the lift", name)
		}
	}
}
