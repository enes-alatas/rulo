//go:build integration

package itest

import (
	"os/exec"
	"strings"
	"testing"
	"time"
)

// dockerWorkstationFromBeforeTheRenameIsKept is a hub upgraded from v0.9
// (ADR-0074). The loop's workstation is set back to what a v0.9 hub left:
// container and volume named spool-ws-<loop>, with only the old labels. The
// new hub reports it up, wakes the loop in it without replacing it, and its
// home is the one it had. Made again, the workstation takes the new name
// on the same volume, with both label sets.
func dockerWorkstationFromBeforeTheRenameIsKept(t *testing.T) {
	dataDir := t.TempDir()
	hub := startDockerServer(t, dataDir)
	hub.createLoop("wsold", nil)
	loopID := hub.loop("wsold").ID
	cleanupWorkstation(t, loopID)
	hub.message("wsold", "first")
	hub.waitTurn("wsold", 60*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "first") })
	hub.waitState("wsold", "asleep", 30*time.Second)
	newName, oldName := "rulo-ws-"+loopID, "spool-ws-"+loopID
	docker(t, "exec", newName, "sh", "-c", "echo kept > /home/loop/marker")
	posture, err := dockerInspect(`{{index .Config.Labels "rulo.ws.posture"}}`, newName)
	if err != nil || posture == "" {
		t.Fatalf("the new workstation carries no rulo.ws.posture: %q, %v", posture, err)
	}
	hub.stop()

	// what a v0.9 hub made: the same home and posture under the old names
	docker(t, "volume", "create", "--label", "spool.loop.id="+loopID, "--label", "spool.loop.name=wsold", oldName)
	docker(t, "run", "--rm", "--user", "0", "--volume", newName+":/from", "--volume", oldName+":/to",
		workstationTestImage, "sh", "-c", "cp -a /from/. /to/")
	docker(t, "rm", "--force", newName)
	docker(t, "volume", "rm", newName)
	run := []string{"run", "--detach", "--init", "--name", oldName, "--restart", "unless-stopped",
		"--volume", oldName + ":/home/loop"}
	run = append(run, strings.Fields(posture)...)
	run = append(run, "--label", "spool.loop.id="+loopID, "--label", "spool.loop.name=wsold",
		"--label", "spool.ws.posture="+posture, workstationTestImage, "sleep", "infinity")
	docker(t, run...)
	oldID, _ := dockerInspect("{{.Id}}", oldName)

	hub = startDockerServer(t, dataDir)
	deadline := time.Now().Add(30 * time.Second)
	for !hub.loop("wsold").WorkstationUp {
		if time.Now().After(deadline) {
			t.Fatalf("the workstation from before the rename is not reported up: %+v", hub.loop("wsold"))
		}
		time.Sleep(200 * time.Millisecond)
	}
	hub.message("wsold", "second")
	hub.waitTurn("wsold", 60*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "second") })
	if after, err := dockerInspect("{{.Id}}", oldName); err != nil || after != oldID {
		t.Fatalf("the rename alone replaced the workstation (%q → %q, %v)", oldID, after, err)
	}
	if err := exec.Command("docker", "inspect", "--type", "container", newName).Run(); err == nil {
		t.Fatalf("a %s was made beside the loop's own workstation", newName)
	}
	if got := docker(t, "exec", oldName, "cat", "/home/loop/marker"); got != "kept" {
		t.Fatalf("the loop's home lost its file: %q", got)
	}
	if ids := sessionIDs(hub.turns("wsold")); len(ids) != 1 {
		t.Fatalf("want the session resumed off the old volume, got %d sessions: %v", len(ids), ids)
	}

	// made again: the new name, on the volume the loop has
	hub.waitState("wsold", "asleep", 30*time.Second)
	docker(t, "rm", "--force", oldName)
	hub.waitState("wsold", "workstation_down", 30*time.Second)
	hub.message("wsold", "third")
	hub.waitTurn("wsold", 120*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "third") })
	mounts, err := dockerInspect("{{range .Mounts}}{{.Name}} {{end}}", newName)
	if err != nil || strings.TrimSpace(mounts) != oldName {
		t.Fatalf("the workstation made again mounts %q (%v), want the loop's volume %s", mounts, err, oldName)
	}
	labels, _ := dockerInspect(`{{index .Config.Labels "rulo.loop.id"}} {{index .Config.Labels "spool.loop.id"}}`, newName)
	if labels != loopID+" "+loopID {
		t.Errorf("the workstation made again is labelled %q, want both label sets", labels)
	}
	if got := docker(t, "exec", newName, "cat", "/home/loop/marker"); got != "kept" {
		t.Fatalf("the workstation made again lost the loop's home: %q", got)
	}
	if err := exec.Command("docker", "volume", "inspect", newName).Run(); err == nil {
		t.Fatalf("a volume %s was made beside the loop's own", newName)
	}
}

// docker runs the docker CLI and fails the test when it fails, returning
// its trimmed output.
func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}
