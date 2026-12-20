//go:build integration

package itest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/store"
)

// standingNote opens the note a resumed session gets when its standing
// instructions changed.
const standingNote = "[system note · your standing instructions changed]"

// A turn the plan's usage limit refuses holds the loop, capped, until the
// limit resets: no turn runs meanwhile, and what it is told waits. The
// turn after the reset carries the refused work and what came meanwhile,
// and a standing-instructions note at most once, as the instructions stand
// when it runs. A note the refused turn carried is in the session already,
// so it is not told again unless the instructions changed since (#1649,
// #1650).
func TestAUsageLimitHoldsTheLoopUntilItResets(t *testing.T) {
	t.Parallel()
	hub := startServer(t, t.TempDir())
	if err := os.MkdirAll(hub.fkState, 0o755); err != nil {
		t.Fatal(err)
	}
	limited := filepath.Join(hub.fkState, "usage-limited")
	hub.createLoop("aster", nil)
	for _, name := range []string{"briar", "cedar", "dahlia"} {
		hub.createLoop(name, nil)
	}
	hub.mustJSON("POST", "/api/channels", map[string]any{"name": "ops"}, nil)
	hub.wantRefusal("PUT", "/api/channels/ops/loops/aster", nil, 204, "")
	hub.waitTurn("aster", firstTurnWait, func(turn) bool { return true })
	hub.waitState("aster", "asleep", 60*time.Second)

	// refuse, with a reset a few seconds off, a turn that owes a note
	limit := func(seconds string) {
		if err := os.WriteFile(limited, []byte(seconds), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	limit("4")
	hub.wantRefusal("PUT", "/api/channels/ops/loops/briar", nil, 204, "")
	sent := time.Now().UnixMilli()
	hub.message("aster", "first")
	hub.waitTurn("aster", 30*time.Second, func(tn turn) bool { return tn.IsError && tn.StartedAt >= sent })
	hub.waitState("aster", "capped", 10*time.Second)
	if held := hub.loop("aster"); !held.UsageLimited || held.CappedUntil < sent+2000 || held.CappedUntil > sent+10000 {
		t.Fatalf("usage_limited %v, capped_until %d; want held by the usage limit until its reset about 4s after %d",
			held.UsageLimited, held.CappedUntil, sent)
	}

	// held: what it is told waits, and the instructions change again
	hub.message("aster", "second")
	hub.wantRefusal("PUT", "/api/channels/ops/loops/cedar", nil, 204, "")
	if err := os.Remove(limited); err != nil {
		t.Fatal(err)
	}
	refused := len(hub.turns("aster"))
	time.Sleep(time.Second)
	if got := len(hub.turns("aster")); got != refused {
		t.Fatalf("aster ran %d turns while the limit held it, want none", got-refused)
	}
	after := hub.waitTurn("aster", 30*time.Second, func(tn turn) bool { return !tn.IsError && tn.StartedAt >= sent })
	// ops as it stands after cedar joined during the hold, not as the
	// refused turn's note had it
	for _, want := range []string{"first", "second", "    channel:ops\n      loops: @briar, @cedar\n"} {
		if !strings.Contains(after.ResultText, want) {
			t.Errorf("the turn after the reset lacks %q:\n%s", want, after.ResultText)
		}
	}
	if notes := strings.Count(after.ResultText, standingNote); notes != 1 {
		t.Errorf("the turn after the reset carries the note %d times, want once:\n%s", notes, after.ResultText)
	}
	if hub.loop("aster").UsageLimited {
		t.Error("usage_limited after the reset, want false")
	}

	// a note the refused turn carried, with nothing changed since, is not
	// told again
	hub.waitState("aster", "asleep", 60*time.Second)
	limit("2")
	hub.wantRefusal("PUT", "/api/channels/ops/loops/dahlia", nil, 204, "")
	sent = time.Now().UnixMilli()
	hub.message("aster", "third")
	hub.waitTurn("aster", 30*time.Second, func(tn turn) bool { return tn.IsError && tn.StartedAt >= sent })
	if err := os.Remove(limited); err != nil {
		t.Fatal(err)
	}
	after = hub.waitTurn("aster", 30*time.Second, func(tn turn) bool { return !tn.IsError && tn.StartedAt >= sent })
	if !strings.Contains(after.ResultText, "third") || strings.Contains(after.ResultText, standingNote) {
		t.Errorf("the turn after the second reset = %q, want third and no note", after.ResultText)
	}
}

// The usage limit is the login's: a loop moved to another Claude login
// while the limit holds it is no longer under it, and wakes with what
// waited, though the refusal named no reset: the operator moving it is
// their say that it may go, and the turn it then runs clears the
// usage_limit problem the refusal opened. The loop is bare, which the API
// refuses to put on a login, so the test names one in the store (#1649).
func TestALoopMovedOffALimitedLoginWakes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := t.TempDir()
	hub := startServer(t, dataDir)
	hub.createLoop("aster", nil)
	hub.waitTurn("aster", firstTurnWait, func(turn) bool { return true })
	hub.stop()
	db := openStoreAt(t, dataDir)
	if err := db.ClaudeLogins().Create(ctx, &store.ClaudeLogin{Name: "ada", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw, err := openHubDB(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE loops SET claude_login = 'ada' WHERE name = 'aster'`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	hub = startServer(t, dataDir)
	hub.waitState("aster", "asleep", 60*time.Second)

	if err := os.MkdirAll(hub.fkState, 0o755); err != nil {
		t.Fatal(err)
	}
	limited := filepath.Join(hub.fkState, "usage-limited")
	if err := os.WriteFile(limited, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	sent := time.Now().UnixMilli()
	hub.message("aster", "first")
	hub.waitTurn("aster", 30*time.Second, func(tn turn) bool { return tn.IsError && tn.StartedAt >= sent })
	hub.waitState("aster", "capped", 10*time.Second)
	if err := os.Remove(limited); err != nil {
		t.Fatal(err)
	}
	hub.message("aster", "second")
	hub.noTurn(time.Second, map[string]string{"aster": "second"})

	hub.mustJSON("PATCH", "/api/loops/aster", map[string]any{"claude_login": "default"}, nil)
	after := hub.waitTurn("aster", 30*time.Second, func(tn turn) bool { return !tn.IsError && tn.StartedAt >= sent })
	for _, want := range []string{"first", "second"} {
		if !strings.Contains(after.ResultText, want) {
			t.Errorf("the turn after the move lacks %q:\n%s", want, after.ResultText)
		}
	}
	hub.waitState("aster", "asleep", 60*time.Second)
	if problems := hub.loop("aster").Problems; len(problems) != 0 {
		t.Errorf("problems after the turn = %+v, want the usage_limit one cleared", problems)
	}
}

// A refusal that names no reset holds the loop until the operator continues
// it: only they can tell when the limit has reset, so the hold opens the
// usage_limit problem, which tells the owner, and has no timer to lift it.
// Acknowledging the problem continues the loop with what waited (#1649).
func TestAUsageLimitWithNoResetWaitsForTheOperator(t *testing.T) {
	t.Parallel()
	hub := startServer(t, t.TempDir())
	if err := os.MkdirAll(hub.fkState, 0o755); err != nil {
		t.Fatal(err)
	}
	limited := filepath.Join(hub.fkState, "usage-limited")
	hub.createLoop("aster", nil)
	hub.waitTurn("aster", firstTurnWait, func(turn) bool { return true })
	hub.waitState("aster", "asleep", 60*time.Second)

	if err := os.WriteFile(limited, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	sent := time.Now().UnixMilli()
	hub.message("aster", "first")
	hub.waitTurn("aster", 30*time.Second, func(tn turn) bool { return tn.IsError && tn.StartedAt >= sent })
	hub.waitState("aster", "capped", 10*time.Second)
	held := hub.loop("aster")
	if len(held.Problems) != 1 || held.Problems[0].Symptom != "usage_limit" || held.Health != "failing" || held.CappedUntil != 0 || !held.UsageLimited {
		t.Fatalf("held: problems %+v, health %q, capped_until %d, usage_limited %v; want usage_limit alone, failing, no reset, and held by the usage limit",
			held.Problems, held.Health, held.CappedUntil, held.UsageLimited)
	}

	// the limit lifts, and nothing but the operator lets the loop go
	if err := os.Remove(limited); err != nil {
		t.Fatal(err)
	}
	hub.message("aster", "second")
	hub.noTurn(2*time.Second, map[string]string{"aster": "second"})

	hub.mustJSON("POST", "/api/loops/aster/problems/usage_limit/acknowledge", nil, nil)
	after := hub.waitTurn("aster", 30*time.Second, func(tn turn) bool { return !tn.IsError && tn.StartedAt >= sent })
	for _, want := range []string{"first", "second"} {
		if !strings.Contains(after.ResultText, want) {
			t.Errorf("the turn after the operator continued it lacks %q:\n%s", want, after.ResultText)
		}
	}
}

// A refused turn is in the session already, so the hub says none of it
// twice and lets it move nothing: the refused batch's tick is not put back
// for the turn after the reset, and a refusal leaves the loop's next tick
// where its last turn put it, rather than at the interval from the refusal
// (#1977). Both were seen on a live hub: one tick read twice, or once per
// refusal, and a 90m ask that came due after 53 minutes.
func TestAUsageLimitRefusalIsNotToldTwice(t *testing.T) {
	t.Parallel()
	hub := startServer(t, t.TempDir())
	if err := os.MkdirAll(hub.fkState, 0o755); err != nil {
		t.Fatal(err)
	}
	limited := filepath.Join(hub.fkState, "usage-limited")
	limit := func(seconds string) {
		if err := os.WriteFile(limited, []byte(seconds), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hub.createLoop("aster", nil)
	hub.waitTurn("aster", firstTurnWait, func(turn) bool { return true })
	hub.waitState("aster", "asleep", 60*time.Second)
	scheduled := hub.loop("aster").NextTickAt
	if scheduled == 0 {
		t.Fatal("no next tick after the first turn")
	}

	// a refused message turn moves no tick
	limit("3")
	sent := time.Now().UnixMilli()
	hub.message("aster", "first")
	hub.waitTurn("aster", 30*time.Second, func(tn turn) bool { return tn.IsError && tn.StartedAt >= sent })
	hub.waitState("aster", "capped", 10*time.Second)
	if got := hub.loop("aster").NextTickAt; got != scheduled {
		t.Errorf("next tick after the refusal = %d, want %d where the first turn put it", got, scheduled)
	}
	if err := os.Remove(limited); err != nil {
		t.Fatal(err)
	}
	hub.waitTurn("aster", 30*time.Second, func(tn turn) bool { return !tn.IsError && tn.StartedAt >= sent })
	hub.waitState("aster", "asleep", 60*time.Second)

	// a refused tick is not said again beside what waited for the reset
	limit("3")
	sent = time.Now().UnixMilli()
	hub.mustJSON("POST", "/api/loops/aster/wake", nil, nil)
	refused := hub.waitTurn("aster", 30*time.Second, func(tn turn) bool { return tn.IsError && tn.StartedAt >= sent })
	if refused.Trigger != "tick" {
		t.Fatalf("the refused turn's trigger = %q, want tick", refused.Trigger)
	}
	hub.waitState("aster", "capped", 10*time.Second)
	hub.message("aster", "second")
	if err := os.Remove(limited); err != nil {
		t.Fatal(err)
	}
	after := hub.waitTurn("aster", 30*time.Second, func(tn turn) bool { return !tn.IsError && tn.StartedAt >= sent })
	if !strings.Contains(after.ResultText, "second") || strings.Contains(after.ResultText, "[tick ·") {
		t.Errorf("the turn after the reset = %q, want second and no tick: the refused one is in the session", after.ResultText)
	}
	hub.waitState("aster", "asleep", 60*time.Second)
	for _, tn := range hub.turns("aster") {
		if tn.StartedAt >= sent && !tn.IsError && strings.Contains(tn.ResultText, "[tick ·") {
			t.Errorf("a turn after the reset carried a tick: %q", tn.ResultText)
		}
	}
}
