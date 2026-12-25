//go:build integration

package itest

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// requestHost calls the loop's request_egress_host and returns the outcome
// and what it says to do next, or "refused" and why for a tool error.
func requestHost(t *testing.T, session *mcp.ClientSession, args map[string]any) (outcome, next string) {
	t.Helper()
	result := manageCall(t, session, "request_egress_host", args)
	if result.IsError {
		return "refused", resultText(result)
	}
	var answer struct {
		Outcome string `json:"outcome"`
		Next    string `json:"next"`
	}
	raw, _ := json.Marshal(result.StructuredContent)
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatalf("request_egress_host %v answered %s: %v", args, raw, err)
	}
	return answer.Outcome, answer.Next
}

// Only a loop the egress wall holds is offered request_egress_host: a
// docker loop, on a hub with the wall on (#2044).
func TestOnlyALoopBehindTheWallIsOfferedTheEgressTool(t *testing.T) {
	t.Parallel()
	walled := startEgressHub(t)
	walled.dockerLoops("red", "gardener")
	walled.createLoop("barely", map[string]any{"fleet": false})
	// a paused loop turned over as dockerLoops does it: a cloud loop needs a
	// login and an environment this test has no use for
	walled.dockerLoops("", "cirrus")
	db, err := openHubDB(walled.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE loops SET runtime='cloud' WHERE name='cirrus'`); err != nil {
		t.Fatal(err)
	}
	open := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--egress-image", "")
	open.dockerLoops("", "gardener")

	const both = "request_egress_host,send_message"
	for _, row := range []struct {
		hub        *server
		loop, want string
	}{{walled, "gardener", both}, {walled, "barely", "send_message"}, {walled, "cirrus", "send_message"}, {open, "gardener", "send_message"}} {
		session := mcpSessionAt(t, row.hub.mcpURL, hubMCPToken(t, row.hub, row.loop))
		if got := manageTools(t, session); got != row.want {
			t.Errorf("%s is offered %s, want %s", row.loop, got, row.want)
		}
	}
}

// A docker loop's call makes a request an admin finds, and the answer says
// where that is decided. Every other answer says which it is and what to do,
// and makes no request (#2044).
func TestALoopAsksForAnEgressHostWithItsTool(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener", "mason")
	gardener := mcpSessionAt(t, hub.mcpURL, hubMCPToken(t, hub, "gardener"))
	mason := mcpSessionAt(t, hub.mcpURL, hubMCPToken(t, hub, "mason"))
	want := func(session *mcp.ClientSession, host string, port int, outcome, says string) {
		t.Helper()
		args := map[string]any{"host": host, "reason": "to build"}
		if port != 0 {
			args["port"] = port
		}
		if got, next := requestHost(t, session, args); got != outcome || !strings.Contains(next, says) {
			t.Errorf("asking for %s port %d = %s, %q; want %s saying %q", host, port, got, next, outcome, says)
		}
	}

	want(gardener, "db.example.dev", 5432, "created", "Settings → Egress")
	want(mason, "db.example.dev", 5432, "joined", "Settings → Egress")
	pending := hub.egressRequests("pending")
	if len(pending) != 1 || pending[0].Host != "db.example.dev:5432" || len(pending[0].Loops) != 2 ||
		pending[0].Loops[0] != (egressRequestLoop{Loop: "gardener", Reason: "to build"}) {
		t.Fatalf("pending = %+v, want db.example.dev:5432, gardener's and mason's", pending)
	}

	hub.mustJSON("POST", "/api/egress-requests/"+pending[0].ID+"/reject", map[string]string{"note": "use the mirror"}, nil)
	want(gardener, "db.example.dev", 5432, "rejected_before", `"use the mirror"`)
	want(gardener, "github.com", 0, "already_allowed", "already holds")
	want(gardener, "10.0.0.1", 0, "refused", "IP literal")
	want(gardener, "https://example.dev/x", 0, "refused", "not a URL")
	want(gardener, "example.dev:443", 443, "refused", "nothing was asked")
	want(gardener, "example.dev", 70000, "refused", "nothing was asked")
	if left := hub.egressRequests("pending"); len(left) != 0 {
		t.Errorf("pending after refusals alone = %+v, want none", left)
	}

	for i := range 5 {
		want(gardener, fmt.Sprintf("h%d.example.dev", i), 0, "created", "Settings → Egress")
	}
	want(gardener, "sixth.example.dev", 0, "too_many_pending", "5 requests")
	if left := hub.egressRequests("pending"); len(left) != 5 {
		t.Errorf("pending after the sixth ask = %d requests, want 5", len(left))
	}
}
