package httpapi

import (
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

	"github.com/enes-alatas/rulo/internal/store"
	"github.com/enes-alatas/rulo/internal/store/sqlite/sqlitetest"
)

// copyingWall is an egress wall whose copies into the proxy succeed, or
// fail while failing is set.
type copyingWall struct {
	failing     bool
	copies      chan struct{} // told of each team copy, when set
	fleetCopies [][]string    // each fleet list handed over
	teamApplied map[string][]string
	teamAt      time.Time
}

func (wall *copyingWall) EgressEnabled() bool           { return true }
func (wall *copyingWall) EgressGateway() string         { return "" }
func (wall *copyingWall) FleetEgressApplied() time.Time { return time.Time{} }
func (wall *copyingWall) SetFleetEgress(_ context.Context, hosts []string) error {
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
