//go:build integration

package itest

import (
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A bare or cloud loop has no containment and can't be given one, at its
// creation or later. Setting one is an admin's: a member is refused, and so
// is an agent, whose tools take no containment, though get_loop shows it
// (ADR-0077).
func TestOnlyAnAdminSetsAContainmentAndOnlyOnADockerLoop(t *testing.T) {
	t.Parallel()
	hub := startCloudHub(t, "cirrus")
	hub.createLoop("plain", nil)
	for _, name := range []string{"plain", "cirrus"} {
		for _, containment := range []string{"gvisor", "standard"} {
			refusedSaying(t, hub, "PATCH", "/api/loops/"+name, map[string]string{"containment": containment}, "docker loops only")
		}
		if got := hub.loop(name); got.Containment != "" || got.WorkstationContainment != "" {
			t.Errorf("%s has the containment %q and runs under %q, want none", name, got.Containment, got.WorkstationContainment)
		}
	}
	for _, loopRuntime := range []string{"bare", "cloud"} {
		refusedSaying(t, hub, "POST", "/api/loops", map[string]any{"name": "fresh", "mission": "m", "runtime": loopRuntime,
			"containment": "gvisor"}, "docker loops only")
	}
	refusedSaying(t, hub, "PATCH", "/api/loops/plain", map[string]string{"containment": "microvm"}, "containment must be")

	member := hub.signedInAs("mia", "member")
	if resp, out := hub.asCookie("PATCH", "/api/loops/plain", member, map[string]string{"containment": "gvisor"}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a member's PATCH = %d %s, want 403", resp.StatusCode, out)
	}

	token, _ := hub.mintManagementToken("", map[string]any{"name": "agent", "scopes": []string{"read", "configure"}})
	agent := manageSession(t, hub.baseURL, token)
	for tool, args := range map[string]map[string]any{
		"create_loop": {"name": "fresh", "mission": "m", "containment": "gvisor"},
		"update_loop": {"name": "plain", "containment": "gvisor"},
	} {
		if refused := manageCall(t, agent, tool, args); !refused.IsError || !strings.Contains(resultText(refused), "containment") {
			t.Errorf("%s with a containment = %q (error %v), want it refused by name", tool, resultText(refused), refused.IsError)
		}
	}
}

// gvisorRegistered reports whether docker has gVisor registered for Rulo.
func gvisorRegistered(t *testing.T) bool {
	t.Helper()
	out, err := exec.Command("docker", "info", "--format", "{{json .Runtimes}}").Output()
	return err == nil && strings.Contains(string(out), `"runsc-rulo"`)
}

// On a machine without gVisor the hub refuses it with what to run, at a
// loop's creation and later, and the loop stays as it was. An agent is
// shown the containment it can't change.
func dockerRefusesGVisorWhereItIsMissing(t *testing.T) {
	hub := startDockerServer(t, t.TempDir())
	if gvisorRegistered(t) {
		t.Skip("gVisor is registered here")
	}
	hub.createLoop("wsplain", nil)
	cleanupWorkstation(t, hub.loop("wsplain").ID)
	for _, call := range []struct {
		method, path string
		body         map[string]any
	}{
		{"POST", "/api/loops", map[string]any{"name": "wsnever", "mission": "m", "containment": "gvisor"}},
		{"PATCH", "/api/loops/wsplain", map[string]any{"containment": "gvisor", "mission": "never saved"}},
	} {
		resp, out := hub.do(call.method, call.path, call.body)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(out), `"gvisor_not_ready"`) ||
			!strings.Contains(string(out), "runsc install --runtime runsc-rulo") {
			t.Errorf("%s %s = %d %s, want 409 gvisor_not_ready with what to run", call.method, call.path, resp.StatusCode, out)
		}
	}
	if resp, _ := hub.do("GET", "/api/loops/wsnever", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("the refused create left a loop: %d", resp.StatusCode)
	}
	if got := hub.loop("wsplain"); got.Containment != "standard" || got.Mission == "never saved" {
		t.Errorf("the refused edit left containment %q and mission %q, want the loop as it was", got.Containment, got.Mission)
	}
	token, _ := hub.mintManagementToken("", map[string]any{"name": "reader", "scopes": []string{"read"}})
	var shown struct {
		Loop struct {
			Containment string `json:"containment"`
		} `json:"loop"`
	}
	manageOK(t, manageSession(t, hub.baseURL, token), "get_loop", map[string]any{"name": "wsplain"}, &shown)
	if shown.Loop.Containment != "standard" {
		t.Errorf("get_loop shows the containment %q, want standard", shown.Loop.Containment)
	}
}

// Under gVisor: a loop created on it runs there from its first turn. One
// moved to it asleep has its old workstation stopped at once, and one moved
// during a turn after the turn has ended, and until the next wake the API
// says what each runs under. The wake after is under gVisor, on the home it
// had, and a move back waits for a wake.
func dockerLoopsMoveToGVisorAndBack(t *testing.T) {
	hub := startDockerServer(t, t.TempDir())
	if !gvisorRegistered(t) {
		t.Skip("gVisor is not registered with this docker")
	}
	runsUnder := func(name string) string {
		t.Helper()
		out, err := dockerInspect("{{.HostConfig.Runtime}} {{.State.Running}}", "rulo-ws-"+hub.loop(name).ID)
		if err != nil {
			t.Fatalf("inspect %s's workstation: %v (%s)", name, err, out)
		}
		return out
	}
	says := func(name, text string) {
		t.Helper()
		hub.message(name, text)
		hub.waitTurn(name, 90*time.Second, func(done turn) bool { return !done.IsError && strings.Contains(done.ResultText, text) })
	}
	move := func(name, containment string) {
		t.Helper()
		hub.mustJSON("PATCH", "/api/loops/"+name, map[string]string{"containment": containment}, nil)
	}
	// the hub says so a moment after docker does, so both are waited for
	waitStopped := func(name string) {
		t.Helper()
		const want = `docker "runc false"; the API asleep, down for "containment_pending", on "gvisor", running under "standard"`
		for deadline := time.Now().Add(40 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			got := hub.loop(name)
			saw := fmt.Sprintf("docker %q; the API %s, down for %q, on %q, running under %q",
				runsUnder(name), got.State, got.DownReason, got.Containment, got.WorkstationContainment)
			if saw == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("before its next wake %s reads %s\nwant %s", name, saw, want)
			}
		}
	}
	wantUnder := func(name, containment, docker string) {
		t.Helper()
		if got := hub.loop(name); got.WorkstationContainment != containment || !got.WorkstationUp || runsUnder(name) != docker+" true" {
			t.Errorf("%s reads %q (up %v) and docker says %q, want it up on %s", name, got.WorkstationContainment, got.WorkstationUp, runsUnder(name), containment)
		}
	}

	hub.createLoop("wsborn", map[string]any{"containment": "gvisor"})
	cleanupWorkstation(t, hub.loop("wsborn").ID)
	says("wsborn", "first words")
	wantUnder("wsborn", "gvisor", "runsc-rulo")

	hub.createLoop("wsmoved", nil)
	cleanupWorkstation(t, hub.loop("wsmoved").ID)
	says("wsmoved", "in a plain container")
	hub.waitState("wsmoved", "asleep", 30*time.Second)
	if out, err := exec.Command("docker", "exec", "rulo-ws-"+hub.loop("wsmoved").ID, "sh", "-c", "echo kept >/home/loop/kept").CombinedOutput(); err != nil {
		t.Fatalf("write to the home: %v (%s)", err, out)
	}
	move("wsmoved", "gvisor")
	waitStopped("wsmoved")
	says("wsmoved", "behind gVisor")
	wantUnder("wsmoved", "gvisor", "runsc-rulo")
	if out, err := exec.Command("docker", "exec", "rulo-ws-"+hub.loop("wsmoved").ID, "cat", "/home/loop/kept").CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "kept" {
		t.Errorf("the home's file reads %q (%v) after the move", out, err)
	}

	hub.waitState("wsmoved", "asleep", 30*time.Second)
	move("wsmoved", "standard")
	time.Sleep(3 * time.Second) // a health check
	wantUnder("wsmoved", "gvisor", "runsc-rulo")
	says("wsmoved", "back in a plain container")
	wantUnder("wsmoved", "standard", "runc")

	hub.waitState("wsmoved", "asleep", 30*time.Second)
	hub.scriptLoop("wsmoved", "!hang 8\n")
	hub.message("wsmoved", "a slow turn")
	hub.waitState("wsmoved", "busy", 30*time.Second)
	move("wsmoved", "gvisor")
	time.Sleep(3 * time.Second) // a health check
	wantUnder("wsmoved", "standard", "runc")
	hub.waitTurn("wsmoved", 60*time.Second, func(done turn) bool { return !done.IsError && strings.Contains(done.ResultText, "hung 8s") })
	waitStopped("wsmoved")
}
