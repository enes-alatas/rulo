package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/enes-alatas/spool/internal/store"
)

// A session keeps the name the hub's MCP server was given in it, and one
// stored before the name was recorded reads as born under the old name
// (ADR-0074). A session the hub has no record of is ErrNotFound.
func TestASessionKeepsItsHubMCPServer(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	if err := db.Loops().Create(ctx, &store.Loop{
		ID: "l1", Name: "aster", Status: store.StatusActive,
		WorkspaceMode: store.WorkspaceNone, Pacing: store.PacingFixed, Runtime: store.RuntimeBare,
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Sessions().Create(ctx, &store.Session{ID: "s-new", LoopID: "l1", StartedAt: 2, HubMCPServer: "rulo"}); err != nil {
		t.Fatal(err)
	}
	// as a hub before the column wrote it
	if _, err := db.db.ExecContext(ctx, `INSERT INTO sessions (id, loop_id, started_at) VALUES ('s-old', 'l1', 1)`); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"s-new": "rulo", "s-old": "spool"} {
		session, err := db.Sessions().Get(ctx, id)
		if err != nil || session.HubMCPServer != want || session.LoopID != "l1" {
			t.Errorf("Get(%q) = %+v, %v; want loop l1 under %q", id, session, err, want)
		}
	}
	listed, err := db.Sessions().ListByLoop(ctx, "l1", 10)
	if err != nil || len(listed) != 2 || listed[0].HubMCPServer != "rulo" || listed[1].HubMCPServer != "spool" {
		t.Errorf("ListByLoop = %+v, %v; want s-new under rulo, then s-old under spool", listed, err)
	}
	if _, err := db.Sessions().Get(ctx, "s-none"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get of an unknown session = %v, want ErrNotFound", err)
	}
}
