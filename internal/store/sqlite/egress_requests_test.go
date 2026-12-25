package sqlite

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/enes-alatas/rulo/internal/store"
)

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
	outcome, request, err := db.EgressRequests().Ask(ctx, store.EgressAsk{LoopID: asking.ID, Host: "pkg.example.dev", Reason: "to build", At: 2})
	if err != nil || outcome != store.EgressAskCreated {
		t.Fatalf("the ask = %s, %v", outcome, err)
	}
	if err := db.Teams().CreateFromChannel(ctx, &store.Team{Name: "red", HomeChannel: "garden", CreatedAt: 3}); err != nil {
		t.Fatal(err)
	}
	got, err := db.EgressRequests().Get(ctx, request.ID)
	if err != nil || got.State != store.EgressRequestWithdrawn || got.DecidedAt != 3 || got.Loops[0].WithdrawnAt != 3 {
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
	_, request, err := db.EgressRequests().Ask(ctx, store.EgressAsk{LoopID: asking.ID, Host: "pkg.example.dev", Reason: "to build", At: 2})
	if err != nil {
		t.Fatal(err)
	}
	// the list takes the host first, then the state fails its check
	if err := db.EgressRequests().Allow(ctx, request.ID, store.EgressDecision{By: "ada", At: 3, For: "nobody"}); err == nil {
		t.Fatal("an allow for no list was stored")
	}
	red, err := db.Teams().Get(ctx, "red")
	if err != nil || len(red.Egress.Hosts) != 0 {
		t.Errorf("red's list after the failed allow = %+v, %v; want it empty", red.Egress, err)
	}
	if got, err := db.EgressRequests().Get(ctx, request.ID); err != nil || got.State != store.EgressRequestPending {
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
			_, request, err := db.EgressRequests().Ask(ctx, store.EgressAsk{LoopID: asking.ID, Host: host, Reason: "to build", At: 2})
			if err != nil {
				t.Fatal(err)
			}
			*id = request.ID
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
		for _, asking := range request.Loops {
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
	ask := func(name, host string) string {
		t.Helper()
		_, request, err := requests.Ask(ctx, store.EgressAsk{LoopID: loops[name], Host: host, Overlapping: []string{host}, Reason: "to build", At: 2})
		if err != nil {
			t.Fatal(err)
		}
		return request.ID
	}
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
