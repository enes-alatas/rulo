package cloud

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// legacySetupScript is the setup script a v0.9 hub served for
// https://hub.example.test/mcp, as an environment set up then still has
// it (ADR-0074).
func legacySetupScript(t *testing.T) string {
	t.Helper()
	script, err := os.ReadFile(filepath.Join("testdata", "setup-v0.9.sh"))
	if err != nil {
		t.Fatal(err)
	}
	return string(script)
}

// runSetup runs script in home as a VM's setup would.
func runSetup(t *testing.T, home, script string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "HOME="+home)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the setup script: %v: %s", err, out)
	}
}

// The setup pasted into an environment that ran the script from before the
// rename takes the old setup away: its hook script, every hook that ran
// it and the hub's server under the old name go, so exactly one hook runs
// per event and the session has the hub's tools under one name. What the
// machine had of its own stays. A second run changes nothing more.
func TestSetupScriptTakesAwayTheSetupFromBeforeTheRename(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 here to merge with")
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"),
		[]byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"notify-me"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	runSetup(t, home, legacySetupScript(t))
	if _, err := os.Stat(filepath.Join(home, legacyHookFile)); err != nil {
		t.Fatalf("the script from before the rename wrote no %s: %v", legacyHookFile, err)
	}
	script, err := SetupScript("https://hub.example.test/mcp")
	if err != nil {
		t.Fatal(err)
	}
	for run := 1; run <= 2; run++ {
		runSetup(t, home, script)

		if _, err := os.Stat(filepath.Join(home, legacyHookFile)); !os.IsNotExist(err) {
			t.Errorf("run %d: %s is still there (%v)", run, legacyHookFile, err)
		}
		var user struct {
			MCPServers map[string]json.RawMessage `json:"mcpServers"`
		}
		raw, _ := os.ReadFile(filepath.Join(home, ".claude.json"))
		if err := json.Unmarshal(raw, &user); err != nil {
			t.Fatalf("~/.claude.json: %v: %s", err, raw)
		}
		if _, ok := user.MCPServers["rulo"]; !ok || len(user.MCPServers) != 1 {
			t.Errorf("run %d: ~/.claude.json's servers are %s, want the hub's under rulo alone", run, raw)
		}

		var settings struct {
			Hooks map[string][]struct {
				Matcher string `json:"matcher"`
				Hooks   []struct {
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"hooks"`
		}
		raw, _ = os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
		if err := json.Unmarshal(raw, &settings); err != nil {
			t.Fatalf("~/.claude/settings.json: %v: %s", err, raw)
		}
		ours := map[string]int{}
		var commands []string
		for event, groups := range settings.Hooks {
			for _, group := range groups {
				for _, hook := range group.Hooks {
					commands = append(commands, hook.Command)
					if strings.Contains(hook.Command, "spool") {
						t.Errorf("run %d: a %s hook still names the old setup: %s", run, event, hook.Command)
					}
					if strings.Contains(hook.Command, hookFile) {
						ours[event+" "+group.Matcher]++
					}
				}
			}
		}
		want := map[string]int{
			HookSessionStart + " " + hookMatcher: 1, HookStop + " ": 1, HookStopFailure + " ": 1,
			HookPreToolUse + " " + AddRepoTool: 1, HookPreToolUse + " " + SendMessageTool: 1,
		}
		if len(ours) != len(want) {
			t.Errorf("run %d: the hook script runs for %v, want once each for %v", run, ours, want)
		}
		for key, count := range want {
			if ours[key] != count {
				t.Errorf("run %d: the hook script runs %d times for %q, want %d", run, ours[key], key, count)
			}
		}
		if !strings.Contains(strings.Join(commands, "\n"), "notify-me") {
			t.Errorf("run %d: the machine's own Stop hook is gone: %v", run, commands)
		}
	}
}

// A transcript a Stop from before the rename counted carries its count
// over: the first Stop after the setup is pasted again posts only the
// lines after it, and the count goes on under the new name.
func TestStopCarriesOverTheCountFromBeforeTheRename(t *testing.T) {
	inbox := &hookInbox{}
	hub := httptest.NewServer(inbox)
	defer hub.Close()
	home := setUpTestVM(t, hub.URL+"/mcp")
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(transcript, []byte("{\"n\":1}\n{\"n\":2}\n{\"n\":3}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript+legacySentSuffix, []byte("2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runHook(t, home, HookStop, `{"hook_event_name":"Stop","transcript_path":"`+transcript+`"}`, "session_01synthetic")
	if posts := inbox.taken(); len(posts) != 1 || posts[0].lines != "{\"n\":3}\n" {
		t.Errorf("the Stop posted %+v, want only the line after the old count", posts)
	}
	if sent, err := os.ReadFile(transcript + sentSuffix); err != nil || string(sent) != "3\n" {
		t.Errorf("the count is %q (%v), want 3 under %s", sent, err, sentSuffix)
	}
}
