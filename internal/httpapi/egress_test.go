package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/loop"
	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite/sqlitetest"
)

// copyingWall is an egress wall whose copies into the proxy succeed, or
// fail while failing is set.
type copyingWall struct {
	failing     bool
	copies      chan struct{} // told of each team copy, when set
	fleetCopies [][]string    // each fleet list handed over
	cut         bool          // the hub's list came on a request that had ended
	fleetAt     time.Time     // when the proxy took the hub's list, as tests set it
	teamApplied map[string][]string
	teamAt      time.Time
}

func (wall *copyingWall) EgressEnabled() bool           { return true }
func (wall *copyingWall) EgressGateway() string         { return "" }
func (wall *copyingWall) FleetEgressApplied() time.Time { return wall.fleetAt }
func (wall *copyingWall) SetFleetEgress(ctx context.Context, hosts []string) error {
	wall.cut = wall.cut || ctx.Err() != nil
	wall.fleetCopies = append(wall.fleetCopies, slices.Clone(hosts))
	return nil
}
func (wall *copyingWall) TeamEgressApplied() (map[string][]string, time.Time) {
	return wall.teamApplied, wall.teamAt
}

func (wall *copyingWall) SetTeamEgress(_ context.Context, teams map[string][]string) error {
	if wall.failing {
		return errors.New("docker cp: the proxy is gone")
	}
	wall.teamApplied, wall.teamAt = maps.Clone(teams), time.Now()
	if wall.copies != nil {
		wall.copies <- struct{}{}
	}
	return nil
}

// A team's hosts that the proxy took show teams_applied_at; a removal
// whose copy failed, which leaves the team's loops reaching the host until
// the next wake, drops it, while the stored list is the narrower one
// (#1737).
func TestATeamNarrowingThatFailedToApplyIsShown(t *testing.T) {
	ctx := context.Background()
	db, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Teams().Create(ctx, &store.Team{Name: "red", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	member := teamLoop("l1", "builder")
	member.Team = "red"
	if err := db.Loops().Create(ctx, member); err != nil {
		t.Fatal(err)
	}
	wall := &copyingWall{}
	server := &Server{Store: db, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Egress: wall}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/settings/egress", server.handleGetEgress)
	mux.HandleFunc("POST /api/settings/egress/hosts", server.handleAddEgressHost)
	mux.HandleFunc("DELETE /api/settings/egress/hosts/{entry}", server.handleRemoveEgressHost)
	call := func(method, path, body string) egressView {
		t.Helper()
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, httptest.NewRequest(method, path, strings.NewReader(body)))
		var view egressView
		if recorder.Code != http.StatusOK || json.Unmarshal(recorder.Body.Bytes(), &view) != nil {
			t.Fatalf("%s %s answered %d %s", method, path, recorder.Code, recorder.Body)
		}
		return view
	}

	if view := call("GET", "/api/settings/egress", ""); view.TeamsAppliedAt != 0 {
		t.Errorf("before the proxy took any team's hosts, teams_applied_at = %d", view.TeamsAppliedAt)
	}
	call("POST", "/api/settings/egress/hosts", `{"host":"red.example","team":"red"}`)
	view := call("POST", "/api/settings/egress/hosts", `{"host":"blue.example","team":"red"}`)
	if view.TeamsAppliedAt == 0 {
		t.Error("hosts the proxy took show no teams_applied_at")
	}

	wall.failing = true
	view = call("DELETE", "/api/settings/egress/hosts/blue.example?team=red", "")
	if !slices.Equal(view.Teams[0].Extra, []string{"red.example"}) {
		t.Errorf("the stored list after the removal = %v, want red.example alone", view.Teams[0].Extra)
	}
	if view.TeamsAppliedAt != 0 {
		t.Errorf("a removal the proxy didn't take shows teams_applied_at = %d", view.TeamsAppliedAt)
	}
	if view := call("GET", "/api/settings/egress", ""); view.TeamsAppliedAt != 0 {
		t.Errorf("a later read shows the failed removal applied at %d", view.TeamsAppliedAt)
	}

	wall.failing = false
	if view := call("POST", "/api/settings/egress/hosts", `{"host":"green.example","team":"red"}`); view.TeamsAppliedAt == 0 {
		t.Error("the next copy that landed shows no teams_applied_at")
	}
}

// A loop's move reads and applies the team hosts under egressMu, as a
// change of a team's hosts does, so a stale read can't land after a
// removal's apply (#1737).
func TestALoopsMoveWaitsForATeamHostChange(t *testing.T) {
	db, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	wall := &copyingWall{copies: make(chan struct{}, 1)}
	server := &Server{Store: db, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Egress: wall}
	server.egressMu.Lock()
	go server.teamEgressChanged(context.Background())
	select {
	case <-wall.copies:
		t.Fatal("the move copied the team hosts while a host change held egressMu")
	case <-time.After(100 * time.Millisecond):
	}
	server.egressMu.Unlock()
	select {
	case <-wall.copies:
	case <-time.After(5 * time.Second):
		t.Fatal("the move never copied the team hosts once egressMu was free")
	}
}

// Many hosts in one add or removal reach the proxy as one new list, and one
// that is refused or changes nothing hands it none (#2028, #2029).
func TestManyEgressHostsReachTheProxyOnce(t *testing.T) {
	db, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	wall := &copyingWall{}
	server := &Server{Store: db, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Egress: wall}
	for _, change := range []struct {
		handle http.HandlerFunc
		body   string
		status int
	}{
		{server.handleAddEgressHost, `{"hosts":["a.example","b.example","c.example"]}`, http.StatusOK},
		{server.handleAddEgressHost, `{"hosts":["c.example","a.example"]}`, http.StatusOK},
		{server.handleAddEgressHost, `{"hosts":["d.example","10.0.0.1"]}`, http.StatusBadRequest},
		{server.handleRemoveEgressHosts, `{"hosts":["a.example","github.com"]}`, http.StatusBadRequest},
		{server.handleRemoveEgressHosts, `{"hosts":["a.example","c.example"]}`, http.StatusOK},
		{server.handleRemoveEgressHosts, `{"hosts":["a.example","c.example"]}`, http.StatusOK},
	} {
		recorder := httptest.NewRecorder()
		change.handle(recorder, httptest.NewRequest("POST", "/", strings.NewReader(change.body)))
		if recorder.Code != change.status {
			t.Fatalf("%s answered %d %s, want %d", change.body, recorder.Code, recorder.Body, change.status)
		}
	}
	want := [][]string{{"a.example", "b.example", "c.example"}, {"b.example"}}
	if !slices.EqualFunc(wall.fleetCopies, want, slices.Equal) {
		t.Errorf("lists handed to the proxy = %q, want %q", wall.fleetCopies, want)
	}
}

// An allowed host is open to a loop once the proxy has the list it is on,
// the hub's or its team's, and is said to be off the lists once an admin
// removes it (#2046).
func TestEgressReachFollowsWhatTheProxyTook(t *testing.T) {
	ctx := context.Background()
	db, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Teams().Create(ctx, &store.Team{Name: "red", CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	asking := &store.Loop{ID: "loop_1", Name: "gardener", Team: "red", Runtime: store.RuntimeDocker, Status: store.StatusActive, WorkspaceMode: store.WorkspaceNone, Pacing: "fixed"}
	if err := db.Loops().Create(ctx, asking); err != nil {
		t.Fatal(err)
	}
	hosts := store.EgressHosts{Hosts: []string{"team.example"}, ChangedAt: 2}
	if _, err := db.Teams().Edit(ctx, "red", store.TeamEdit{Egress: &hosts}); err != nil {
		t.Fatal(err)
	}
	if err := storeEgressHosts(ctx, db.Settings(), store.EgressHosts{Hosts: []string{"hub.example"}}); err != nil {
		t.Fatal(err)
	}
	wall := &copyingWall{}
	want := func(when, host string, reach loop.EgressReach) {
		t.Helper()
		if got := EgressReach(ctx, db, wall, asking, host); got != reach {
			t.Errorf("%s: %s = %d, want %d", when, host, got, reach)
		}
	}
	want("before the proxy took a list", "hub.example", loop.EgressNotApplied)
	want("before the proxy took a list", "team.example", loop.EgressNotApplied)
	wall.fleetAt = time.Now()
	want("the hub's list taken", "hub.example", loop.EgressOpen)
	want("the hub's list taken", "team.example", loop.EgressNotApplied)
	if err := wall.SetTeamEgress(ctx, map[string][]string{asking.ID: hosts.Hosts}); err != nil {
		t.Fatal(err)
	}
	want("the team's list taken", "team.example", loop.EgressOpen)
	want("on no list", "gone.example", loop.EgressDelisted)
}

// An admin who closes the page as they decide on a host leaves nothing half
// done: the proxy is handed the list, the request is closed and its loops
// are looked up to be woken (#2046).
func TestAClosedPageCutsNoEgressDecisionShort(t *testing.T) {
	for _, row := range []struct {
		name, body, state string
		decide            func(*Server) http.HandlerFunc
		applied           int
	}{
		{"allow", `{"for":"hub"}`, store.EgressRequestAllowed, func(server *Server) http.HandlerFunc { return server.handleAllowEgressRequest }, 1},
		{"reject", `{}`, store.EgressRequestRejected, func(server *Server) http.HandlerFunc { return server.handleRejectEgressRequest }, 0},
		{"add by hand", `{"host":"pkg.example.dev"}`, store.EgressRequestAllowed, func(server *Server) http.HandlerFunc { return server.handleAddEgressHost }, 1},
	} {
		t.Run(row.name, func(t *testing.T) {
			ctx := context.Background()
			db, err := sqlitetest.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			asking := &store.Loop{ID: "loop_1", Name: "gardener", Runtime: store.RuntimeDocker, Status: store.StatusActive, WorkspaceMode: store.WorkspaceNone, Pacing: "fixed"}
			if err := db.Loops().Create(ctx, asking); err != nil {
				t.Fatal(err)
			}
			asked, err := db.EgressRequests().Ask(ctx, store.EgressAsk{LoopID: asking.ID, Hosts: []store.EgressAskHost{{Host: "pkg.example.dev"}}, Reason: "to build", At: 1})
			if err != nil {
				t.Fatal(err)
			}
			var logged bytes.Buffer
			log := slog.New(slog.NewTextHandler(&logged, nil))
			wall := &copyingWall{}
			server := &Server{Store: db, Log: log, Egress: wall, Manager: loop.NewManager(loop.Deps{Store: db})}

			closed, closePage := context.WithCancel(ctx)
			closePage()
			decision := httptest.NewRequest("POST", "/", strings.NewReader(row.body)).WithContext(closed)
			decision.SetPathValue("id", asked[0].RequestID)
			row.decide(server)(httptest.NewRecorder(), decision)

			got, err := db.EgressRequests().Get(ctx, asked[0].RequestID)
			if err != nil || got.State != row.state {
				t.Errorf("the request = %+v, %v; want it %s", got, err, row.state)
			}
			if len(wall.fleetCopies) != row.applied || wall.cut {
				t.Errorf("the proxy was handed %d lists, cut short: %v; want %d whole", len(wall.fleetCopies), wall.cut, row.applied)
			}
			if logged.Len() != 0 {
				t.Errorf("the hub logged:\n%s", logged.String())
			}
		})
	}
}
