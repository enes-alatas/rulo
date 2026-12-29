//go:build integration

package itest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

type egressAnswer struct {
	Outcome string `json:"outcome"`
	Host    string `json:"host"`
	Reason  string `json:"reason"`
	Request string `json:"request"`
	Note    string `json:"note"`
}

type egressRequestLoop struct {
	Loop        string `json:"loop"`
	Reason      string `json:"reason"`
	WithdrawnAt int64  `json:"withdrawn_at"`
}

// egressRequest is a request as an admin reads it. The fields of its first
// host stand beside its own, for the control room's page of one host.
type egressRequest struct {
	ID      string              `json:"id"`
	Version int                 `json:"version"`
	Team    string              `json:"team"`
	State   string              `json:"state"`
	Hosts   []egressRequestHost `json:"hosts"`

	Host       string              `json:"host"`
	Name       string              `json:"name"`
	Ports      []string            `json:"ports"`
	Punycode   bool                `json:"punycode"`
	DecidedAt  int64               `json:"decided_at"`
	DecidedBy  string              `json:"decided_by"`
	AllowedFor string              `json:"allowed_for"`
	Note       string              `json:"note"`
	Loops      []egressRequestLoop `json:"loops"`
}

type egressRequestHost struct {
	Host       string              `json:"host"`
	Name       string              `json:"name"`
	Ports      []string            `json:"ports"`
	Punycode   bool                `json:"punycode"`
	State      string              `json:"state"`
	DecidedAt  int64               `json:"decided_at"`
	DecidedBy  string              `json:"decided_by"`
	AllowedFor string              `json:"allowed_for"`
	Note       string              `json:"note"`
	Loops      []egressRequestLoop `json:"loops"`
}

// egressLists is what these tests read of GET /api/settings/egress.
type egressLists struct {
	Extra    []string          `json:"extra"`
	Requests map[string]string `json:"requests"`
	Teams    []struct {
		Team     string            `json:"team"`
		Extra    []string          `json:"extra"`
		Requests map[string]string `json:"requests"`
	} `json:"teams"`
}

// dockerLoops makes paused loops in team, "" for none, that the hub holds
// for docker loops. The runner may have no docker daemon, and creating one
// needs it, so the row is turned over in the hub's database: an ask reads
// the loop's runtime, and a paused loop never wakes to build a workstation.
func (hub *server) dockerLoops(team string, names ...string) {
	hub.t.Helper()
	db, err := openHubDB(hub.dataDir)
	if err != nil {
		hub.t.Fatal(err)
	}
	defer db.Close()
	for _, name := range names {
		overrides := map[string]any{"fleet": false}
		if team != "" {
			overrides["team"] = team
		}
		hub.createLoop(name, overrides)
		hub.mustJSON("POST", "/api/loops/"+name+"/pause", nil, nil)
		if _, err := db.Exec(`UPDATE loops SET runtime='docker' WHERE name=?`, name); err != nil {
			hub.t.Fatal(err)
		}
	}
}

// tryAskEgress asks for hosts as the loop itself does: on the loop listener,
// with its own token.
func (hub *server) tryAskEgress(name, reason string, hosts ...string) (int, []byte) {
	hub.t.Helper()
	return hub.postEgress(name, map[string]any{"hosts": hosts, "reason": reason})
}

func (hub *server) postEgress(name string, ask map[string]any) (int, []byte) {
	hub.t.Helper()
	body, err := json.Marshal(ask)
	if err != nil {
		hub.t.Fatal(err)
	}
	req, err := http.NewRequest("POST", hub.mcpURL+"/egress/requests", strings.NewReader(string(body)))
	if err != nil {
		hub.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+hubMCPToken(hub.t, hub, name))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		hub.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		hub.t.Fatal(err)
	}
	return resp.StatusCode, out
}

func (hub *server) askEgress(name, host, reason, outcome string) egressAnswer {
	hub.t.Helper()
	answers := hub.askEgressHosts(name, reason, host)
	if len(answers) != 1 || answers[0].Outcome != outcome {
		hub.t.Fatalf("%s asking for %q = %+v, want outcome %s", name, host, answers, outcome)
	}
	return answers[0]
}

// askEgressHosts asks for hosts in one ask and returns the hub's answers.
func (hub *server) askEgressHosts(name, reason string, hosts ...string) []egressAnswer {
	hub.t.Helper()
	status, body := hub.tryAskEgress(name, reason, hosts...)
	var answered struct {
		Hosts []egressAnswer `json:"hosts"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &answered) != nil {
		hub.t.Fatalf("%s asking for %q = %d %s", name, hosts, status, body)
	}
	return answered.Hosts
}

func (hub *server) egressRequest(id string) egressRequest {
	hub.t.Helper()
	var request egressRequest
	hub.mustJSON("GET", "/api/egress-requests/"+id, nil, &request)
	return request
}

func (hub *server) egressRequests(state string) []egressRequest {
	hub.t.Helper()
	var list struct {
		Requests []egressRequest `json:"requests"`
	}
	hub.mustJSON("GET", "/api/egress-requests?state="+state, nil, &list)
	return list.Requests
}

func (hub *server) egressLists() egressLists {
	hub.t.Helper()
	var lists egressLists
	hub.mustJSON("GET", "/api/settings/egress", nil, &lists)
	return lists
}

// wantDecided holds a refused decision to a 409 that carries the request as
// it stands.
func (hub *server) wantDecided(id, verb string, body any, state string) {
	hub.t.Helper()
	resp, out := hub.do("POST", "/api/egress-requests/"+id+"/"+verb, body)
	var refusal struct {
		Code    string        `json:"code"`
		Request egressRequest `json:"request"`
	}
	if resp.StatusCode != http.StatusConflict || json.Unmarshal(out, &refusal) != nil ||
		refusal.Code != "egress_request_decided" || refusal.Request.ID != id || refusal.Request.State != state {
		hub.t.Errorf("%s of a decided request = %d %s, want 409 egress_request_decided, still %s", verb, resp.StatusCode, out, state)
	}
}

// startEgressHub starts a hub whose egress wall is on, with teams red and
// blue. No docker loop of it ever wakes, so it writes into no proxy.
func startEgressHub(t *testing.T) *server {
	t.Helper()
	hub := startServer(t, t.TempDir())
	for _, team := range []string{"red", "blue"} {
		hub.mustJSON("POST", "/api/teams", map[string]any{"name": team}, nil)
	}
	return hub
}

// A docker loop's ask is pending and opens nothing, a teammate's for the
// same host joins it with a reason of its own, and another team's is a
// request of its own. A loop no wall holds has nothing to ask for (#2043).
func TestALoopsEgressAskIsKeptAndATeammateJoinsIt(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener", "mason")
	hub.dockerLoops("blue", "sailor")
	hub.createLoop("barely", map[string]any{"fleet": false})

	made := hub.askEgress("gardener", "PKG.example.dev", "to  install\nthe \u202epackage", "created")
	joined := hub.askEgress("mason", "pkg.example.dev.", "same build", "joined")
	again := hub.askEgress("gardener", "pkg.example.dev", "another story", "joined")
	if made.Host != "pkg.example.dev" || made.Request == "" || joined.Request != made.Request || again.Request != made.Request {
		t.Fatalf("the asks answered %+v, %+v, %+v; want one request for pkg.example.dev", made, joined, again)
	}
	other := hub.askEgress("sailor", "pkg.example.dev", "for the boat", "created")
	if other.Request == made.Request {
		t.Fatal("another team's ask joined red's request")
	}

	loops := []egressRequestLoop{{Loop: "gardener", Reason: "to install the package"}, {Loop: "mason", Reason: "same build"}}
	want := egressRequest{ID: made.Request, Version: 1, Team: "red", State: "pending",
		Hosts: []egressRequestHost{{Host: "pkg.example.dev", Name: "pkg.example.dev", Ports: []string{"80", "443"}, State: "pending", Loops: loops}},
		Host:  "pkg.example.dev", Name: "pkg.example.dev", Ports: []string{"80", "443"}, Loops: loops}
	if got := hub.egressRequest(made.Request); !reflect.DeepEqual(got, want) {
		t.Errorf("the request = %+v, want %+v", got, want)
	}
	if pending := hub.egressRequests("pending"); len(pending) != 2 {
		t.Errorf("pending = %+v, want red's and blue's", pending)
	}
	if lists := hub.egressLists(); len(lists.Extra) != 0 || len(lists.Teams[0].Extra) != 0 || len(lists.Teams[1].Extra) != 0 {
		t.Errorf("after asks alone the lists hold %+v, want nothing", lists)
	}

	if status, body := hub.tryAskEgress("barely", "why not", "pkg.example.dev"); status != http.StatusConflict || errorCode(body) != "egress_not_filtered" {
		t.Errorf("a bare loop's ask = %d %s, want 409 egress_not_filtered", status, body)
	}
	resp, err := http.Post(hub.mcpURL+"/egress/requests", "application/json", strings.NewReader(`{"hosts":["x.example"]}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("an ask with no token = %d, want 401", resp.StatusCode)
	}
}

// A host the list would refuse, and one a request may not name, is refused
// to the loop with the reason, and nothing is kept (#2043).
func TestAnEgressAskForWhatNoListTakesIsRefused(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener")
	for host, why := range map[string]string{
		"10.0.0.1":                  "IP literal",
		".example.com":              "one exact host",
		"*.example.com":             "one exact host",
		"g\u0456thub.com":           "plain ASCII",
		"host.docker.internal:8080": "the hub's own machine",
		"https://example.com/x":     "not a URL",
		"langfuse-web":              "Langfuse",
	} {
		if answer := hub.askEgress("gardener", host, "because", "refused"); !strings.Contains(answer.Reason, why) || answer.Request != "" {
			t.Errorf("asking for %q = %+v, want it refused with %q", host, answer, why)
		}
	}
	for reason, why := range map[string]string{" \n": "what the host is for", strings.Repeat("a", 301): "at most 300"} {
		if answer := hub.askEgress("gardener", "pkg.example.dev", reason, "refused"); !strings.Contains(answer.Reason, why) {
			t.Errorf("a reason of %d characters = %+v, want it refused with %q", len(reason), answer, why)
		}
	}
	if answer := hub.askEgress("gardener", "github.com:443", "to clone", "already_allowed"); answer.Request != "" {
		t.Errorf("asking for a built-in host = %+v, want no request", answer)
	}
	for _, state := range []string{"pending", "allowed", "rejected", "withdrawn"} {
		if kept := hub.egressRequests(state); len(kept) != 0 {
			t.Errorf("%s requests after refusals alone = %+v", state, kept)
		}
	}
}

// A loop can't ask for a name the operator gave the control room, on any
// port. An admin can still add one by hand, and the loop then has it (#2058).
func TestALoopCantAskForTheControlRoomsOwnName(t *testing.T) {
	t.Parallel()
	hub := startServerArgs(t, t.TempDir(), "--runtime", "bare",
		"--trusted-host", "Rulo.example.com,ops.example.com:8443", "--public-url", "https://room.example.com:9443")
	hub.dockerLoops("", "gardener")
	for _, host := range []string{"rulo.example.com", "RULO.example.com.", "rulo.example.com:22", "ops.example.com", "ops.example.com:8443",
		"room.example.com", "room.example.com:9443"} {
		if answer := hub.askEgress("gardener", host, "because", "refused"); !strings.Contains(answer.Reason, "control room's own address") {
			t.Errorf("asking for %q = %+v, want it refused as the control room's", host, answer)
		}
	}
	if kept := hub.egressRequests("pending"); len(kept) != 0 {
		t.Errorf("pending after refusals alone = %+v", kept)
	}
	hub.askEgress("gardener", "www.rulo.example.com", "another host", "created")

	hub.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": "rulo.example.com"}, nil)
	hub.askEgress("gardener", "rulo.example.com", "because", "already_allowed")
}

// A loop has at most five requests pending; one decided makes room (#2043).
func TestALoopHasAtMostFivePendingEgressRequests(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener", "mason")
	var first string
	for i := range 5 {
		answer := hub.askEgress("gardener", fmt.Sprintf("h%d.example.dev", i), "one of many", "created")
		if i == 0 {
			first = answer.Request
		}
	}
	hub.askEgress("mason", "sixth.example.dev", "mine", "created")
	hub.askEgress("gardener", "sixth.example.dev", "even a teammate's", "too_many_pending")
	if pending := hub.egressRequests("pending"); len(pending) != 6 || len(pending[0].Loops) != 1 {
		t.Fatalf("pending after the refused ask = %+v, want five of gardener's and mason's alone", pending)
	}
	hub.askEgress("gardener", "h1.example.dev", "again", "joined")
	hub.mustJSON("POST", "/api/egress-requests/"+first+"/reject", map[string]string{}, nil)
	hub.askEgress("gardener", "sixth.example.dev", "now there is room", "joined")
}

// Allowing puts the host on the list the admin named in the same step, says
// which request it came from, and closes every other request the list now
// answers. A second decision is a 409 with the outcome (#2043).
func TestAnAdminAllowsAnEgressRequestOnce(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener")
	hub.dockerLoops("blue", "sailor")
	hub.dockerLoops("", "hermit")
	ada := hub.signedInAs("ada", "admin")

	db := hub.askEgress("gardener", "db.example.dev:5432", "the database", "created").Request
	resp, out := hub.asCookie("POST", "/api/egress-requests/"+db+"/allow", ada, map[string]string{"for": "team"})
	var allowed egressRequest
	if resp.StatusCode != http.StatusOK || json.Unmarshal(out, &allowed) != nil {
		t.Fatalf("the allow = %d %s", resp.StatusCode, out)
	}
	if allowed.State != "allowed" || allowed.AllowedFor != "team" || allowed.DecidedBy != "ada" || allowed.DecidedAt == 0 ||
		!reflect.DeepEqual(allowed.Ports, []string{"5432"}) {
		t.Errorf("the allowed request = %+v, want ada's, for the team, on port 5432", allowed)
	}
	lists := hub.egressLists()
	if red := lists.Teams[0]; !reflect.DeepEqual(red.Extra, []string{"db.example.dev:5432"}) || red.Requests["db.example.dev:5432"] != db ||
		len(lists.Teams[1].Extra) != 0 || len(lists.Extra) != 0 {
		t.Errorf("the lists after the allow = %+v, want the host on red's alone, from the request", lists)
	}
	hub.wantDecided(db, "allow", map[string]string{"for": "hub"}, "allowed")
	hub.wantDecided(db, "reject", map[string]string{}, "allowed")
	if got := hub.egressLists().Extra; len(got) != 0 {
		t.Errorf("a refused second decision put %q on the hub's list", got)
	}
	hub.askEgress("gardener", "db.example.dev:5432", "once more", "already_allowed")

	// a loop in no team has only the hub's list, which answers every team
	alone := hub.askEgress("hermit", "pkg.example.dev", "to build", "created").Request
	theirs := hub.askEgress("sailor", "pkg.example.dev:443", "to sail", "created").Request
	unrelated := hub.askEgress("sailor", "pkg.example.dev:8443", "another port", "created").Request
	hub.wantRefusal("POST", "/api/egress-requests/"+alone+"/allow", map[string]string{"for": "team"}, 409, "egress_request_no_team")
	hub.wantRefusal("POST", "/api/egress-requests/"+alone+"/allow", map[string]string{}, 400, "egress_request_invalid")
	hub.mustJSON("POST", "/api/egress-requests/"+alone+"/allow", map[string]string{"for": "hub"}, nil)
	if got := hub.egressRequest(theirs); got.State != "allowed" || got.AllowedFor != "hub" {
		t.Errorf("a request the hub's list now answers = %+v, want it allowed for the hub", got)
	}
	if got := hub.egressRequest(unrelated); got.State != "pending" {
		t.Errorf("a request for another port = %+v, want it still pending", got)
	}
	if lists := hub.egressLists(); !reflect.DeepEqual(lists.Requests, map[string]string{"pkg.example.dev": alone}) {
		t.Errorf("the hub list's requests = %v, want pkg.example.dev from %s", lists.Requests, alone)
	}

	// a host an admin adds by hand answers what waits for it, and one taken
	// off and added again came from no request
	hub.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": "pkg.example.dev:8443", "team": "blue"}, nil)
	if got := hub.egressRequest(unrelated); got.State != "allowed" || got.AllowedFor != "team" {
		t.Errorf("a request a hand-added host answers = %+v, want it allowed for the team", got)
	}
	hub.mustJSON("DELETE", "/api/settings/egress/hosts/pkg.example.dev", nil, nil)
	hub.mustJSON("POST", "/api/settings/egress/hosts", map[string]string{"host": "pkg.example.dev"}, nil)
	if lists := hub.egressLists(); len(lists.Requests) != 0 || !reflect.DeepEqual(lists.Extra, []string{"pkg.example.dev"}) {
		t.Errorf("after a hand removal and add = %+v, want the host with no request behind it", lists)
	}
}

// A rejected host stays rejected for the loop that asked, with the admin's
// note, until an admin reopens the request or allows it after all (#2043).
func TestARejectedEgressRequestStaysRejected(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener", "mason")
	id := hub.askEgress("gardener", "pkg.example.dev", "to build", "created").Request
	hub.wantRefusal("POST", "/api/egress-requests/"+id+"/reject", map[string]string{"note": strings.Repeat("n", 301)}, 400, "egress_request_invalid")
	hub.mustJSON("POST", "/api/egress-requests/"+id+"/reject", map[string]string{"note": "use the mirror"}, nil)

	if answer := hub.askEgress("gardener", "pkg.example.dev", "please", "rejected_before"); answer.Request != id || answer.Note != "use the mirror" {
		t.Errorf("asking again = %+v, want the rejected request and its note", answer)
	}
	// the ports it opens, under their other spellings
	for _, spelling := range []string{"pkg.example.dev:443", "pkg.example.dev:80"} {
		if answer := hub.askEgress("gardener", spelling, "please", "rejected_before"); answer.Request != id {
			t.Errorf("asking for %s = %+v, want the rejected request %s", spelling, answer, id)
		}
	}
	hub.askEgress("gardener", "pkg.example.dev:8443", "another port", "created")
	secure := hub.askEgress("gardener", "cdn.example.dev:443", "to build", "created").Request
	hub.mustJSON("POST", "/api/egress-requests/"+secure+"/reject", map[string]string{}, nil)
	if answer := hub.askEgress("gardener", "cdn.example.dev", "please", "rejected_before"); answer.Request != secure {
		t.Errorf("asking without the rejected port = %+v, want the rejected request %s", answer, secure)
	}
	hub.askEgress("gardener", "cdn.example.dev:80", "the port nobody rejected", "created")
	theirs := hub.askEgress("mason", "pkg.example.dev", "I never asked before", "created").Request

	hub.wantRefusal("POST", "/api/egress-requests/"+id+"/reopen", nil, 409, "egress_request_pending")
	hub.mustJSON("POST", "/api/egress-requests/"+theirs+"/reject", map[string]string{}, nil)
	hub.mustJSON("POST", "/api/egress-requests/"+id+"/reopen", nil, nil)
	if got := hub.egressRequest(id); got.State != "pending" || got.DecidedAt != 0 || got.Note != "" {
		t.Errorf("the reopened request = %+v, want it pending with nothing decided", got)
	}
	hub.wantDecided(id, "reopen", nil, "pending")
	hub.mustJSON("POST", "/api/egress-requests/"+theirs+"/allow", map[string]string{"for": "team"}, nil)
	if got := hub.egressRequest(id); got.State != "allowed" {
		t.Errorf("the reopened request once a teammate's was allowed after all = %+v, want it allowed too", got)
	}
}

// Only an admin reads or decides requests: not a member, not a management
// token, and not a loop's own token (#2043).
func TestOnlyAnAdminDecidesAnEgressRequest(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener")
	id := hub.askEgress("gardener", "pkg.example.dev", "to build", "created").Request
	mia := hub.signedInAs("mia", "member")
	agent, _ := hub.mintManagementToken("", map[string]any{"name": "agent", "scopes": watchAndRun})

	calls := []struct{ method, path, body string }{
		{"GET", "", ""}, {"GET", "/" + id, ""},
		{"POST", "/" + id + "/allow", `{"for":"team"}`}, {"POST", "/" + id + "/reject", `{}`}, {"POST", "/" + id + "/reopen", ""},
	}
	for _, call := range calls {
		path := "/api/egress-requests" + call.path
		headers := map[string]string{"Content-Type": "application/json", "Cookie": "rulo_operator=" + mia}
		if resp, out := hub.raw(call.method, path, strings.NewReader(call.body), headers); resp.StatusCode != http.StatusForbidden {
			t.Errorf("a member's %s %s = %d %s, want 403", call.method, path, resp.StatusCode, out)
		}
		for holder, token := range map[string]string{"a management token": agent, "a loop's token": hubMCPToken(t, hub, "gardener")} {
			headers := map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + token}
			if resp, out := hub.raw(call.method, path, strings.NewReader(call.body), headers); resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s on %s %s = %d %s, want 401", holder, call.method, path, resp.StatusCode, out)
			}
		}
	}
	if got := hub.egressRequest(id); got.State != "pending" {
		t.Errorf("after refused decisions the request = %+v, want it pending", got)
	}
	if lists := hub.egressLists(); len(lists.Teams[0].Extra) != 0 {
		t.Errorf("after refused decisions red's list = %q", lists.Teams[0].Extra)
	}
}

// A loop that is deleted or changes team takes its asks back: a request
// nobody asks for any more is withdrawn, one a teammate still asks for
// stays, and a rejection no longer answers for the loop that left (#2043).
func TestALoopThatLeavesWithdrawsItsEgressRequests(t *testing.T) {
	t.Parallel()
	hub := startEgressHub(t)
	hub.dockerLoops("red", "gardener", "mason", "smith")
	moved := hub.askEgress("gardener", "moved.example.dev", "mine", "created").Request
	shared := hub.askEgress("gardener", "shared.example.dev", "mine too", "created").Request
	hub.askEgress("mason", "shared.example.dev", "and mine", "joined")
	rejected := hub.askEgress("gardener", "rejected.example.dev", "long shot", "created").Request
	hub.mustJSON("POST", "/api/egress-requests/"+rejected+"/reject", map[string]string{}, nil)
	deleted := hub.askEgress("smith", "deleted.example.dev", "briefly", "created").Request

	// a rename moves no loop
	hub.mustJSON("PATCH", "/api/teams/red", map[string]any{"name": "crimson"}, nil)
	if got := hub.egressRequest(moved); got.State != "pending" || got.Team != "crimson" {
		t.Fatalf("after the team's rename = %+v, want it pending for crimson", got)
	}

	hub.mustJSON("PATCH", "/api/loops/gardener", map[string]any{"team": "blue"}, nil)
	hub.mustJSON("DELETE", "/api/loops/smith", nil, nil)
	for _, id := range []string{moved, deleted} {
		if got := hub.egressRequest(id); got.State != "withdrawn" || got.DecidedAt == 0 || got.Loops[0].WithdrawnAt == 0 {
			t.Errorf("a request whose only loop left = %+v, want it withdrawn", got)
		}
		hub.wantDecided(id, "allow", map[string]string{"for": "hub"}, "withdrawn")
	}
	if got := hub.egressRequest(deleted); got.Loops[0].Loop != "smith" {
		t.Errorf("a deleted loop's request names %q, want smith", got.Loops[0].Loop)
	}
	if got := hub.egressRequest(shared); got.State != "pending" || got.Loops[0].WithdrawnAt == 0 || got.Loops[1].WithdrawnAt != 0 {
		t.Errorf("a request mason still asks for = %+v, want it pending with gardener's part withdrawn", got)
	}
	hub.wantRefusal("POST", "/api/egress-requests/"+rejected+"/reopen", nil, 409, "egress_request_no_loop")
	hub.askEgress("gardener", "rejected.example.dev", "in a new team", "created")
}
