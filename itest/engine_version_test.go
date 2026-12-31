//go:build integration

package itest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// engineDNSWarning is the start of the boot warning for an engine that
// lets a workstation resolve outside names (CVE-2024-29018, #899).
const engineDNSWarning = "this docker engine lets a workstation resolve outside names"

// hostReachWarning is the start of the boot warning for an engine that
// can't keep its host off a loop network (#2093).
const hostReachWarning = "this docker engine lets a docker loop connect to services on this machine"

// dockerReporting puts a docker on PATH that reports version as its engine
// and has every image; every other command fails, as on a daemon with
// nothing else on it.
func dockerReporting(t *testing.T, version string) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"case \"$*\" in\n" +
		"'version --format {{.Server.Version}}') echo '" + version + "' ;;\n" +
		"'image inspect '*) echo '[{}]' ;;\n" +
		"*) echo 'Error: not in this fake' >&2; exit 1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A hub whose egress wall sits on an engine without the CVE-2024-29018 fix
// says so at boot and names the engine, and still starts: a workstation's
// DNS reaches the host's resolvers there, past the allowlist (#899). One on
// a fixed engine, or with no wall to bypass, says nothing of it. Serial: it
// sets the PATH every hub inherits, which t.Setenv refuses to do under
// t.Parallel.
func TestTheHubWarnsWhenTheEngineForwardsOutsideNames(t *testing.T) {
	for _, row := range []struct {
		name, engine, egressImage string
		warns                     bool
	}{
		{"unfixed engine", "24.0.7", "spool-egress", true},
		{"fixed engine", "25.0.5", "spool-egress", false},
		{"no wall", "24.0.7", "", false},
	} {
		t.Run(row.name, func(t *testing.T) {
			dockerReporting(t, row.engine)
			hub := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--egress-image", row.egressImage)
			// the hub is listening, so its whole boot is in the log
			log := hub.log()
			if got := strings.Contains(log, engineDNSWarning); got != row.warns {
				t.Fatalf("engine %s warned = %v, want %v:\n%s", row.engine, got, row.warns, log)
			}
			if row.warns && !strings.Contains(log, "engine="+row.engine) {
				t.Errorf("the warning does not name engine %s:\n%s", row.engine, log)
			}
		})
	}
}

// A hub on an engine older than 28 says at boot that a docker loop can
// connect to this machine's own services past the proxy, and still starts
// (#2093). One on a later engine, or with no wall to pass, says nothing of
// it. Serial, as the test above is.
func TestTheHubWarnsWhenALoopCanReachTheHost(t *testing.T) {
	for _, row := range []struct {
		name, engine, egressImage string
		warns                     bool
	}{
		{"older engine", "27.5.1", "spool-egress", true},
		{"engine with the isolated mode", "28.0.0", "spool-egress", false},
		{"no wall", "27.5.1", "", false},
	} {
		t.Run(row.name, func(t *testing.T) {
			dockerReporting(t, row.engine)
			hub := startServerArgs(t, t.TempDir(), "--runtime", "bare", "--egress-image", row.egressImage)
			log := hub.log()
			if got := strings.Contains(log, hostReachWarning); got != row.warns {
				t.Fatalf("engine %s warned = %v, want %v:\n%s", row.engine, got, row.warns, log)
			}
		})
	}
}

// A hub's start isolates the networks of the wall only when the hub has a
// docker loop. One without leaves them alone: they may be another hub's on
// the same docker, whose loops it would cut off and whose proxy it would
// hand its own hosts (#2093, ADR-0028). Serial, as the test above is.
func TestOnlyAHubWithADockerLoopIsolatesNetworksAtItsStart(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	dockerReporting(t, "28.0.0")
	fake, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(fake)
	if err != nil {
		t.Fatal(err)
	}
	recording := strings.Replace(string(script), "#!/bin/sh\n", "#!/bin/sh\necho \"$*\" >>"+calls+"\n", 1)
	if err := os.WriteFile(fake, []byte(recording), 0o755); err != nil {
		t.Fatal(err)
	}
	// the start's first look for loop networks; no wake on this docker gets
	// as far as one
	looked := func() bool {
		log, err := os.ReadFile(calls)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(log), "network ls ")
	}
	dataDir := t.TempDir()
	args := []string{"--runtime", "bare", "--egress-image", "spool-egress"}

	hub := startServerArgs(t, dataDir, args...)
	hub.createLoop("hostloop", nil)
	hub.stop()
	hub = startServerArgs(t, dataDir, args...)
	// a whole turn, so a look begun at the start is in the log by now
	hub.message("hostloop", "hello")
	hub.waitTurn("hostloop", 30*time.Second, func(tn turn) bool { return tn.Trigger == "message" })
	if looked() {
		t.Fatal("a hub with no docker loop looked for networks to isolate")
	}
	hub.createLoop("contained", map[string]any{"runtime": "docker"})
	hub.stop()
	if looked() {
		t.Fatal("something but a hub's start looked for loop networks, so this test shows nothing")
	}

	startServerArgs(t, dataDir, args...)
	deadline := time.Now().Add(20 * time.Second)
	for !looked() {
		if time.Now().After(deadline) {
			t.Fatal("a hub with a docker loop never looked for networks to isolate")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
