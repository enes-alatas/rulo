//go:build integration

package itest

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// berlinTime is a fixed wake time in Berlin at the whole minute of at, on
// days, or every day for none.
func berlinTime(t *testing.T, at time.Time, days ...string) map[string]any {
	t.Helper()
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	wake := map[string]any{"time": at.In(berlin).Format("15:04"), "zone": "Europe/Berlin"}
	if len(days) > 0 {
		wake["days"] = days
	}
	return wake
}

// berlinDay is the weekday it is in Berlin at at, as the API names it.
func berlinDay(t *testing.T, at time.Time) string {
	t.Helper()
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	return strings.ToLower(at.In(berlin).Format("Mon"))
}

// nextMinute is the next whole minute that is at least lead away.
func nextMinute(lead time.Duration) time.Time {
	return time.Now().Add(lead + time.Minute).Truncate(time.Minute)
}

func (hub *server) setFixedWakes(loop string, wakes ...map[string]any) {
	hub.t.Helper()
	if wakes == nil {
		wakes = []map[string]any{}
	}
	hub.mustJSON("PATCH", "/api/loops/"+loop, map[string]any{"fixed_wakes": wakes}, nil)
}

// startSleeper starts a hub with a loop asleep after its first turn, whose
// own next wake is the hour it asked for. It returns that wake.
func startSleeper(t *testing.T, script string) (hub *server, own int64) {
	t.Helper()
	hub = startServer(t, t.TempDir())
	hub.createLoop("sleeper", map[string]any{"workspace_path": workspaceWithScript(t, script), "idle_timeout_sec": 1})
	hub.waitTurn("sleeper", firstTurnWait, func(turn) bool { return true })
	hub.waitState("sleeper", "asleep", 30*time.Second)
	own = hub.loop("sleeper").NextTickAt
	if ahead := time.Until(time.UnixMilli(own)); ahead < 50*time.Minute {
		t.Fatalf("the loop's own wake is only %s off, so this proves nothing", ahead)
	}
	return hub, own
}

// A loop is woken at a fixed time its operator set, though its own ask is
// later, and its next one is a day on. The turn reads as any other tick,
// and the loop's instructions don't change (#1898).
func TestALoopIsWokenAtItsFixedTime(t *testing.T) {
	t.Parallel()
	hub, _ := startSleeper(t, "done [next-wake: 1h]\ndone [next-wake: 1h]\n!echo\n")
	// joining the fleet channel changed its instructions since the first
	// turn; this one is told, so the next is told only of a later change
	hub.message("sleeper", "settle in")
	hub.waitTurn("sleeper", 30*time.Second, func(done turn) bool { return done.Trigger == "message" })
	hub.waitState("sleeper", "asleep", 30*time.Second)
	before := len(hub.turns("sleeper"))
	at := nextMinute(5 * time.Second)
	hub.setFixedWakes("sleeper", berlinTime(t, at))
	if next := hub.loop("sleeper").NextTickAt; next != at.UnixMilli() {
		t.Fatalf("the next wake is %s, want the fixed time, %s", time.UnixMilli(next), at)
	}

	woken := hub.waitTurn("sleeper", 90*time.Second, func(done turn) bool { return done.StartedAt >= at.UnixMilli() })
	if late := time.UnixMilli(woken.StartedAt).Sub(at); woken.Trigger != "tick" || late > 20*time.Second {
		t.Errorf("woken by %s, %s after the fixed time", woken.Trigger, late)
	}
	if turns := len(hub.turns("sleeper")); turns != before+1 {
		t.Errorf("%d turns, want the one the fixed time started", turns-before)
	}
	input := strings.Join(hub.turnInputs("sleeper")[woken.ID], "\n")
	if !strings.HasPrefix(input, "[tick ·") || strings.Contains(strings.ToLower(input), "fixed") {
		t.Errorf("the turn doesn't read as any other tick:\n%s", input)
	}
	if strings.Contains(woken.ResultText, "standing instructions changed") {
		t.Errorf("the fixed time changed the loop's instructions:\n%s", woken.ResultText)
	}

	if fixedAt := hub.fixedAt("sleeper"); fixedAt <= at.Add(22*time.Hour).UnixMilli() || fixedAt > at.Add(26*time.Hour).UnixMilli() {
		t.Errorf("the fixed time comes next at %s, want a day after %s", time.UnixMilli(fixedAt), at)
	}
}

// fixedAt is when the next of a loop's fixed wake times comes, which the
// API shows only while it is the loop's next wake.
func (hub *server) fixedAt(name string) int64 {
	hub.t.Helper()
	db, err := openHubDB(hub.dataDir, "mode=ro")
	if err != nil {
		hub.t.Fatal(err)
	}
	defer db.Close()
	var at int64
	if err := db.QueryRow(`SELECT fixed_at FROM schedule JOIN loops ON loops.id=loop_id WHERE name=?`, name).Scan(&at); err != nil {
		hub.t.Fatal(err)
	}
	return at
}

// A fixed time set for some weekdays wakes the loop on none of the others
// (#1898).
func TestAFixedTimeKeepsToItsDays(t *testing.T) {
	t.Parallel()
	hub, own := startSleeper(t, "done [next-wake: 1h]\n!echo\n")
	before := len(hub.turns("sleeper"))
	at := nextMinute(5 * time.Second)
	var others []string
	for day := 1; day < 7; day++ {
		others = append(others, berlinDay(t, at.AddDate(0, 0, day)))
	}
	hub.setFixedWakes("sleeper", berlinTime(t, at, others...))
	if next := hub.loop("sleeper").NextTickAt; next != own {
		t.Fatalf("the next wake is %s, want the loop's own, %s", time.UnixMilli(next), time.UnixMilli(own))
	}
	if fixedAt := time.UnixMilli(hub.fixedAt("sleeper")); berlinDay(t, fixedAt) != others[0] {
		t.Errorf("the fixed time comes next at %s, want tomorrow's %s", fixedAt, others[0])
	}
	time.Sleep(time.Until(at.Add(5 * time.Second)))
	if turns := len(hub.turns("sleeper")); turns != before {
		t.Fatalf("the loop took %d turns on a day the time is not set for", turns-before)
	}
}

// A fixed time that falls during a turn starts one of its own as soon as
// that turn ends (#1898).
func TestAFixedTimeDuringATurnStartsTheNext(t *testing.T) {
	t.Parallel()
	hub, _ := startSleeper(t, "done [next-wake: 1h]\n!hang 14\n!echo\n")
	at := nextMinute(8 * time.Second)
	hub.setFixedWakes("sleeper", berlinTime(t, at))
	time.Sleep(time.Until(at.Add(-7 * time.Second)))
	hub.message("sleeper", "work through it")
	during := hub.waitTurn("sleeper", 60*time.Second, func(done turn) bool { return strings.Contains(done.ResultText, "hung 14s") })
	if during.StartedAt >= at.UnixMilli() || during.EndedAt <= at.UnixMilli() {
		t.Fatalf("the turn ran from %s to %s, not across %s, so this proves nothing",
			time.UnixMilli(during.StartedAt), time.UnixMilli(during.EndedAt), at)
	}
	next := hub.waitTurn("sleeper", 20*time.Second, func(done turn) bool { return done.StartedAt >= during.EndedAt })
	if wait := time.Duration(next.StartedAt-during.EndedAt) * time.Millisecond; next.Trigger != "tick" || wait > 5*time.Second {
		t.Errorf("the turn after it was a %s's, %s later, want the fixed time's at once", next.Trigger, wait)
	}
}

// A fixed time that passes while the loop is paused is skipped: the resume
// gives the one wake it always does, and the next fixed time is tomorrow's
// (#1898).
func TestAPausedLoopSkipsItsFixedTime(t *testing.T) {
	t.Parallel()
	hub, _ := startSleeper(t, "done [next-wake: 1h]\n!echo\n")
	at := nextMinute(5 * time.Second)
	hub.setFixedWakes("sleeper", berlinTime(t, at))
	hub.mustJSON("POST", "/api/loops/sleeper/pause", nil, nil)
	before := len(hub.turns("sleeper"))
	if next := hub.loop("sleeper").NextTickAt; next != 0 {
		t.Fatalf("the paused loop's next wake is %s, want none", time.UnixMilli(next))
	}
	time.Sleep(time.Until(at.Add(5 * time.Second)))
	if turns := len(hub.turns("sleeper")); turns != before {
		t.Fatalf("the paused loop took %d turns at its fixed time", turns-before)
	}
	hub.mustJSON("POST", "/api/loops/sleeper/resume", nil, nil)
	hub.waitTurn("sleeper", 30*time.Second, func(done turn) bool { return done.StartedAt > at.UnixMilli() })
	hub.waitState("sleeper", "asleep", 30*time.Second)
	time.Sleep(5 * time.Second)
	if turns := len(hub.turns("sleeper")); turns != before+1 {
		t.Errorf("%d turns after the resume, want its own one", turns-before)
	}
	if fixedAt := hub.fixedAt("sleeper"); fixedAt <= at.UnixMilli() {
		t.Errorf("the fixed time comes next at %s, want the one after %s", time.UnixMilli(fixedAt), at)
	}
}

// Editing or removing a fixed time leaves the wake the loop asked for
// (#1898).
func TestAnEditOfAFixedTimeKeepsTheLoopsOwnWake(t *testing.T) {
	t.Parallel()
	hub, own := startSleeper(t, "done [next-wake: 1h]\n!echo\n")
	sooner, later := nextMinute(10*time.Minute), nextMinute(20*time.Minute)
	for _, step := range []struct {
		name  string
		wakes []map[string]any
		next  int64
	}{
		{"set", []map[string]any{berlinTime(t, sooner)}, sooner.UnixMilli()},
		{"edited", []map[string]any{berlinTime(t, later)}, later.UnixMilli()},
		{"past the loop's own", []map[string]any{berlinTime(t, sooner.Add(3*time.Hour))}, own},
		{"set again", []map[string]any{berlinTime(t, later), berlinTime(t, sooner)}, sooner.UnixMilli()},
		{"removed", nil, own},
	} {
		hub.setFixedWakes("sleeper", step.wakes...)
		if next := hub.loop("sleeper").NextTickAt; next != step.next {
			t.Errorf("%s: the next wake is %s, want %s", step.name, time.UnixMilli(next), time.UnixMilli(step.next))
		}
	}
}

// The hub refuses a list it can't keep and says why, and keeps the one the
// loop has; one it takes is served back in one form (#1898).
func TestTheHubRefusesAFixedTimeItCannotKeep(t *testing.T) {
	t.Parallel()
	hub := startServer(t, t.TempDir())
	hub.createLoop("sleeper", nil)
	var served struct {
		FixedWakes []struct {
			Time string   `json:"time"`
			Zone string   `json:"zone"`
			Days []string `json:"days"`
		} `json:"fixed_wakes"`
	}
	hub.mustJSON("PATCH", "/api/loops/sleeper", map[string]any{"fixed_wakes": []map[string]any{
		{"time": "7:00", "zone": "Europe/Berlin", "days": []string{"fri", "mon"}},
		{"time": "19:30", "zone": "UTC", "days": []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}},
	}}, &served)
	const kept = "[{07:00 Europe/Berlin [mon fri]} {19:30 UTC []}]"
	if got := fmt.Sprint(served.FixedWakes); got != kept {
		t.Fatalf("the hub keeps %s, want %s", got, kept)
	}

	eleven := make([]map[string]any, 11)
	for i := range eleven {
		eleven[i] = map[string]any{"time": fmt.Sprintf("%02d:00", i), "zone": "UTC"}
	}
	for _, row := range []struct {
		wakes []map[string]any
		why   string
	}{
		{eleven, "at most 10 fixed wake times, and this list has 11"},
		{[]map[string]any{{"time": "07:00", "zone": "Mars/Olympus"}}, `no time zone called "Mars/Olympus"`},
		{[]map[string]any{{"time": "07:00"}}, `no time zone called ""`},
		{[]map[string]any{{"time": "07:00", "zone": "Local"}}, `no time zone called "Local"`},
		{[]map[string]any{{"time": "25:00", "zone": "UTC"}}, `"25:00" is no time of day`},
		{[]map[string]any{{"time": "07:00", "zone": "UTC", "days": []string{"monday"}}}, `"monday", given for the fixed wake time 07:00, is no weekday`},
	} {
		resp, body := hub.do("PATCH", "/api/loops/sleeper", map[string]any{"fixed_wakes": row.wakes})
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), strings.ReplaceAll(row.why, `"`, `\"`)) {
			t.Errorf("%v: answered %d %s, want 400 saying %s", row.wakes, resp.StatusCode, body, row.why)
		}
	}
	hub.mustJSON("GET", "/api/loops/sleeper", nil, &served)
	if got := fmt.Sprint(served.FixedWakes); got != kept {
		t.Errorf("after the refusals the hub keeps %s, want %s", got, kept)
	}
}
