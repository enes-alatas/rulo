package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/enes-alatas/rulo/internal/egress"
	"github.com/enes-alatas/rulo/internal/loop"
	"github.com/enes-alatas/rulo/internal/store"
)

// --- egress requests ---
//
// What docker loops ask to reach past the egress wall (ADR-0028, #2043). A
// loop asks over its own listener, and the ask changes no list. An admin
// decides over the operator's API, and an allow puts the host on the list
// the admin named.

const (
	// codeEgressNotFiltered refuses an ask from a loop no wall holds.
	codeEgressNotFiltered = "egress_not_filtered"
	// codeEgressRequestInvalid refuses an ask or a note the hub can't keep.
	codeEgressRequestInvalid = "egress_request_invalid"
	// codeEgressRequestNotFound answers for a request the hub doesn't have.
	codeEgressRequestNotFound = "egress_request_not_found"
	// codeEgressRequestDecided refuses a second decision, with the request
	// as it stands beside it.
	codeEgressRequestDecided = "egress_request_decided"
	// codeEgressRequestNoLoop refuses to allow or reopen a request whose
	// loops have all been deleted or changed team.
	codeEgressRequestNoLoop = "egress_request_no_loop"
	// codeEgressRequestNoTeam refuses the team's list for a request from
	// loops in no team.
	codeEgressRequestNoTeam = "egress_request_no_team"
	// codeEgressRequestChanged refuses a decision on a request that isn't as
	// the admin read it, with the request as it stands beside it.
	codeEgressRequestChanged = "egress_request_changed"
	// codeEgressRequestPending refuses to reopen a request while the team
	// has one of its hosts pending in another.
	codeEgressRequestPending = "egress_request_pending"
)

// maxEgressWords is how many characters a loop's reason, or an admin's note
// back, may have.
const maxEgressWords = 300

// egressAskAllowed and egressAskRefused are what an ask can come to besides
// the store's own outcomes: neither stores anything.
const (
	egressAskAllowed = "already_allowed"
	egressAskRefused = "refused"
)

// egressAskAnswer is what a loop's ask for one host came to.
type egressAskAnswer struct {
	// Outcome is one of store.EgressAsk*, egressAskAllowed or
	// egressAskRefused.
	Outcome string `json:"outcome"`
	// Host is the entry as the hub reads it, or as the loop wrote it when
	// it was refused; "" when the ask as a whole was.
	Host string `json:"host,omitempty"`
	// Reason is why it was refused.
	Reason string `json:"reason,omitempty"`
	// Request is the request the ask made, changed, joined or was rejected
	// in.
	Request string `json:"request,omitempty"`
	// Note is what the admin who rejected it wrote.
	Note string `json:"note,omitempty"`
}

// egressAskReq is what a loop asks for.
type egressAskReq struct {
	// Hosts is each "host" or "host:port".
	Hosts  []string `json:"hosts"`
	Reason string   `json:"reason"`
	// Request is the loop's waiting request that Hosts and Reason replace
	// what it asked for in, "" for a new ask. No hosts takes it back.
	Request string `json:"request"`
}

// askEgress asks for hosts for the loop, or changes what it asked for. It
// is the one way a request is made or changed, whichever way the loop
// called. When the hub refuses one of the hosts, nothing is asked, and the
// answers are the refused ones alone. A returned error is the hub's own
// failure, or a requestError for a loop that has nothing to ask for.
func (server *Server) askEgress(ctx context.Context, asking *store.Loop, req egressAskReq) ([]egressAskAnswer, *requestError) {
	if !server.egressHolds(asking) {
		return nil, refusalf(http.StatusConflict, codeEgressNotFiltered,
			"no egress allowlist holds this loop, so there is no host to ask for")
	}
	req.Reason = oneLine(req.Reason)
	refusedWhole := func(why string) ([]egressAskAnswer, *requestError) {
		return []egressAskAnswer{{Outcome: egressAskRefused, Reason: why}}, nil
	}
	if why := refuseEgressAsk(req); why != "" {
		return refusedWhole(why)
	}

	failed := func(err error) ([]egressAskAnswer, *requestError) {
		return nil, refusalf(http.StatusInternalServerError, "", "%v", err)
	}
	langfuse, err := loop.LoadLangfuse(ctx, server.Store.Settings())
	if err != nil {
		return failed(err)
	}
	langfuseHosts := egress.LangfuseHosts(langfuse.RelayUpstream, langfuse.ReadAddress)

	// Held to the write, so a host can't be allowed between the check and
	// the ask.
	server.egressMu.Lock()
	defer server.egressMu.Unlock()
	lists, err := server.egressLists(ctx)
	if err != nil {
		return failed(err)
	}
	// the stored loop, for a team it joined since it called
	current, err := server.Store.Loops().Get(ctx, asking.ID)
	if err != nil {
		return failed(err)
	}
	var entries []string
	var allowed, refused []egressAskAnswer
	for _, host := range req.Hosts {
		entry, err := egressRequestEntry(host)
		switch name, _ := egress.HostAndPorts(entry); {
		case err != nil:
			refused = append(refused, egressAskAnswer{Outcome: egressAskRefused, Host: host, Reason: err.Error()})
		case egress.IsLangfuseHost(name, langfuseHosts):
			refused = append(refused, egressAskAnswer{Outcome: egressAskRefused, Host: host, Reason: "loops never reach Langfuse, whatever the allowlist says"})
		case lists.covers(current.Team, entry):
			allowed = append(allowed, egressAskAnswer{Outcome: egressAskAllowed, Host: entry})
		case server.isControlRoomName(entry):
			refused = append(refused, egressAskAnswer{Outcome: egressAskRefused, Host: host, Reason: "this is the control room's own address, which loops don't reach"})
		default:
			entries = append(entries, entry)
		}
	}
	if len(refused) > 0 {
		return refused, nil
	}
	ask := store.EgressAsk{LoopID: asking.ID, Reason: req.Reason, At: time.Now().UnixMilli()}
	for _, entry := range withoutRepeats(entries) {
		ask.Hosts = append(ask.Hosts, store.EgressAskHost{Host: entry, Overlapping: egress.Overlapping(entry)})
	}
	var outcomes []store.EgressAskOutcome
	if req.Request == "" {
		outcomes, err = server.Store.EgressRequests().Ask(ctx, ask)
	} else {
		outcomes, err = server.Store.EgressRequests().Change(ctx, req.Request, ask)
	}
	switch {
	case req.Request != "" && errors.Is(err, store.ErrNotFound):
		return refusedWhole(fmt.Sprintf("the hub has no request %q that you ask in", req.Request))
	case errors.Is(err, store.ErrEgressRequestNotMaker):
		return refusedWhole("a teammate made this request, so you can change your reason in it or take back a host you asked for, " +
			"not add one: ask for a new host without naming a request")
	case errors.Is(err, store.ErrEgressRequestFull):
		return refusedWhole(fmt.Sprintf("too many hosts: at most %d wait in one request, those a teammate asks for in it among them", store.MaxEgressRequestHosts))
	case errors.Is(err, store.ErrEgressRequestDecided):
		decided, err := server.Store.EgressRequests().Get(ctx, req.Request)
		if err != nil {
			return failed(err)
		}
		return refusedWhole(egressRequestOver(decided, asking.ID))
	case err != nil:
		return failed(err)
	}
	answers := make([]egressAskAnswer, 0, len(outcomes)+len(allowed))
	for _, outcome := range outcomes {
		answers = append(answers, egressAskAnswer{Outcome: outcome.Outcome, Host: outcome.Host, Request: outcome.RequestID, Note: outcome.Note})
	}
	return append(answers, allowed...), nil
}

// egressRequestOver is why the loop can't change a request that no longer
// waits: what became of each host it asked for in it.
func egressRequestOver(request *store.EgressRequest, loopID string) string {
	if request.State == store.EgressRequestWithdrawn {
		return "this request was taken back: ask again without naming it"
	}
	var became []string
	for _, host := range request.Hosts {
		if !slices.ContainsFunc(host.Loops, func(asking store.EgressRequestLoop) bool { return asking.LoopID == loopID && asking.WithdrawnAt == 0 }) {
			continue
		}
		line := host.Host + " was " + host.State
		if host.DecidedBy != "" {
			line += " by " + host.DecidedBy
		}
		if host.Note != "" {
			line += fmt.Sprintf(", with the note %q", host.Note)
		}
		became = append(became, line)
	}
	return "an admin has decided this request, so it can't change: " + strings.Join(became, "; ")
}

// refuseEgressAsk is why an ask is refused whatever its hosts are, or "".
func refuseEgressAsk(req egressAskReq) string {
	switch length := utf8.RuneCountInString(req.Reason); {
	case len(req.Hosts) == 0 && req.Request == "":
		return "name a host to ask for"
	case req.Hosts == nil:
		return "name every host the request should ask for now, or give an empty list to take it back"
	case len(req.Hosts) == 0:
		return ""
	case len(req.Hosts) > store.MaxEgressRequestHosts:
		return fmt.Sprintf("too many hosts: at most %d in one request", store.MaxEgressRequestHosts)
	case length == 0:
		return "say in a sentence what the host is for"
	case length > maxEgressWords:
		return "the reason is too long: at most 300 characters"
	}
	return ""
}

// egressRequestEntry is host as a request holds it, or an error that says
// why a loop can't ask for it.
func egressRequestEntry(host string) (string, error) {
	entry, err := egress.RequestEntry(host)
	if err == nil {
		entry, err = acceptEgressHost(entry)
	}
	var refusal *egress.EntryError
	if errors.As(err, &refusal) {
		return "", errors.New(refusal.Reason)
	}
	return entry, err
}

// withoutRepeats is entries without those another of them opens already: a
// second spelling of a host, or a port of a host asked for without one.
func withoutRepeats(entries []string) []string {
	var kept []string
	for i, entry := range entries {
		repeats := slices.Contains(entries[:i], entry) || slices.ContainsFunc(entries, func(other string) bool {
			return other != entry && egress.New([]string{other}).Covers(entry)
		})
		if !repeats {
			kept = append(kept, entry)
		}
	}
	return kept
}

// isControlRoomName reports whether entry's host, on any port, is a name
// the operator gave the control room: --public-url's, or a --trusted-host.
// Behind it is the listener the wall keeps loops from (#2058).
func (server *Server) isControlRoomName(entry string) bool {
	host, _ := egress.HostAndPorts(entry)
	_, public, _ := strings.Cut(server.PublicURL, "://")
	for _, name := range append([]string{public}, server.TrustedHosts...) {
		if bare, _, err := net.SplitHostPort(name); err == nil {
			name = bare
		}
		if strings.EqualFold(host, strings.TrimSuffix(name, ".")) {
			return true
		}
	}
	return false
}

// oneLine is a loop's or an admin's words as one line of text: no control
// or invisible formatting character, which could reorder what is drawn
// around it, and no run of spaces.
func oneLine(text string) string {
	return strings.Join(strings.Fields(strings.Map(func(char rune) rune {
		switch {
		case unicode.IsSpace(char):
			return ' '
		case !unicode.IsGraphic(char):
			return -1
		}
		return char
	}, text)), " ")
}

// egressLists is every allowlist a docker loop is held to, but the hub's
// own port.
type egressLists struct {
	hub   []string
	teams map[string][]string
}

func (server *Server) egressLists(ctx context.Context) (egressLists, error) {
	return loadEgressLists(ctx, server.Store)
}

func loadEgressLists(ctx context.Context, from store.Store) (egressLists, error) {
	hosts, _, err := loadEgressHosts(ctx, from.Settings())
	if err != nil {
		return egressLists{}, err
	}
	teams, err := from.Teams().List(ctx)
	if err != nil {
		return egressLists{}, err
	}
	lists := egressLists{hub: hosts.Hosts, teams: map[string][]string{}}
	for _, team := range teams {
		lists.teams[team.Name] = team.Egress.Hosts
	}
	return lists, nil
}

// covers reports whether a loop of team, "" for none, reaches all of entry,
// judged as the proxy judges it: by host and port, across every list.
func (lists egressLists) covers(team, entry string) bool {
	return egress.New(slices.Concat(egress.DefaultHosts(), lists.hub, lists.teams[team])).Covers(entry)
}

// EgressReach is whether wall lets the loop through to entry, a host an
// admin allowed it (loop.Deps.EgressReach). A list it can't read counts as
// not applied: the loop is told its host may still be closed.
func EgressReach(ctx context.Context, from store.Store, wall EgressWall, asking *store.Loop, entry string) loop.EgressReach {
	if !wall.EgressEnabled() {
		return loop.EgressOpen
	}
	lists, err := loadEgressLists(ctx, from)
	if err != nil {
		return loop.EgressNotApplied
	}
	current, err := from.Loops().Get(ctx, asking.ID)
	if err != nil {
		return loop.EgressNotApplied
	}
	if !lists.covers(current.Team, entry) {
		return loop.EgressDelisted
	}
	applied := egress.DefaultHosts()
	if !wall.FleetEgressApplied().IsZero() {
		applied = append(applied, lists.hub...)
	}
	teams, _ := wall.TeamEgressApplied()
	if !egress.New(append(applied, teams[asking.ID]...)).Covers(entry) {
		return loop.EgressNotApplied
	}
	return loop.EgressOpen
}

// coveredHosts is the pending hosts the lists already answer, but for those
// of the request except.
func (server *Server) coveredHosts(ctx context.Context, lists egressLists, except string) ([]store.EgressHostRef, error) {
	pending, err := server.Store.EgressRequests().List(ctx, store.EgressRequestPending)
	if err != nil {
		return nil, err
	}
	var covered []store.EgressHostRef
	for _, request := range pending {
		for _, host := range request.Hosts {
			if request.ID != except && host.State == store.EgressRequestPending && lists.covers(request.Team, host.Host) {
				covered = append(covered, store.EgressHostRef{RequestID: request.ID, Host: host.Host})
			}
		}
	}
	return covered, nil
}

// egressListEdited follows an admin's edit of a list by hand: a host taken
// off no longer says which request it came from, and one put on allows the
// pending asks it answers. The list is stored by now, so a failure is
// logged; the requests stay pending, and allowing one then changes nothing
// else. The caller holds egressMu.
func (server *Server) egressListEdited(ctx context.Context, team string, before, after []string, by string) {
	gone := slices.DeleteFunc(slices.Clone(before), func(host string) bool { return slices.Contains(after, host) })
	if err := server.Store.EgressRequests().Unlist(ctx, team, gone); err != nil {
		server.Log.Warn("egress hosts removed, but their requests still name them", "err", err)
	}
	if !slices.ContainsFunc(after, func(host string) bool { return !slices.Contains(before, host) }) {
		return
	}
	if err := server.coverEgressRequests(ctx, by); err != nil {
		server.Log.Warn("egress hosts added, but the requests they answer are still pending", "err", err)
	}
}

// coverEgressRequests allows the pending hosts the stored lists answer,
// as by's doing.
func (server *Server) coverEgressRequests(ctx context.Context, by string) error {
	lists, err := server.egressLists(ctx)
	if err != nil {
		return err
	}
	everyTeam := egressLists{hub: lists.hub}
	at := time.Now().UnixMilli()
	// what the hub's list answers first, then what only a team's does
	for _, step := range []struct {
		lists      egressLists
		allowedFor string
	}{{everyTeam, store.EgressForHub}, {lists, store.EgressForTeam}} {
		covered, err := server.coveredHosts(ctx, step.lists, "")
		if err != nil {
			return err
		}
		if err := server.Store.EgressRequests().Cover(ctx, covered, store.EgressDecision{By: by, At: at, For: step.allowedFor}); err != nil {
			return err
		}
		server.egressDecided(ctx, covered)
	}
	return nil
}

// egressDecided wakes the loops that asked for hosts, which an admin has
// just allowed or rejected, to be told (#2046). A failure is logged: the
// outcome is stored, and a loop's next turn tells it anyway.
func (server *Server) egressDecided(ctx context.Context, hosts []store.EgressHostRef) {
	for _, ref := range hosts {
		request, err := server.Store.EgressRequests().Get(ctx, ref.RequestID)
		if err != nil {
			server.Log.Warn("an egress request was decided, but its loops are not woken", "request", ref.RequestID, "err", err)
			continue
		}
		for _, host := range request.Hosts {
			if host.Host != ref.Host {
				continue
			}
			for _, asking := range host.Loops {
				if asking.WithdrawnAt == 0 {
					server.Manager.EgressDecided(asking.LoopID)
				}
			}
		}
	}
}

// handleAskEgress is a loop asking for hosts, on the loop listener. The
// loop is the one its token names, never one the body does.
func (server *Server) handleAskEgress(w http.ResponseWriter, r *http.Request) {
	asking, ok := server.mcpCaller(w, r)
	if !ok {
		return
	}
	var req egressAskReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		server.jsonErr(w, http.StatusBadRequest, "bad json: %v", err)
		return
	}
	answers, refusal := server.askEgress(r.Context(), asking, req)
	if refusal != nil {
		server.refuse(w, refusal)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": answers})
}

// egressRequestView is one request as an admin reads it.
type egressRequestView struct {
	ID string `json:"id"`
	// Version is what a decision on the request as read here names.
	Version   int                     `json:"version"`
	Team      string                  `json:"team"`
	State     string                  `json:"state"`
	CreatedAt int64                   `json:"created_at"`
	Hosts     []egressRequestHostView `json:"hosts"`
	// The first host's fields again, beside the request's own, for the
	// control room's page until it reads Hosts (#2075). That page names no
	// version, so it can't decide a request of several.
	egressRequestHostView
}

// egressRequestHostView is one host of a request.
type egressRequestHostView struct {
	// Host is the entry the list would hold; Name and Ports are what
	// allowing it opens.
	Host  string   `json:"host"`
	Name  string   `json:"name"`
	Ports []string `json:"ports"`
	// Punycode is set for an international name in its ASCII form, which
	// can stand for one that draws like another.
	Punycode   bool                    `json:"punycode,omitempty"`
	State      string                  `json:"state"`
	DecidedAt  int64                   `json:"decided_at,omitempty"`
	DecidedBy  string                  `json:"decided_by,omitempty"`
	AllowedFor string                  `json:"allowed_for,omitempty"`
	Note       string                  `json:"note,omitempty"`
	Loops      []egressRequestLoopView `json:"loops"`
}

// egressRequestLoopView is one asking loop, its reason in its own words.
type egressRequestLoopView struct {
	Loop        string `json:"loop"`
	Reason      string `json:"reason"`
	AskedAt     int64  `json:"asked_at"`
	WithdrawnAt int64  `json:"withdrawn_at,omitempty"`
	ToldAt      int64  `json:"told_at,omitempty"`
}

func viewEgressRequest(request *store.EgressRequest) egressRequestView {
	view := egressRequestView{ID: request.ID, Version: request.Version, Team: request.Team, State: request.State,
		CreatedAt: request.CreatedAt, Hosts: make([]egressRequestHostView, 0, len(request.Hosts))}
	for _, host := range request.Hosts {
		view.Hosts = append(view.Hosts, viewEgressRequestHost(host))
	}
	if len(view.Hosts) > 0 {
		view.egressRequestHostView = view.Hosts[0]
	}
	return view
}

func viewEgressRequestHost(host store.EgressRequestHost) egressRequestHostView {
	name, ports := egress.HostAndPorts(host.Host)
	view := egressRequestHostView{
		Host: host.Host, Name: name, Ports: ports,
		Punycode: slices.ContainsFunc(strings.Split(name, "."), func(label string) bool { return strings.HasPrefix(label, "xn--") }),
		State:    host.State, DecidedAt: host.DecidedAt, DecidedBy: host.DecidedBy, AllowedFor: host.AllowedFor, Note: host.Note,
		Loops: make([]egressRequestLoopView, 0, len(host.Loops)),
	}
	for _, asking := range host.Loops {
		view.Loops = append(view.Loops, egressRequestLoopView{Loop: asking.Name, Reason: asking.Reason,
			AskedAt: asking.AskedAt, WithdrawnAt: asking.WithdrawnAt, ToldAt: asking.ToldAt})
	}
	return view
}

// handleListEgressRequests lists the requests in ?state=, the pending ones
// without it, newest first.
func (server *Server) handleListEgressRequests(w http.ResponseWriter, r *http.Request) {
	state := defaultStr(r.URL.Query().Get("state"), store.EgressRequestPending)
	if !slices.Contains([]string{store.EgressRequestPending, store.EgressRequestAllowed, store.EgressRequestRejected, store.EgressRequestWithdrawn}, state) {
		server.jsonErr(w, http.StatusBadRequest, "state is pending, allowed, rejected or withdrawn")
		return
	}
	requests, err := server.Store.EgressRequests().List(r.Context(), state)
	if err != nil {
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return
	}
	views := make([]egressRequestView, 0, len(requests))
	for _, request := range requests {
		views = append(views, viewEgressRequest(request))
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": views})
}

func (server *Server) handleGetEgressRequest(w http.ResponseWriter, r *http.Request) {
	server.writeEgressRequest(w, r, nil)
}

// writeEgressRequest answers with the request the path names as it stands,
// or with why decided could not be done to it.
func (server *Server) writeEgressRequest(w http.ResponseWriter, r *http.Request, decided error) {
	request, err := server.Store.EgressRequests().Get(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		server.jsonErrCode(w, http.StatusNotFound, codeEgressRequestNotFound, "the hub has no such egress request")
		return
	case err != nil:
		server.jsonErr(w, http.StatusInternalServerError, "%v", err)
		return
	case decided == nil:
		writeJSON(w, http.StatusOK, viewEgressRequest(request))
		return
	}
	var code, message string
	switch {
	case errors.Is(decided, store.ErrEgressRequestDecided):
		code, message = codeEgressRequestDecided, "this request is already "+request.State
	case errors.Is(decided, store.ErrEgressRequestChanged):
		code, message = codeEgressRequestChanged, "this request is not the one you read: read it again, and decide on the version it has now"
	case errors.Is(decided, store.ErrEgressRequestNoLoop):
		code, message = codeEgressRequestNoLoop, "no loop asks for these hosts any more: each was deleted or changed team"
	case errors.Is(decided, store.ErrEgressRequestNoTeam):
		code, message = codeEgressRequestNoTeam, "the asking loops are in no team, so only the hub's list can take these hosts"
	case errors.Is(decided, store.ErrDuplicate):
		code, message = codeEgressRequestPending, "another request for one of these hosts is pending for the same loops' team: decide that one"
	default:
		server.jsonErr(w, http.StatusInternalServerError, "%v", decided)
		return
	}
	writeJSON(w, http.StatusConflict, struct {
		Error   string            `json:"error"`
		Code    string            `json:"code"`
		Request egressRequestView `json:"request"`
	}{message, code, viewEgressRequest(request)})
}

// handleAllowEgressRequest puts the request's hosts on the list the admin
// named and marks them allowed, in one write, with every other pending ask
// that answers.
func (server *Server) handleAllowEgressRequest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		For     string `json:"for"`
		Version int    `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, http.StatusBadRequest, "bad json: %v", err)
		return
	}
	if req.For != store.EgressForTeam && req.For != store.EgressForHub {
		server.jsonErrCode(w, http.StatusBadRequest, codeEgressRequestInvalid, `"for" is team, for the asking loops' team, or hub, for every docker loop`)
		return
	}
	server.egressMu.Lock()
	defer server.egressMu.Unlock()
	r = outlivingPage(r)
	server.writeEgressRequest(w, r, server.allowEgressRequest(r, req.For, req.Version))
}

// allowEgressRequest is handleAllowEgressRequest's work; the caller holds
// egressMu. An apply that failed is logged, as an edit by hand is: the proxy
// takes the list at the next wake.
func (server *Server) allowEgressRequest(r *http.Request, allowFor string, version int) error {
	ctx := r.Context()
	request, err := server.Store.EgressRequests().Get(ctx, r.PathValue("id"))
	if err != nil {
		return err
	}
	lists, err := server.egressLists(ctx)
	if err != nil {
		return err
	}
	hosts := request.ToDecide()
	for _, ref := range hosts {
		if allowFor == store.EgressForHub {
			lists.hub = append(slices.Clone(lists.hub), ref.Host)
		} else if request.Team != "" {
			lists.teams[request.Team] = append(slices.Clone(lists.teams[request.Team]), ref.Host)
		}
	}
	covered, err := server.coveredHosts(ctx, lists, request.ID)
	if err != nil {
		return err
	}
	if err := server.Store.EgressRequests().Allow(ctx, request.ID, store.EgressDecision{
		By: authorOf(r, ""), At: time.Now().UnixMilli(), For: allowFor, Covered: covered, Hosts: hosts, Version: version}); err != nil {
		return err
	}
	// once the proxy has the list, so the loops are told of an open host
	defer server.egressDecided(ctx, append(covered, hosts...))
	if allowFor == store.EgressForTeam {
		server.applyTeamEgress(ctx)
		return nil
	}
	hubList, err := server.egressHosts(ctx)
	if err != nil {
		return err
	}
	server.applyHubEgress(ctx, hubList.Hosts)
	return nil
}

// handleRejectEgressRequest rejects a pending request, with an optional
// note its loops are told.
func (server *Server) handleRejectEgressRequest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Note    string `json:"note"`
		Version int    `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, http.StatusBadRequest, "bad json: %v", err)
		return
	}
	note := oneLine(req.Note)
	if utf8.RuneCountInString(note) > maxEgressWords {
		server.jsonErrCode(w, http.StatusBadRequest, codeEgressRequestInvalid, "the note is too long: at most 300 characters")
		return
	}
	r = outlivingPage(r)
	server.writeEgressRequest(w, r, server.rejectEgressRequest(r, note, req.Version))
}

// rejectEgressRequest is handleRejectEgressRequest's work.
func (server *Server) rejectEgressRequest(r *http.Request, note string, version int) error {
	request, err := server.Store.EgressRequests().Get(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if err := server.Store.EgressRequests().Reject(r.Context(), request.ID, store.EgressDecision{
		By: authorOf(r, ""), At: time.Now().UnixMilli(), Note: note, Version: version}); err != nil {
		return err
	}
	server.egressDecided(r.Context(), request.ToDecide())
	return nil
}

// handleReopenEgressRequest makes a rejected request pending again. A host
// of it that was allowed another way since is answered by that.
func (server *Server) handleReopenEgressRequest(w http.ResponseWriter, r *http.Request) {
	server.egressMu.Lock()
	defer server.egressMu.Unlock()
	r = outlivingPage(r)
	err := server.Store.EgressRequests().Reopen(r.Context(), r.PathValue("id"))
	if err == nil {
		err = server.coverEgressRequests(r.Context(), authorOf(r, ""))
	}
	server.writeEgressRequest(w, r, err)
}
