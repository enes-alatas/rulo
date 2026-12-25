package httpapi

import (
	"context"
	"encoding/json"
	"errors"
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
	// codeEgressRequestPending refuses to reopen a request while the team
	// has the same host pending in another.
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

// egressAskAnswer is what a loop's ask came to.
type egressAskAnswer struct {
	// Outcome is one of store.EgressAsk*, egressAskAllowed or
	// egressAskRefused.
	Outcome string `json:"outcome"`
	// Host is the entry as the hub reads it, "" when it was refused.
	Host string `json:"host,omitempty"`
	// Reason is why it was refused.
	Reason string `json:"reason,omitempty"`
	// Request is the request the ask made, joined or was rejected in.
	Request string `json:"request,omitempty"`
	// Note is what the admin who rejected it wrote.
	Note string `json:"note,omitempty"`
}

// askEgress asks for host, "host" or "host:port", for the loop. It is the
// one way a request is made, whichever way the loop called. A returned
// error is the hub's own failure, or a requestError for a loop that has
// nothing to ask for.
func (server *Server) askEgress(ctx context.Context, asking *store.Loop, host, reason string) (egressAskAnswer, *requestError) {
	if !server.egressHolds(asking) {
		return egressAskAnswer{}, refusalf(http.StatusConflict, codeEgressNotFiltered,
			"no egress allowlist holds this loop, so there is no host to ask for")
	}
	entry, err := egress.RequestEntry(host)
	if err == nil {
		entry, err = acceptEgressHost(entry)
	}
	if err != nil {
		why := err.Error()
		var refusal *egress.EntryError
		if errors.As(err, &refusal) {
			why = refusal.Reason
		}
		return egressAskAnswer{Outcome: egressAskRefused, Reason: why}, nil
	}
	reason = oneLine(reason)
	switch length := utf8.RuneCountInString(reason); {
	case length == 0:
		return egressAskAnswer{Outcome: egressAskRefused, Reason: "say in a sentence what the host is for"}, nil
	case length > maxEgressWords:
		return egressAskAnswer{Outcome: egressAskRefused, Reason: "the reason is too long: at most 300 characters"}, nil
	}

	failed := func(err error) (egressAskAnswer, *requestError) {
		return egressAskAnswer{}, refusalf(http.StatusInternalServerError, "", "%v", err)
	}
	langfuse, err := loop.LoadLangfuse(ctx, server.Store.Settings())
	if err != nil {
		return failed(err)
	}
	if name, _ := egress.HostAndPorts(entry); egress.IsLangfuseHost(name, egress.LangfuseHosts(langfuse.RelayUpstream, langfuse.ReadAddress)) {
		return egressAskAnswer{Outcome: egressAskRefused, Reason: "loops never reach Langfuse, whatever the allowlist says"}, nil
	}

	// Held to the write, so the host can't be allowed between the check and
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
	if lists.covers(current.Team, entry) {
		return egressAskAnswer{Outcome: egressAskAllowed, Host: entry}, nil
	}
	if server.isControlRoomName(entry) {
		return egressAskAnswer{Outcome: egressAskRefused, Reason: "this is the control room's own address, which loops don't reach"}, nil
	}
	outcome, request, err := server.Store.EgressRequests().Ask(ctx, store.EgressAsk{
		LoopID: asking.ID, Host: entry, Overlapping: egress.Overlapping(entry), Reason: reason, At: time.Now().UnixMilli()})
	if err != nil {
		return failed(err)
	}
	answer := egressAskAnswer{Outcome: outcome, Host: entry}
	if request != nil {
		answer.Request, answer.Note = request.ID, request.Note
	}
	return answer, nil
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

// coveredRequests is the pending requests the lists already answer, but
// except.
func (server *Server) coveredRequests(ctx context.Context, lists egressLists, except string) ([]string, error) {
	pending, err := server.Store.EgressRequests().List(ctx, store.EgressRequestPending)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, request := range pending {
		if request.ID != except && lists.covers(request.Team, request.Host) {
			ids = append(ids, request.ID)
		}
	}
	return ids, nil
}

// egressListEdited follows an admin's edit of a list by hand: a host taken
// off no longer says which request it came from, and one put on closes the
// pending requests it answers. The list is stored by now, so a failure is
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

// coverEgressRequests closes the pending requests the stored lists answer,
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
		covered, err := server.coveredRequests(ctx, step.lists, "")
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

// egressDecided wakes the loops that asked in the requests ids names, which
// an admin has just allowed or rejected, to be told (#2046). A failure is
// logged: the outcome is stored, and a loop's next turn tells it anyway.
func (server *Server) egressDecided(ctx context.Context, ids []string) {
	for _, id := range ids {
		request, err := server.Store.EgressRequests().Get(ctx, id)
		if err != nil {
			server.Log.Warn("an egress request was decided, but its loops are not woken", "request", id, "err", err)
			continue
		}
		for _, asking := range request.Loops {
			if asking.WithdrawnAt == 0 {
				server.Manager.EgressDecided(asking.LoopID)
			}
		}
	}
}

type egressAskReq struct {
	Host   string `json:"host"`
	Reason string `json:"reason"`
}

// handleAskEgress is a loop asking for a host, on the loop listener. The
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
	answer, refusal := server.askEgress(r.Context(), asking, req.Host, req.Reason)
	if refusal != nil {
		server.refuse(w, refusal)
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

// egressRequestView is one request as an admin reads it.
type egressRequestView struct {
	ID string `json:"id"`
	// Host is the entry the list would hold; Name and Ports are what
	// allowing it opens.
	Host  string   `json:"host"`
	Name  string   `json:"name"`
	Ports []string `json:"ports"`
	// Punycode is set for an international name in its ASCII form, which
	// can stand for one that draws like another.
	Punycode   bool                    `json:"punycode,omitempty"`
	Team       string                  `json:"team"`
	State      string                  `json:"state"`
	CreatedAt  int64                   `json:"created_at"`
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
	name, ports := egress.HostAndPorts(request.Host)
	view := egressRequestView{
		ID: request.ID, Host: request.Host, Name: name, Ports: ports,
		Punycode: slices.ContainsFunc(strings.Split(name, "."), func(label string) bool { return strings.HasPrefix(label, "xn--") }),
		Team:     request.Team, State: request.State, CreatedAt: request.CreatedAt,
		DecidedAt: request.DecidedAt, DecidedBy: request.DecidedBy, AllowedFor: request.AllowedFor, Note: request.Note,
		Loops: make([]egressRequestLoopView, 0, len(request.Loops)),
	}
	for _, asking := range request.Loops {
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
	case errors.Is(decided, store.ErrEgressRequestNoLoop):
		code, message = codeEgressRequestNoLoop, "no loop asks for this host any more: each was deleted or changed team"
	case errors.Is(decided, store.ErrEgressRequestNoTeam):
		code, message = codeEgressRequestNoTeam, "the asking loops are in no team, so only the hub's list can take this host"
	case errors.Is(decided, store.ErrDuplicate):
		code, message = codeEgressRequestPending, "another request for this host is pending for the same loops' team: decide that one"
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

// handleAllowEgressRequest puts the request's host on the list the admin
// named and marks it allowed, in one write, with every other pending
// request that answers.
func (server *Server) handleAllowEgressRequest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		For string `json:"for"`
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
	server.writeEgressRequest(w, r, server.allowEgressRequest(r, req.For))
}

// allowEgressRequest is handleAllowEgressRequest's work; the caller holds
// egressMu. An apply that failed is logged, as an edit by hand is: the proxy
// takes the list at the next wake.
func (server *Server) allowEgressRequest(r *http.Request, allowFor string) error {
	ctx := r.Context()
	request, err := server.Store.EgressRequests().Get(ctx, r.PathValue("id"))
	if err != nil {
		return err
	}
	lists, err := server.egressLists(ctx)
	if err != nil {
		return err
	}
	if allowFor == store.EgressForHub {
		lists.hub = append(slices.Clone(lists.hub), request.Host)
	} else if request.Team != "" {
		lists.teams[request.Team] = append(slices.Clone(lists.teams[request.Team]), request.Host)
	}
	covered, err := server.coveredRequests(ctx, lists, request.ID)
	if err != nil {
		return err
	}
	if err := server.Store.EgressRequests().Allow(ctx, request.ID, store.EgressDecision{
		By: authorOf(r, ""), At: time.Now().UnixMilli(), For: allowFor, Covered: covered}); err != nil {
		return err
	}
	// once the proxy has the list, so the loops are told of an open host
	defer server.egressDecided(ctx, append(covered, request.ID))
	if allowFor == store.EgressForTeam {
		server.applyTeamEgress(ctx)
		return nil
	}
	hosts, err := server.egressHosts(ctx)
	if err != nil {
		return err
	}
	server.applyHubEgress(ctx, hosts.Hosts)
	return nil
}

// handleRejectEgressRequest rejects a pending request, with an optional
// note its loops are told.
func (server *Server) handleRejectEgressRequest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Note string `json:"note"`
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
	id := r.PathValue("id")
	err := server.Store.EgressRequests().Reject(r.Context(), id, store.EgressDecision{By: authorOf(r, ""), At: time.Now().UnixMilli(), Note: note})
	if err == nil {
		server.egressDecided(r.Context(), []string{id})
	}
	server.writeEgressRequest(w, r, err)
}

// handleReopenEgressRequest makes a rejected request pending again. One
// whose host was allowed another way since is answered by that.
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
