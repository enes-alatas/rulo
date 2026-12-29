//go:build integration

package itest

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// requestHosts calls the loop's request_egress_host and returns what came of
// each host, as "host outcome", and what the loop is told to do next. For a
// tool error that is "refused" alone, and why.
func requestHosts(t *testing.T, session *mcp.ClientSession, reason string, hosts ...string) (outcomes []string, next string) {
	t.Helper()
	result := manageCall(t, session, "request_egress_host", map[string]any{"hosts": hosts, "reason": reason})
	if result.IsError {
		return []string{"refused"}, resultText(result)
	}
	var answer struct {
		Hosts []egressAnswer `json:"hosts"`
		Next  string         `json:"next"`
	}
	raw, _ := json.Marshal(result.StructuredContent)
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatalf("request_egress_host %q answered %s: %v", hosts, raw, err)
	}
	for _, host := range answer.Hosts {
		outcomes = append(outcomes, host.Host+" "+host.Outcome)
	}
	return outcomes, answer.Next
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

// On a hub started with --public-url the answer carries the link to the
// request's page, and without it none (#2049).
func TestTheEgressToolLinksToTheRequest(t *testing.T) {
	t.Parallel()
	linked := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--public-url", "https://Rulo.example.com/")
	if !linked.logged("name the host with --trusted-host too") {
		t.Error("the hub said nothing of a --public-url its control room refuses")
	}
	unlinked := startEgressHub(t)
	for _, row := range []struct {
		hub  *server
		page string
	}{{linked, "https://rulo.example.com/egress-requests/"}, {unlinked, ""}} {
		row.hub.dockerLoops("", "gardener", "mason")
		for _, ask := range []struct{ loop, outcome string }{{"gardener", "created"}, {"mason", "joined"}} {
			session := mcpSessionAt(t, row.hub.mcpURL, hubMCPToken(t, row.hub, ask.loop))
			outcomes, next := requestHosts(t, session, "to build", "pkg.example.dev")
			if !reflect.DeepEqual(outcomes, []string{"pkg.example.dev " + ask.outcome}) {
				t.Fatalf("%s's ask = %q, %q; want %s", ask.loop, outcomes, next, ask.outcome)
			}
			if row.page == "" {
				if !strings.Contains(next, "Settings → Egress") || strings.Contains(next, "://") {
					t.Errorf("%s with no public url: %q, want Settings → Egress and no link", ask.outcome, next)
				}
				continue
			}
			if link := row.page + row.hub.egressRequests("pending")[0].ID; !strings.Contains(next, " "+link+" ") {
				t.Errorf("%s: %q, want the link %s", ask.outcome, next, link)
			}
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
	want := func(session *mcp.ClientSession, host, outcome, says string) {
		t.Helper()
		wanted := []string{host + " " + outcome}
		if outcome == "refused" {
			wanted = []string{outcome}
		}
		if got, next := requestHosts(t, session, "to build", host); !reflect.DeepEqual(got, wanted) || !strings.Contains(next, says) {
			t.Errorf("asking for %s = %q, %q; want %q saying %q", host, got, next, wanted, says)
		}
	}

	want(gardener, "db.example.dev:5432", "created", "Settings → Egress")
	want(mason, "db.example.dev:5432", "joined", "Settings → Egress")
	pending := hub.egressRequests("pending")
	if len(pending) != 1 || pending[0].Hosts[0].Host != "db.example.dev:5432" || len(pending[0].Hosts[0].Loops) != 2 ||
		pending[0].Hosts[0].Loops[0] != (egressRequestLoop{Loop: "gardener", Reason: "to build"}) {
		t.Fatalf("pending = %+v, want db.example.dev:5432, gardener's and mason's", pending)
	}

	hub.mustJSON("POST", "/api/egress-requests/"+pending[0].ID+"/reject", map[string]string{"note": "use the mirror"}, nil)
	want(gardener, "db.example.dev:5432", "rejected_before", `"use the mirror"`)
	want(gardener, "github.com", "already_allowed", "already holds")
	want(gardener, "10.0.0.1", "refused", "IP literal")
	want(gardener, "https://example.dev/x", "refused", "not a URL")
	want(gardener, "example.dev:70000", "refused", "nothing was asked")
	if left := hub.egressRequests("pending"); len(left) != 0 {
		t.Errorf("pending after refusals alone = %+v, want none", left)
	}

	for i := range 5 {
		want(gardener, fmt.Sprintf("h%d.example.dev", i), "created", "Settings → Egress")
	}
	want(gardener, "sixth.example.dev", "too_many_pending", "5 requests")
	if left := hub.egressRequests("pending"); len(left) != 5 {
		t.Errorf("pending after the sixth ask = %d requests, want 5", len(left))
	}
}

// One call names several hosts. The new ones share a request and its link,
// and what the loop is told covers each host that was left out or joined
// (#2076).
func TestALoopAsksForSeveralHostsInOneCall(t *testing.T) {
	t.Parallel()
	hub := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--public-url", "https://room.example.com")
	hub.mustJSON("POST", "/api/teams", map[string]string{"name": "red"}, nil)
	hub.dockerLoops("red", "gardener", "mason")
	theirs := hub.askEgress("mason", "shared.example.dev", "mine first", "created").Request
	rejected := hub.askEgress("gardener", "no.example.dev", "long shot", "created").Request
	hub.mustJSON("POST", "/api/egress-requests/"+rejected+"/reject", map[string]string{"note": "never"}, nil)
	gardener := mcpSessionAt(t, hub.mcpURL, hubMCPToken(t, hub, "gardener"))

	got, next := requestHosts(t, gardener, "to build the docs", "pkg.example.dev", "github.com", "shared.example.dev",
		"no.example.dev", "cdn.example.dev", "db.example.dev:5432")
	want := []string{"pkg.example.dev created", "shared.example.dev joined", "no.example.dev rejected_before",
		"cdn.example.dev created", "db.example.dev:5432 created", "github.com already_allowed"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the call answered %q, %q; want %q", got, next, want)
	}
	pending := hub.egressRequests("pending")
	if len(pending) != 2 {
		t.Fatalf("pending = %+v, want mason's request and one of gardener's", pending)
	}
	made := pending[0].ID
	if made == theirs {
		made = pending[1].ID
	}
	hub.wantHostStates("asked", made, "pending", "pkg.example.dev pending", "cdn.example.dev pending", "db.example.dev:5432 pending")
	const page = "https://room.example.com/egress-requests/"
	for _, says := range []string{
		"An admin decides at " + page + made + " on pkg.example.dev, cdn.example.dev, db.example.dev:5432.",
		"still waiting. An admin decides at " + page + theirs + " on shared.example.dev.",
		"Send your owner each link here",
		"already holds github.com. Try again",
		`An admin rejected no.example.dev for you, with the note "never".`,
	} {
		if !strings.Contains(next, says) {
			t.Errorf("the loop is told %q, want %q in it", next, says)
		}
	}
	if links := strings.Count(next, page); links != 2 {
		t.Errorf("the loop is told %q, with %d links, want 2", next, links)
	}
}

// A call with a host the hub refuses asks for none of them, and the error
// names each refused host with its reason. A call past the ten a request
// holds, or with no host, is refused as a whole (#2076).
func TestTheEgressToolRefusesTheWholeCall(t *testing.T) {
	t.Parallel()
	hub := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--public-url", "https://room.example.com")
	hub.dockerLoops("", "gardener")
	gardener := mcpSessionAt(t, hub.mcpURL, hubMCPToken(t, hub, "gardener"))
	eleven := make([]string, 11)
	for i := range eleven {
		eleven[i] = fmt.Sprintf("h%d.example.dev", i)
	}
	for _, row := range []struct{ hosts, says []string }{
		{[]string{"pkg.example.dev", "room.example.com", "10.0.0.1"}, []string{`"room.example.com": this is the control room's own address`, `"10.0.0.1": `, "IP literal"}},
		{eleven, []string{"at most 10"}},
		{[]string{}, []string{"name a host"}},
	} {
		got, why := requestHosts(t, gardener, "to build", row.hosts...)
		if !reflect.DeepEqual(got, []string{"refused"}) || strings.Contains(why, "pkg.example.dev") {
			t.Errorf("asking for %q = %q, %q; want it refused, naming the refused hosts alone", row.hosts, got, why)
		}
		for _, says := range append(row.says, "nothing was asked") {
			if !strings.Contains(why, says) {
				t.Errorf("asking for %q is refused with %q, want %q in it", row.hosts, why, says)
			}
		}
	}
	if kept := hub.egressRequests("pending"); len(kept) != 0 {
		t.Errorf("pending after refusals alone = %+v", kept)
	}
}
