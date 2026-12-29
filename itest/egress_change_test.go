//go:build integration

package itest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// egressTool is a loop's request_egress_host, on a session of its own.
func (hub *server) egressTool(loop string) *mcp.ClientSession {
	hub.t.Helper()
	return mcpSessionAt(hub.t, hub.mcpURL, hubMCPToken(hub.t, hub, loop))
}

// changeRequest calls the loop's request_egress_host for a request it made
// or joined, and returns what came of each host, as "host outcome", and what
// the loop is told. For a tool error that is "refused" alone, and why.
func changeRequest(t *testing.T, session *mcp.ClientSession, id, reason string, hosts ...string) (outcomes []string, next string) {
	t.Helper()
	if hosts == nil {
		hosts = []string{}
	}
	args := map[string]any{"request": id, "hosts": hosts}
	if reason != "" {
		args["reason"] = reason
	}
	result := manageCall(t, session, "request_egress_host", args)
	if result.IsError {
		return []string{"refused"}, resultText(result)
	}
	var answer struct {
		Hosts []egressAnswer `json:"hosts"`
		Next  string         `json:"next"`
	}
	raw, _ := json.Marshal(result.StructuredContent)
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatalf("changing %s answered %s: %v", id, raw, err)
	}
	for _, host := range answer.Hosts {
		outcomes = append(outcomes, host.Host+" "+host.Outcome)
	}
	return outcomes, answer.Next
}

// wantAsked is who asks for each host of the request and why, as
// "host loop: reason", with the version it is at.
func (hub *server) wantAsked(when, id string, version int, want ...string) {
	hub.t.Helper()
	request := hub.egressRequest(id)
	var got []string
	for _, host := range request.Hosts {
		for _, asking := range host.Loops {
			got = append(got, host.Host+" "+asking.Loop+": "+asking.Reason)
		}
	}
	if request.State != "pending" || request.Version != version || !reflect.DeepEqual(got, want) {
		hub.t.Errorf("%s: the request is %s at version %d with %q, want it pending at %d with %q", when, request.State, request.Version, got, version, want)
	}
}

// A loop replaces the hosts and the reason of its waiting request, under the
// same id, and the hub refuses an admin's decision on what it said before,
// one that names no version among them. The answer to the ask names the
// request, for a hub that gives no link (#2073).
func TestALoopChangesItsWaitingEgressRequest(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener")
	gardener := hub.egressTool("gardener")
	result := manageCall(t, gardener, "request_egress_host", map[string]any{"hosts": []string{"pkg.example.dev", "pypi.example.og"}, "reason": "to build"})
	var made struct {
		Hosts []egressAnswer `json:"hosts"`
	}
	raw, _ := json.Marshal(result.StructuredContent)
	if err := json.Unmarshal(raw, &made); err != nil || len(made.Hosts) != 2 || made.Hosts[0].Request == "" {
		t.Fatalf("the ask answered %s, %v; want the request's id with each host", raw, err)
	}
	id := made.Hosts[0].Request

	got, next := changeRequest(t, gardener, id, "to build the docs", "pkg.example.dev", "pypi.example.org:8443", "github.com")
	want := []string{"pkg.example.dev kept", "pypi.example.org:8443 created", "pypi.example.og taken_back", "github.com already_allowed"}
	if !reflect.DeepEqual(got, want) || !strings.Contains(next, "on pkg.example.dev, pypi.example.org:8443.") ||
		!strings.Contains(next, "You no longer ask for pypi.example.og.") || strings.Contains(next, "teammate already asked") {
		t.Fatalf("the change answered %q, %q; want %q", got, next, want)
	}
	hub.wantAsked("changed", id, 2, "pkg.example.dev gardener: to build the docs", "pypi.example.org:8443 gardener: to build the docs")

	var dated struct {
		Hosts []struct {
			Loops []struct {
				AskedAt int64 `json:"asked_at"`
			} `json:"loops"`
		} `json:"hosts"`
	}
	hub.mustJSON("GET", "/api/egress-requests/"+id, nil, &dated)
	if dated.Hosts[0].Loops[0].AskedAt != dated.Hosts[1].Loops[0].AskedAt {
		t.Errorf("the changed request = %+v, want its hosts asked for at one time", dated)
	}
	changeRequest(t, gardener, id, "to build the docs", "pypi.example.org:8443", "pkg.example.dev")
	hub.wantAsked("sent again as it is", id, 2, "pkg.example.dev gardener: to build the docs", "pypi.example.org:8443 gardener: to build the docs")
	changeRequest(t, gardener, id, "to ship the docs", "pypi.example.org:8443")
	hub.wantAsked("down to one host", id, 3, "pypi.example.org:8443 gardener: to ship the docs")

	for name, call := range map[string]struct {
		verb string
		body map[string]any
	}{
		"an allow of the version before":    {"allow", map[string]any{"for": "team", "version": 2}},
		"an allow that names no version":    {"allow", map[string]any{"for": "team"}},
		"a rejection of the version before": {"reject", map[string]any{"version": 2}},
		"a rejection that names no version": {"reject", map[string]any{}},
	} {
		resp, out := hub.do("POST", "/api/egress-requests/"+id+"/"+call.verb, call.body)
		var refusal struct {
			Code    string        `json:"code"`
			Request egressRequest `json:"request"`
		}
		if resp.StatusCode != http.StatusConflict || json.Unmarshal(out, &refusal) != nil || refusal.Code != "egress_request_changed" || refusal.Request.Version != 3 {
			t.Errorf("%s = %d %s, want 409 egress_request_changed with the request at version 3", name, resp.StatusCode, out)
		}
	}
	if lists := hub.egressLists(); len(lists.Teams[0].Extra) != 0 {
		t.Fatalf("refused decisions put %q on red's list", lists.Teams[0].Extra)
	}
	hub.mustJSON("POST", "/api/egress-requests/"+id+"/allow", map[string]any{"for": "team", "version": 3}, nil)
	if lists := hub.egressLists(); !reflect.DeepEqual(lists.Teams[0].Extra, []string{"pypi.example.org:8443"}) {
		t.Errorf("the allow put %q on red's list, want the one host left", lists.Teams[0].Extra)
	}
}

// A loop takes its request back with an empty list and no reason. It then
// waits on one fewer, the request stays readable as withdrawn, and the loop
// can't change it any more (#2073).
func TestALoopTakesItsEgressRequestBack(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener")
	gardener := hub.egressTool("gardener")
	var ids []string
	for i := range 5 {
		ids = append(ids, hub.askEgressHosts("gardener", "to build", fmt.Sprintf("a%d.example.dev", i), fmt.Sprintf("b%d.example.dev", i))[0].Request)
	}
	hub.askEgress("gardener", "sixth.example.dev", "to build", "too_many_pending")

	if got, next := changeRequest(t, gardener, ids[0], ""); !reflect.DeepEqual(got, []string{"a0.example.dev taken_back", "b0.example.dev taken_back"}) ||
		!strings.HasPrefix(next, "You no longer ask for a0.example.dev, b0.example.dev.") {
		t.Errorf("taking the request back answered %q, %q", got, next)
	}
	hub.wantHostStates("taken back", ids[0], "withdrawn", "a0.example.dev withdrawn", "b0.example.dev withdrawn")
	hub.wantDecided(ids[0], "allow", map[string]any{"for": "team", "version": 1}, "withdrawn")
	hub.askEgress("gardener", "sixth.example.dev", "to build", "created")
	if got, why := changeRequest(t, gardener, ids[0], "after all", "a0.example.dev"); got[0] != "refused" || !strings.Contains(why, "taken back") {
		t.Errorf("changing a request taken back = %q, %q; want it refused", got, why)
	}

	// without a list the call says neither, so it takes nothing back
	status, out := hub.postEgress("gardener", map[string]any{"request": ids[1], "reason": "to build"})
	if status != http.StatusOK || !strings.Contains(string(out), "or give an empty list") {
		t.Errorf("a change with no list = %d %s, want it refused", status, out)
	}
	hub.wantHostStates("a change with no list", ids[1], "pending", "a1.example.dev pending", "b1.example.dev pending")
}

// Each loop changes its own part alone. A host one takes back stays for the
// other, and only the loop that made the request adds a host to it (#2073).
func TestLoopsInOneEgressRequestChangeTheirOwnPart(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener", "mason", "smith")
	gardener, mason := hub.egressTool("gardener"), hub.egressTool("mason")
	id := hub.askEgressHosts("gardener", "to build", "pkg.example.dev", "cdn.example.dev", "db.example.dev")[0].Request
	for _, host := range []string{"pkg.example.dev", "cdn.example.dev"} {
		hub.askEgress("mason", host, "me too", "joined")
	}

	if got, why := changeRequest(t, mason, id, "me too", "pkg.example.dev", "new.example.dev"); got[0] != "refused" ||
		!strings.Contains(why, "nothing changed") || !strings.Contains(why, "a teammate made this request") {
		t.Errorf("a joined loop adding a host = %q, %q; want it refused", got, why)
	}
	hub.wantAsked("a joined loop's new host was refused", id, 1, "pkg.example.dev gardener: to build", "pkg.example.dev mason: me too",
		"cdn.example.dev gardener: to build", "cdn.example.dev mason: me too", "db.example.dev gardener: to build")

	if got, _ := changeRequest(t, mason, id, "for the walls", "pkg.example.dev"); !reflect.DeepEqual(got, []string{"pkg.example.dev kept", "cdn.example.dev taken_back"}) {
		t.Errorf("mason's change answered %q", got)
	}
	hub.wantAsked("mason changed its part", id, 2, "pkg.example.dev gardener: to build", "pkg.example.dev mason: for the walls",
		"cdn.example.dev gardener: to build", "db.example.dev gardener: to build")

	changeRequest(t, gardener, id, "to build", "db.example.dev")
	hub.wantAsked("gardener dropped a host mason asks for", id, 3, "pkg.example.dev mason: for the walls", "db.example.dev gardener: to build")

	if got, why := changeRequest(t, hub.egressTool("smith"), id, "hello", "db.example.dev"); got[0] != "refused" || !strings.Contains(why, "the hub has no request") {
		t.Errorf("a loop with no part in it = %q, %q; want no such request", got, why)
	}
	if got, why := changeRequest(t, gardener, "egress_none", "hello", "db.example.dev"); got[0] != "refused" || !strings.Contains(why, "the hub has no request") {
		t.Errorf("a request the hub doesn't have = %q, %q", got, why)
	}

	many := make([]string, 10)
	for i := range many {
		many[i] = fmt.Sprintf("h%d.example.dev", i)
	}
	if got, why := changeRequest(t, gardener, id, "to build", many...); got[0] != "refused" || !strings.Contains(why, "at most 10 wait") {
		t.Errorf("ten hosts beside mason's = %q, %q; want it refused", got, why)
	}
	changeRequest(t, gardener, id, "")
	hub.wantAsked("gardener took its part back", id, 4, "pkg.example.dev mason: for the walls")
}

// A change the hub refuses, or that would leave the loop waiting on a sixth
// request, changes nothing (#2073).
func TestARefusedEgressChangeChangesNothing(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener", "mason")
	gardener := hub.egressTool("gardener")
	id := hub.askEgressHosts("gardener", "to build", "pkg.example.dev", "cdn.example.dev")[0].Request
	unchanged := func(when string) {
		t.Helper()
		hub.wantAsked(when, id, 1, "pkg.example.dev gardener: to build", "cdn.example.dev gardener: to build")
	}

	got, why := changeRequest(t, gardener, id, "anew", "pkg.example.dev", "10.0.0.1")
	if got[0] != "refused" || !strings.Contains(why, `nothing changed: "10.0.0.1": `) || !strings.Contains(why, "IP literal") {
		t.Errorf("a refused host = %q, %q; want it named with the reason", got, why)
	}
	unchanged("a refused host")
	if got, why := changeRequest(t, gardener, id, "", "pkg.example.dev"); got[0] != "refused" || !strings.Contains(why, "what the host is for") {
		t.Errorf("a change without a reason = %q, %q", got, why)
	}
	unchanged("no reason")

	for i := range 4 {
		hub.askEgress("gardener", fmt.Sprintf("h%d.example.dev", i), "to build", "created")
	}
	hub.askEgress("mason", "shared.example.dev", "mine", "created")
	got, next := changeRequest(t, gardener, id, "anew", "pkg.example.dev", "shared.example.dev")
	if !reflect.DeepEqual(got, []string{"pkg.example.dev kept", "shared.example.dev too_many_pending"}) || !strings.Contains(next, "nothing changed") {
		t.Errorf("a change that joins a sixth request = %q, %q", got, next)
	}
	unchanged("a sixth request")
	// moving over to mason's request leaves the loop waiting on five
	if got, _ := changeRequest(t, gardener, id, "anew", "shared.example.dev"); got[0] != "shared.example.dev joined" {
		t.Errorf("a change that swaps one request for another = %q", got)
	}
	hub.wantHostStates("swapped for mason's", id, "withdrawn", "pkg.example.dev withdrawn", "cdn.example.dev withdrawn")
}

// Once an admin has decided a request, the loop can't change it, and is told
// what became of each host (#2073).
func TestADecidedEgressRequestDoesNotChange(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener")
	gardener := hub.egressTool("gardener")
	for _, row := range []struct {
		verb  string
		body  map[string]any
		state string
		says  []string
	}{
		{"allow", map[string]any{"for": "team", "version": 1}, "allowed", []string{"a.allow.dev was allowed by operator", "b.allow.dev was allowed by operator"}},
		{"reject", map[string]any{"note": "use the mirror", "version": 1}, "rejected", []string{`a.reject.dev was rejected by operator, with the note "use the mirror"`, "b.reject.dev was rejected"}},
	} {
		hosts := []string{"a." + row.verb + ".dev", "b." + row.verb + ".dev"}
		id := hub.askEgressHosts("gardener", "to build", hosts...)[0].Request
		hub.mustJSON("POST", "/api/egress-requests/"+id+"/"+row.verb, row.body, nil)
		for _, change := range [][]string{{"c.example.dev"}, nil} {
			got, why := changeRequest(t, gardener, id, "please", change...)
			if got[0] != "refused" {
				t.Errorf("changing a request after its %s to %q = %q, want it refused", row.verb, change, got)
			}
			for _, says := range row.says {
				if !strings.Contains(why, says) {
					t.Errorf("after the %s the loop is told %q, want %q in it", row.verb, why, says)
				}
			}
		}
		hub.wantHostStates("changed after the "+row.verb, id, row.state, hosts[0]+" "+row.state, hosts[1]+" "+row.state)
	}
}

// A loop that changed team has no part left in its old team's request, even
// where a host it asked for there was allowed by hand before it moved. One
// that stayed and waits for nothing there is told so (#2073).
func TestALoopThatChangedTeamChangesNoEgressRequest(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener", "mason")
	gardener := hub.egressTool("gardener")
	id := hub.askEgressHosts("gardener", "to build", "pkg.example.dev", "cdn.example.dev")[0].Request
	hub.askEgress("mason", "cdn.example.dev", "me too", "joined")
	hub.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": "pkg.example.dev", "team": "red"}, nil)
	changeRequest(t, gardener, id, "to build", "pkg.example.dev")
	left := []string{"pkg.example.dev gardener: to build", "cdn.example.dev mason: me too"}
	hub.wantAsked("gardener waits for nothing there", id, 2, left...)
	if got, next := changeRequest(t, gardener, id, ""); len(got) != 0 || !strings.Contains(next, "Nothing changed") {
		t.Errorf("taking back nothing = %q, %q; want the loop told that nothing changed", got, next)
	}

	hub.mustJSON("PATCH", "/api/loops/gardener", map[string]any{"team": "blue"}, nil)
	for _, host := range []string{"new.example.dev", "cdn.example.dev"} {
		if got, why := changeRequest(t, gardener, id, "to sail", host); got[0] != "refused" || !strings.Contains(why, "the hub has no request") {
			t.Errorf("changing red's request from blue to %s = %q, %q; want no such request", host, got, why)
		}
	}
	hub.wantAsked("changed from another team", id, 2, left...)

	// a team's new name is no change of team
	hub.mustJSON("PATCH", "/api/teams/red", map[string]any{"name": "crimson"}, nil)
	changeRequest(t, hub.egressTool("mason"), id, "for the walls", "cdn.example.dev")
	hub.wantAsked("the team was renamed", id, 3, "pkg.example.dev gardener: to build", "cdn.example.dev mason: for the walls")
}
