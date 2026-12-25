//go:build integration

package itest

import (
	"strings"
	"testing"
	"time"
)

// configureTools is the tools the configure scope opens, as manageTools
// joins them.
const configureTools = "create_loop,create_team,get_mission,update_loop"

// changeFields is the loop's change record as "by action fields" lines,
// newest first, the fields joined by commas.
func changeFields(srv *server, loopName string) []string {
	srv.t.Helper()
	var changes []struct {
		By     string   `json:"by"`
		Action string   `json:"action"`
		Fields []string `json:"fields"`
	}
	srv.mustJSON("GET", "/api/changes?loop="+loopName, nil, &changes)
	lines := make([]string, 0, len(changes))
	for _, change := range changes {
		lines = append(lines, strings.TrimSpace(change.By+" "+change.Action+" "+strings.Join(change.Fields, ",")))
	}
	return lines
}

// A token with configure is offered create_loop, update_loop, get_mission
// and create_team, and a token without it none of them. Its tools touch
// docker loops alone: update_loop and get_mission refuse a bare loop and a
// cloud loop, saying why, and leave it as it was, and create_loop on a hub
// with no docker is refused, saying so. create_team makes a team with its
// home channel, as the control room does (ADR-0067, #1912).
func TestAConfigureTokenTouchesDockerLoopsAlone(t *testing.T) {
	t.Parallel()
	hub := startCloudHub(t, "cirrus")
	hub.createLoop("plain", map[string]any{"mission": "the plain mission, never read", "fleet": false})
	configurer, _ := hub.mintManagementToken("", map[string]any{"name": "configurer", "scopes": []string{"configure"}})
	watcher, _ := hub.mintManagementToken("", map[string]any{"name": "watcher", "scopes": watchAndRun})
	if got, want := manageTools(t, manageSession(t, hub.baseURL, watcher)), readTools+",pause_loop,resume_loop"; got != want {
		t.Fatalf("a read and run token is offered %q, want %s and no configure tool", got, want)
	}
	agent := manageSession(t, hub.baseURL, configurer)
	if got := manageTools(t, agent); got != configureTools {
		t.Fatalf("a configure token is offered %q, want %s", got, configureTools)
	}

	before := map[string]loopView{"plain": hub.loop("plain"), "cirrus": hub.loop("cirrus")}
	for name, why := range map[string]string{"plain": "bare loop", "cirrus": "cloud loop"} {
		for _, call := range []struct {
			tool string
			args map[string]any
		}{
			{"update_loop", map[string]any{"name": name, "model": "claude-haiku-5-5", "mission": "rewritten"}},
			{"get_mission", map[string]any{"name": name}},
		} {
			refused := manageCall(t, agent, call.tool, call.args)
			text := resultText(refused)
			if !refused.IsError || !strings.Contains(text, why) || strings.Contains(text, "never read") {
				t.Fatalf("%s on %s = %q (error %v), want refused as a %s, with no mission", call.tool, name, text, refused.IsError, why)
			}
		}
		after := hub.loop(name)
		if after.Model != before[name].Model || after.Mission != before[name].Mission {
			t.Fatalf("%s changed after a refused update_loop: model %q, was %q", name, after.Model, before[name].Model)
		}
		for _, line := range changeFields(hub, name) {
			if strings.HasPrefix(line, "manage:") {
				t.Fatalf("%s's change record has the token's refused edit: %q", name, line)
			}
		}
	}

	refused := manageCall(t, agent, "create_loop", map[string]any{"name": "newbie", "mission": "a new loop"})
	if text := resultText(refused); !refused.IsError || !strings.Contains(text, "docker") {
		t.Fatalf("create_loop on a hub with no docker = %q (error %v), want refused naming docker", text, refused.IsError)
	}
	if resp, _ := hub.do("GET", "/api/loops/newbie", nil); resp.StatusCode != 404 {
		t.Fatalf("a refused create_loop left a loop: GET newbie = %d", resp.StatusCode)
	}

	var team struct {
		Team struct {
			Name        string   `json:"name"`
			Description string   `json:"description"`
			HomeChannel string   `json:"home_channel"`
			Loops       []string `json:"loops"`
		} `json:"team"`
	}
	manageOK(t, agent, "create_team", map[string]any{"name": "blue", "description": "the blue team"}, &team)
	if team.Team.Name != "blue" || team.Team.Description != "the blue team" || team.Team.HomeChannel != "blue" || len(team.Team.Loops) != 0 {
		t.Fatalf("create_team answered %+v, want blue, the blue team, at home in channel blue, with no loops", team.Team)
	}
	var listed []struct {
		Name        string `json:"name"`
		HomeChannel string `json:"home_channel"`
	}
	hub.mustJSON("GET", "/api/teams", nil, &listed)
	found := false
	for _, each := range listed {
		found = found || (each.Name == "blue" && each.HomeChannel == "blue")
	}
	if !found {
		t.Fatalf("the teams after create_team: %+v, want blue at home in blue", listed)
	}
	if again := manageCall(t, agent, "create_team", map[string]any{"name": "blue"}); !again.IsError {
		t.Fatal("a second team named blue was made")
	}
	if strings.Contains(hub.log(), "never read") {
		t.Fatal("a mission is in the hub log")
	}
}

// anAgentCreatesAndEditsADockerLoop: a token with configure creates a
// docker loop with a name and a mission, which takes its first turn, and
// whose change record names the token; minted by the operator token, it
// gives the loop the hub's earliest owner, "admin", and the answer and the
// record say why (ADR-0075). It reads the mission back, and an
// edit of the model reaches the loop's next turn, as an edit from the
// control room does; the record names the fields it changed and never a
// value (ADR-0067, #1912). A row of TestDockerRows.
func anAgentCreatesAndEditsADockerLoop(t *testing.T) {
	hub := startDockerServer(t, t.TempDir())
	token, id := hub.mintManagementToken("", map[string]any{"name": "builder", "scopes": []string{"configure"}})
	actor := "manage:builder#" + id
	agent := manageSession(t, hub.baseURL, token)

	var created struct {
		Loop struct {
			Name    string `json:"name"`
			Runtime string `json:"runtime"`
		} `json:"loop"`
		Owner struct {
			User string `json:"user"`
			From string `json:"from"`
			Note string `json:"note"`
		} `json:"owner"`
	}
	manageOK(t, agent, "create_loop", map[string]any{"name": "wsmanaged", "mission": "the managed mission",
		"idle_timeout_sec": 2}, &created)
	view := hub.loop("wsmanaged")
	cleanupWorkstation(t, view.ID)
	if created.Loop.Name != "wsmanaged" || created.Loop.Runtime != "docker" || view.Runtime != "docker" {
		t.Fatalf("create_loop answered %+v and made a %s loop, want wsmanaged, a docker loop", created.Loop, view.Runtime)
	}
	hub.waitTurn("wsmanaged", 90*time.Second, func(turn) bool { return true })
	if got := changeFields(hub, "wsmanaged"); len(got) == 0 || got[len(got)-1] != actor+" create" {
		t.Fatalf("wsmanaged's change record = %q, want its creation by %s", got, actor)
	}
	// the operator token minted the token, which belongs to no user, so the
	// hub's earliest owner owns the loop, and the answer and the record say why
	if created.Owner.User != "admin" || created.Owner.From != "hub_owner" || !strings.Contains(created.Owner.Note, "operator token") ||
		view.OwnerUser != "admin" {
		t.Fatalf("create_loop's owner = %+v and the loop's %q, want admin from hub_owner, saying the operator token minted the token",
			created.Owner, view.OwnerUser)
	}
	var changes []struct {
		Action string `json:"action"`
		Note   string `json:"note"`
	}
	hub.mustJSON("GET", "/api/changes?loop=wsmanaged", nil, &changes)
	if oldest := changes[len(changes)-1]; oldest.Action != "create" || oldest.Note != created.Owner.Note {
		t.Fatalf("wsmanaged's create is recorded as %+v, want the note create_loop answered, %q", oldest, created.Owner.Note)
	}
	var mission struct {
		Mission string `json:"mission"`
	}
	manageOK(t, agent, "get_mission", map[string]any{"name": "wsmanaged"}, &mission)
	if mission.Mission != "the managed mission" {
		t.Fatalf("get_mission = %q, want the managed mission", mission.Mission)
	}

	// the first turn's process closes before the edit, so the next turn
	// spawns one that reads the new model
	hub.waitState("wsmanaged", "asleep", 60*time.Second)
	time.Sleep(3 * time.Second)
	const model = "claude-sonnet-4-5"
	var updated struct {
		Loop struct {
			Model      string           `json:"model"`
			FixedWakes []map[string]any `json:"fixed_wakes"`
		} `json:"loop"`
	}
	manageOK(t, agent, "update_loop", map[string]any{"name": "wsmanaged", "model": model, "daily_cap_usd": 3,
		"fixed_wakes": []map[string]any{{"time": "07:00", "zone": "Europe/Berlin"}}}, &updated)
	if updated.Loop.Model != model {
		t.Fatalf("update_loop answered the model %q, want %s", updated.Loop.Model, model)
	}
	if len(updated.Loop.FixedWakes) != 1 || updated.Loop.FixedWakes[0]["time"] != "07:00" {
		t.Fatalf("update_loop answered the fixed wake times %v, want 07:00 alone", updated.Loop.FixedWakes)
	}
	if got := changeFields(hub, "wsmanaged"); got[0] != actor+" edit model,daily_cap_usd,fixed_wakes" {
		t.Fatalf("wsmanaged's newest change = %q, want %s's edit naming model, daily_cap_usd and fixed_wakes", got[0], actor)
	}
	hub.message("wsmanaged", "on the new model")
	hub.waitTurn("wsmanaged", 90*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "on the new model") })
	if resolved := hub.loop("wsmanaged").ResolvedModel; resolved != model {
		t.Fatalf("the turn after the edit ran on %q, want %s", resolved, model)
	}
	if strings.Contains(hub.log(), "the managed mission") {
		t.Fatal("the mission is in the hub log")
	}
}
