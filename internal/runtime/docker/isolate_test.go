package docker

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/enes-alatas/rulo/internal/runtime"
)

func TestReachesTheHost(t *testing.T) {
	for version, want := range map[string]bool{
		"20.10.24+dfsg1": true, "26.0.0": true, "27.5.1": true,
		"28.0.0": false, "29.4.2": false, "dev": false, "": false,
	} {
		if got := ReachesTheHost(version); got != want {
			t.Errorf("ReachesTheHost(%q) = %v, want %v", version, got, want)
		}
	}
}

// A loop network is made isolated where the engine can, and plainly
// internal where it can't. An engine that doesn't answer makes none: the
// hub can't tell an open network from the best one the engine has.
func TestALoopNetworkIsIsolatedWhereTheEngineCan(t *testing.T) {
	const isolated = " --opt com.docker.network.bridge.gateway_mode_ipv4=isolated --opt com.docker.network.bridge.gateway_mode_ipv6=isolated"
	for _, tc := range []struct{ name, version, options string }{
		{"engine 28", "echo 28.0.0", isolated},
		{"engine 27", "echo 27.5.1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, calls := versionedDocker(t, tc.version, "")
			rt := New(Options{Bin: bin, EgressImage: "spool-egress"})
			if err := rt.Ensure(context.Background(), runtime.Spec{LoopID: "l1"}); err != nil {
				t.Fatal(err)
			}
			if log := readCalls(t, calls); callIndex(log, "network create --internal"+tc.options+" --label rulo.egress=loop-network") < 0 {
				t.Fatalf("want the loop network made with options %q; docker was called with:\n%s", tc.options, strings.Join(log, "\n"))
			}
		})
	}
	t.Run("no answer", func(t *testing.T) {
		bin, calls := versionedDocker(t, "echo boom >&2; exit 1", "")
		rt := New(Options{Bin: bin, EgressImage: "spool-egress"})
		if err := rt.Ensure(context.Background(), runtime.Spec{LoopID: "l1"}); err == nil {
			t.Fatal("Ensure made a workstation without knowing whether its network could be isolated")
		}
		if log := readCalls(t, calls); callIndex(log, "network create") >= 0 {
			t.Fatalf("a network was made; docker was called with:\n%s", strings.Join(log, "\n"))
		}
	})
}

// A hub's first check of the wall makes its network and each loop network
// that isn't isolated again, and leaves the others alone. Langfuse goes back
// on the wall under the name the relay reaches it by. The workstation goes back on
// only once the proxy's file names its loop at the proxy's new address. The
// next check does none of it over.
func TestLoopNetworksAreIsolatedOncePerRun(t *testing.T) {
	bin, calls := versionedDocker(t, "echo 28.0.0", "rulo-egress true <no value>\nrulo-egress-loop-other true <no value>\nrulo-egress-loop-done true isolated")
	rt := New(Options{Bin: bin, EgressImage: "spool-egress"})
	for range 2 {
		if err := rt.ensureEgress(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	log := readCalls(t, calls)
	last := -1
	for _, want := range []string{
		"network disconnect --force rulo-egress rulo-egress-proxy",
		"network disconnect --force rulo-egress langfuse-1",
		"network rm rulo-egress",
		"network create --internal --opt",
		"network connect rulo-egress rulo-egress-proxy",
		"network connect --alias langfuse-web rulo-egress langfuse-1",
		"network disconnect --force rulo-egress-loop-other rulo-egress-proxy",
		"network disconnect --force rulo-egress-loop-other rulo-ws-other",
		"network rm rulo-egress-loop-other",
		"network create --internal --opt",
		"network connect rulo-egress-loop-other rulo-egress-proxy",
		"cp - rulo-egress-proxy:/",
		"network connect rulo-egress-loop-other rulo-ws-other",
	} {
		at := slices.IndexFunc(log[last+1:], func(call string) bool { return strings.HasPrefix(call, want) })
		if at < 0 {
			t.Fatalf("no %q after call %d; docker was called with:\n%s", want, last, strings.Join(log, "\n"))
		}
		last += at + 1
	}
	removed := callsMatching(log, "network rm ")
	if removed != 2 {
		t.Errorf("%d networks were removed, want the two that weren't isolated, once each; docker was called with:\n%s", removed, strings.Join(log, "\n"))
	}
}

// openLoopNetwork is a wall already isolated and loop other's network not.
const openLoopNetwork = "rulo-egress true isolated\nrulo-egress-loop-other true <no value>"

// A move that fails partway puts the containers back on the network as it
// was, and no later check of the wall tries again: by then a loop can be in
// a turn, which a move would cut off.
func TestAFailedMovePutsTheLoopBack(t *testing.T) {
	for _, tc := range []struct{ name, refusal string }{
		{"the old network can't be removed", `'network rm '*) echo 'Error response from daemon: boom' >&2; exit 1 ;;`},
		{"the new one can't be made", `'network create --internal --opt '*) echo 'Error response from daemon: boom' >&2; exit 1 ;;`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, calls := versionedDocker(t, "echo 28.0.0", openLoopNetwork, tc.refusal)
			rt := New(Options{Bin: bin, EgressImage: "spool-egress"})
			logged := captureLog(t)
			for range 2 {
				if err := rt.ensureEgress(context.Background()); err != nil {
					t.Fatalf("a failed move failed the wall's check: %v", err)
				}
			}
			log := readCalls(t, calls)
			last := -1
			for _, want := range []string{
				"network disconnect --force rulo-egress-loop-other rulo-ws-other",
				"network create --internal --label rulo.egress=loop-network",
				"network connect rulo-egress-loop-other rulo-egress-proxy",
				"cp - rulo-egress-proxy:/",
				"network connect rulo-egress-loop-other rulo-ws-other",
			} {
				at := slices.IndexFunc(log[last+1:], func(call string) bool { return strings.HasPrefix(call, want) })
				if at < 0 {
					t.Fatalf("no %q after call %d; docker was called with:\n%s", want, last, strings.Join(log, "\n"))
				}
				last += at + 1
			}
			if tries := callsMatching(log, "network rm rulo-egress-loop-other"); tries != 1 {
				t.Errorf("the move was tried %d times, want once a hub run", tries)
			}
			if !strings.Contains(logged(), "rulo-egress-loop-other: docker network: exit status 1") {
				t.Errorf("the log doesn't name the network left open:\n%s", logged())
			}
		})
	}
}

// A wake whose own check of the wall takes the workstation off its network,
// and can't put it back, does so itself: it acts on the networks the
// workstation is on after the check, not on those it read beside it.
func TestAWakePutsBackAWorkstationItsCheckLeftOff(t *testing.T) {
	left, refused := filepath.Join(t.TempDir(), "left"), filepath.Join(t.TempDir(), "refused")
	spec := runtime.Spec{LoopID: "other"}
	posture := New(Options{EgressImage: "spool-egress"}).posture(spec)
	bin, calls := versionedDocker(t, "echo 28.0.0", openLoopNetwork,
		`'network rm '*) echo 'Error response from daemon: boom' >&2; exit 1 ;;`,
		`'network disconnect '*' rulo-ws-other') touch `+left+` ;;`,
		`'network connect '*' rulo-ws-other') if [ ! -e `+refused+` ]; then touch `+refused+`; echo 'Error response from daemon: boom' >&2; exit 1; fi; rm -f `+left+` ;;`,
		`*'.State'*' rulo-ws-other') networks='"rulo-egress-loop-other":{}'; [ ! -e `+left+` ] || networks=; `+
			`echo '{"State":{"Running":true},"Image":"sha256:1","Labels":{"`+legacyLabelPrefix+postureKey+`":"`+posture+`"},"Networks":{'"$networks"'}}' ;;`)
	rt := New(Options{Bin: bin, EgressImage: "spool-egress"})
	if err := rt.Ensure(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	log := readCalls(t, calls)
	if tries := callsMatching(log, "network connect rulo-egress-loop-other rulo-ws-other"); tries != 2 {
		t.Errorf("the workstation was put back %d times, want by the check, which fails, and by the wake; docker was called with:\n%s", tries, strings.Join(log, "\n"))
	}
	if _, err := os.Stat(left); err == nil {
		t.Error("the wake left the workstation off its network")
	}
}

// The hub's start isolates the networks it finds open, with no loop awake,
// and starts no proxy when there are none.
func TestTheHubsStartIsolatesLoopNetworks(t *testing.T) {
	for _, tc := range []struct {
		name, modes string
		moved       int
	}{
		{"an open network", openLoopNetwork, 1},
		{"all isolated", "rulo-egress true isolated\nrulo-egress-loop-other true isolated", 0},
		{"no wall yet", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, calls := versionedDocker(t, "echo 28.0.0", tc.modes)
			logged := captureLog(t)
			New(Options{Bin: bin, EgressImage: "spool-egress"}).IsolateNetworks(context.Background())
			log := readCalls(t, calls)
			if moved := callsMatching(log, "network create --internal --opt"); moved != tc.moved {
				t.Errorf("%d networks were made again, want %d; docker was called with:\n%s", moved, tc.moved, strings.Join(log, "\n"))
			}
			if proxied := callIndex(log, "cp - rulo-egress-proxy:/") >= 0; proxied != (tc.moved > 0) {
				t.Errorf("the proxy was handed its file = %v with %d networks to isolate", proxied, tc.moved)
			}
			if strings.Contains(logged(), "WARN") {
				t.Errorf("a start with nothing wrong warned:\n%s", logged())
			}
		})
	}
}

// Whenever networks are made on an engine that can't isolate them, or whose
// version can't be read, the hub says so, once a run: also when the daemon
// wasn't up at the hub's start.
func TestTheHubSaysWhenItCannotIsolate(t *testing.T) {
	for _, tc := range []struct{ name, version, want string }{
		{"older engine", "27.5.1", "this docker engine lets a docker loop connect"},
		{"unreadable version", "dev", "could not read this docker engine's version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := filepath.Join(t.TempDir(), "up")
			bin, _ := versionedDocker(t, "[ -e "+up+" ] || { echo 'Cannot connect to the Docker daemon' >&2; exit 1; }; echo "+tc.version, openLoopNetwork)
			rt := New(Options{Bin: bin, EgressImage: "spool-egress"})
			logged := captureLog(t)
			rt.WarnIfHostReachable(context.Background())
			rt.IsolateNetworks(context.Background())
			if logged() != "" {
				t.Fatalf("a hub with no daemon to ask logged:\n%s", logged())
			}
			if err := os.WriteFile(up, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := rt.Ensure(context.Background(), runtime.Spec{LoopID: "l1"}); err != nil {
					t.Fatal(err)
				}
			}
			if warned := strings.Count(logged(), tc.want); warned != 1 {
				t.Errorf("%q was logged %d times, want once:\n%s", tc.want, warned, logged())
			}
		})
	}
}

func callsMatching(log []string, prefix string) int {
	count := 0
	for _, call := range log {
		if strings.HasPrefix(call, prefix) {
			count++
		}
	}
	return count
}

// captureLog collects what the default logger writes until the test ends.
func captureLog(t *testing.T) func() string {
	t.Helper()
	var buffer bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buffer, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return buffer.String
}

// versionedDocker is a docker whose engine answers a version query by
// running version, with a proxy that is up and gone from loop l1's network
// alone, and loop networks whose gateway modes read as modes.
// The shell cases in overrides are tried before its own.
func versionedDocker(t *testing.T, version, modes string, overrides ...string) (bin, calls string) {
	t.Helper()
	dir := t.TempDir()
	bin, calls = filepath.Join(dir, "docker"), filepath.Join(dir, "calls")
	rt := New(Options{EgressImage: "spool-egress"})
	names := ""
	for line := range strings.Lines(modes) {
		if name := strings.Fields(line)[0]; name != "rulo-egress" {
			names += name + "\n"
		}
	}
	script := `#!/bin/sh
cat >/dev/null
echo "$*" >>` + calls + `
for last; do :; done
case "$*" in
` + strings.Join(overrides, "\n") + `
'version '*) ` + version + ` ;;
'network ls '*) echo '` + names + `' ;;
'network inspect --format {{.Name}} '*) echo '` + modes + `' | grep "^$last " || { echo "Error response from daemon: network $last not found" >&2; exit 1; } ;;
'network inspect '*rulo-egress-loop-l1) echo 'Error response from daemon: network not found' >&2; exit 1 ;;
'network inspect '*) echo true ;;
'ps --all '*network=rulo-egress-loop-other) printf 'rulo-egress-proxy \nrulo-ws-other \n' ;;
'ps --all '*network=rulo-egress) printf 'rulo-egress-proxy \nlangfuse-1 langfuse-web\n' ;;
'inspect --format {{json .NetworkSettings.Networks}} '*) echo '` + proxyNetworks(rt, "l1", "other") + `' ;;
*'{{.Id}}'*) echo sha256:1 ;;
*'.State'*' rulo-egress-proxy') echo '{"State":{"Running":true},"Labels":{"` + legacyLabelPrefix + egressSpecKey + `":"` + rt.egressSpecHash("sha256:1") + `"},"Networks":{"rulo-egress":{}}}' ;;
*'.State'*' rulo-ws-other'|*'.State'*' langfuse-1') echo '{"State":{"Running":true},"Runtime":"runc"}' ;;
*'.State'*) echo 'Error: No such object' >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, calls
}
