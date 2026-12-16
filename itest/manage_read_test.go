//go:build integration

package itest

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// readTools is the tools the read scope opens, as manageTools joins them.
const readTools = "get_loop,list_connections,list_loops,list_teams"

// manageRead calls a read tool that must succeed, decodes its answer into
// out, and returns the answer as raw text, structured and plain, for a
// test to look for what it must not carry.
func manageRead(t *testing.T, agent *mcp.ClientSession, tool string, args map[string]any, out any) string {
	t.Helper()
	result := manageCall(t, agent, tool, args)
	if result.IsError {
		t.Fatalf("%s %v refused: %s", tool, args, resultText(result))
	}
	raw, _ := json.Marshal(result.StructuredContent)
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("%s %v answered %s: %v", tool, args, raw, err)
	}
	return string(raw) + "\n" + resultText(result)
}

// A token with read sees a loop's settings, the teams and the connections,
// and none of a mission, a connection's config or any credential: a
// connection is named, by name and kind, and a bot by whether it is
// attached and its public name. A revoked connection isn't listed, and a
// token without read is offered none of these tools (ADR-0067, #1911).
func TestAReadTokenSeesSettingsTeamsAndConnections(t *testing.T) {
	t.Parallel()
	hub := startTelegramServer(t, t.TempDir(), startFakeTelegram(t, "aster"))
	hub.mustJSON("POST", "/api/teams", map[string]any{"name": "red", "description": "the red team"}, nil)
	hub.createLoop("aster", map[string]any{"team": "red", "mission": "the aster mission, never read",
		"tg_bot_token": "aster", "daily_cap_usd": 2.5, "fleet": false})
	hub.createLoop("briar", map[string]any{"mission": "the briar mission, never read", "fleet": false})
	secrets := map[string]string{}
	envVar := func(name, env, owner string) {
		secrets[name] = "fixture-" + name + "-value-0000"
		body := map[string]any{"name": name, "kind": "env-var", "config": map[string]any{"env": env}, "secret": secrets[name]}
		if owner != "" {
			body["owner_loop"] = owner
		}
		hub.mustJSON("POST", "/api/connections", body, nil)
	}
	envVar("reds", "RED_ENV_NAME", "")
	envVar("briars", "BRIAR_ENV_NAME", "briar")
	envVar("gone", "GONE_ENV_NAME", "")
	hub.mustJSON("PUT", "/api/teams/red/connections/reds", nil, nil)
	hub.mustJSON("POST", "/api/connections/gone/revoke", nil, nil)

	reader, _ := hub.mintManagementToken("", map[string]any{"name": "reader", "scopes": []string{"read"}})
	runner, _ := hub.mintManagementToken("", map[string]any{"name": "runner", "scopes": []string{"run"}})
	if got := manageTools(t, manageSession(t, hub.baseURL, runner)); got != "pause_loop,resume_loop" {
		t.Fatalf("a token without read is offered %q, want no read tool", got)
	}
	agent := manageSession(t, hub.baseURL, reader)
	if got := manageTools(t, agent); got != readTools {
		t.Fatalf("a read token is offered %q, want %s", got, readTools)
	}

	var answered []string
	var aster struct {
		Loop struct {
			Name        string  `json:"name"`
			Runtime     string  `json:"runtime"`
			Model       string  `json:"model"`
			Pacing      string  `json:"pacing"`
			MaxWakeSec  int     `json:"max_wake_sec"`
			DailyCapUSD float64 `json:"daily_cap_usd"`
			Team        string  `json:"team"`
			Connections []struct {
				Name string `json:"name"`
				Kind string `json:"kind"`
			} `json:"connections"`
			Chat struct {
				Telegram struct {
					Attached bool   `json:"attached"`
					Username string `json:"username"`
				} `json:"telegram"`
				Slack struct {
					Attached bool `json:"attached"`
				} `json:"slack"`
			} `json:"chat"`
		} `json:"loop"`
	}
	answered = append(answered, manageRead(t, agent, "get_loop", map[string]any{"name": "aster"}, &aster))
	view := hub.loop("aster")
	got := aster.Loop
	if got.Name != "aster" || got.Runtime != view.Runtime || got.Model != view.Model || got.Pacing == "" || got.MaxWakeSec == 0 ||
		got.DailyCapUSD != 2.5 || got.Team != "red" {
		t.Fatalf("get_loop aster = %+v, want its settings, in team red with a 2.5 cap", got)
	}
	if len(got.Connections) != 1 || got.Connections[0].Name != "reds" || got.Connections[0].Kind != "env-var" {
		t.Fatalf("get_loop aster holds %+v, want reds, an env-var, through its team", got.Connections)
	}
	if !got.Chat.Telegram.Attached || got.Chat.Telegram.Username != view.TGBotUsername || got.Chat.Slack.Attached {
		t.Fatalf("get_loop aster's chat = %+v, want its Telegram bot @%s and no Slack bot", got.Chat, view.TGBotUsername)
	}
	var briar struct {
		Loop struct {
			Connections []struct {
				Name string `json:"name"`
			} `json:"connections"`
			Chat struct {
				Telegram struct {
					Attached bool `json:"attached"`
				} `json:"telegram"`
			} `json:"chat"`
		} `json:"loop"`
	}
	answered = append(answered, manageRead(t, agent, "get_loop", map[string]any{"name": "briar"}, &briar))
	if len(briar.Loop.Connections) != 1 || briar.Loop.Connections[0].Name != "briars" || briar.Loop.Chat.Telegram.Attached {
		t.Fatalf("get_loop briar = %+v, want its private briars and no bot", briar.Loop)
	}
	if refused := manageCall(t, agent, "get_loop", map[string]any{"name": "nope"}); !refused.IsError {
		t.Fatal("get_loop of a loop there isn't answered")
	}

	type team struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Loops       []string `json:"loops"`
	}
	var teams struct {
		Teams []team `json:"teams"`
	}
	answered = append(answered, manageRead(t, agent, "list_teams", map[string]any{}, &teams))
	red := slices.IndexFunc(teams.Teams, func(each team) bool { return each.Name == "red" })
	if red < 0 || teams.Teams[red].Description != "the red team" || strings.Join(teams.Teams[red].Loops, ",") != "aster" {
		t.Fatalf("list_teams = %+v, want red, the red team, with aster", teams.Teams)
	}

	type connection struct {
		Name      string   `json:"name"`
		Kind      string   `json:"kind"`
		PrivateTo string   `json:"private_to"`
		Loops     []string `json:"loops"`
		Teams     []string `json:"teams"`
	}
	var connections struct {
		Connections []connection `json:"connections"`
	}
	answered = append(answered, manageRead(t, agent, "list_connections", map[string]any{}, &connections))
	listed := map[string]connection{}
	for _, each := range connections.Connections {
		listed[each.Name] = each
	}
	if len(listed) != 2 {
		t.Fatalf("list_connections = %+v, want reds and briars, and not the revoked gone", connections.Connections)
	}
	if reds := listed["reds"]; reds.Kind != "env-var" || reds.PrivateTo != "" ||
		strings.Join(reds.Loops, ",") != "aster" || strings.Join(reds.Teams, ",") != "red" {
		t.Fatalf("reds listed as %+v, want shared, held by aster through red", reds)
	}
	if briars := listed["briars"]; briars.PrivateTo != "briar" || strings.Join(briars.Loops, ",") != "briar" || len(briars.Teams) != 0 {
		t.Fatalf("briars listed as %+v, want private to briar and held by it alone", briars)
	}

	all := strings.Join(answered, "\n")
	for what, text := range map[string]string{
		"a mission": "mission, never read", "a connection's config": "_ENV_NAME",
		"the bot token's field": "bot_token",
	} {
		if strings.Contains(all, text) {
			t.Fatalf("a read answered %s (%q):\n%s", what, text, all)
		}
	}
	for name, secret := range secrets {
		if strings.Contains(all, secret) || strings.Contains(hub.log(), secret) {
			t.Fatalf("%s's value is in a read's answer or the log", name)
		}
	}
}
