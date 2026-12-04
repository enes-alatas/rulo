//go:build integration

package itest

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	dockerrt "github.com/enes-alatas/spool/internal/runtime/docker"
)

// dockerWorkstationFromBeforeTheRenameMoves is a hub upgraded from v0.9
// (ADR-0074). The loop's workstation is set back to what a v0.9 hub left:
// container and volume named spool-ws-<loop>, with only the old labels,
// behind the wall the old hub named for its egress image. The new hub
// comes up without touching it, but removes the old proxy, so it fails
// closed until it moves. At the loop's next wake its home is copied
// to rulo-ws-<loop> and its workstation made again there, behind the new
// wall: every file is there, a path under .spool/files still opens, the
// stale MCP config is gone, and the session resumes. The old volume is
// kept, and the old wall, whose last loop this was, is taken down.
func dockerWorkstationFromBeforeTheRenameMoves(t *testing.T) {
	dataDir := t.TempDir()
	hub := startDockerServer(t, dataDir)
	hub.createLoop("wsold", nil)
	loopID := hub.loop("wsold").ID
	cleanupWorkstation(t, loopID)
	oldWall := egressTestImage // a v0.9 hub named the wall for its image
	oldLoopNetwork, oldProxy := oldWall+"-loop-"+loopID, oldWall+"-proxy"
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "--force", oldProxy).Run()
		_ = exec.Command("docker", "network", "rm", oldLoopNetwork).Run()
		_ = exec.Command("docker", "network", "rm", oldWall).Run()
	})
	hub.message("wsold", "first")
	hub.waitTurn("wsold", 60*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "first") })
	hub.waitState("wsold", "asleep", 30*time.Second)
	newName, oldName := "rulo-ws-"+loopID, "spool-ws-"+loopID
	docker(t, "exec", newName, "sh", "-c", "echo kept > /home/loop/marker && mkdir -p /home/loop/.spool/files && "+
		"echo given > /home/loop/.spool/files/ab12-old.txt && echo synthetic-stale-config > /home/loop/.spool-mcp.json")
	hub.stop()

	// what a v0.9 hub made: the same home under the old names, behind the
	// old wall
	docker(t, "volume", "create", "--label", "spool.loop.id="+loopID, "--label", "spool.loop.name=wsold", oldName)
	docker(t, "run", "--rm", "--user", "0", "--volume", newName+":/from", "--volume", oldName+":/to",
		workstationTestImage, "sh", "-c", "cp -a /from/. /to/")
	docker(t, "rm", "--force", newName)
	docker(t, "volume", "rm", newName)
	docker(t, "network", "create", "--internal", "--label", "spool.egress=network", oldWall)
	docker(t, "network", "create", "--internal", "--label", "spool.egress=loop-network",
		"--label", "spool.egress.wall="+oldWall, "--label", "spool.loop.id="+loopID, oldLoopNetwork)
	docker(t, "run", "--detach", "--name", oldProxy, "--network", oldWall, "--label", "spool.egress=proxy",
		egressTestImage, "--listen", ":3128")
	docker(t, "network", "connect", oldLoopNetwork, oldProxy)
	posture := "--cap-drop NET_RAW --network " + oldLoopNetwork
	run := []string{"run", "--detach", "--init", "--name", oldName, "--restart", "unless-stopped",
		"--volume", oldName + ":/home/loop"}
	run = append(run, strings.Fields(posture)...)
	run = append(run, "--label", "spool.loop.id="+loopID, "--label", "spool.loop.name=wsold",
		"--label", "spool.ws.posture="+posture, workstationTestImage, "sleep", "infinity")
	docker(t, run...)

	// the hub is up before anything moves
	hub = startDockerServer(t, dataDir)
	if running, err := dockerInspect("{{.State.Running}}", oldName); err != nil || running != "true" {
		t.Fatalf("the hub's start touched the workstation from before the rename: running %q, %v", running, err)
	}
	if err := exec.Command("docker", "volume", "inspect", newName).Run(); err == nil {
		t.Fatalf("the hub's start made %s before the loop woke", newName)
	}
	// but the old proxy, whose allowlist nothing updates any more, is gone:
	// the workstation behind it has no way out until its loop wakes
	if err := exec.Command("docker", "inspect", "--type", "container", oldProxy).Run(); err == nil {
		t.Errorf("the old proxy %s still runs after the hub's start", oldProxy)
	}
	if err := exec.Command("docker", "network", "inspect", oldLoopNetwork).Run(); err != nil {
		t.Errorf("the hub's start removed the old loop network %s under a running workstation: %v", oldLoopNetwork, err)
	}

	hub.message("wsold", "second")
	hub.waitTurn("wsold", 120*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "second") })
	mounts, err := dockerInspect("{{range .Mounts}}{{.Name}} {{end}}", newName)
	if err != nil || strings.TrimSpace(mounts) != newName {
		t.Fatalf("the workstation mounts %q (%v), want its moved home %s", mounts, err, newName)
	}
	networks, _ := dockerInspect("{{range $net, $_ := .NetworkSettings.Networks}}{{$net}} {{end}}", newName)
	if strings.TrimSpace(networks) != egressTestWall+"-loop-"+loopID {
		t.Errorf("the moved workstation is on %q, want the new wall's %s", networks, egressTestWall+"-loop-"+loopID)
	}
	if err := exec.Command("docker", "inspect", "--type", "container", oldName).Run(); err == nil {
		t.Errorf("the workstation from before the rename still runs beside the moved one")
	}
	if got := docker(t, "exec", newName, "cat", "/home/loop/marker"); got != "kept" {
		t.Errorf("the moved home lost the loop's file: %q", got)
	}
	if got := docker(t, "exec", newName, "cat", "/home/loop/.spool/files/ab12-old.txt"); got != "given" {
		t.Errorf("a path an old envelope quotes no longer opens: %q", got)
	}
	if got := docker(t, "exec", newName, "cat", "/home/loop/.rulo/files/ab12-old.txt"); got != "given" {
		t.Errorf("the file did not move to .rulo/files: %q", got)
	}
	if out, err := exec.Command("docker", "exec", newName, "test", "-e", "/home/loop/.spool-mcp.json").CombinedOutput(); err == nil {
		t.Errorf("the stale MCP config from before the rename is still in the home (%s)", out)
	}
	if owner := docker(t, "exec", newName, "stat", "-c", "%U", "/home/loop/.rulo"); owner != "loop" {
		t.Errorf("/home/loop/.rulo belongs to %q, want the loop's user", owner)
	}
	if ids := sessionIDs(hub.turns("wsold")); len(ids) != 1 {
		t.Errorf("want the session resumed off the moved home, got %d sessions: %v", len(ids), ids)
	}
	if err := exec.Command("docker", "volume", "inspect", oldName).Run(); err != nil {
		t.Errorf("the volume from before the rename is gone, and with it the rollback: %v", err)
	}
	// the upgrade's check sees the finished copy, though the home is kept
	// from everyone but its owner: useradd's 0750, or a loop's chmod 700 ~
	// (#1831)
	docker(t, "exec", "--user", "0", newName, "chmod", "700", "/home/loop")
	if out, err := exec.Command("docker", dockerrt.HomeCopiedCheck(newName, workstationTestImage)...).CombinedOutput(); err != nil {
		t.Errorf("the upgrade's check finds no finished copy in a 0700 home: %v %s", err, out)
	}
	for _, gone := range [][]string{{"network", "inspect", oldLoopNetwork}, {"inspect", "--type", "container", oldProxy}, {"network", "inspect", oldWall}} {
		if err := exec.Command("docker", gone...).Run(); err == nil {
			t.Errorf("the old wall's %s is still up after its last loop moved", gone[len(gone)-1])
		}
	}
}

// aBareHubRemovesTheOldProxy is a hub upgraded from v0.9 that runs bare
// by default: docker loops can still sit behind the old wall, so its boot
// removes the old proxy all the same (ADR-0074).
func aBareHubRemovesTheOldProxy(t *testing.T) {
	requireWorkstationImage(t)
	oldWall := egressTestImage // a v0.9 hub named the wall for its image
	oldProxy := oldWall + "-proxy"
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "--force", oldProxy).Run()
		_ = exec.Command("docker", "network", "rm", oldWall).Run()
	})
	docker(t, "network", "create", "--internal", "--label", "spool.egress=network", oldWall)
	docker(t, "run", "--detach", "--name", oldProxy, "--network", oldWall, "--label", "spool.egress=proxy",
		egressTestImage, "--listen", ":3128")
	startDockerServer(t, t.TempDir(), "--runtime", "bare")
	if err := exec.Command("docker", "inspect", "--type", "container", oldProxy).Run(); err == nil {
		t.Fatalf("a hub that runs bare by default left the old proxy %s up", oldProxy)
	}
}

// langfuseFollowsTheWall is a hub upgraded from v0.9 with Langfuse beside
// it (ADR-0074, #1809): Langfuse's compose file joined langfuse-web to the
// wall the old hub named for its egress image. At the first wake the hub
// joins it to the new wall under the alias the relay sends to, and leaves
// the old wall up while Langfuse is still on it, since its compose file
// names that network until the next upgrade rewrites it.
func langfuseFollowsTheWall(t *testing.T) {
	requireWorkstationImage(t)
	oldWall := egressTestImage // a v0.9 hub named the wall for its image
	langfuse := "itest-langfuse-web"
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "--force", langfuse).Run()
		_ = exec.Command("docker", "network", "rm", oldWall).Run()
	})
	docker(t, "network", "create", "--internal", "--label", "spool.egress=network", oldWall)
	docker(t, "run", "--detach", "--name", langfuse, "--network", oldWall, "--network-alias", "langfuse-web",
		"--label", "com.docker.compose.service=langfuse-web", workstationTestImage, "sleep", "infinity")

	hub := startDockerServer(t, t.TempDir())
	hub.createLoop("traced", nil)
	cleanupWorkstation(t, hub.loop("traced").ID)
	hub.message("traced", "first")
	hub.waitTurn("traced", 120*time.Second, func(tr turn) bool { return strings.Contains(tr.ResultText, "first") })

	aliases, err := dockerInspect(`{{with index .NetworkSettings.Networks "`+egressTestWall+`"}}{{join .Aliases " "}}{{end}}`, langfuse)
	if err != nil || !strings.Contains(" "+aliases+" ", " langfuse-web ") {
		t.Errorf("Langfuse is not on the new wall %s as langfuse-web: aliases %q, %v", egressTestWall, aliases, err)
	}
	if on, _ := dockerInspect(`{{with index .NetworkSettings.Networks "`+oldWall+`"}}yes{{end}}`, langfuse); on != "yes" {
		t.Errorf("Langfuse was taken off the old wall %s, which its compose file still names", oldWall)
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
