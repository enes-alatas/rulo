//go:build integration

package itest

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/datadir"
	"github.com/enes-alatas/rulo/internal/store"
)

// noTurn fails if any loop named in replies takes a turn whose reply
// contains the text given for it, checked across the whole window and at
// least once: a capped loop must stay asleep, and only waiting shows it.
func (s *server) noTurn(window time.Duration, replies map[string]string) {
	s.t.Helper()
	deadline := time.Now().Add(window)
	for {
		for loop, text := range replies {
			for _, tr := range s.turns(loop) {
				if strings.Contains(tr.ResultText, text) {
					s.t.Fatalf("%s took a turn while capped: %+v", loop, tr)
				}
			}
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// Above the plan cap every loop on the login sleeps at its next quiet
// boundary (ADR-0047), here the default, which both loops run on: unknown
// usage caps nothing; the turn whose usage crossed a threshold finishes and
// the message queued behind it waits; a loop that was asleep is capped too
// and keeps what it is told; and raising the threshold wakes both with
// what waited.
func TestThePlanCapSleepsTheFleetUntilAThresholdIsRaised(t *testing.T) {
	t.Parallel()
	srv := startServer(t, t.TempDir())
	srv.createLoop("spender", map[string]any{"workspace_path": workspaceWithScript(t,
		"first\n!usage 0.95 0.3 !hang 3\nheld\n")})
	srv.createLoop("bystander", map[string]any{"workspace_path": workspaceWithScript(t, "first\nlater\n")})
	for _, name := range []string{"spender", "bystander"} {
		srv.waitTurn(name, firstTurnWait, func(tr turn) bool { return strings.Contains(tr.ResultText, "first") })
	}
	if view := srv.planUsage(); view.Cap != nil {
		t.Fatalf("unknown usage capped the fleet: %+v", view.Cap)
	}

	srv.message("spender", "spend")
	srv.waitRunningTurn("spender", 30*time.Second, func(turn) bool { return true })
	srv.message("spender", "and again")
	srv.waitTurn("spender", 30*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "hung 3s") })
	srv.waitState("spender", "capped", 15*time.Second)
	srv.waitState("bystander", "capped", 15*time.Second)

	view := srv.planUsage()
	fiveHoursOut := time.Now().Add(5 * time.Hour).UnixMilli()
	if view.Cap == nil || !slices.Equal(view.Cap.Windows, []string{"five_hour"}) ||
		view.Cap.Until < fiveHoursOut-time.Minute.Milliseconds() || view.Cap.Until > fiveHoursOut {
		t.Fatalf("cap = %+v; want the five-hour window, until its reset five hours out", view.Cap)
	}
	if view.FiveHour == nil || view.FiveHour.CapPercent != 90 || view.SevenDay.CapPercent != 90 {
		t.Fatalf("windows = %+v %+v; want each to carry the default 90%% threshold", view.FiveHour, view.SevenDay)
	}
	if until := srv.loop("bystander").CappedUntil; until != view.Cap.Until {
		t.Fatalf("bystander capped_until = %d; want the cap's %d", until, view.Cap.Until)
	}

	srv.message("bystander", "while capped")
	srv.noTurn(3*time.Second, map[string]string{"spender": "held", "bystander": "later"})

	if resp, body := srv.do("PUT", "/api/settings", map[string]any{"plan_cap_five_hour_percent": 101}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a threshold of 101 answered %d %s; want 400", resp.StatusCode, body)
	}
	srv.mustJSON("PUT", "/api/settings", map[string]any{"plan_cap_five_hour_percent": 96}, nil)
	srv.waitTurn("spender", 30*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "held") })
	srv.waitTurn("bystander", 30*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "later") })
	if view := srv.planUsage(); view.Cap != nil || view.FiveHour.CapPercent != 96 {
		t.Fatalf("after raising the threshold: cap %+v, five_hour %+v", view.Cap, view.FiveHour)
	}
}

// A capped loop wakes on its own once the window over its threshold
// resets, and a Resume now wakes it at once without touching the
// thresholds (ADR-0047).
func TestThePlanCapLiftsAtTheResetAndOnResumeNow(t *testing.T) {
	t.Parallel()
	srv := startServer(t, t.TempDir())
	srv.createLoop("spender", map[string]any{"workspace_path": workspaceWithScript(t,
		"first\n!usage 0.95 0.3 resets=8 over\nwoke\n!usage 0.95 0.3 over again\nresumed\n")})
	srv.waitTurn("spender", firstTurnWait, func(tr turn) bool { return strings.Contains(tr.ResultText, "first") })

	srv.message("spender", "spend")
	srv.waitTurn("spender", 30*time.Second, func(tr turn) bool { return tr.ResultText == "over" })
	srv.waitState("spender", "capped", 15*time.Second)
	until := srv.loop("spender").CappedUntil
	srv.message("spender", "after the reset")
	woke := srv.waitTurn("spender", 30*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "woke") })
	if woke.StartedAt < until {
		t.Fatalf("the loop woke at %d, before the reset at %d", woke.StartedAt, until)
	}

	srv.message("spender", "spend again")
	srv.waitTurn("spender", 30*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "over again") })
	srv.waitState("spender", "capped", 15*time.Second)
	srv.message("spender", "resume")
	srv.noTurn(2*time.Second, map[string]string{"spender": "resumed"})

	var answered planUsagesJSON
	srv.mustJSON("POST", "/api/plan-cap/resume", nil, &answered)
	if resumed := answered.login("default"); resumed.Cap != nil || resumed.ResumedUntil < time.Now().Add(4*time.Hour).UnixMilli() {
		t.Fatalf("Resume now answered cap %+v, resumed_until %d; want no cap, held to the five-hour reset", resumed.Cap, resumed.ResumedUntil)
	}
	srv.waitTurn("spender", 30*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "resumed") })
	if settings := srv.settingsThresholds(); settings[0] != 90 || settings[1] != 90 {
		t.Fatalf("Resume now changed the thresholds to %v", settings)
	}
}

// settingsThresholds reads the plan cap's two thresholds from settings.
func (s *server) settingsThresholds() [2]int {
	s.t.Helper()
	var view struct {
		FiveHour int `json:"plan_cap_five_hour_percent"`
		SevenDay int `json:"plan_cap_seven_day_percent"`
	}
	s.mustJSON("GET", "/api/settings", nil, &view)
	return [2]int{view.FiveHour, view.SevenDay}
}

// Each Claude login has its own plan cap (ADR-0060): a login over a
// threshold sleeps the loops on it alone, while the default's loops keep
// taking turns; a loop moved off it wakes; Resume now names the login it
// lifts, and one naming the default leaves another login's cap. Cap again
// puts that login's cap back, and its loop sleeps again with no pause
// recorded (#1651). The loops are bare, which the API refuses to put on a
// login, so the test names one in the store: the cap holds a loop the
// same way on any runtime.
func TestThePlanCapSleepsOnlyTheLoopsOnTheLoginOver(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dataDir := t.TempDir()
	hub := startServer(t, dataDir)
	hub.createLoop("aster", map[string]any{"workspace_path": workspaceWithScript(t, "first\nanswered\n")})
	hub.createLoop("bloom", map[string]any{"workspace_path": workspaceWithScript(t, "first\n!usage 0.95 0.3 over\nheld\nagain\n")})
	hub.createLoop("dahlia", map[string]any{"workspace_path": workspaceWithScript(t, "first\nmoved\n")})
	for _, name := range []string{"aster", "bloom", "dahlia"} {
		hub.waitTurn(name, firstTurnWait, func(tr turn) bool { return strings.Contains(tr.ResultText, "first") })
	}
	hub.stop()
	db := openStoreAt(t, dataDir)
	if err := db.ClaudeLogins().Create(ctx, &store.ClaudeLogin{Name: "ada", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw, err := sql.Open("sqlite", "file:"+datadir.DBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE loops SET claude_login = 'ada' WHERE name IN ('bloom', 'dahlia')`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	hub = startServer(t, dataDir)

	hub.message("bloom", "spend")
	hub.waitTurn("bloom", 30*time.Second, func(tr turn) bool { return tr.ResultText == "over" })
	hub.waitState("bloom", "capped", 15*time.Second)
	hub.waitState("dahlia", "capped", 15*time.Second)
	hub.message("aster", "still here?")
	hub.waitTurn("aster", 30*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "answered") })

	view := hub.planUsages()
	ada := view.login("ada")
	if view.login("default").Cap != nil || ada.Cap == nil || !slices.Equal(ada.Cap.Windows, []string{"five_hour"}) {
		t.Fatalf("caps: default %+v, ada %+v; want ada's alone", view.login("default").Cap, ada.Cap)
	}
	if aster, bloom := hub.loop("aster").CappedUntil, hub.loop("bloom").CappedUntil; aster != 0 || bloom != ada.Cap.Until {
		t.Fatalf("capped_until: aster %d, bloom %d; want 0 and ada's %d", aster, bloom, ada.Cap.Until)
	}
	if hub.loop("bloom").UsageLimited {
		t.Fatal("bloom, under the plan cap alone, reads usage_limited")
	}

	hub.message("dahlia", "on the move")
	hub.message("bloom", "while capped")
	hub.noTurn(2*time.Second, map[string]string{"bloom": "held", "dahlia": "moved"})
	var moved loopView
	hub.mustJSON("PATCH", "/api/loops/dahlia", map[string]any{"claude_login": "default"}, &moved)
	hub.waitTurn("dahlia", 30*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "moved") })

	hub.wantRefusal("POST", "/api/plan-cap/resume", map[string]any{"claude_login": "nobody"}, 400, "claude_login")
	hub.mustJSON("POST", "/api/plan-cap/resume", nil, nil)
	hub.noTurn(time.Second, map[string]string{"bloom": "held"})
	var resumed planUsagesJSON
	hub.mustJSON("POST", "/api/plan-cap/resume", map[string]any{"claude_login": "ada"}, &resumed)
	if ada := resumed.login("ada"); ada.Cap != nil || ada.ResumedUntil < time.Now().Add(4*time.Hour).UnixMilli() || resumed.login("default").ResumedUntil != 0 {
		t.Fatalf("Resume now on ada answered ada %+v %d, default %d; want ada held off to its reset, the default untouched",
			ada.Cap, ada.ResumedUntil, resumed.login("default").ResumedUntil)
	}
	if ada := resumed.login("ada"); ada.ResumedCap == nil || ada.ResumedCap.Until != ada.ResumedUntil || resumed.login("default").ResumedCap != nil {
		t.Fatalf("after Resume now on ada: ada's resumed_cap %+v, the default's %+v; want ada's alone, until its hold",
			ada.ResumedCap, resumed.login("default").ResumedCap)
	}
	hub.waitTurn("bloom", 30*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "held") })

	hub.wantRefusal("POST", "/api/plan-cap/cap-again", map[string]any{"claude_login": "nobody"}, 400, "claude_login")
	var capped planUsagesJSON
	hub.mustJSON("POST", "/api/plan-cap/cap-again", map[string]any{"claude_login": "ada"}, &capped)
	if ada := capped.login("ada"); ada.Cap == nil || ada.Cap.Until != resumed.login("ada").ResumedUntil || ada.ResumedCap != nil {
		t.Fatalf("Cap again on ada answered cap %+v, resumed_cap %+v; want the cap back until its reset, nothing resumed", ada.Cap, ada.ResumedCap)
	}
	hub.mustJSON("POST", "/api/plan-cap/cap-again", map[string]any{"claude_login": "ada"}, nil)
	hub.waitState("bloom", "capped", 15*time.Second)
	if bloom := hub.loop("bloom"); bloom.CappedUntil != capped.login("ada").Cap.Until {
		t.Fatalf("bloom capped_until %d; want ada's %d", bloom.CappedUntil, capped.login("ada").Cap.Until)
	}
	hub.message("bloom", "capped again")
	hub.noTurn(2*time.Second, map[string]string{"bloom": "again"})
}

// When the plan's limit is reset before its window ends, the operator says
// the reading is out of date (#1870): the login's usage reads unknown, its
// cap lifts and the capped loop wakes with what waited. The first reading
// after is taken as it comes, though lower, and the raise-only rule holds
// again from there (ADR-0047).
func TestAReadingOutOfDateLiftsThePlanCap(t *testing.T) {
	t.Parallel()
	srv := startServer(t, t.TempDir())
	srv.createLoop("spender", map[string]any{"workspace_path": workspaceWithScript(t,
		"first\n!usage 0.3 0.95 over\n!usage 0.2 0.1 fresh\n!usage 0.1 0.05 lower\n")})
	srv.waitTurn("spender", firstTurnWait, func(tr turn) bool { return strings.Contains(tr.ResultText, "first") })

	srv.message("spender", "spend")
	srv.waitTurn("spender", 30*time.Second, func(tr turn) bool { return tr.ResultText == "over" })
	srv.waitState("spender", "capped", 15*time.Second)
	srv.message("spender", "after the early reset")
	srv.noTurn(2*time.Second, map[string]string{"spender": "fresh"})

	var answered planUsagesJSON
	srv.mustJSON("POST", "/api/plan-usage/clear", nil, &answered)
	if cleared := answered.login("default"); cleared.Cap != nil || cleared.SevenDay != nil ||
		!strings.Contains(cleared.Unknown, "out of date") {
		t.Fatalf("clearing the reading answered cap %+v, seven_day %+v, unknown %q; want no cap and an unknown reading",
			cleared.Cap, cleared.SevenDay, cleared.Unknown)
	}
	srv.waitTurn("spender", 30*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "fresh") })
	if view := srv.planUsage(); view.SevenDay == nil || view.SevenDay.UsedPercent != 10 || view.Cap != nil {
		t.Fatalf("after the clear: seven_day %+v, cap %+v; want the lower reading, 10%%, and no cap", view.SevenDay, view.Cap)
	}

	srv.message("spender", "and now?")
	srv.waitTurn("spender", 30*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "lower") })
	if view := srv.planUsage(); view.SevenDay == nil || view.SevenDay.UsedPercent != 10 {
		t.Fatalf("a lower reading after the first lowered it: seven_day %+v; want 10%%", view.SevenDay)
	}
}
