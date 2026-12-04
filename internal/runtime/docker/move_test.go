package docker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/enes-alatas/spool/internal/runtime"
)

// The wall is named for the product whichever name its image has, and a
// suffix after the product's name still gives a test suite a wall of its
// own (ADR-0074).
func TestTheWallIsNamedForTheProduct(t *testing.T) {
	for _, tc := range []struct{ image, wall, legacy string }{
		{"spool-egress", "rulo-egress", "spool-egress"},
		{"rulo-egress", "rulo-egress", "spool-egress"},
		{"spool-egress:v0.9.0", "rulo-egress", "spool-egress"},
		{"ghcr.io/enes-alatas/spool-egress@sha256:2222", "rulo-egress", "spool-egress"},
		{"spool-egress-itest", "rulo-egress-itest", "spool-egress-itest"},
		{"rulo-egress-itest-docker", "rulo-egress-itest-docker", "spool-egress-itest-docker"},
		{"localhost:5000/acme/door:2", "rulo-egress-door", "door"},
		{"spool-egressive", "rulo-egress-spool-egressive", "spool-egressive"},
	} {
		if got := wallName(tc.image); got != tc.wall {
			t.Errorf("wallName(%s) = %s, want %s", tc.image, got, tc.wall)
		}
		if got := legacyWallName(tc.image); got != tc.legacy {
			t.Errorf("legacyWallName(%s) = %s, want %s", tc.image, got, tc.legacy)
		}
	}
}

// moveDocker is a docker on which loop l1 has its volume from before the
// rename, spool-ws-l1, the new one too when newExists, and no workstation,
// until one is made, which then runs on the volume the hub made it on. The
// home's copy exits moveExit. Egress is left open. It returns the CLI and
// the file it logs each call's argv to.
func moveDocker(t *testing.T, moveExit int, newExists bool) (bin, calls string) {
	t.Helper()
	dir := t.TempDir()
	bin, calls = filepath.Join(dir, "docker"), filepath.Join(dir, "calls")
	made := filepath.Join(dir, "made")
	newVolume := ""
	if newExists {
		newVolume = "'volume inspect '*rulo-ws-l1) echo rulo-ws-l1 ;;\n"
	}
	script := "#!/bin/sh\ncat >/dev/null\necho \"$*\" >>" + calls + "\n" +
		"case \"$*\" in\n" +
		"'volume inspect '*spool-ws-l1) echo spool-ws-l1 ;;\n" + newVolume +
		"'volume inspect '*) echo 'Error response from daemon: get rulo-ws-l1: no such volume' >&2; exit 1 ;;\n" +
		"'run --pull=never --rm --name rulo-move-'*) exit " + strconv.Itoa(moveExit) + " ;;\n" +
		"'run --pull=never --detach '*) echo \"$*\" | sed 's/.*--volume \\([^:]*\\):.*/\\1/' >" + made + " ;;\n" +
		"*'{{.Id}}'*) echo sha256:1 ;;\n" +
		"*'.State'*rulo-ws-l1) [ -f " + made + " ] || { echo 'Error: No such object' >&2; exit 1; }\n" +
		"  echo '{\"State\":{\"Running\":true},\"Image\":\"sha256:1\",\"Labels\":{\"" + labelPrefix + postureKey + "\":\"" +
		workstationPosture([]string{"--add-host", "host.docker.internal:host-gateway"}) +
		"\"},\"Mounts\":[{\"Name\":\"'$(cat " + made + ")'\",\"Destination\":\"/home/loop\"}]}' ;;\n" +
		"*'.State'*) echo 'Error: No such object' >&2; exit 1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, calls
}

// A home the disk can't hold a copy of stays on its old volume, and the
// workstation runs there. The hub doesn't try again at every wake, only
// once a hub run: a new run moves it once the disk has room.
func TestAHomeThatCannotMoveStaysOnItsOldVolume(t *testing.T) {
	bin, calls := moveDocker(t, moveNoRoom, false)
	spec := runtime.Spec{LoopID: "l1", LoopName: "terra"}
	rt := New(Options{Bin: bin, DefaultImage: "spool-workstation"})
	for range 2 {
		if err := rt.Ensure(context.Background(), spec); err != nil {
			t.Fatal(err)
		}
	}
	log := readCalls(t, calls)
	if copies := countPrefix(log, "run --pull=never --rm --name rulo-move-l1"); copies != 1 {
		t.Errorf("tried the copy %d times in one hub run, want once; docker was called with:\n%s", copies, strings.Join(log, "\n"))
	}
	if made := countPrefix(log, "run --pull=never --detach --init --name rulo-ws-l1 --restart unless-stopped --volume spool-ws-l1:/home/loop"); made != 1 {
		t.Fatalf("made the workstation on spool-ws-l1 %d times, want once; docker was called with:\n%s", made, strings.Join(log, "\n"))
	}
	if callIndex(log, "volume rm") >= 0 {
		t.Errorf("a volume was removed; docker was called with:\n%s", strings.Join(log, "\n"))
	}

	// the next hub run tries again, and the home moves
	if err := os.WriteFile(bin, []byte(strings.Replace(mustRead(t, bin), "exit "+strconv.Itoa(moveNoRoom), "exit 0", 1)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := New(Options{Bin: bin, DefaultImage: "spool-workstation"}).Ensure(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	log = readCalls(t, calls)
	if callIndex(log, "rm --force rulo-ws-l1") < 0 ||
		callIndex(log, "run --pull=never --detach --init --name rulo-ws-l1 --restart unless-stopped --volume rulo-ws-l1:/home/loop") < 0 {
		t.Errorf("the next hub run left the home on its old volume; docker was called with:\n%s", strings.Join(log, "\n"))
	}
}

// A copy that fails for any other reason leaves the loop on its old volume
// too, and removes the copy's container, which a killed client leaves
// running (ADR-0018).
func TestAFailedCopyLeavesTheOldVolume(t *testing.T) {
	bin, calls := moveDocker(t, 1, false)
	if err := New(Options{Bin: bin, DefaultImage: "spool-workstation"}).Ensure(context.Background(), runtime.Spec{LoopID: "l1", LoopName: "terra"}); err != nil {
		t.Fatal(err)
	}
	log := readCalls(t, calls)
	copied := callIndex(log, "run --pull=never --rm --name rulo-move-l1")
	if copied < 0 || callIndex(log[copied:], "rm --force rulo-move-l1") < 0 {
		t.Errorf("the copy's container was not removed after it failed; docker was called with:\n%s", strings.Join(log, "\n"))
	}
	if callIndex(log, "run --pull=never --detach --init --name rulo-ws-l1 --restart unless-stopped --volume spool-ws-l1:/home/loop") < 0 {
		t.Errorf("the workstation was not made on its old volume; docker was called with:\n%s", strings.Join(log, "\n"))
	}
}

// Beside a new volume that may hold the moved home, a helper docker could
// not run (125), or whose client timed out, says nothing about which home
// is current: the old volume may be a stale snapshot from before the move.
// The wake fails, and no workstation is made on the old volume. A script
// that ran and answered got past the marker check, so the home never
// moved, and the old volume is current.
func TestAHelperThatNeverRanKeepsAMovedHomeOffItsOldVolume(t *testing.T) {
	for _, tc := range []struct {
		name     string
		moveExit int
		fails    bool
	}{
		{"daemon refused the helper", 125, true},
		{"script failed", 1, false},
		{"no room", moveNoRoom, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, calls := moveDocker(t, tc.moveExit, true)
			err := New(Options{Bin: bin, DefaultImage: "spool-workstation"}).Ensure(context.Background(), runtime.Spec{LoopID: "l1", LoopName: "terra"})
			if (err != nil) != tc.fails {
				t.Fatalf("Ensure = %v, want an error: %v", err, tc.fails)
			}
			log := readCalls(t, calls)
			onOld := callIndex(log, "run --pull=never --detach --init --name rulo-ws-l1 --restart unless-stopped --volume spool-ws-l1:/home/loop") >= 0
			if onOld == tc.fails {
				t.Errorf("made on the old volume = %v; docker was called with:\n%s", onOld, strings.Join(log, "\n"))
			}
			if callIndex(log, "volume create") >= 0 {
				t.Errorf("the new volume was made again; docker was called with:\n%s", strings.Join(log, "\n"))
			}
		})
	}
}

// The move script, run on two directories: it copies the home with its
// owners and modes, moves .spool/files to .rulo/files leaving a link,
// drops the stale MCP config, and marks the copy complete. A complete copy
// is left alone, and one cut short is cleared and made again.
func TestTheMoveScriptCopiesTheHome(t *testing.T) {
	if goruntime.GOOS != "linux" {
		t.Skip("the script runs in a linux workstation, with GNU stat")
	}
	dir := t.TempDir()
	from, to := filepath.Join(dir, "from"), filepath.Join(dir, "to")
	for _, file := range []struct{ name, body string }{
		{"work/notes.md", "kept"},
		{".spool/files/in/a.png", "image"},
		{".spool-mcp.json", "synthetic-config"},
		{".rulo-mcp.json", "synthetic-config"},
		{".claude/projects/p.jsonl", "{}"},
	} {
		writeTestFile(t, filepath.Join(from, file.name), file.body)
	}
	if err := os.Chmod(filepath.Join(from, "work/notes.md"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(to, "partial"), "cut short")
	writeTestFile(t, filepath.Join(to, ".partial"), "cut short")
	writeTestFile(t, filepath.Join(from, ".rulo/files/new.txt"), "given after a failed move")
	run := func() {
		t.Helper()
		script := strings.NewReplacer("/from", from, "/to", to).Replace(moveScript)
		if out, err := exec.Command("sh", "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("move script: %v\n%s", err, out)
		}
	}
	run()
	for name, want := range map[string]string{
		"work/notes.md":            "kept",
		".rulo/files/in/a.png":     "image",
		".spool/files/in/a.png":    "image", // the path past envelopes quote
		".claude/projects/p.jsonl": "{}",
		".rulo-mcp.json":           "synthetic-config",
		".rulo/files/new.txt":      "given after a failed move",
	} {
		if got, err := os.ReadFile(filepath.Join(to, name)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
	if info, err := os.Stat(filepath.Join(to, "work/notes.md")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the copy lost a file's mode: %v, %v", info, err)
	}
	if link, err := os.Readlink(filepath.Join(to, ".spool/files")); err != nil || link != "../.rulo/files" {
		t.Errorf(".spool/files is %q, %v; want a link to ../.rulo/files", link, err)
	}
	for _, gone := range []string{".spool-mcp.json", "partial", ".partial", ".rulo/files/files"} {
		if _, err := os.Lstat(filepath.Join(to, gone)); !os.IsNotExist(err) {
			t.Errorf("%s is still in the copy: %v", gone, err)
		}
	}
	if _, err := os.Stat(filepath.Join(to, homeCopiedMarker)); err != nil {
		t.Fatalf("the copy is not marked complete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(from, ".spool/files/in/a.png")); err != nil {
		t.Errorf("the old home was changed: %v", err)
	}

	// a complete copy is left as it is
	writeTestFile(t, filepath.Join(to, "work/since.md"), "written after the move")
	run()
	if _, err := os.Stat(filepath.Join(to, "work/since.md")); err != nil {
		t.Errorf("a complete copy was copied again: %v", err)
	}
}

// The script says the disk is short with the status moveHome reads as
// that.
func TestTheMoveScriptExitsNoRoomWithMoveNoRoom(t *testing.T) {
	if !strings.Contains(moveScript, "\texit "+strconv.Itoa(moveNoRoom)+"\n") {
		t.Errorf("moveScript does not exit %d when the disk is short:\n%s", moveNoRoom, moveScript)
	}
}

// With the wall named for the product, a workstation made behind it
// leaves the wall a hub before the rename put it behind: its old loop
// network goes, and the old proxy and wall go once no loop network of
// theirs is left. An old proxy the hub's start already removed is no
// error.
func TestAMovedWorkstationLeavesTheOldWall(t *testing.T) {
	for _, tc := range []struct {
		name          string
		networksLeft  string
		disconnectErr string
		wallRemoved   bool
	}{
		{"last loop", "", "", true},
		{"other loops left", "spool-egress-loop-other", "", false},
		// docker's name filter matches anywhere in a name
		{"only a lookalike left", "acme-spool-egress-loop-other", "", true},
		{"old proxy already removed", "", "Error response from daemon: endpoint spool-egress-proxy not found", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin, calls := filepath.Join(dir, "docker"), filepath.Join(dir, "calls")
			disconnect := ":"
			if tc.disconnectErr != "" {
				disconnect = "echo '" + tc.disconnectErr + "' >&2; exit 1"
			}
			script := "#!/bin/sh\ncat >/dev/null\necho \"$*\" >>" + calls + "\n" +
				"case \"$*\" in\n" +
				"'network ls '*) echo '" + tc.networksLeft + "' ;;\n" +
				"'network disconnect '*) " + disconnect + " ;;\n" +
				"esac\n"
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			New(Options{Bin: bin, EgressImage: "spool-egress"}).leaveLegacyWall(context.Background(), "l1")
			log := readCalls(t, calls)
			detached := callIndex(log, "network disconnect --force spool-egress-loop-l1 spool-egress-proxy")
			removed := callIndex(log, "network rm spool-egress-loop-l1")
			if detached < 0 || removed < detached {
				t.Errorf("the loop's old network was not taken down; docker was called with:\n%s", strings.Join(log, "\n"))
			}
			wallGone := callIndex(log, "rm --force spool-egress-proxy") >= 0 && callIndex(log, "network rm spool-egress") >= 0
			if wallGone != tc.wallRemoved {
				t.Errorf("old proxy and wall removed = %v, want %v; docker was called with:\n%s", wallGone, tc.wallRemoved, strings.Join(log, "\n"))
			}
			for _, call := range log {
				if strings.Contains(call, "rulo-egress") {
					t.Errorf("leaving the old wall touched the new one: %s", call)
				}
			}
		})
	}
}

// The hub's start removes the old wall's proxy while workstations are
// still behind it, on their old loop networks: nothing updates its
// allowlist any more, so they go without a way out until their loops wake
// (ADR-0074). The loop networks and the workstations are left alone, and a
// host with no daemon is asked nothing more.
func TestTheHubsStartRemovesTheOldProxy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version string
		removed bool
	}{
		{"daemon up", "echo 27.0.0", true},
		{"no daemon", "echo 'Cannot connect to the Docker daemon' >&2; exit 1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin, calls := filepath.Join(dir, "docker"), filepath.Join(dir, "calls")
			script := "#!/bin/sh\ncat >/dev/null\necho \"$*\" >>" + calls + "\n" +
				"case \"$*\" in\n" +
				"version*) " + tc.version + " ;;\n" +
				"esac\n"
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			New(Options{Bin: bin, DefaultImage: "spool-workstation", EgressImage: "spool-egress"}).RetireLegacyProxy(context.Background())
			log := readCalls(t, calls)
			if removed := callIndex(log, "rm --force spool-egress-proxy") >= 0; removed != tc.removed {
				t.Errorf("old proxy removed = %v, want %v; docker was called with:\n%s", removed, tc.removed, strings.Join(log, "\n"))
			}
			for _, call := range log {
				if strings.HasPrefix(call, "network ") || strings.Contains(call, "-ws-") {
					t.Errorf("the hub's start touched a loop network or a workstation: %s", call)
				}
			}
		})
	}
}

// A host that runs rulo-egress now still takes down the wall its v0.9 hub
// named spool-egress: the old wall's name is the one the old hub gave the
// product's image, whichever name this host runs.
func TestAHostOnRuloEgressLeavesTheSpoolEgressWall(t *testing.T) {
	dir := t.TempDir()
	bin, calls := filepath.Join(dir, "docker"), filepath.Join(dir, "calls")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$*\" >>"+calls+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rt := New(Options{Bin: bin, EgressImage: "rulo-egress"})
	rt.RetireLegacyProxy(context.Background())
	rt.leaveLegacyWall(context.Background(), "l1")
	log := readCalls(t, calls)
	for _, want := range []string{"rm --force spool-egress-proxy", "network rm spool-egress-loop-l1", "network rm spool-egress"} {
		if callIndex(log, want) < 0 {
			t.Errorf("no %q; docker was called with:\n%s", want, strings.Join(log, "\n"))
		}
	}
}

func countPrefix(log []string, prefix string) int {
	count := 0
	for _, call := range log {
		if strings.HasPrefix(call, prefix) {
			count++
		}
	}
	return count
}

func mustRead(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeTestFile(t *testing.T, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
