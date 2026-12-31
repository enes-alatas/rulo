//go:build integration

package docker

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/enes-alatas/rulo/internal/runtime"
)

// containmentEnv puts every workstation of this suite under the containment
// it names, so the same tests run in plain docker and under gVisor.
const containmentEnv = "RULO_ITEST_CONTAINMENT"

func testContainment() string { return os.Getenv(containmentEnv) }

// requireGVisor skips on a docker without gVisor registered for Rulo.
func requireGVisor(t *testing.T) *Runtime {
	t.Helper()
	rt := requireDocker(t)
	if err := rt.gvisorReady(context.Background()); err != nil {
		t.Skip(err)
	}
	return rt
}

// reachesProxy reports whether the loop's workstation connects to the proxy
// by the name its clients use.
func reachesProxy(t *testing.T, rt *Runtime, loopID string) bool {
	t.Helper()
	_, err := dockerOut(t, "exec", containerName(loopID), "timeout", "5", "bash", "-c", "exec 3<>/dev/tcp/"+rt.egressContainer()+"/"+egressPort)
	return err == nil
}

func mustDocker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := dockerOut(t, args...)
	if err != nil {
		t.Fatalf("docker %s: %v (%s)", strings.Join(args, " "), err, out)
	}
	return out
}

// runsUnder is the runtime docker runs the loop's workstation under, and
// whether the kernel it sees is another than the machine's, so gVisor's.
func runsUnder(t *testing.T, loopID string) (name string, gvisorKernel bool) {
	t.Helper()
	name = mustDocker(t, "inspect", "--format", "{{.HostConfig.Runtime}}", containerName(loopID))
	machine := mustDocker(t, "info", "--format", "{{.KernelVersion}}")
	return name, mustDocker(t, "exec", containerName(loopID), "uname", "-r") != machine
}

// A workstation under gVisor finds the proxy again at its loop's next wake
// after its address moved, as a docker restart moves it, and after the
// proxy was replaced. What was installed outside its home is still there.
func TestAGVisorWorkstationFindsAMovedProxy(t *testing.T) {
	rt := requireGVisor(t)
	spec := testSpec(t, rt)
	spec.Containment = runtime.ContainmentGVisor
	mustEnsure(t, rt, spec)
	name := containerName(spec.LoopID)
	if under, kernel := runsUnder(t, spec.LoopID); under != gvisorRuntime || !kernel {
		t.Fatalf("the workstation runs under %q, gVisor's kernel = %v", under, kernel)
	}
	if !reachesProxy(t, rt, spec.LoopID) {
		t.Fatal("no way to the proxy after the first wake")
	}
	mustDocker(t, "exec", "--user", "0", name, "sh", "-c", "echo tool >/usr/local/bin/itest-tool")
	created := mustDocker(t, "inspect", "--format", "{{.Id}}", name)

	addressOf := func() string {
		return mustDocker(t, "inspect", "--format", `{{(index .NetworkSettings.Networks "`+rt.loopNetwork(spec.LoopID)+`").IPAddress}}`, rt.egressContainer())
	}
	before := addressOf()
	// started in the other order, each takes the address the other had
	mustDocker(t, "stop", "--time", "1", rt.egressContainer(), name)
	mustDocker(t, "start", name)
	mustDocker(t, "start", rt.egressContainer())
	if after := addressOf(); after == before {
		t.Fatalf("the proxy kept its address %s, so this shows nothing", after)
	}
	if reachesProxy(t, rt, spec.LoopID) {
		t.Fatal("the workstation reached the moved proxy before a wake, so this shows nothing")
	}
	mustEnsure(t, rt, spec)
	if !reachesProxy(t, rt, spec.LoopID) {
		t.Error("no way to the proxy after its address moved and a wake")
	}

	mustDocker(t, "rm", "--force", rt.egressContainer())
	mustEnsure(t, rt, spec)
	if !reachesProxy(t, rt, spec.LoopID) {
		t.Error("no way to the proxy after it was replaced and a wake")
	}
	if tool, err := dockerOut(t, "exec", name, "cat", "/usr/local/bin/itest-tool"); err != nil || tool != "tool" {
		t.Errorf("the installed tool reads %q (%v)", tool, err)
	}
	if now := mustDocker(t, "inspect", "--format", "{{.Id}}", name); now != created {
		t.Error("the workstation was made again, where a restart was enough")
	}
}

// A loop moved to gVisor gets its workstation made again there on the same
// home, and the same on the way back.
func TestAWorkstationMovesToGVisorAndBack(t *testing.T) {
	rt := requireGVisor(t)
	spec := testSpec(t, rt)
	name := containerName(spec.LoopID)
	spec.Containment = runtime.ContainmentStandard
	mustEnsure(t, rt, spec)
	mustDocker(t, "exec", name, "sh", "-c", "echo kept >"+runtime.WorkstationHome+"/note")
	for _, step := range []struct {
		containment string
		gvisor      bool
	}{{runtime.ContainmentGVisor, true}, {runtime.ContainmentStandard, false}} {
		spec.Containment = step.containment
		mustEnsure(t, rt, spec)
		if under, kernel := runsUnder(t, spec.LoopID); (under == gvisorRuntime) != step.gvisor || kernel != step.gvisor {
			t.Errorf("%s: the workstation runs under %q, gVisor's kernel = %v", step.containment, under, kernel)
		}
		if note, err := dockerOut(t, "exec", name, "cat", runtime.WorkstationHome+"/note"); err != nil || note != "kept" {
			t.Errorf("%s: the home's note reads %q (%v)", step.containment, note, err)
		}
		if !reachesProxy(t, rt, spec.LoopID) {
			t.Errorf("%s: no way to the proxy", step.containment)
		}
	}
}

// A hub that isolates the network of a workstation running under gVisor
// (#2093) leaves it able to use the new one: gVisor sees no network that
// joins it while it runs.
func TestAGVisorWorkstationSurvivesItsNetworkBeingIsolated(t *testing.T) {
	rt := requireGVisor(t)
	ctx := context.Background()
	if options, err := rt.isolatedGateway(ctx); err != nil || len(options) == 0 {
		t.Skipf("the engine has no isolated gateway mode (%v)", err)
	}
	spec := testSpec(t, rt)
	spec.Containment = runtime.ContainmentGVisor
	network := rt.loopNetwork(spec.LoopID)
	argv := []string{"network", "create", "--internal"}
	for _, label := range rt.loopNetworkLabels(spec.LoopID) {
		argv = append(argv, "--label", label)
	}
	mustDocker(t, append(argv, network)...)
	rt.isolationTried.Store(true)
	mustEnsure(t, rt, spec)

	next := New(Options{DefaultImage: testImage, EgressImage: testEgressImage})
	next.IsolateNetworks(ctx)
	if mode := mustDocker(t, "network", "inspect", "--format", gatewayModeFormat, network); mode != network+" true isolated" {
		t.Fatalf("the network reads %q, want it isolated", mode)
	}
	mustEnsure(t, next, spec)
	if !reachesProxy(t, next, spec.LoopID) {
		t.Error("no way to the proxy after the network was isolated and a wake")
	}
}
