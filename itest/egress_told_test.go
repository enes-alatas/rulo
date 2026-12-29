//go:build integration

package itest

import (
	"strings"
	"testing"
	"time"
)

// startAsker starts a hub with a sleeping loop that made asks, each for one
// host or several with spaces between, and returns their requests' ids. The
// loop runs bare, since the runner may have no docker daemon: its row is a
// docker loop's only while it asks. Its proxy never runs, so an allowed host
// is never in force there; the docker row dockerAllowedLoopReachesItsHost
// covers one that is.
func startAsker(t *testing.T, dataDir string, asks ...string) (hub *server, ids []string) {
	t.Helper()
	hub = startServer(t, dataDir)
	hub.createLoop("gardener", map[string]any{"fleet": false})
	hub.waitTurn("gardener", 30*time.Second, func(turn) bool { return true })
	hub.waitState("gardener", "asleep", 30*time.Second)
	runAs := func(kind string) {
		t.Helper()
		db, err := openHubDB(hub.dataDir)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`UPDATE loops SET runtime=? WHERE name='gardener'`, kind); err != nil {
			t.Fatal(err)
		}
	}
	runAs("docker")
	for _, ask := range asks {
		ids = append(ids, hub.askEgressHosts("gardener", "to build", strings.Fields(ask)...)[0].Request)
	}
	runAs("bare")
	return hub, ids
}

// toldOfEgress is the loop's completed turns that told it of its requests.
func (hub *server) toldOfEgress(name string) []turn {
	hub.t.Helper()
	var told []turn
	for _, done := range hub.completed(name) {
		if isToldOfEgress(done) {
			told = append(told, done)
		}
	}
	return told
}

func wantToldOfEgress(t *testing.T, told turn, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(told.ResultText, line) {
			t.Errorf("the turn lacks %q:\n%s", line, told.ResultText)
		}
	}
}

func isToldOfEgress(done turn) bool {
	return strings.Contains(done.ResultText, "[your egress requests ·")
}

// An admin's decisions wake the loop that asked, once for two made close
// together, and the turn tells both, the reject with its note (#2046).
func TestTwoEgressDecisionsWakeTheLoopOnce(t *testing.T) {
	t.Parallel()
	hub, ids := startAsker(t, t.TempDir(), "pkg.example.dev", "db.example.dev:5432")
	hub.mustJSON("POST", "/api/egress-requests/"+ids[0]+"/reject", map[string]string{"note": "use the mirror"}, nil)
	hub.mustJSON("POST", "/api/egress-requests/"+ids[1]+"/allow", map[string]string{"for": "hub"}, nil)

	told := hub.waitTurn("gardener", 40*time.Second, isToldOfEgress)
	wantToldOfEgress(t, told,
		`- pkg.example.dev: rejected by operator, with the note "use the mirror".`,
		"- db.example.dev:5432: allowed by operator, but the egress proxy has not taken it yet")
	if told.Trigger != "message" || strings.Contains(told.ResultText, "[tick ·") {
		t.Errorf("the decisions did not wake the loop alone: %s\n%s", told.Trigger, told.ResultText)
	}

	// told once: the next turn is about something else
	hub.message("gardener", "carry on")
	hub.waitTurn("gardener", 30*time.Second, func(done turn) bool { return strings.Contains(done.ResultText, "carry on") })
	if again := hub.toldOfEgress("gardener"); len(again) != 1 {
		t.Errorf("%d turns told the decisions, want one", len(again))
	}

	// a rejection allowed after all is news again
	hub.mustJSON("POST", "/api/egress-requests/"+ids[0]+"/allow", map[string]string{"for": "hub"}, nil)
	hub.waitTurn("gardener", 40*time.Second, func(done turn) bool {
		return strings.Contains(done.ResultText, "- pkg.example.dev: allowed by operator")
	})
}

// A request of several hosts wakes the loop once for its decision, and tells
// it what became of each. A host an admin adds by hand is told at once, while
// the others keep waiting (#2072).
func TestADecisionOnSeveralHostsTellsEachInOneTurn(t *testing.T) {
	t.Parallel()
	hub, ids := startAsker(t, t.TempDir(), "pkg.example.dev cdn.example.dev db.example.dev:5432")
	hub.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": "cdn.example.dev"}, nil)
	early := hub.waitTurn("gardener", 40*time.Second, isToldOfEgress)
	wantToldOfEgress(t, early, "- cdn.example.dev: allowed by operator")
	if strings.Contains(early.ResultText, "pkg.example.dev") {
		t.Errorf("the turn tells of a host that still waits:\n%s", early.ResultText)
	}

	hub.mustJSON("POST", "/api/egress-requests/"+ids[0]+"/reject", map[string]any{"note": "use the mirror", "version": 1}, nil)
	const why = `: rejected by operator, with the note "use the mirror".`
	decided := hub.waitTurn("gardener", 40*time.Second, func(done turn) bool { return strings.Contains(done.ResultText, "- pkg.example.dev") })
	wantToldOfEgress(t, decided, "- pkg.example.dev"+why, "- db.example.dev:5432"+why)
	if strings.Contains(decided.ResultText, "cdn.example.dev") {
		t.Errorf("the turn tells of the host added by hand again:\n%s", decided.ResultText)
	}
	time.Sleep(13 * time.Second) // past another wake, had one been owed
	if told := hub.toldOfEgress("gardener"); len(told) != 2 {
		t.Errorf("%d turns told of the request, want two", len(told))
	}
}

// A paused loop is not woken for a decision, and reads it on the turn it
// takes once it is resumed (#2046).
func TestAPausedLoopReadsAnEgressDecisionWhenResumed(t *testing.T) {
	t.Parallel()
	hub, ids := startAsker(t, t.TempDir(), "pkg.example.dev")
	hub.mustJSON("POST", "/api/loops/gardener/pause", nil, nil)
	before := len(hub.turns("gardener"))
	hub.mustJSON("POST", "/api/egress-requests/"+ids[0]+"/reject", map[string]string{}, nil)
	time.Sleep(13 * time.Second) // past the wake a running loop would get
	if after := len(hub.turns("gardener")); after != before {
		t.Fatalf("the paused loop took %d turns for the decision", after-before)
	}
	hub.mustJSON("POST", "/api/loops/gardener/resume", nil, nil)
	wantToldOfEgress(t, hub.waitTurn("gardener", 30*time.Second, isToldOfEgress), "- pkg.example.dev: rejected by operator. Don't ask")
}

// A hub that stops between the decision and the loop's turn still tells it
// (#2046).
func TestAnEgressDecisionOutlivesAHubRestart(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	hub, ids := startAsker(t, dataDir, "pkg.example.dev")
	hub.mustJSON("POST", "/api/egress-requests/"+ids[0]+"/reject", map[string]string{"note": "no"}, nil)
	hub.stop()
	hub = startServer(t, dataDir)
	if early := hub.toldOfEgress("gardener"); len(early) != 0 {
		t.Fatalf("told before the restart: %+v, so this proves nothing", early)
	}
	wantToldOfEgress(t, hub.waitTurn("gardener", 40*time.Second, isToldOfEgress), `with the note "no"`)
}

// A turn the CLI starts itself on a command's exit carries no notes, so a
// decision made meanwhile is still owed when such turns end, and its wake
// tells it (#2046).
func TestACommandsTurnSpendsNoEgressDecision(t *testing.T) {
	t.Parallel()
	hub, ids := startAsker(t, t.TempDir(), "pkg.example.dev")
	hub.leaveTwoCommands("gardener")
	hub.mustJSON("POST", "/api/egress-requests/"+ids[0]+"/reject", map[string]string{"note": "no"}, nil)
	hub.waitTwoCommands("gardener")
	if early := hub.toldOfEgress("gardener"); len(early) != 0 {
		t.Fatalf("told before the commands' turns ended: %+v, so this proves nothing", early)
	}
	wantToldOfEgress(t, hub.waitTurn("gardener", 40*time.Second, isToldOfEgress), `with the note "no"`)
}
