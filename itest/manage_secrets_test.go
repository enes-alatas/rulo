//go:build integration

package itest

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/datadir"
)

// credentialsTools are the tools a credentials token is offered.
const credentialsTools = "attach_connection,create_secret,detach_connection,set_loop_bot,set_loop_team,set_secret"

// connectionActions is a connection's record as its actions, newest first,
// and the record's raw JSON, which must carry no value.
func connectionActions(t *testing.T, hub *server, name string) ([]string, string) {
	t.Helper()
	var events []struct {
		Action string `json:"action"`
		Loop   string `json:"loop"`
		Team   string `json:"team"`
	}
	hub.mustJSON("GET", "/api/connections/"+name+"/events", nil, &events)
	raw, _ := json.Marshal(events)
	actions := make([]string, 0, len(events))
	for _, event := range events {
		actions = append(actions, strings.TrimSpace(event.Action+" "+event.Loop+event.Team))
	}
	return actions, string(raw)
}

// An operator's agent holding a credentials token creates secrets, gives one
// a new value, and attaches and detaches connections on a docker loop and a
// team (ADR-0067, #1915). No answer, refusal, log line, change record or
// connection event carries a value, and the calling turn's stored copy is
// masked once the call lands, a refused value included. A bare loop is
// refused, an existing mcp-server attaches, and a token without credentials
// isn't offered the tools.
func TestAnAgentSetsSecretsAndAttachesConnections(t *testing.T) {
	t.Parallel()
	const (
		sharedValue  = "itest-shared-secret-value-0001"
		privateValue = "itest-private-secret-value-0002"
		newValue     = "itest-rotated-secret-value-0003"
		bareValue    = "itest-never-stored-bare-value-0004"
		hostValue    = "itest-person-set-host-value-0006"
		swapValue    = "itest-refused-swap-value-0007"
	)
	dataDir := t.TempDir()
	hub := startServer(t, dataDir)
	hub.mustJSON("POST", "/api/teams", map[string]any{"name": "hostcrew"}, nil)
	for _, name := range []string{"dock", "caller"} {
		hub.createLoop(name, map[string]any{"fleet": false})
	}
	hub.createLoop("hostside", map[string]any{"fleet": false, "team": "hostcrew"})
	hub.stop()
	raw, err := sql.Open("sqlite", "file:"+datadir.DBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE loops SET runtime = 'docker' WHERE name = 'dock'`); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	hub = startServer(t, dataDir)
	hub.mustJSON("POST", "/api/teams", map[string]any{"name": "crew"}, nil)
	hub.mustJSON("POST", "/api/connections", map[string]any{"name": "notes", "kind": "mcp-server",
		"config": map[string]any{"transport": "stdio", "command": "notes-mcp"}}, nil)

	token, id := hub.mintManagementToken("", map[string]any{"name": "keeper", "scopes": []string{"credentials"}})
	actor := "manage:keeper#" + id
	agent := manageSession(t, hub.baseURL, token)
	if got := manageTools(t, agent); got != credentialsTools {
		t.Fatalf("a credentials token is offered %q, want %s", got, credentialsTools)
	}
	builder, _ := hub.mintManagementToken("", map[string]any{"name": "builder", "scopes": []string{"read", "run", "configure"}})
	if got := manageTools(t, manageSession(t, hub.baseURL, builder)); strings.Contains(got, "_secret") || strings.Contains(got, "attach_") || strings.Contains(got, "detach_") {
		t.Fatalf("a token without credentials is offered %q", got)
	}

	var placed struct {
		Attached bool `json:"attached"`
	}
	// A shared secret, attached to a team: the answer names it, never its value.
	sharedEvents := storeCallerEvent(t, dataDir, "caller", sharedValue)
	var created struct {
		Connection string `json:"connection"`
		Variable   string `json:"variable"`
		PrivateTo  string `json:"private_to"`
	}
	set := manageCall(t, agent, "create_secret", map[string]any{"name": "shared-key", "variable": "SHARED_KEY", "value": sharedValue})
	answer, _ := json.Marshal(set.StructuredContent)
	if set.IsError || strings.Contains(string(answer), sharedValue) || json.Unmarshal(answer, &created) != nil ||
		created.Connection != "shared-key" || created.Variable != "SHARED_KEY" || created.PrivateTo != "" {
		t.Fatalf("create_secret answered %s (error %v), want shared-key on SHARED_KEY, shared, with no value", answer, set.IsError)
	}
	if stored := sharedEvents(); strings.Contains(stored, sharedValue) {
		t.Fatalf("the calling turn still holds the shared value: %.200s", stored)
	}
	manageOK(t, agent, "attach_connection", map[string]any{"connection": "shared-key", "team": "crew"}, &placed)

	// A private secret on the docker loop is attached to it and recorded.
	privateEvents := storeCallerEvent(t, dataDir, "caller", privateValue)
	manageOK(t, agent, "create_secret", map[string]any{"name": "dock-key", "variable": "DOCK_KEY", "value": privateValue,
		"private_to": "dock"}, &created)
	if created.PrivateTo != "dock" {
		t.Fatalf("create_secret made dock-key private to %q, want dock", created.PrivateTo)
	}
	if stored := privateEvents(); strings.Contains(stored, privateValue) {
		t.Fatalf("the calling turn still holds the private value: %.200s", stored)
	}

	// A new value is on the connection's record as a rotation, without it.
	rotatedEvents := storeCallerEvent(t, dataDir, "caller", newValue)
	var rotated struct {
		Changed bool `json:"changed"`
	}
	manageOK(t, agent, "set_secret", map[string]any{"name": "dock-key", "value": newValue}, &rotated)
	if !rotated.Changed {
		t.Fatal("set_secret answered unchanged for a new value")
	}
	if stored := rotatedEvents(); strings.Contains(stored, newValue) {
		t.Fatalf("the calling turn still holds the new value: %.200s", stored)
	}
	actions, record := connectionActions(t, hub, "dock-key")
	if len(actions) == 0 || actions[0] != "rotate" || !strings.Contains(strings.Join(actions, ","), "create") {
		t.Fatalf("dock-key's record = %q, want its creation and then a rotation", actions)
	}
	if strings.Contains(record, privateValue) || strings.Contains(record, newValue) {
		t.Fatalf("dock-key's record carries a value: %s", record)
	}
	refused := manageCall(t, agent, "set_secret", map[string]any{"name": "notes", "value": newValue})
	if !refused.IsError || !strings.Contains(resultText(refused), "mcp-server") || strings.Contains(resultText(refused), newValue) {
		t.Fatalf("set_secret on an mcp-server answered %q (error %v), want a refusal naming its kind, without the value",
			resultText(refused), refused.IsError)
	}

	// An existing mcp-server attaches to the docker loop, and detaches.
	manageOK(t, agent, "attach_connection", map[string]any{"connection": "notes", "loop": "dock"}, &placed)
	var dock struct {
		Loop struct {
			Connections []struct {
				Name string `json:"name"`
			} `json:"connections"`
		} `json:"loop"`
	}
	reader, _ := hub.mintManagementToken("", map[string]any{"name": "reader", "scopes": []string{"read"}})
	readAgent := manageSession(t, hub.baseURL, reader)
	manageOK(t, readAgent, "get_loop", map[string]any{"name": "dock"}, &dock)
	if held, _ := json.Marshal(dock.Loop.Connections); !strings.Contains(string(held), `"notes"`) || !strings.Contains(string(held), `"dock-key"`) {
		t.Fatalf("dock holds %s, want notes and dock-key", held)
	}
	manageOK(t, agent, "detach_connection", map[string]any{"connection": "notes", "loop": "dock"}, &placed)
	if got := changeFields(hub, "dock"); len(got) < 3 || got[0] != actor+" detach" || got[1] != actor+" attach" || got[2] != actor+" attach" {
		t.Fatalf("dock's change record = %q, want the private secret's attach, notes' attach and its detach by %s", got, actor)
	}

	// A bare loop is refused, with the value masked though never stored.
	bareEvents := storeCallerEvent(t, dataDir, "caller", bareValue)
	bare := manageCall(t, agent, "create_secret", map[string]any{"name": "host-key", "variable": "HOST_KEY", "value": bareValue,
		"private_to": "hostside"})
	if !bare.IsError || !strings.Contains(resultText(bare), "bare loop") || strings.Contains(resultText(bare), bareValue) {
		t.Fatalf("a secret private to a bare loop answered %q (error %v), want a refusal naming it bare, without the value",
			resultText(bare), bare.IsError)
	}
	if stored := bareEvents(); strings.Contains(stored, bareValue) {
		t.Fatalf("the calling turn still holds the refused value: %.200s", stored)
	}
	attachBare := manageCall(t, agent, "attach_connection", map[string]any{"connection": "shared-key", "loop": "hostside"})
	if !attachBare.IsError || !strings.Contains(resultText(attachBare), "bare loop") {
		t.Fatalf("attaching to a bare loop answered %q (error %v), want a refusal naming it bare", resultText(attachBare), attachBare.IsError)
	}
	var conns []struct {
		Name string `json:"name"`
	}
	hub.mustJSON("GET", "/api/connections", nil, &conns)
	for _, connection := range conns {
		if connection.Name == "host-key" {
			t.Fatal("the refused secret was made")
		}
	}

	// A team holding a bare loop refuses the attach: a team's env-var would
	// be configuration of a process that runs as the operator. The bare
	// loop's next session has no such variable.
	attachTeam := manageCall(t, agent, "attach_connection", map[string]any{"connection": "shared-key", "team": "hostcrew"})
	if !attachTeam.IsError || !strings.Contains(resultText(attachTeam), "hostside, a bare loop") {
		t.Fatalf("attaching to a team holding a bare loop answered %q (error %v), want a refusal naming the bare loop",
			resultText(attachTeam), attachTeam.IsError)
	}
	if actions, _ := connectionActions(t, hub, "shared-key"); strings.Contains(strings.Join(actions, ","), "hostcrew") {
		t.Fatalf("shared-key's record = %q, want no attach to hostcrew", actions)
	}
	hub.scriptLoop("hostside", "!env SHARED_KEY")
	hub.message("hostside", "what is in your env")
	if tn := hub.waitTurn("hostside", 30*time.Second, func(tn turn) bool { return strings.Contains(tn.ResultText, "SHARED_KEY=") }); tn.ResultText != "SHARED_KEY=" {
		t.Fatalf("the bare loop's env holds %q, want SHARED_KEY= and nothing after it", tn.ResultText)
	}

	// A secret a bare loop holds refuses a new value, with the refused one
	// masked; its record keeps the person's value, unrotated.
	hub.mustJSON("POST", "/api/connections", map[string]any{"name": "host-own", "kind": "env-var", "secret": hostValue,
		"config": map[string]any{"env": "HOST_OWN"}, "owner_loop": "hostside"}, nil)
	swapEvents := storeCallerEvent(t, dataDir, "caller", swapValue)
	swap := manageCall(t, agent, "set_secret", map[string]any{"name": "host-own", "value": swapValue})
	if !swap.IsError || !strings.Contains(resultText(swap), "hostside, a bare loop") || strings.Contains(resultText(swap), swapValue) {
		t.Fatalf("set_secret on a bare loop's secret answered %q (error %v), want a refusal naming the bare loop, without the value",
			resultText(swap), swap.IsError)
	}
	if stored := swapEvents(); strings.Contains(stored, swapValue) {
		t.Fatalf("the calling turn still holds the refused new value: %.200s", stored)
	}
	if actions, _ := connectionActions(t, hub, "host-own"); strings.Contains(strings.Join(actions, ","), "rotate") {
		t.Fatalf("host-own's record = %q, want no rotation", actions)
	}

	var changes json.RawMessage
	hub.mustJSON("GET", "/api/changes", nil, &changes)
	for _, value := range []string{sharedValue, privateValue, newValue, bareValue, swapValue} {
		if strings.Contains(string(changes), value) {
			t.Fatalf("the change record holds %.14s…", value)
		}
		if strings.Contains(hub.log(), value) {
			t.Fatalf("the hub's log holds %.14s…", value)
		}
	}
}

// A secret an agent creates private to a docker loop reaches the loop's
// next session as its variable, and comes back from it redacted
// (ADR-0067, #1915). A row of TestDockerRows: it needs a daemon.
func anAgentGivesADockerLoopASecret(t *testing.T) {
	const value = "itest-docker-secret-value-0005"
	hub := startDockerServer(t, t.TempDir())
	hub.createLoop("wssecret", map[string]any{"idle_timeout_sec": 2})
	view := hub.loop("wssecret")
	cleanupWorkstation(t, view.ID)
	// every turn answers with what the loop's WS_KEY holds
	hub.scriptLoop("wssecret", "!env WS_KEY\n")

	token, _ := hub.mintManagementToken("", map[string]any{"name": "keeper", "scopes": []string{"credentials"}})
	agent := manageSession(t, hub.baseURL, token)
	var created struct {
		PrivateTo string `json:"private_to"`
	}
	manageOK(t, agent, "create_secret", map[string]any{"name": "ws-key", "variable": "WS_KEY", "value": value,
		"private_to": "wssecret"}, &created)
	if created.PrivateTo != "wssecret" {
		t.Fatalf("create_secret made ws-key private to %q, want wssecret", created.PrivateTo)
	}
	// the attach closes the live process at its quiet boundary, so the next
	// turn spawns with the variable
	time.Sleep(3 * time.Second)
	hub.message("wssecret", "what is WS_KEY now?")
	shown := hub.waitTurn("wssecret", 90*time.Second, func(tr turn) bool { return strings.HasPrefix(tr.ResultText, "WS_KEY=<") })
	if strings.Contains(shown.ResultText, value) || !strings.HasPrefix(shown.ResultText, "WS_KEY=<redacted") {
		t.Fatalf("the next turn saw %q, want WS_KEY set and its value redacted", shown.ResultText)
	}
	if strings.Contains(hub.log(), value) {
		t.Fatal("the secret's value is in the hub log")
	}
}
