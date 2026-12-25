package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/enes-alatas/rulo/internal/egress"
	"github.com/enes-alatas/rulo/internal/roomtext"
	"github.com/enes-alatas/rulo/internal/store"
)

// --- egress settings ---
//
// The operator's extra egress hosts (#542): on top of the built-in
// allowlist, reachable by every docker loop, edited through these routes and
// applied without a hub restart. The hub stores the list and hands it to the
// egress wall, which copies it into the proxy (ADR-0028).

// EgressWall is the part of the docker runtime these routes drive.
type EgressWall interface {
	// EgressEnabled reports whether workstation egress is filtered at all.
	EgressEnabled() bool
	// EgressGateway is the entry the hub is reached by, "" when unfiltered.
	EgressGateway() string
	// SetFleetEgress applies the extra hosts to the proxy, or holds them
	// until there is one.
	SetFleetEgress(ctx context.Context, entries []string) error
	// FleetEgressApplied is when the proxy took the current list, zero when
	// it hasn't.
	FleetEgressApplied() time.Time
	// SetTeamEgress applies each loop's team's extra hosts, by loop ID, to
	// the proxy, or holds them until there is one (#1737).
	SetTeamEgress(ctx context.Context, teams map[string][]string) error
	// TeamEgressApplied is the team hosts, by loop ID, the proxy last
	// took, and when; zero when it hasn't.
	TeamEgressApplied() (teams map[string][]string, at time.Time)
}

// codeEgressHostInvalid refuses an entry the allowlist can't act on, with
// the reason as the message for the form to show.
const codeEgressHostInvalid = "egress_host_invalid"

// codeEgressHostBuiltIn refuses a removal that names a host every docker
// loop reaches whatever the lists say.
const codeEgressHostBuiltIn = "egress_host_built_in"

// gatewayReason is the built-in group the hub's own entry is shown in.
const gatewayReason = "The hub: the loop's MCP tools and hooks reach Rulo on this one port of your machine, and on no other."

// egressView is GET /api/settings/egress, and the answer to every change.
type egressView struct {
	Enforced bool               `json:"enforced"`
	BuiltIn  []egress.HostGroup `json:"built_in"`
	Extra    []string           `json:"extra"`
	// Requests names the egress request a host on Extra came from, by host
	// (#2043).
	Requests  map[string]string `json:"requests,omitempty"`
	Flag      []string          `json:"flag,omitzero"` // [] for a hub started with an empty flag
	ChangedAt int64             `json:"changed_at,omitempty"`
	AppliedAt int64             `json:"applied_at,omitempty"`
	// Teams is every team's extra hosts, in the hub's order of its teams,
	// a team with none among them (ADR-0066, #1737).
	Teams []teamEgressView `json:"teams"`
	// TeamsAppliedAt is when the proxy took every loop's team's hosts as
	// they are stored now, absent while it doesn't hold them: a host
	// removed, or a loop moved out of a team, whose copy failed keeps the
	// loop reaching the host until the next wake, and this says so.
	TeamsAppliedAt int64 `json:"teams_applied_at,omitempty"`
}

// teamEgressView is one team's extra hosts: its docker loops reach them on
// top of the built-in list and the hub's.
type teamEgressView struct {
	Team  string   `json:"team"`
	Extra []string `json:"extra"`
	// Requests is as the hub list's.
	Requests  map[string]string `json:"requests,omitempty"`
	ChangedAt int64             `json:"changed_at,omitempty"`
}

type addEgressHostReq struct {
	Host string `json:"host"`
	// Hosts adds many at once, beside Host when both are sent (#2028).
	Hosts []string `json:"hosts,omitempty"`
	// Team adds the hosts to that team's list, "" to the hub's.
	Team string `json:"team,omitempty"`
}

// refusedEgressHost is one entry an add or a removal of many refused, as it
// was sent, and why, the entry not repeated in the reason.
type refusedEgressHost struct {
	Host   string `json:"host"`
	Reason string `json:"reason"`
}

// egressHostsRefusal answers an add or a removal of many with an entry the
// hub refuses: every such entry, in the order sent, with Error saying the
// same in a sentence.
type egressHostsRefusal struct {
	Error   string              `json:"error"`
	Code    string              `json:"code"`
	Refused []refusedEgressHost `json:"refused"`
}

func (server *Server) handleGetEgress(w http.ResponseWriter, r *http.Request) {
	server.writeEgressView(w, r)
}

// handleAddEgressHost adds one host or many, each on 80 and 443 or on the
// one port the entry names (#2022). It is all or nothing: one refused entry
// stores none, and the answer names every refused one (#2028). A host
// already listed, or sent twice, changes nothing.
func (server *Server) handleAddEgressHost(w http.ResponseWriter, r *http.Request) {
	var req addEgressHostReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, 400, "bad json: %v", err)
		return
	}
	sent := req.Hosts
	if req.Host != "" || len(sent) == 0 {
		sent = append([]string{req.Host}, sent...)
	}
	entries := make([]string, 0, len(sent))
	var refused []refusedEgressHost
	var sentences []string
	for _, host := range sent {
		entry, err := acceptEgressHost(host)
		if err != nil {
			reason := err.Error()
			var refusal *egress.EntryError
			if errors.As(err, &refusal) {
				reason = refusal.Reason
			}
			// The words quote what was sent, whose backticks would draw a
			// copy chip on the page (#959).
			refused = append(refused, refusedEgressHost{Host: host, Reason: roomtext.Plain(reason)})
			sentences = append(sentences, roomtext.Plain(err.Error()))
			continue
		}
		entries = append(entries, entry)
	}
	if len(refused) > 0 {
		message := strings.Join(sentences, "; ")
		if len(sent) > 1 {
			message = fmt.Sprintf("no host was added, %d of %d refused: %s", len(refused), len(sent), message)
		}
		writeJSON(w, 400, egressHostsRefusal{Error: message, Code: codeEgressHostInvalid, Refused: refused})
		return
	}
	server.changeEgressHosts(w, r, req.Team, func(hosts []string) ([]string, *egressHostsRefusal) {
		for _, entry := range entries {
			if !slices.Contains(hosts, entry) {
				hosts = append(hosts, entry)
			}
		}
		return hosts, nil
	})
}

// acceptEgressHost is host as the list stores it, or why it is refused. The
// hub's own machine is refused, with a port or without: a loop reaches the
// hub on the loop listener's port and no other (#238).
func acceptEgressHost(host string) (string, error) {
	entry, err := egress.Canonical(host)
	if err != nil {
		return "", err
	}
	if egress.OpensGateway(entry) {
		return "", &egress.EntryError{
			Entry:  host,
			Reason: "this would open the hub's own machine; loops reach the hub on its loop port already, and on no other",
		}
	}
	return entry, nil
}

// handleRemoveEgressHost removes one entry, as the view lists it, from the
// hub's list or, with ?team=, that team's. One not on the list changes
// nothing.
func (server *Server) handleRemoveEgressHost(w http.ResponseWriter, r *http.Request) {
	entry := r.PathValue("entry")
	server.changeEgressHosts(w, r, r.URL.Query().Get("team"), func(hosts []string) ([]string, *egressHostsRefusal) {
		target := listedEgressHost(hosts, entry)
		return slices.DeleteFunc(hosts, func(host string) bool { return host == target }), nil
	})
}

// listedEgressHost is entry as hosts would hold it. An entry stored as
// written is itself. One with a * stored before the hub refused it now reads
// as the domain form (#972), and removing it must not take that rule in its
// place.
func listedEgressHost(hosts []string, entry string) string {
	if canonical, err := egress.Canonical(entry); err == nil && !slices.Contains(hosts, entry) {
		return canonical
	}
	return entry
}

type removeEgressHostsReq struct {
	Hosts []string `json:"hosts"`
	// Team removes the hosts from that team's list, "" from the hub's.
	Team string `json:"team,omitempty"`
}

// handleRemoveEgressHosts removes many entries, as the view lists them, in
// one change of the list (#2029). One not on the list is skipped: somebody
// else removed it first. A built-in host is on no list, and naming one
// refuses the whole removal; an admin's own entry for the same host goes.
func (server *Server) handleRemoveEgressHosts(w http.ResponseWriter, r *http.Request) {
	var req removeEgressHostsReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		server.jsonErr(w, 400, "bad json: %v", err)
		return
	}
	if len(req.Hosts) == 0 {
		server.jsonErr(w, 400, "name the hosts to remove in \"hosts\"")
		return
	}
	builtIn := egress.DefaultHosts()
	if server.Egress != nil {
		builtIn = append(builtIn, server.Egress.EgressGateway())
	}
	server.changeEgressHosts(w, r, req.Team, func(hosts []string) ([]string, *egressHostsRefusal) {
		gone := map[string]bool{}
		var refused []refusedEgressHost
		for _, entry := range req.Hosts {
			target := listedEgressHost(hosts, entry)
			if slices.Contains(builtIn, target) && !slices.Contains(hosts, target) {
				refused = append(refused, refusedEgressHost{Host: entry, Reason: "built in, so it can't be removed"})
				continue
			}
			gone[target] = true
		}
		if len(refused) > 0 {
			names := make([]string, 0, len(refused))
			for _, host := range refused {
				names = append(names, host.Host)
			}
			return nil, &egressHostsRefusal{Code: codeEgressHostBuiltIn, Refused: refused,
				Error: "no host was removed; built in, and always allowed: " + strings.Join(names, ", ")}
		}
		return slices.DeleteFunc(hosts, func(host string) bool { return gone[host] }), nil
	})
}

// outlivingPage is r for an admin's decision on a host, which a closed page
// doesn't cut short: stored but left there, it would reach neither the
// proxy nor the loops that wait on it (#2046).
func outlivingPage(r *http.Request) *http.Request {
	return r.WithContext(context.WithoutCancel(r.Context()))
}

// changeEgressHosts stores the list change makes of the current one, the
// hub's or team's, and applies it, or answers 400 with change's refusal. A
// list that didn't change is neither stored nor applied, so its changed_at
// stays the moment it last did. A failed apply still answers with the stored
// list: the proxy takes it at the next wake, and until then the view's
// applied_at says it hasn't.
func (server *Server) changeEgressHosts(w http.ResponseWriter, r *http.Request, team string, change func([]string) ([]string, *egressHostsRefusal)) {
	r = outlivingPage(r)
	server.egressMu.Lock()
	defer server.egressMu.Unlock()
	if team != "" {
		server.changeTeamEgressHosts(w, r, team, change)
		return
	}
	hosts, err := server.egressHosts(r.Context())
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	next, refusal := change(slices.Clone(hosts.Hosts))
	if refusal != nil {
		writeJSON(w, 400, refusal)
		return
	}
	if before := hosts.Hosts; !slices.Equal(next, before) {
		hosts = store.EgressHosts{Hosts: next, ChangedAt: time.Now().UnixMilli()}
		if err := storeEgressHosts(r.Context(), server.Store.Settings(), hosts); err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
		server.applyHubEgress(r.Context(), next)
		server.egressListEdited(r.Context(), "", before, next, authorOf(r, ""))
	}
	server.writeEgressView(w, r)
}

// applyHubEgress gives the proxy the hub's extra hosts as they are stored.
func (server *Server) applyHubEgress(ctx context.Context, hosts []string) {
	if server.Egress == nil {
		return
	}
	if err := server.Egress.SetFleetEgress(ctx, hosts); err != nil {
		server.Log.Warn("egress hosts stored but not yet applied; the next wake retries", "err", err)
	}
}

// changeTeamEgressHosts is changeEgressHosts for team's list; a team the
// hub doesn't have is 404.
func (server *Server) changeTeamEgressHosts(w http.ResponseWriter, r *http.Request, team string, change func([]string) ([]string, *egressHostsRefusal)) {
	current, err := server.Store.Teams().Get(r.Context(), team)
	if errors.Is(err, store.ErrNotFound) {
		server.jsonErrCode(w, 404, codeTeamNotFound, "team %q not found", team)
		return
	}
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	next, refusal := change(slices.Clone(current.Egress.Hosts))
	if refusal != nil {
		writeJSON(w, 400, refusal)
		return
	}
	if !slices.Equal(next, current.Egress.Hosts) {
		hosts := store.EgressHosts{Hosts: next, ChangedAt: time.Now().UnixMilli()}
		if _, err := server.Store.Teams().Edit(r.Context(), team, store.TeamEdit{Egress: &hosts}); err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
		server.applyTeamEgress(r.Context())
		server.egressListEdited(r.Context(), team, current.Egress.Hosts, next, authorOf(r, ""))
	}
	server.writeEgressView(w, r)
}

// teamEgressChanged gives the proxy every loop's team's extra hosts as they
// are stored now: after a team's list changes, and a loop joins, leaves or
// is made into a team (#1737). A failed apply is logged, and the view's
// teams_applied_at says it hasn't landed; the proxy takes the hosts at the
// next wake. The read and the apply sit under egressMu, beside every
// change of a team's hosts, so a loop's move that read the teams before a
// host was removed can't copy that host back after the removal's apply.
func (server *Server) teamEgressChanged(ctx context.Context) {
	server.egressMu.Lock()
	defer server.egressMu.Unlock()
	server.applyTeamEgress(ctx)
}

// applyTeamEgress is teamEgressChanged for a caller that holds egressMu.
func (server *Server) applyTeamEgress(ctx context.Context) {
	if server.Egress == nil {
		return
	}
	teams, err := TeamEgressByLoop(ctx, server.Store.Teams())
	if err != nil {
		server.Log.Warn("team egress hosts not read; the proxy keeps what it had", "err", err)
		return
	}
	if err := server.Egress.SetTeamEgress(ctx, teams); err != nil {
		server.Log.Warn("team egress hosts stored but not yet applied; the next wake retries", "err", err)
	}
}

// TeamEgressByLoop is each loop's team's extra hosts, by loop ID: a loop in
// no team, or in one that opens nothing, is absent.
func TeamEgressByLoop(ctx context.Context, teams store.TeamStore) (map[string][]string, error) {
	all, err := teams.List(ctx)
	if err != nil {
		return nil, err
	}
	return teamEgressByLoop(all), nil
}

func teamEgressByLoop(teams []*store.Team) map[string][]string {
	byLoop := map[string][]string{}
	for _, team := range teams {
		if len(team.Egress.Hosts) == 0 {
			continue
		}
		for _, loopID := range team.LoopIDs {
			byLoop[loopID] = team.Egress.Hosts
		}
	}
	return byLoop
}

// writeEgressView answers with the hub's extra hosts and every team's.
func (server *Server) writeEgressView(w http.ResponseWriter, r *http.Request) {
	hosts, err := server.egressHosts(r.Context())
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	teams, err := server.Store.Teams().List(r.Context())
	if err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	view := server.egressView(hosts)
	if view.Requests, err = server.Store.EgressRequests().Sources(r.Context(), ""); err != nil {
		server.jsonErr(w, 500, "%v", err)
		return
	}
	view.Teams = make([]teamEgressView, 0, len(teams))
	for _, team := range teams {
		extra := team.Egress.Hosts
		if extra == nil {
			extra = []string{}
		}
		requests, err := server.Store.EgressRequests().Sources(r.Context(), team.Name)
		if err != nil {
			server.jsonErr(w, 500, "%v", err)
			return
		}
		view.Teams = append(view.Teams, teamEgressView{Team: team.Name, Extra: extra, Requests: requests, ChangedAt: team.Egress.ChangedAt})
	}
	if view.Enforced {
		applied, at := server.Egress.TeamEgressApplied()
		if !at.IsZero() && maps.EqualFunc(applied, teamEgressByLoop(teams), slices.Equal) {
			view.TeamsAppliedAt = at.UnixMilli()
		}
	}
	writeJSON(w, 200, view)
}

func (server *Server) egressHosts(ctx context.Context) (store.EgressHosts, error) {
	hosts, _, err := loadEgressHosts(ctx, server.Store.Settings())
	return hosts, err
}

func (server *Server) egressView(hosts store.EgressHosts) egressView {
	view := egressView{
		BuiltIn:   egress.BuiltIn,
		Extra:     hosts.Hosts,
		ChangedAt: hosts.ChangedAt,
	}
	if view.Extra == nil {
		view.Extra = []string{}
	}
	if server.EgressFlag != nil && !slices.Equal(server.EgressFlag, hosts.Hosts) {
		view.Flag = server.EgressFlag
	}
	if server.Egress == nil || !server.Egress.EgressEnabled() {
		return view
	}
	view.Enforced = true
	if gateway := server.Egress.EgressGateway(); gateway != "" {
		view.BuiltIn = append(slices.Clone(egress.BuiltIn), egress.HostGroup{Reason: gatewayReason, Hosts: []string{gateway}})
	}
	if applied := server.Egress.FleetEgressApplied(); !applied.IsZero() {
		view.AppliedAt = applied.UnixMilli()
	}
	return view
}

// SeedEgressHosts is the extra hosts a starting hub applies: the stored
// list, or on the first start, flag's, which it stores and reports as
// seeded. From then on the stored list wins, and the view shows flag
// beside it when they differ. flag's entries are canonical and distinct,
// as the stored ones are.
func SeedEgressHosts(ctx context.Context, settings store.SettingsStore, flag []string) (hosts []string, seeded bool, err error) {
	stored, found, err := loadEgressHosts(ctx, settings)
	if err != nil || found {
		return stored.Hosts, false, err
	}
	stored = store.EgressHosts{Hosts: slices.Clone(flag), ChangedAt: time.Now().UnixMilli()}
	return stored.Hosts, true, storeEgressHosts(ctx, settings, stored)
}

// loadEgressHosts reads the stored extra hosts; found is false when the
// hub has never stored any.
func loadEgressHosts(ctx context.Context, settings store.SettingsStore) (hosts store.EgressHosts, found bool, err error) {
	raw, err := settings.Get(ctx, store.SettingEgressHosts)
	if errors.Is(err, store.ErrNotFound) {
		return store.EgressHosts{}, false, nil
	}
	if err != nil {
		return store.EgressHosts{}, false, err
	}
	if err := json.Unmarshal([]byte(raw), &hosts); err != nil {
		return store.EgressHosts{}, false, err
	}
	return hosts, true, nil
}

// storeEgressHosts writes the extra hosts.
func storeEgressHosts(ctx context.Context, settings store.SettingsStore, hosts store.EgressHosts) error {
	raw, err := json.Marshal(hosts)
	if err != nil {
		return err
	}
	return settings.Set(ctx, store.SettingEgressHosts, string(raw))
}
