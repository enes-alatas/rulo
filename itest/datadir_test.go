//go:build integration

package itest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/datadir"
)

// The unit tests pin what Secure does; this pins that startup actually calls
// it. A data directory left over from an older build, world-readable with a
// database full of bot tokens in it, is private by the time the server is
// answering — and the loop homes underneath it are unreachable to other
// accounts because the directory above them denies traversal (#149).
func TestServerTightensItsDataDir(t *testing.T) {
	t.Parallel()
	dataDir := filepath.Join(t.TempDir(), "spool")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dataDir, "server.log")
	if err := os.WriteFile(log, []byte("a leaked bot token used to live here"), 0o644); err != nil {
		t.Fatal(err)
	}

	startServer(t, dataDir)

	// The database is the interesting one: it does not exist when the server
	// starts, so its mode is the one sqlite gave it under the ambient umask.
	for _, tc := range []struct {
		path string
		want os.FileMode
	}{
		{dataDir, 0o700},
		{log, 0o600},
		{datadir.DBPath(dataDir), 0o600},
		{datadir.DBPath(dataDir) + "-wal", 0o600},
		{filepath.Join(dataDir, "hub.key"), 0o600},
	} {
		info, err := os.Stat(tc.path)
		if err != nil {
			t.Fatalf("stat %s: %v", tc.path, err)
		}
		if got := info.Mode().Perm(); got != tc.want {
			t.Errorf("%s mode = %#o, want %#o", filepath.Base(tc.path), got, tc.want)
		}
	}
}

// A hub made before the rename keeps its fleet (ADR-0074): with only
// ~/.spool/spool.db on the machine and no --data-dir, the new build opens
// that database where it is, every loop and turn still there, and says which
// directory it took. Nothing named rulo is made beside it. The database is
// sealed under the key the first start minted, so the start getting as far
// as serving is also the key check passing.
func TestAHubFromBeforeTheRenameKeepsItsFleet(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	legacy := filepath.Join(home, ".spool")
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}

	hub := startServer(t, legacy)
	hub.createLoop("keeper", nil)
	hub.message("keeper", "before the rename")
	before := hub.waitTurn("keeper", firstTurnWait, func(turn) bool { return true })
	hub.stop()
	// what a v0.9 hub leaves: the same database under the old name
	for _, suffix := range []string{"", "-wal", "-shm"} {
		err := os.Rename(filepath.Join(legacy, datadir.DBName+suffix), filepath.Join(legacy, "spool.db"+suffix))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}

	hub = startServerHome(t, home, legacy)
	if turns := hub.turns("keeper"); !slices.ContainsFunc(turns, func(tn turn) bool { return tn.ID == before.ID }) {
		t.Errorf("the loop's turn from before the rename is gone: %+v", turns)
	}
	for _, want := range []string{"data directory chosen", legacy, filepath.Join(legacy, "spool.db")} {
		if !strings.Contains(hub.log(), want) {
			t.Errorf("the hub's log never says %q:\n%s", want, hub.log())
		}
	}
	for _, made := range []string{filepath.Join(home, ".rulo"), filepath.Join(legacy, datadir.DBName)} {
		if _, err := os.Stat(made); !os.IsNotExist(err) {
			t.Errorf("the hub made %s beside the old fleet: %v", made, err)
		}
	}
}

// A fresh machine gets the new names and nothing named spool. The harness
// makes ~/.rulo for its own files first; with no ~/.spool that is the same
// choice as an empty home, and Secure making the directory is unit-tested.
func TestAFreshHubTakesTheNewNames(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dataDir := filepath.Join(home, ".rulo")

	startServerHome(t, home, dataDir)
	if _, err := os.Stat(filepath.Join(dataDir, datadir.DBName)); err != nil {
		t.Errorf("no %s in the default data directory: %v", datadir.DBName, err)
	}
	for _, old := range []string{filepath.Join(home, ".spool"), filepath.Join(dataDir, "spool.db")} {
		if _, err := os.Stat(old); !os.IsNotExist(err) {
			t.Errorf("a fresh hub made %s: %v", old, err)
		}
	}
}

// With both directories there, the new one wins and the log says the old
// one was passed over, so an operator whose fleet seems gone knows where it
// is.
func TestAHubWithBothDataDirsTakesTheNewOne(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	legacy := filepath.Join(home, ".spool")
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(home, ".rulo")

	hub := startServerHome(t, home, dataDir)
	if _, err := os.Stat(filepath.Join(dataDir, datadir.DBName)); err != nil {
		t.Errorf("the hub did not open %s in the new directory: %v", datadir.DBName, err)
	}
	if entries, _ := os.ReadDir(legacy); len(entries) != 0 {
		t.Errorf("the hub wrote into the old directory: %v", entries)
	}
	for _, want := range []string{"data directory chosen", legacy + " is there too"} {
		if !strings.Contains(hub.log(), want) {
			t.Errorf("the hub's log never says %q:\n%s", want, hub.log())
		}
	}
}

// A data directory holding both databases is refused: either could be an
// empty one beside the fleet, a stray rulo.db beside a v0.9 fleet's
// spool.db as #1885's trial upgrade met, and an empty fleet starts
// healthy. The hub names both files, exits before it mints a token or
// opens either, and leaves both as they were.
func TestAHubWithBothDatabasesRefusesToStart(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	dataDir := t.TempDir()
	for _, name := range []string{"spool.db", datadir.DBName} {
		if err := os.WriteFile(filepath.Join(dataDir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(root, "bin", "rulo"),
		"--listen", "127.0.0.1:0", "--mcp-listen", "127.0.0.1:0", "--runtime", "bare",
		"--data-dir", dataDir, "--claude-bin", filepath.Join(root, "bin", "fakeclaude"),
		"--langfuse-env", filepath.Join(dataDir, "no-langfuse.env"))
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "CLAUDE_CONFIG_DIR="+filepath.Join(t.TempDir(), "claude-config"))
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("the hub kept running on a data directory holding both databases:\n%s", out)
	}
	if err == nil || !strings.Contains(string(out), "two hub databases") {
		t.Fatalf("the hub exited %v; want a refusal naming both databases:\n%s", err, out)
	}
	if strings.Contains(string(out), "Operator token") || strings.Contains(string(out), "listening") {
		t.Errorf("the refused hub minted a token or served:\n%s", out)
	}
	for _, name := range []string{"spool.db", datadir.DBName} {
		if info, err := os.Stat(filepath.Join(dataDir, name)); err != nil || info.Size() != 0 {
			t.Errorf("%s was touched: %v", name, err)
		}
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, []string{datadir.DBName, "spool.db"}) {
		t.Errorf("the refused hub wrote into the data directory: %v", names)
	}
}
