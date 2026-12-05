//go:build integration

package itest

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/datadir"
)

// A hub created by Rulo types its own events rulo, never spool. History a
// hub wrote before the rename, typed spool, is still listed after the
// upgrade, beside the events the hub writes from then on (ADR-0074).
func TestHubEventsAreTypedRuloBesideHistoryFromBeforeTheRename(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	hub := startServer(t, dataDir)
	hub.createLoop("aster", nil)
	hub.message("aster", "before the upgrade")
	hub.waitTurn("aster", firstTurnWait, func(tn turn) bool {
		return strings.Contains(tn.ResultText, "before the upgrade")
	})
	if spawns := spawnTypes(hub, "aster"); len(spawns) == 0 || spawns["spool"] > 0 {
		t.Fatalf("the proc_spawn events by type are %v, want rulo only", spawns)
	}
	for _, event := range hub.eventsQuery("aster", "limit=500") {
		if event.Type == "spool" {
			t.Fatalf("a hub created by Rulo wrote a spool event: %+v", event)
		}
	}
	hub.stop()

	// the history as a hub before the rename wrote it
	raw, err := sql.Open("sqlite", "file:"+datadir.DBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	retyped, err := raw.Exec(`UPDATE events SET type = 'spool' WHERE type = 'rulo'`)
	if err != nil {
		t.Fatal(err)
	}
	if rows, _ := retyped.RowsAffected(); rows == 0 {
		t.Fatal("no hub event to retype as the old hub's")
	}
	raw.Close()

	hub = startServer(t, dataDir)
	since := time.Now().UnixMilli()
	hub.message("aster", "after the upgrade")
	hub.waitTurn("aster", firstTurnWait, func(tn turn) bool {
		return tn.EndedAt >= since && strings.Contains(tn.ResultText, "after the upgrade")
	})
	deadline := time.Now().Add(10 * time.Second)
	for spawns := spawnTypes(hub, "aster"); spawns["rulo"] == 0 || spawns["spool"] == 0; spawns = spawnTypes(hub, "aster") {
		if time.Now().After(deadline) {
			t.Fatalf("the proc_spawn events by type are %v, want the old spool one listed beside a new rulo one", spawns)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// spawnTypes counts a loop's proc_spawn events by their type.
func spawnTypes(hub *server, name string) map[string]int {
	hub.t.Helper()
	types := map[string]int{}
	for _, event := range hub.eventsQuery(name, "limit=500") {
		if event.Subtype == "proc_spawn" {
			types[event.Type]++
		}
	}
	return types
}
