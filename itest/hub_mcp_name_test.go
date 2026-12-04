//go:build integration

package itest

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/spool/internal/datadir"
)

// A session keeps the name the hub's MCP server was born with in it
// (ADR-0074): one the hub mints serves the hub's tools as mcp__rulo__*, one
// from before the rename resumes as mcp__spool__* and still sends, and the
// session that follows it by rotation is a new one, under the new name. No
// session is given both. Both names stay reserved for connections.
func TestASessionKeepsTheHubServerNameItWasBornWith(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	ws := workspaceWithScript(t, `!send {"destination":"control_room","text":"through the hub"}`+"\n")
	hub := startServer(t, dataDir)
	hub.createLoop("aster", map[string]any{"workspace_path": ws})

	hubServer := func(want string) {
		t.Helper()
		var reach mcpReachView
		hub.mustJSON("GET", "/api/loops/aster", nil, &reach)
		if len(reach.MCPServers) != 1 || reach.MCPServers[0].Name != want || reach.MCPServers[0].Status != "connected" ||
			reach.MCPServers[0].ToolCount != 1 {
			t.Fatalf("the session's MCP servers are %+v, want only %s, connected with its one tool", reach.MCPServers, want)
		}
	}
	sent := func(trigger string, since int64) turn {
		t.Helper()
		hub.message("aster", trigger)
		return hub.waitTurn("aster", firstTurnWait, func(tn turn) bool {
			return tn.EndedAt >= since && strings.Contains(tn.ResultText, "sent")
		})
	}

	sent("hello", 0)
	hubServer("rulo")
	born := hub.loop("aster").CurrentSessionID
	hub.stop()

	// the session as a hub before the rename left it: the migration gave
	// every such session the old name
	raw, err := sql.Open("sqlite", "file:"+datadir.DBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE sessions SET hub_mcp_server = 'spool' WHERE id = ?`, born); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	hub = startServer(t, dataDir)
	resumed := sent("after the upgrade", time.Now().UnixMilli())
	if resumed.SessionID != born {
		t.Fatalf("the turn after the upgrade ran on session %s, want the resumed %s", resumed.SessionID, born)
	}
	hubServer("spool")

	hub.mustJSON("POST", "/api/loops/aster/rotate", nil, nil)
	deadline := time.Now().Add(30 * time.Second)
	for hub.loop("aster").CurrentSessionID == born {
		if time.Now().After(deadline) {
			t.Fatalf("aster still on session %s 30s after /rotate", born)
		}
		time.Sleep(50 * time.Millisecond)
	}
	successor := sent("on the successor", time.Now().UnixMilli())
	if successor.SessionID == born {
		t.Fatalf("the turn after the rotation ran on the old session %s", born)
	}
	hubServer("rulo")

	for _, name := range []string{"rulo", "spool"} {
		hub.wantRefusal("POST", "/api/connections", map[string]any{
			"name": name, "kind": "mcp-server", "config": map[string]any{"transport": "http", "url": "https://mcp.example.test/"},
		}, 400, "connection_name_invalid")
	}
}
