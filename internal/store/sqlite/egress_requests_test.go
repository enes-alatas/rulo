package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/enes-alatas/rulo/internal/store"
)

// askEgress asks for hosts as the loop and returns the request the first of
// them is in.
func askEgress(t *testing.T, db *DB, loopID string, hosts ...string) string {
	t.Helper()
	ask := store.EgressAsk{LoopID: loopID, Reason: "to build", At: 2}
	for _, host := range hosts {
		ask.Hosts = append(ask.Hosts, store.EgressAskHost{Host: host, Overlapping: []string{host}})
	}
	outcomes, err := db.EgressRequests().Ask(context.Background(), ask)
	if err != nil || len(outcomes) != len(hosts) || outcomes[0].RequestID == "" {
		t.Fatalf("asking for %q = %+v, %v", hosts, outcomes, err)
	}
	return outcomes[0].RequestID
}

// A team made from a channel takes loops that were in none, so what they
// asked for in no team is withdrawn as by any other move (#2043).
func TestATeamMadeFromAChannelWithdrawsItsLoopsEgressAsks(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	asking := testLoop()
	if err := db.Loops().Create(ctx, asking); err != nil {
		t.Fatal(err)
	}
	if err := db.Channels().Create(ctx, &store.Channel{Name: "garden", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if err := db.Channels().AddLoop(ctx, "garden", asking.ID, 1); err != nil {
		t.Fatal(err)
	}
	id := askEgress(t, db, asking.ID, "pkg.example.dev")
	if err := db.Teams().CreateFromChannel(ctx, &store.Team{Name: "red", HomeChannel: "garden", CreatedAt: 3}); err != nil {
		t.Fatal(err)
	}
	got, err := db.EgressRequests().Get(ctx, id)
	if err != nil || got.State != store.EgressRequestWithdrawn || got.Hosts[0].DecidedAt != 3 || got.Hosts[0].Loops[0].WithdrawnAt != 3 {
		t.Fatalf("the ask after the team was made = %+v, %v; want it withdrawn at 3", got, err)
	}
}

// An allow that can't be stored in full stores nothing: the host stays off
// the list and the request stays pending (#2043).
func TestAnEgressAllowIsOneWrite(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.Teams().Create(ctx, &store.Team{Name: "red", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	asking := testLoop()
	asking.Team = "red"
	if err := db.Loops().Create(ctx, asking); err != nil {
		t.Fatal(err)
	}
	id := askEgress(t, db, asking.ID, "pkg.example.dev", "cdn.example.dev")
	// the list takes the first host, then its state fails its check
	if err := db.EgressRequests().Allow(ctx, id, store.EgressDecision{By: "ada", At: 3, For: "nobody", Version: 1}); err == nil {
		t.Fatal("an allow for no list was stored")
	}
	red, err := db.Teams().Get(ctx, "red")
	if err != nil || len(red.Egress.Hosts) != 0 {
		t.Errorf("red's list after the failed allow = %+v, %v; want it empty", red.Egress, err)
	}
	if got, err := db.EgressRequests().Get(ctx, id); err != nil || got.State != store.EgressRequestPending {
		t.Errorf("the request after the failed allow = %+v, %v; want it pending", got, err)
	}
	if err := db.EgressRequests().Allow(ctx, "egress_none", store.EgressDecision{For: store.EgressForHub}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("allowing a request the hub doesn't have = %v, want ErrNotFound", err)
	}
}

// Only a decision that is about a loop makes it untold again: not one made
// after it left the request, and not its own leaving of a rejected one
// (#2043).
func TestALoopStaysToldOfWhatIsNotNewToIt(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	for _, team := range []string{"red", "blue"} {
		if err := db.Teams().Create(ctx, &store.Team{Name: team, CreatedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	gardener, mason := testLoop(), testLoop()
	gardener.Name, gardener.Team = "gardener", "red"
	mason.ID, mason.Name, mason.Team = "loop_mason", "mason", "red"
	var shared, rejected string
	for _, asking := range []*store.Loop{gardener, mason} {
		if err := db.Loops().Create(ctx, asking); err != nil {
			t.Fatal(err)
		}
		for host, id := range map[string]*string{"pkg.example.dev": &shared, "cdn.example.dev": &rejected} {
			*id = askEgress(t, db, asking.ID, host)
		}
	}
	tell := func() {
		t.Helper()
		if _, err := db.db.ExecContext(ctx, `UPDATE egress_request_loops SET told_at=9`); err != nil {
			t.Fatal(err)
		}
	}
	wantTold := func(when, id string, gardenerTold, masonTold int64) {
		t.Helper()
		request, err := db.EgressRequests().Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, asking := range request.Hosts[0].Loops {
			want := gardenerTold
			if asking.Name == "mason" {
				want = masonTold
			}
			if asking.ToldAt != want {
				t.Errorf("%s: %s was told at %d, want %d", when, asking.Name, asking.ToldAt, want)
			}
		}
	}

	if err := db.EgressRequests().Reject(ctx, rejected, store.EgressDecision{By: "ada", At: 3}); err != nil {
		t.Fatal(err)
	}
	tell()
	blue := "blue"
	if _, err := db.Loops().Edit(ctx, gardener.ID, store.LoopEdit{Team: &blue, UpdatedAt: 4}); err != nil {
		t.Fatal(err)
	}
	wantTold("after leaving a rejected request", rejected, 9, 9)
	tell()
	if err := db.EgressRequests().Allow(ctx, shared, store.EgressDecision{By: "ada", At: 5, For: store.EgressForTeam}); err != nil {
		t.Fatal(err)
	}
	wantTold("after an allow for the team it left", shared, 9, 0)
}

// A loop is told each outcome once. One that changed between the read and
// the mark stays untold, and a loop that left a request is told that, not
// what became of the request since (#2046).
func TestALoopIsToldEachEgressOutcomeOnce(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	if err := db.Teams().Create(ctx, &store.Team{Name: "red", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	loops := map[string]string{}
	for _, name := range []string{"gardener", "mason"} {
		asking := testLoop()
		asking.ID, asking.Name, asking.Team = "loop_"+name, name, "red"
		if err := db.Loops().Create(ctx, asking); err != nil {
			t.Fatal(err)
		}
		loops[name] = asking.ID
	}
	requests := db.EgressRequests()
	ask := func(name, host string) string { return askEgress(t, db, loops[name], host) }
	wantUntold := func(when, name string, want ...store.EgressOutcome) []store.EgressOutcome {
		t.Helper()
		got, err := requests.Untold(ctx, loops[name])
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: %s is owed %+v, want %+v", when, name, got, want)
		}
		return got
	}

	shared := ask("gardener", "pkg.example.dev")
	ask("mason", "pkg.example.dev")
	wantUntold("while it is pending", "gardener")
	if err := requests.Reject(ctx, shared, store.EgressDecision{By: "ada", At: 3, Note: "no"}); err != nil {
		t.Fatal(err)
	}
	rejected := store.EgressOutcome{RequestID: shared, Host: "pkg.example.dev", State: "rejected", By: "ada", Note: "no", At: 3}
	stale := wantUntold("rejected", "gardener", rejected)

	if err := requests.Allow(ctx, shared, store.EgressDecision{By: "bea", At: 4, For: store.EgressForHub}); err != nil {
		t.Fatal(err)
	}
	if err := requests.MarkTold(ctx, loops["gardener"], stale, 5); err != nil {
		t.Fatal(err)
	}
	allowed := store.EgressOutcome{RequestID: shared, Host: "pkg.example.dev", State: "allowed", By: "bea", At: 4}
	news := wantUntold("allowed while a turn told the rejection", "gardener", allowed)
	if err := requests.MarkTold(ctx, loops["gardener"], news, 6); err != nil {
		t.Fatal(err)
	}
	wantUntold("told", "gardener")
	wantUntold("when only gardener was told", "mason", allowed)

	left := ask("gardener", "cdn.example.dev")
	ask("mason", "cdn.example.dev")
	none := ""
	if _, err := db.Loops().Edit(ctx, loops["gardener"], store.LoopEdit{Team: &none, UpdatedAt: 7}); err != nil {
		t.Fatal(err)
	}
	if err := requests.Reject(ctx, left, store.EgressDecision{By: "ada", At: 8, Note: "for mason"}); err != nil {
		t.Fatal(err)
	}
	gone := wantUntold("after leaving the team", "gardener", store.EgressOutcome{RequestID: left, Host: "cdn.example.dev", State: "withdrawn", At: 7})
	if err := requests.MarkTold(ctx, loops["gardener"], gone, 9); err != nil {
		t.Fatal(err)
	}
	wantUntold("told of the withdrawal", "gardener")
}

// A request whose loops have partly left is decided for the hosts still
// asked for, and the rejected one nobody asks for any more doesn't hold it
// back (#2072).
func TestADecisionLeavesOutAHostNoLoopAsksForAnyMore(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	if err := db.Teams().Create(ctx, &store.Team{Name: "red", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"gardener", "mason"} {
		asking := testLoop()
		asking.ID, asking.Name, asking.Team = "loop_"+name, name, "red"
		if err := db.Loops().Create(ctx, asking); err != nil {
			t.Fatal(err)
		}
	}
	id := askEgress(t, db, "loop_gardener", "pkg.example.dev", "cdn.example.dev")
	if joined := askEgress(t, db, "loop_mason", "cdn.example.dev"); joined != id {
		t.Fatalf("mason's ask went into %s, want gardener's %s", joined, id)
	}
	if err := db.EgressRequests().Reject(ctx, id, store.EgressDecision{By: "ada", At: 3, Version: 1}); err != nil {
		t.Fatal(err)
	}
	none := ""
	if _, err := db.Loops().Edit(ctx, "loop_gardener", store.LoopEdit{Team: &none, UpdatedAt: 4}); err != nil {
		t.Fatal(err)
	}
	if err := db.EgressRequests().Allow(ctx, id, store.EgressDecision{By: "ada", At: 5, For: store.EgressForTeam, Version: 1}); err != nil {
		t.Fatal(err)
	}
	got, err := db.EgressRequests().Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.EgressRequestAllowed || got.Hosts[0].State != store.EgressRequestWithdrawn || got.Hosts[1].State != store.EgressRequestAllowed {
		t.Errorf("the request = %+v; want it allowed, for mason's host alone", got)
	}
	red, err := db.Teams().Get(ctx, "red")
	if err != nil || !slices.Equal(red.Egress.Hosts, []string{"cdn.example.dev"}) {
		t.Errorf("red's list = %q, %v; want cdn.example.dev alone", red.Egress.Hosts, err)
	}
}

// An allow whose request lost a host since it was read stores nothing when
// it would close other asks: one of them may be for the host that left, which
// it puts on no list (#2072).
func TestAnAllowClosesNoAskForAHostItNoLongerLists(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	teams := map[string]string{"gardener": "red", "mason": "red", "sailor": "blue"}
	for _, team := range []string{"red", "blue"} {
		if err := db.Teams().Create(ctx, &store.Team{Name: team, CreatedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	for name, team := range teams {
		asking := testLoop()
		asking.ID, asking.Name, asking.Team = "loop_"+name, name, team
		if err := db.Loops().Create(ctx, asking); err != nil {
			t.Fatal(err)
		}
	}
	id := askEgress(t, db, "loop_gardener", "pkg.example.dev", "cdn.example.dev")
	askEgress(t, db, "loop_mason", "pkg.example.dev")
	theirs := askEgress(t, db, "loop_sailor", "cdn.example.dev")
	read, err := db.EgressRequests().Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	none := ""
	if _, err := db.Loops().Edit(ctx, "loop_gardener", store.LoopEdit{Team: &none, UpdatedAt: 3}); err != nil {
		t.Fatal(err)
	}

	decision := store.EgressDecision{By: "ada", At: 4, For: store.EgressForHub, Version: 1, Hosts: read.ToDecide(),
		Covered: []store.EgressHostRef{{RequestID: theirs, Host: "cdn.example.dev"}}}
	if err := db.EgressRequests().Allow(ctx, id, decision); !errors.Is(err, store.ErrEgressRequestChanged) {
		t.Errorf("allowing a request that lost a host = %v, want ErrEgressRequestChanged", err)
	}
	for _, pending := range []string{id, theirs} {
		if got, err := db.EgressRequests().Get(ctx, pending); err != nil || got.State != store.EgressRequestPending {
			t.Errorf("after the refused allow %s = %+v, %v; want it pending", pending, got, err)
		}
	}
	if sources, err := db.EgressRequests().Sources(ctx, ""); err != nil || len(sources) != 0 {
		t.Errorf("the refused allow listed %v, %v", sources, err)
	}
}

// An upgrade keeps each request of one host under its id, with what was
// decided, who asked, and which list still holds its host (#2072).
func TestTheUpgradeKeepsEachEgressRequest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	raw := openBefore(t, path, "0098_egress_request_hosts.sql")
	for _, stmt := range []string{
		`INSERT INTO teams (name, created_at) VALUES ('red', 1)`,
		`INSERT INTO loops (id, name, team, created_at, updated_at) VALUES ('l1', 'gardener', 'red', 1, 1), ('l2', 'mason', 'red', 1, 1)`,
		`INSERT INTO egress_requests (id, host, team, state, created_at, decided_at, decided_by, allowed_for, note, listed) VALUES
			('egress_a', 'pkg.example.dev', 'red', 'allowed', 2, 5, 'ada', 'team', '', 1),
			('egress_b', 'db.example.dev:5432', 'red', 'rejected', 3, 6, 'ada', '', 'use the mirror', 0),
			('egress_c', 'cdn.example.dev', NULL, 'pending', 4, 0, '', '', '', 0)`,
		`INSERT INTO egress_request_loops (request_id, loop_id, loop_name, reason, asked_at, withdrawn_at, told_at) VALUES
			('egress_a', 'l1', 'gardener', 'to build', 2, 0, 7), ('egress_b', 'l1', 'gardener', 'the data', 3, 0, 0),
			('egress_b', 'l2', 'mason', 'the same data', 4, 0, 8), ('egress_c', 'gone', 'smith', 'briefly', 4, 9, 0)`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			t.Fatalf("%v\n%s", err, stmt)
		}
	}
	raw.Close()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()
	got, err := db.EgressRequests().List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []*store.EgressRequest{
		{ID: "egress_c", State: "pending", CreatedAt: 4, Version: 1, Hosts: []store.EgressRequestHost{{Host: "cdn.example.dev", State: "pending",
			Loops: []store.EgressRequestLoop{{LoopID: "gone", Name: "smith", Reason: "briefly", AskedAt: 4, WithdrawnAt: 9}}}}},
		{ID: "egress_b", Team: "red", State: "rejected", CreatedAt: 3, Version: 1, Hosts: []store.EgressRequestHost{{Host: "db.example.dev:5432", State: "rejected",
			DecidedAt: 6, DecidedBy: "ada", Note: "use the mirror", Loops: []store.EgressRequestLoop{
				{LoopID: "l1", Name: "gardener", Reason: "the data", AskedAt: 3}, {LoopID: "l2", Name: "mason", Reason: "the same data", AskedAt: 4, ToldAt: 8}}}}},
		{ID: "egress_a", Team: "red", State: "allowed", CreatedAt: 2, Version: 1, Hosts: []store.EgressRequestHost{{Host: "pkg.example.dev", State: "allowed",
			DecidedAt: 5, DecidedBy: "ada", AllowedFor: "team", Loops: []store.EgressRequestLoop{{LoopID: "l1", Name: "gardener", Reason: "to build", AskedAt: 2, ToldAt: 7}}}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("after the upgrade = %s, want %s", dump(t, got), dump(t, want))
	}
	var makers string
	if err := db.db.QueryRow(`SELECT group_concat(id || ' ' || made_by) FROM egress_requests`).Scan(&makers); err != nil ||
		makers != "egress_a l1,egress_b l1,egress_c gone" {
		t.Errorf("the requests were made by %q, %v; want the first loop to ask in each", makers, err)
	}
	if sources, err := db.EgressRequests().Sources(ctx, "red"); err != nil || sources["pkg.example.dev"] != "egress_a" {
		t.Errorf("red's list came from %v, %v; want pkg.example.dev from egress_a", sources, err)
	}
}

// A loop is not told later of what it took back itself, whether that was the
// whole request or a host of it. A teammate that changed team before is
// still told that its ask was withdrawn (#2073).
func TestALoopIsNotToldOfWhatItTookBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, stmt := range []string{
		`INSERT INTO teams (name, created_at) VALUES ('red', 1), ('blue', 1)`,
		`INSERT INTO loops (id, name, team, created_at, updated_at) VALUES ('l1', 'gardener', 'red', 1, 1), ('l2', 'mason', 'red', 1, 1)`,
	} {
		if _, err := db.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	requests := db.EgressRequests()
	id := askEgress(t, db, "l1", "pkg.example.dev", "cdn.example.dev")
	askEgress(t, db, "l2", "pkg.example.dev")
	tx, err := db.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := withdrawEgressAsks(ctx, tx, 3, `id='l2'`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	change := func(at int64, state string, hosts ...string) {
		t.Helper()
		ask := store.EgressAsk{LoopID: "l1", Reason: "to build", At: at}
		for _, host := range hosts {
			ask.Hosts = append(ask.Hosts, store.EgressAskHost{Host: host, Overlapping: []string{host}})
		}
		if _, err := requests.Change(ctx, id, ask); err != nil {
			t.Fatal(err)
		}
		if got, err := requests.Get(ctx, id); err != nil || got.State != state {
			t.Errorf("after the change to %q the request is %s, %v; want it %s", hosts, dump(t, got), err, state)
		}
		if untold, err := requests.Untold(ctx, "l1"); err != nil || len(untold) != 0 {
			t.Errorf("after the change to %q gardener would be told %+v, %v; want nothing", hosts, untold, err)
		}
		if untold, err := requests.Untold(ctx, "l2"); err != nil || len(untold) != 1 || untold[0].State != store.EgressRequestWithdrawn {
			t.Errorf("after the change to %q mason would be told %+v, %v; want its withdrawal", hosts, untold, err)
		}
	}
	change(4, "pending", "cdn.example.dev")
	change(5, "pending", "cdn.example.dev", "pkg.example.dev") // asked for anew where it was withdrawn
	change(6, "withdrawn")
}

func dump(t *testing.T, value any) string {
	t.Helper()
	out, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
