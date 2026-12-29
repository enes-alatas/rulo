//go:build integration

package itest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// hostStates is each host of the request with its state, in order.
func (request egressRequest) hostStates() []string {
	var states []string
	for _, host := range request.Hosts {
		states = append(states, host.Host+" "+host.State)
	}
	return states
}

func (hub *server) wantHostStates(when, id, state string, hosts ...string) egressRequest {
	hub.t.Helper()
	got := hub.egressRequest(id)
	if got.State != state || !reflect.DeepEqual(got.hostStates(), hosts) {
		hub.t.Errorf("%s: the request is %s with %q, want %s with %q", when, got.State, got.hostStates(), state, hosts)
	}
	return got
}

// A loop asks for several hosts at once and gets one request. A host it can
// reach already and one it was rejected for are left out and said so, one a
// teammate waits for is joined where it is, and a second spelling of a host
// in the ask is no host of its own (#2072).
func TestALoopAsksForSeveralHostsInOneRequest(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener", "mason")
	theirs := hub.askEgress("mason", "shared.example.dev", "mine first", "created").Request
	rejected := hub.askEgress("gardener", "no.example.dev", "long shot", "created").Request
	hub.mustJSON("POST", "/api/egress-requests/"+rejected+"/reject", map[string]string{"note": "never"}, nil)

	got := hub.askEgressHosts("gardener", "to build the docs",
		"pkg.example.dev", "github.com", "shared.example.dev", "PKG.example.dev", "pkg.example.dev:443", "no.example.dev", "db.example.dev:5432")
	made := got[0].Request
	want := []egressAnswer{
		{Outcome: "created", Host: "pkg.example.dev", Request: made},
		{Outcome: "joined", Host: "shared.example.dev", Request: theirs},
		{Outcome: "rejected_before", Host: "no.example.dev", Request: rejected, Note: "never"},
		{Outcome: "created", Host: "db.example.dev:5432", Request: made},
		{Outcome: "already_allowed", Host: "github.com"},
	}
	if made == "" || made == theirs || !reflect.DeepEqual(got, want) {
		t.Fatalf("the ask answered %+v, want %+v", got, want)
	}
	request := hub.wantHostStates("asked", made, "pending", "pkg.example.dev pending", "db.example.dev:5432 pending")
	for _, host := range request.Hosts {
		if !reflect.DeepEqual(host.Loops, []egressRequestLoop{{Loop: "gardener", Reason: "to build the docs"}}) {
			t.Errorf("%s is asked for by %+v, want gardener with its reason", host.Host, host.Loops)
		}
	}
	if joined := hub.egressRequest(theirs); len(joined.Hosts) != 1 || len(joined.Hosts[0].Loops) != 2 {
		t.Errorf("mason's request = %+v, want its one host asked for by both", joined)
	}
}

// When the hub refuses one host of an ask, nothing is asked, and the loop is
// told of every refused host and why (#2072).
func TestAnAskWithARefusedHostAsksForNothing(t *testing.T) {
	t.Parallel()
	hub := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--public-url", "https://room.example.com")
	hub.dockerLoops("", "gardener")
	many := make([]string, 11)
	for i := range many {
		many[i] = fmt.Sprintf("h%d.example.dev", i)
	}
	for _, row := range []struct {
		hosts, refused []string
		why            []string
	}{
		{[]string{"pkg.example.dev", "room.example.com", "github.com", "10.0.0.1"}, []string{"room.example.com", "10.0.0.1"}, []string{"control room's own address", "IP literal"}},
		{many, []string{""}, []string{"at most 10"}},
		{nil, []string{""}, []string{"name a host"}},
	} {
		answers := hub.askEgressHosts("gardener", "to build", row.hosts...)
		if len(answers) != len(row.refused) {
			t.Errorf("asking for %q answered %+v, want %q refused alone", row.hosts, answers, row.refused)
			continue
		}
		for i, answer := range answers {
			if answer.Outcome != "refused" || answer.Host != row.refused[i] || !strings.Contains(answer.Reason, row.why[i]) || answer.Request != "" {
				t.Errorf("asking for %q answered %+v, want %q refused with %q", row.hosts, answer, row.refused[i], row.why[i])
			}
		}
	}
	if kept := hub.egressRequests("pending"); len(kept) != 0 {
		t.Errorf("pending after refusals alone = %+v", kept)
	}
	if answers := hub.askEgressHosts("gardener", "to build", many[:10]...); len(answers) != 10 || answers[9].Request != answers[0].Request {
		t.Errorf("asking for ten hosts answered %+v, want one request of ten", answers)
	}
}

// An ask that would leave the loop waiting on a sixth request writes none
// of it. The hosts it already waits for are still answered (#2072).
func TestAnAskPastTheLoopsLimitWritesNothing(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener", "mason")
	for i := range 4 {
		hub.askEgressHosts("gardener", "to build", fmt.Sprintf("a%d.example.dev", i), fmt.Sprintf("b%d.example.dev", i))
	}
	theirs := hub.askEgress("mason", "shared.example.dev", "mine", "created").Request
	outcomes := map[string]string{}
	for _, answer := range hub.askEgressHosts("gardener", "to build", "b1.example.dev", "shared.example.dev", "new.example.dev") {
		outcomes[answer.Host] = answer.Outcome
	}
	if want := (map[string]string{"b1.example.dev": "joined", "shared.example.dev": "too_many_pending", "new.example.dev": "too_many_pending"}); !reflect.DeepEqual(outcomes, want) {
		t.Errorf("an ask for a fifth and a sixth request answered %v, want %v", outcomes, want)
	}
	if got := hub.egressRequest(theirs); len(got.Hosts[0].Loops) != 1 || len(hub.egressRequests("pending")) != 5 {
		t.Errorf("the refused ask wrote something: mason's request is %+v", got)
	}
	hub.askEgress("gardener", "shared.example.dev", "a fifth alone", "joined")
}

// One decision covers every waiting host of a request, in one step. It names
// the version the admin read, and a request of several hosts is not decided
// without it, since a page that shows one host doesn't send it. A host an
// admin adds by hand goes ahead of the others (#2072).
func TestAnAdminDecidesSeveralHostsTogether(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener")
	hub.dockerLoops("blue", "sailor")
	ask := func(hosts ...string) string { return hub.askEgressHosts("gardener", "to build", hosts...)[0].Request }

	id := ask("pkg.example.dev", "cdn.example.dev", "db.example.dev:5432")
	path := "/api/egress-requests/" + id
	for name, call := range map[string]struct {
		verb string
		body map[string]any
	}{
		"an allow that names no version":    {"allow", map[string]any{"for": "team"}},
		"an allow of another version":       {"allow", map[string]any{"for": "team", "version": 2}},
		"a rejection that names no version": {"reject", map[string]any{}},
		"a rejection of another version":    {"reject", map[string]any{"version": 2}},
	} {
		resp, out := hub.do("POST", path+"/"+call.verb, call.body)
		var refusal struct {
			Code    string        `json:"code"`
			Request egressRequest `json:"request"`
		}
		if resp.StatusCode != http.StatusConflict || json.Unmarshal(out, &refusal) != nil || refusal.Code != "egress_request_changed" || len(refusal.Request.Hosts) != 3 {
			t.Errorf("%s = %d %s, want 409 egress_request_changed with the request", name, resp.StatusCode, out)
		}
	}
	if lists := hub.egressLists(); len(lists.Teams[0].Extra) != 0 {
		t.Fatalf("refused decisions put %q on red's list", lists.Teams[0].Extra)
	}

	hub.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": "cdn.example.dev", "team": "red"}, nil)
	hub.wantHostStates("one host added by hand", id, "pending", "pkg.example.dev pending", "cdn.example.dev allowed", "db.example.dev:5432 pending")
	hub.mustJSON("POST", path+"/reject", map[string]any{"note": "not yet", "version": 1}, nil)
	hub.wantHostStates("rejected", id, "rejected", "pkg.example.dev rejected", "cdn.example.dev allowed", "db.example.dev:5432 rejected")
	hub.askEgress("gardener", "db.example.dev:5432", "please", "rejected_before")
	hub.mustJSON("POST", path+"/reopen", nil, nil)
	hub.wantHostStates("reopened", id, "pending", "pkg.example.dev pending", "cdn.example.dev allowed", "db.example.dev:5432 pending")

	theirs := hub.askEgressHosts("sailor", "to sail", "db.example.dev:5432", "sea.example.dev")[0].Request
	hub.mustJSON("POST", path+"/allow", map[string]any{"for": "hub", "version": 1}, nil)
	hub.wantHostStates("allowed", id, "allowed", "pkg.example.dev allowed", "cdn.example.dev allowed", "db.example.dev:5432 allowed")
	hub.wantHostStates("blue's, once the hub's list has one of its hosts", theirs, "pending", "db.example.dev:5432 allowed", "sea.example.dev pending")
	lists := hub.egressLists()
	if want := map[string]string{"pkg.example.dev": id, "db.example.dev:5432": id}; !reflect.DeepEqual(lists.Requests, want) {
		t.Errorf("the hub list's requests = %v, want %v", lists.Requests, want)
	}
	if red := lists.Teams[0]; !reflect.DeepEqual(red.Extra, []string{"cdn.example.dev"}) || len(red.Requests) != 0 {
		t.Errorf("red's list = %+v, want the host added by hand alone, from no request", red)
	}
	hub.wantDecided(id, "reject", map[string]any{"version": 1}, "allowed")
}

// An allow for the team puts every host of the request on the team's list
// alone, each from that request (#2072).
func TestAnAdminAllowsSeveralHostsForTheTeam(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener")
	hosts := []string{"pkg.example.dev", "cdn.example.dev", "db.example.dev:5432"}
	id := hub.askEgressHosts("gardener", "to build", hosts...)[0].Request
	hub.mustJSON("POST", "/api/egress-requests/"+id+"/allow", map[string]any{"for": "team", "version": 1}, nil)
	got := hub.wantHostStates("allowed", id, "allowed", "pkg.example.dev allowed", "cdn.example.dev allowed", "db.example.dev:5432 allowed")
	for _, host := range got.Hosts {
		if host.AllowedFor != "team" || host.DecidedBy != "operator" {
			t.Errorf("%s = %+v, want it allowed for the team by the operator", host.Host, host)
		}
	}
	lists := hub.egressLists()
	from := map[string]string{"pkg.example.dev": id, "cdn.example.dev": id, "db.example.dev:5432": id}
	if red := lists.Teams[0]; !reflect.DeepEqual(red.Extra, hosts) || !reflect.DeepEqual(red.Requests, from) {
		t.Errorf("red's list = %+v, want %q from %s", red, hosts, id)
	}
	if len(lists.Extra) != 0 || len(lists.Teams[1].Extra) != 0 {
		t.Errorf("the hub's list holds %q and blue's %q, want neither touched", lists.Extra, lists.Teams[1].Extra)
	}
}

// Every answer that carries a request has its hosts' fields inside hosts
// alone: beside it they would be one host's, and read as the request's
// (#2082).
func TestAnEgressRequestHasItsHostsFieldsInHostsAlone(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener")
	id := hub.askEgressHosts("gardener", "to build", "pkg.example.dev", "cdn.example.dev")[0].Request
	path := "/api/egress-requests/" + id
	wantShape := func(where string, request map[string]any) {
		t.Helper()
		var fields []string
		for field := range request {
			fields = append(fields, field)
		}
		slices.Sort(fields)
		if want := []string{"created_at", "hosts", "id", "state", "team", "version"}; !reflect.DeepEqual(fields, want) {
			t.Errorf("the request %s has the fields %q, want %q", where, fields, want)
		}
	}
	refused := func(where, code string, body map[string]any) {
		t.Helper()
		resp, out := hub.do("POST", path+"/reject", body)
		var refusal struct {
			Code    string         `json:"code"`
			Request map[string]any `json:"request"`
		}
		if err := json.Unmarshal(out, &refusal); err != nil || resp.StatusCode != http.StatusConflict || refusal.Code != code {
			t.Fatalf("the decision %s = %d %s, want 409 %s", where, resp.StatusCode, out, code)
		}
		wantShape(where, refusal.Request)
	}

	var alone map[string]any
	hub.mustJSON("GET", path, nil, &alone)
	wantShape("read alone", alone)
	var list struct {
		Requests []map[string]any `json:"requests"`
	}
	hub.mustJSON("GET", "/api/egress-requests", nil, &list)
	if len(list.Requests) != 1 {
		t.Fatalf("the list holds %d requests, want one", len(list.Requests))
	}
	wantShape("in the list", list.Requests[0])
	refused("beside a decision on another version", "egress_request_changed", map[string]any{"version": 2})
	var decided map[string]any
	hub.mustJSON("POST", path+"/reject", map[string]any{"version": 1}, &decided)
	wantShape("a decision answers with", decided)
	refused("beside a second decision", "egress_request_decided", map[string]any{"version": 1})
}
