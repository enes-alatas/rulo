//go:build integration

package itest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/enes-alatas/spool/internal/datadir"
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

// A data directory holding both databases opens the new one, and the log
// names the old one it left, so a fleet that looks fresh has its reason on
// record.
func TestAHubWithBothDatabasesSaysWhichItLeft(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	legacyDB := filepath.Join(dataDir, "spool.db")
	if err := os.WriteFile(legacyDB, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, datadir.DBName), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	hub := startServer(t, dataDir)
	for _, want := range []string{"database chosen", legacyDB + " is there too"} {
		if !strings.Contains(hub.log(), want) {
			t.Errorf("the hub's log never says %q:\n%s", want, hub.log())
		}
	}
}
