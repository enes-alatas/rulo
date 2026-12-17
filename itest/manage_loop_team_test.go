//go:build integration

package itest

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/enes-alatas/rulo/internal/datadir"
)

// An operator's agent holding a credentials token moves a docker loop into
// a team, where it is in the team's home channel and holds the team's
// connection, and out of it again, as the control room does; each move is
// on the loop's change record under the token. A bare loop and a cloud
// loop are refused, saying why, and stay where they were, and a token with
// configure alone isn't offered the tool (ADR-0067, #1913).
func TestAnAgentMovesADockerLoopIntoATeam(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	hub := startServer(t, dataDir)
	for _, name := range []string{"dock", "hostside", "cirrus"} {
		hub.createLoop(name, map[string]any{"fleet": false})
	}
	hub.stop()
	raw, err := sql.Open("sqlite", "file:"+datadir.DBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	for name, runtime := range map[string]string{"dock": "docker", "cirrus": "cloud"} {
		if _, err := raw.Exec(`UPDATE loops SET runtime = ? WHERE name = ?`, runtime, name); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	hub = startServer(t, dataDir)
	hub.mustJSON("POST", "/api/teams", map[string]any{"name": "blue", "description": "the blue team"}, nil)
	hub.mustJSON("POST", "/api/connections", map[string]any{"name": "blues", "kind": "env-var",
		"config": map[string]any{"env": "BLUE_ENV_NAME"}, "secret": "fixture-blues-value-0000"}, nil)
	hub.mustJSON("PUT", "/api/teams/blue/connections/blues", nil, nil)

	configurer, _ := hub.mintManagementToken("", map[string]any{"name": "configurer", "scopes": []string{"configure"}})
	if got := manageTools(t, manageSession(t, hub.baseURL, configurer)); strings.Contains(got, "set_loop_team") {
		t.Fatalf("a configure token is offered %q, with set_loop_team", got)
	}
	token, id := hub.mintManagementToken("", map[string]any{"name": "mover", "scopes": []string{"credentials"}})
	actor := "manage:mover#" + id
	agent := manageSession(t, hub.baseURL, token)
	if got := manageTools(t, agent); got != credentialsTools {
		t.Fatalf("a credentials token is offered %q, want %s", got, credentialsTools)
	}

	type heldConnection struct {
		Name string `json:"name"`
	}
	var moved struct {
		Loop struct {
			Team        string           `json:"team"`
			Connections []heldConnection `json:"connections"`
		} `json:"loop"`
	}
	manageOK(t, agent, "set_loop_team", map[string]any{"loop": "dock", "team": "blue"}, &moved)
	if moved.Loop.Team != "blue" || !slices.Contains(moved.Loop.Connections, heldConnection{Name: "blues"}) {
		t.Fatalf("set_loop_team answered %+v, want dock in blue, holding blues", moved.Loop)
	}
	if got := hub.loop("dock").Team; got != "blue" {
		t.Fatalf("dock's team after set_loop_team = %q, want blue", got)
	}
	if !slices.Contains(channelLoops(hub, "blue"), "dock") {
		t.Fatalf("blue's home channel holds %v, want dock in it", channelLoops(hub, "blue"))
	}
	if got := changeFields(hub, "dock"); len(got) == 0 || got[0] != actor+" edit team" {
		t.Fatalf("dock's change record = %q, want %s's edit of its team first", got, actor)
	}

	if refused := manageCall(t, agent, "set_loop_team", map[string]any{"loop": "dock", "team": "nowhere"}); !refused.IsError ||
		!strings.Contains(resultText(refused), "nowhere") {
		t.Fatalf("a move into no team = %q (error %v), want refused naming the team", resultText(refused), refused.IsError)
	}
	if got := hub.loop("dock").Team; got != "blue" {
		t.Fatalf("dock's team after a refused move = %q, want blue", got)
	}

	for name, why := range map[string]string{"hostside": "bare loop", "cirrus": "cloud loop"} {
		refused := manageCall(t, agent, "set_loop_team", map[string]any{"loop": name, "team": "blue"})
		if text := resultText(refused); !refused.IsError || !strings.Contains(text, why) {
			t.Fatalf("set_loop_team on %s = %q (error %v), want refused as a %s", name, text, refused.IsError, why)
		}
		if got := hub.loop(name).Team; got != "" {
			t.Fatalf("%s's team after a refused move = %q, want none", name, got)
		}
		for _, line := range changeFields(hub, name) {
			if strings.HasPrefix(line, "manage:") {
				t.Fatalf("%s's change record has the token's refused move: %q", name, line)
			}
		}
	}

	manageOK(t, agent, "set_loop_team", map[string]any{"loop": "dock", "team": ""}, &moved)
	if moved.Loop.Team != "" || len(moved.Loop.Connections) != 0 || hub.loop("dock").Team != "" {
		t.Fatalf("set_loop_team out of blue answered %+v, and dock is in %q; want no team and no connection",
			moved.Loop, hub.loop("dock").Team)
	}
	if slices.Contains(channelLoops(hub, "blue"), "dock") {
		t.Fatalf("blue's home channel still holds dock: %v", channelLoops(hub, "blue"))
	}
}

// channelLoops is the loops in the channel named name, none for a channel
// the hub doesn't list.
func channelLoops(srv *server, name string) []string {
	srv.t.Helper()
	var channels []struct {
		Name  string   `json:"name"`
		Loops []string `json:"loops"`
	}
	srv.mustJSON("GET", "/api/channels", nil, &channels)
	for _, channel := range channels {
		if channel.Name == name {
			return channel.Loops
		}
	}
	return nil
}
