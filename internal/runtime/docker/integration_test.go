//go:build integration

// Tier-2 tests for the docker runtime against a real daemon and the
// fakeclaude workstation image (built by `make itest`). They self-skip when
// no daemon is reachable; CI always runs them.
package docker

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/spool/internal/claude"
	"github.com/enes-alatas/spool/internal/runtime"
)

const (
	testImage = "spool-workstation-itest"
	// A tag of this suite's own, not the one itest/ uses. The egress wall
	// takes its name from its image's (ADR-0028, ADR-0074), so a shared tag
	// means a single `rulo-egress-itest-proxy` for both suites — and they do not merely
	// share it. The spec hash covers the allowlist, which carries each
	// suite's own hub port, so each reads the other's proxy as misconfigured,
	// force-removes it and builds its own. Whichever was mid-provision when
	// the other's removal landed then failed against a container that had
	// stopped existing (#221). Two tags, two walls, no race. The Makefile
	// tags this from the same build, so the image is byte-identical.
	testEgressImage = "spool-egress-itest-docker"
)

func requireDocker(t *testing.T) *Runtime {
	t.Helper()
	if err := exec.Command("docker", "version").Run(); err != nil {
		t.Skip("docker daemon not reachable — docker workstation itests skipped")
	}
	for _, image := range []string{testImage, testEgressImage} {
		if err := exec.Command("docker", "image", "inspect", image).Run(); err != nil {
			t.Skipf("%s image missing — run via `make itest`", image)
		}
	}
	// The suite's own proxy image, so these workstations are provisioned
	// behind a wall of their own rather than a real fleet's (ADR-0028).
	return New(Options{
		DefaultImage: testImage,
		EgressImage:  testEgressImage,
		HealthTTL:    time.Second,
	})
}

func randomHex(bytes int) string {
	buf := make([]byte, bytes)
	if _, err := crand.Read(buf); err != nil {
		panic(err)
	}
	return hex.EncodeToString(buf)
}

// testSpec provisions under a unique loop id and registers Destroy cleanup
// so failed tests don't leak containers.
func testSpec(t *testing.T, rt *Runtime) runtime.Spec {
	t.Helper()
	loopID := "itest-" + randomHex(6)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = rt.Destroy(ctx, loopID)
	})
	return runtime.Spec{
		LoopID:    loopID,
		LoopName:  "itest",
		WorkDir:   runtime.WorkstationHome,
		SessionID: "sess-" + randomHex(6),
		MemMB:     512,
		CPUs:      1,
	}
}

func mustEnsure(t *testing.T, rt *Runtime, spec runtime.Spec) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := rt.Ensure(ctx, spec); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
}

func mustStart(t *testing.T, rt *Runtime, spec runtime.Spec) runtime.Proc {
	t.Helper()
	proc, err := rt.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return proc
}

// awaitResult reads events until the first result (echoed by fakeclaude
// inside the container) or fails on close/timeout.
func awaitResult(t *testing.T, proc runtime.Proc, timeout time.Duration) claude.Event {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev, ok := <-proc.Events():
			if !ok {
				t.Fatalf("stdout closed before a result arrived (stderr: %s)", proc.Wait().Stderr)
			}
			if ev.Type == "result" {
				return ev
			}
		case <-deadline:
			t.Fatalf("no result within %s", timeout)
		}
	}
}

// awaitClose drains events until stdout closes, or fails on timeout.
func awaitClose(t *testing.T, proc runtime.Proc, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case _, ok := <-proc.Events():
			if !ok {
				return
			}
		case <-deadline:
			t.Fatalf("stdout did not close within %s", timeout)
		}
	}
}

// dockerOut runs a docker CLI query for assertions.
func dockerOut(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func TestEnsureCreatesWorkstation(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)

	name := containerName(spec.LoopID)
	format := `{{.State.Running}} {{.HostConfig.Memory}} {{.HostConfig.NanoCpus}} {{.HostConfig.RestartPolicy.Name}} {{index .Config.Labels "rulo.loop.id"}} {{index .Config.Labels "spool.loop.id"}}`
	out, err := dockerOut(t, "inspect", "--format", format, name)
	if err != nil {
		t.Fatalf("inspect: %v (%s)", err, out)
	}
	want := fmt.Sprintf("true %d %d unless-stopped %s %s", 512*1024*1024, int64(1e9), spec.LoopID, spec.LoopID)
	if out != want {
		t.Fatalf("workstation config = %q, want %q", out, want)
	}
	if out, err := dockerOut(t, "volume", "inspect", name); err != nil {
		t.Fatalf("volume missing: %v (%s)", err, out)
	}
}

// A real daemon's refusal of an image that is not on the host is the one
// the hub turns into a remedy (#766), here for a loop's own image: the
// stub in the unit test only imitates it.
func TestEnsureNamesTheRemedyForAMissingImageOnARealDaemon(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	spec.Image = "spool-itest-missing-" + randomHex(6)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	err := rt.Ensure(ctx, spec)
	if err == nil {
		t.Fatal("Ensure succeeded without the image")
	}
	assertRemedy(t, err, spec.Image, loopsOwnImage, []string{"rulo images", "spool images", "make image"})
}

func TestEnsureIdempotentAndRestartsStopped(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)
	mustEnsure(t, rt, spec) // running: no-op

	name := containerName(spec.LoopID)
	if out, err := dockerOut(t, "stop", "--time", "1", name); err != nil {
		t.Fatalf("stop: %v (%s)", err, out)
	}
	mustEnsure(t, rt, spec)
	out, err := dockerOut(t, "inspect", "--format", "{{.State.Running}}", name)
	if err != nil || out != "true" {
		t.Fatalf("stopped workstation did not come back: %q %v", out, err)
	}
}

// TestStartRunsTurnAndDrainsOnStdinClose pins the riskiest protocol
// assumption: client-side stdin EOF reaches the exec'd claude, which then
// exits 0 — the idle-drain path the engine depends on.
func TestStartRunsTurnAndDrainsOnStdinClose(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)
	proc := mustStart(t, rt, spec)

	if err := proc.Send("hello wall"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	result := awaitResult(t, proc, 30*time.Second)
	if result.Result == nil || result.Result.ResultText != "echo: hello wall" {
		t.Fatalf("unexpected result: %+v", result.Result)
	}

	if err := proc.CloseStdin(); err != nil {
		t.Fatalf("CloseStdin: %v", err)
	}
	awaitClose(t, proc, 30*time.Second)
	if exit := proc.Wait(); exit.Code != 0 {
		t.Fatalf("drain exit = %d, want 0 (stderr: %s)", exit.Code, exit.Stderr)
	}
}

func TestResumeFailurePropagatesThroughExec(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)

	spec.SessionID = ""
	spec.ResumeID = "sess-never-existed"
	proc := mustStart(t, rt, spec)
	awaitClose(t, proc, 30*time.Second)
	exit := proc.Wait()
	if !claude.IsSessionNotFound(exit) {
		t.Fatalf("want the canonical session-lost exit through the exec; got code %d stderr %q", exit.Code, exit.Stderr)
	}
}

func TestHomePersistsAcrossExecs(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)

	proc := mustStart(t, rt, spec)
	if err := proc.Send("first"); err != nil {
		t.Fatal(err)
	}
	awaitResult(t, proc, 30*time.Second)
	_ = proc.CloseStdin()
	awaitClose(t, proc, 30*time.Second)

	resume := spec
	resume.SessionID = ""
	resume.ResumeID = spec.SessionID
	proc = mustStart(t, rt, resume)
	if err := proc.Send("second"); err != nil {
		t.Fatal(err)
	}
	if result := awaitResult(t, proc, 30*time.Second); result.Result.IsError {
		t.Fatalf("resume failed: %+v", result.Result)
	}
	_ = proc.CloseStdin()
	awaitClose(t, proc, 30*time.Second)
}

func TestHomePersistsAcrossContainerRecreate(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)

	proc := mustStart(t, rt, spec)
	if err := proc.Send("before recreate"); err != nil {
		t.Fatal(err)
	}
	awaitResult(t, proc, 30*time.Second)
	_ = proc.CloseStdin()
	awaitClose(t, proc, 30*time.Second)

	// the container dies; the volume — the workstation's home — survives
	if out, err := dockerOut(t, "rm", "--force", containerName(spec.LoopID)); err != nil {
		t.Fatalf("rm: %v (%s)", err, out)
	}
	mustEnsure(t, rt, spec)

	resume := spec
	resume.SessionID = ""
	resume.ResumeID = spec.SessionID
	proc = mustStart(t, rt, resume)
	if err := proc.Send("after recreate"); err != nil {
		t.Fatal(err)
	}
	if result := awaitResult(t, proc, 30*time.Second); result.Result.IsError {
		t.Fatalf("resume after recreate failed: %+v", result.Result)
	}
	_ = proc.CloseStdin()
	awaitClose(t, proc, 30*time.Second)
}

// A workstation from before loop networks, on the wall's shared network
// with docker's default NET_RAW, is replaced at its next Ensure: onto its
// own network with the proxy, NET_RAW dropped, its home kept.
func TestAWorkstationFromBeforeLoopNetworksMovesOntoItsOwn(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)
	name := containerName(spec.LoopID)
	if out, err := dockerOut(t, "rm", "--force", name); err != nil {
		t.Fatalf("rm: %v (%s)", err, out)
	}
	if out, err := dockerOut(t, "run", "--pull=never", "--detach", "--init", "--name", name,
		"--volume", name+":"+runtime.WorkstationHome, "--network", rt.egressNetwork(),
		testImage, "sleep", "infinity"); err != nil {
		t.Fatalf("run the old workstation: %v (%s)", err, out)
	}
	if out, err := dockerOut(t, "exec", name, "sh", "-c", "echo kept > "+runtime.WorkstationHome+"/marker"); err != nil {
		t.Fatalf("write the marker: %v (%s)", err, out)
	}

	mustEnsure(t, rt, spec)
	networks, err := dockerOut(t, "inspect", "--format", "{{range $net, $_ := .NetworkSettings.Networks}}{{$net}} {{end}}", name)
	if err != nil || networks != rt.loopNetwork(spec.LoopID) {
		t.Fatalf("networks after Ensure = %q (%v), want only %q", networks, err, rt.loopNetwork(spec.LoopID))
	}
	if capDrop, err := dockerOut(t, "inspect", "--format", "{{.HostConfig.CapDrop}}", name); err != nil || !strings.Contains(capDrop, "NET_RAW") {
		t.Fatalf("CapDrop after Ensure = %q (%v), want NET_RAW", capDrop, err)
	}
	if marker, err := dockerOut(t, "exec", name, "cat", runtime.WorkstationHome+"/marker"); err != nil || marker != "kept" {
		t.Fatalf("home after the move = %q (%v), want the marker kept", marker, err)
	}
	members, err := dockerOut(t, "network", "inspect", "--format", "{{range $_, $member := .Containers}}{{$member.Name}} {{end}}", rt.loopNetwork(spec.LoopID))
	if err != nil || !strings.Contains(members, rt.egressContainer()) {
		t.Fatalf("loop network members = %q (%v), want the proxy among them", members, err)
	}
}

// One loop's workstation cannot reach another's at all: a TCP connect from
// A to B's address finds no route, where on one shared network B's kernel
// would answer it, if only to refuse. A connect from A to the proxy, on
// A's own network, shows the probe itself works.
func TestAWorkstationCannotReachAnother(t *testing.T) {
	rt := requireDocker(t)
	a, b := testSpec(t, rt), testSpec(t, rt)
	mustEnsure(t, rt, a)
	mustEnsure(t, rt, b)
	address := func(container, network string) string {
		t.Helper()
		ip, err := dockerOut(t, "inspect", "--format", `{{(index .NetworkSettings.Networks "`+network+`").IPAddress}}`, container)
		if err != nil || ip == "" {
			t.Fatalf("%s's address on %s = %q (%v)", container, network, ip, err)
		}
		return ip
	}
	connect := func(ip, port string) (string, error) {
		return dockerOut(t, "exec", containerName(a.LoopID), "timeout", "5", "bash", "-c", "exec 3<>/dev/tcp/"+ip+"/"+port)
	}

	if out, err := connect(address(rt.egressContainer(), rt.loopNetwork(a.LoopID)), egressPort); err != nil {
		t.Fatalf("A could not connect to the proxy on its own network: %v (%s)", err, out)
	}
	out, err := connect(address(containerName(b.LoopID), rt.loopNetwork(b.LoopID)), "9")
	if err == nil || strings.Contains(strings.ToLower(out), "connection refused") {
		t.Fatalf("A reached B's address (%v): %s", err, out)
	}
}

func TestKillTerminatesInnerClaude(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)
	proc := mustStart(t, rt, spec)
	if err := proc.Send("waiting"); err != nil {
		t.Fatal(err)
	}
	awaitResult(t, proc, 30*time.Second)

	if err := proc.Kill(); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	awaitClose(t, proc, 30*time.Second)
	proc.Wait()
	assertNoClaudeInside(t, containerName(spec.LoopID))
}

func TestReapKillsLeftoverClaude(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)
	proc := mustStart(t, rt, spec)
	if err := proc.Send("orphan me"); err != nil {
		t.Fatal(err)
	}
	awaitResult(t, proc, 30*time.Second)

	// abandon the exec client (a previous orchestrator's leftover) and reap
	if err := rt.Reap(context.Background(), spec.LoopID, proc.PID()); err != nil {
		t.Fatalf("Reap: %v", err)
	}
	awaitClose(t, proc, 30*time.Second)
	assertNoClaudeInside(t, containerName(spec.LoopID))
	if err := rt.Reap(context.Background(), spec.LoopID, proc.PID()); err != nil {
		t.Fatalf("Reap with no claude left inside: %v", err)
	}
}

func assertNoClaudeInside(t *testing.T, container string) {
	t.Helper()
	deadline := time.Now().Add(orphanGrace + 10*time.Second)
	for time.Now().Before(deadline) {
		if err := exec.Command("docker", "exec", container, "pgrep", "-x", "claude").Run(); err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
				return // pgrep: no process matched
			}
			t.Fatalf("pgrep inside %s: %v", container, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("claude still running inside %s", container)
}

func TestDestroyRemovesContainerAndVolume(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)

	if err := rt.Destroy(context.Background(), spec.LoopID); err != nil {
		t.Fatalf("Destroy: %v", err)
	}
	name := containerName(spec.LoopID)
	if _, err := dockerOut(t, "inspect", name); err == nil {
		t.Fatal("container survived Destroy")
	}
	if _, err := dockerOut(t, "volume", "inspect", name); err == nil {
		t.Fatal("volume survived Destroy")
	}
	if _, err := dockerOut(t, "network", "inspect", rt.loopNetwork(spec.LoopID)); err == nil {
		t.Fatal("loop network survived Destroy")
	}
	if err := rt.Destroy(context.Background(), spec.LoopID); err != nil {
		t.Fatalf("second Destroy must be a no-op: %v", err)
	}
}

func TestHealthReflectsContainerState(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)

	awaitHealth(t, rt, spec.LoopID, true, "")
	if out, err := dockerOut(t, "stop", "--time", "1", containerName(spec.LoopID)); err != nil {
		t.Fatalf("stop: %v (%s)", err, out)
	}
	awaitHealth(t, rt, spec.LoopID, false, "Exited")

	if health, err := rt.Health(context.Background(), "no-such-loop"); err != nil || health.Up || !health.Missing {
		t.Fatalf("unknown loop health = %+v, %v", health, err)
	}
}

// awaitHealth polls past the runtime's cache TTL until the wanted liveness
// shows up.
func awaitHealth(t *testing.T, rt *Runtime, loopID string, wantUp bool, wantDetail string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last runtime.Health
	for time.Now().Before(deadline) {
		health, err := rt.Health(context.Background(), loopID)
		if err != nil {
			t.Fatalf("Health: %v", err)
		}
		last = health
		if health.Up == wantUp && strings.Contains(health.Detail, wantDetail) {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("health never reached up=%v detail~%q; last %+v", wantUp, wantDetail, last)
}

// Halt stops the workstation and keeps it: the container is still there,
// stopped, with its volume intact, and Ensure brings it back.
func TestHaltStopsWithoutDestroying(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)
	name := containerName(spec.LoopID)

	if err := rt.Halt(context.Background(), spec.LoopID); err != nil {
		t.Fatalf("Halt: %v", err)
	}
	if state, err := dockerOut(t, "inspect", "--format", "{{.State.Running}}", name); err != nil || strings.TrimSpace(state) != "false" {
		t.Fatalf("container running after Halt: %q %v", state, err)
	}
	if _, err := dockerOut(t, "volume", "inspect", name); err != nil {
		t.Fatalf("volume gone after Halt: %v", err)
	}
	// A claude recorded running in a workstation stopped since leaves
	// nothing to reap: the workstation refuses the exec.
	if err := rt.Reap(context.Background(), spec.LoopID, 4242); err != nil {
		t.Fatalf("Reap of a stopped workstation: %v", err)
	}

	mustEnsure(t, rt, spec)
	if state, err := dockerOut(t, "inspect", "--format", "{{.State.Running}}", name); err != nil || strings.TrimSpace(state) != "true" {
		t.Fatalf("container not running after Ensure: %q %v", state, err)
	}
	if err := rt.Halt(context.Background(), "itest-absent-"+randomHex(4)); err != nil {
		t.Fatalf("Halt of a workstation that isn't there must be a no-op: %v", err)
	}
	if err := rt.Reap(context.Background(), "itest-absent-"+randomHex(4), 4242); err != nil {
		t.Fatalf("Reap of a workstation that isn't there must be a no-op: %v", err)
	}
}

// A resolution run is a throwaway container with no network, removed when
// its init has been read (ADR-0033).
func TestResolveModelRunsInAThrowawayContainerWithNoNetwork(t *testing.T) {
	rt := requireDocker(t)
	// The run is made from a tag of this test's own, so a container another
	// hub's resolution made meanwhile, from the shared image, is not counted
	// as this run's (#479).
	image := testImage + "-resolve-" + randomHex(6)
	if out, err := exec.Command("docker", "tag", testImage, image).CombinedOutput(); err != nil {
		t.Fatalf("docker tag: %v: %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", image).Run() })
	rt.defaultImage = image
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	resolved, err := rt.ResolveModel(ctx, "opus")
	if err != nil {
		t.Fatalf("ResolveModel: %v", err)
	}
	if resolved != "claude-opus-5-5" {
		t.Fatalf("resolved = %q, want what the image's claude reported at init", resolved)
	}
	if left := resolveContainersFrom(t, image); len(left) != 0 {
		t.Fatalf("resolution containers left behind: %v", left)
	}
}

// resolveContainersFrom names the resolution containers made from image.
func resolveContainersFrom(t *testing.T, image string) []string {
	t.Helper()
	out, err := exec.Command("docker", "ps", "-a", "--filter", "label="+resolveLabel,
		"--format", "{{.Names}}\t{{.Image}}").Output()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if name, from, ok := strings.Cut(line, "\t"); ok && from == image {
			names = append(names, name)
		}
	}
	return names
}

// A file a message carries lands inside the workstation at the path the
// envelope names, byte for byte, owned by the user the loop runs as — a
// root-owned copy would name a file the loop cannot open (#123).
func TestPutFileLandsReadableForTheLoop(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)

	content := []byte("\x89PNG\r\n\x1a\nnot really a png, but binary all the same\x00\xff")
	hostPath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(hostPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	target := runtime.WorkstationHome + "/.rulo/files/ab12-shot.png"
	if err := rt.PutFile(context.Background(), spec.LoopID, hostPath, target); err != nil {
		t.Fatalf("PutFile: %v", err)
	}

	got, err := exec.Command("docker", "exec", containerName(spec.LoopID), "cat", target).Output()
	if err != nil {
		t.Fatalf("reading it back: %v", err)
	}
	if !bytes.Equal(got, content) {
		t.Errorf("read back %q, want %q", got, content)
	}
	owner, _ := dockerOut(t, "exec", containerName(spec.LoopID), "stat", "-c", "%U", target)
	user, _ := dockerOut(t, "exec", containerName(spec.LoopID), "id", "-un")
	if owner != user {
		t.Errorf("file owned by %q, the loop runs as %q", owner, user)
	}
}

// GetFile reads a file back out as the loop, relative to its working
// directory or by absolute path, and says why when it will not.
func TestGetFileReadsWhatTheLoopCanRead(t *testing.T) {
	rt := requireDocker(t)
	spec := testSpec(t, rt)
	mustEnsure(t, rt, spec)

	content := []byte("\x89PNG\r\n\x1a\nbinary\x00\xff")
	hostPath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(hostPath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := rt.PutFile(context.Background(), spec.LoopID, hostPath, runtime.WorkstationHome+"/out/shot.png"); err != nil {
		t.Fatalf("PutFile: %v", err)
	}
	for _, path := range []string{"out/shot.png", runtime.WorkstationHome + "/out/shot.png"} {
		got, err := rt.GetFile(context.Background(), spec.LoopID, runtime.WorkstationHome, path, 1024)
		if err != nil || !bytes.Equal(got, content) {
			t.Errorf("%s: read %q, %v; want the file", path, got, err)
		}
	}
	for _, c := range []struct {
		path  string
		limit int64
		want  error
	}{
		{"out/missing.png", 1024, runtime.ErrNoSuchFile},
		{"out", 1024, runtime.ErrNotAFile},
		{"out/shot.png", int64(len(content)) - 1, runtime.ErrFileTooLarge},
	} {
		if _, err := rt.GetFile(context.Background(), spec.LoopID, runtime.WorkstationHome, c.path, c.limit); !errors.Is(err, c.want) {
			t.Errorf("%s (limit %d): %v, want %v", c.path, c.limit, err, c.want)
		}
	}
}
