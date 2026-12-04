//go:build integration

package itest

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/spool/internal/runtime/cloud"
)

// A cloud environment set up before the rename keeps working until the
// operator pastes its setup script again (ADR-0074): its session reaches
// the hub under the old header and server name, a file it sends arrives
// under the old tool name, and the room says its script is old. Pasted
// again and checked, the loop's next session has the hub's server as
// rulo alone, and a file it sends arrives too.
func TestACloudEnvironmentFromBeforeTheRenameKeepsWorking(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 here, which the cloud image has")
	}
	hub := startCloudHub(t, "cirrus")
	legacy, err := os.ReadFile(filepath.Join(repoRoot(t), "internal", "runtime", "cloud", "testdata", "setup-v0.9.sh"))
	if err != nil {
		t.Fatal(err)
	}
	current, err := cloud.SetupScript(hub.cloudURL + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	setupFile := filepath.Join(hub.fkState, "environments", cloudEnvironmentOf("cirrus"), "setup.sh")
	writeSetup := func(script string) {
		t.Helper()
		if err := os.WriteFile(setupFile, []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sendFile := func(text string) {
		t.Helper()
		hub.waitState("cirrus", "asleep", 20*time.Second)
		since := time.Now().UnixMilli()
		hub.message("cirrus", "!mkfile report.txt 64\n"+
			`!send {"destination":"control_room","text":"`+text+`","attach":"report.txt"}`)
		sent := hub.waitTurn("cirrus", 60*time.Second, func(turn turn) bool {
			return turn.EndedAt >= since && (strings.HasPrefix(turn.ResultText, "sent ") || strings.Contains(turn.ResultText, "send"))
		})
		if sent.IsError || !strings.HasPrefix(sent.ResultText, "sent ") {
			t.Fatalf("the send of %q: %+v, want it sent", text, sent)
		}
		var activity []struct {
			Text        string           `json:"text"`
			Attachments []attachmentView `json:"attachments"`
		}
		hub.mustJSON("GET", "/api/activity", nil, &activity)
		for _, message := range activity {
			if message.Text == text && len(message.Attachments) == 1 && message.Attachments[0].Name == "report.txt" {
				return
			}
		}
		t.Fatalf("no message %q carries the file: %s", text, dump(activity))
	}
	// newestServers are the MCP servers the loop's newest session's VM has
	newestServers := func() []string {
		t.Helper()
		vms := cloudVMs(t, hub)
		if len(vms) == 0 {
			t.Fatal("the loop has no session")
		}
		newest, newestAt := "", time.Time{}
		for _, id := range vms {
			info, err := os.Stat(filepath.Join(hub.fkState, "cloud", id))
			if err != nil {
				t.Fatal(err)
			}
			if info.ModTime().After(newestAt) {
				newest, newestAt = id, info.ModTime()
			}
		}
		raw, err := os.ReadFile(filepath.Join(hub.fkState, "cloud", newest, "home", ".claude.json"))
		if err != nil {
			t.Fatal(err)
		}
		var user struct {
			MCPServers map[string]json.RawMessage `json:"mcpServers"`
		}
		if err := json.Unmarshal(raw, &user); err != nil {
			t.Fatalf("the VM's ~/.claude.json: %v: %s", err, raw)
		}
		var names []string
		for name := range user.MCPServers {
			names = append(names, name)
		}
		slices.Sort(names)
		return names
	}

	// the environment still runs the script a v0.9 hub served it
	writeSetup(strings.ReplaceAll(string(legacy), "https://hub.example.test", hub.cloudURL))
	sendFile("from before the rename")
	if got := newestServers(); !slices.Equal(got, []string{"spool"}) {
		t.Errorf("the session under the old script has servers %v, want spool", got)
	}
	var view cloudLoopSetup
	hub.mustJSON("GET", "/api/loops/cirrus/cloud/setup", nil, &view)
	if view.ScriptState != "outdated" || view.Script != current {
		t.Errorf("under the old script: script_state %q, want outdated with the current script", view.ScriptState)
	}

	// the operator pastes the current script and checks it
	writeSetup(current)
	if view := checkCloudLoop(t, hub, "cirrus"); view.Check == nil || view.Check.State != "ok" {
		t.Fatalf("the check under the pasted script = %+v, want a pass", view.Check)
	}
	sendFile("after the paste")
	if got := newestServers(); !slices.Equal(got, []string{"rulo"}) {
		t.Errorf("the session under the pasted script has servers %v, want rulo alone", got)
	}
	hub.mustJSON("GET", "/api/loops/cirrus/cloud/setup", nil, &view)
	if view.ScriptState != "current" {
		t.Errorf("after the paste: script_state %q, want current", view.ScriptState)
	}
}
