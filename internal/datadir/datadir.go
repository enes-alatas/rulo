// Package datadir owns Rulo's data directory: where it is, what the
// database in it is called, and the file permissions on it.
//
// Everything Rulo keeps lives under one directory: the database, with bot
// tokens and injected secrets in it; the loop homes, with transcripts and
// checked-out repositories; the worktrees. A default umask creates that
// directory world-readable, which on a shared host means every other local
// account can read a working bot token without going near Rulo (#149).
package datadir

import (
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
)

// DirMode and FileMode are what Rulo's own data should be: reachable by the
// account that runs the server, by nobody else.
const (
	DirMode  fs.FileMode = 0o700
	FileMode fs.FileMode = 0o600
)

// ownedFiles are the entries directly under the data directory that Rulo
// writes and that carry secrets. The two sidecars are the right ones because
// sqlite.Open asks for journal_mode(WAL); a different journal mode would
// leave a different file next to the database, so that pragma and this list
// have to move together.
//
// server.log is the exception: Rulo writes to stderr and the operator
// redirects it, so its mode comes from their umask rather than from us — but
// it is where the tokens surfaced in the incident, and covering it costs one
// line here.
//
// A data directory holds one database, under either name (see DBPath); both
// are listed so the one it has is covered.
var ownedFiles = []string{
	"hub.key",
	DBName,
	DBName + "-wal",
	DBName + "-shm",
	legacyDBName, // until 1.1 (ADR-0074)
	legacyDBName + "-wal",
	legacyDBName + "-shm",
	"server.log",
}

// DBName is the hub's database, a file in the data directory.
const DBName = "rulo.db"

// legacyDBName is the database every hub made before the rename. A hub that
// has one keeps it: nothing renames a live database.
//
// until 1.1 (ADR-0074)
const legacyDBName = "spool.db"

// DBPath is the database a hub with data directory dir opens: DBName, or
// the pre-rename name when only that one is there (ADR-0074). SQLite keeps
// its -wal and -shm files beside the one opened, so they follow it. A
// directory holding both is refused by OneDB, which every opener checks
// first.
func DBPath(dir string) string {
	path := filepath.Join(dir, DBName)
	if _, err := os.Lstat(path); err == nil || !os.IsNotExist(err) {
		return path
	}
	// until 1.1 (ADR-0074)
	if legacy := filepath.Join(dir, legacyDBName); isFile(legacy) {
		return legacy
	}
	return path
}

// OneDB refuses a data directory that holds a database under both names.
// Which of the two is the fleet is a guess either way: a stray rulo.db
// beside a fleet's spool.db, or an empty spool.db a pre-rename build made
// beside a fleet's rulo.db. A wrong guess starts a healthy, empty fleet, so
// only the operator chooses, by moving the other one aside (#1885).
//
// until 1.1 (ADR-0074)
func OneDB(dir string) error {
	path := filepath.Join(dir, DBName)
	legacy := filepath.Join(dir, legacyDBName)
	if _, err := os.Lstat(path); os.IsNotExist(err) || !isFile(legacy) {
		return nil
	}
	return fmt.Errorf("%s holds two hub databases, %s and %s, and which one is the fleet is not for Rulo to guess: "+
		"move the one that isn't aside, with its -wal and -shm files, then try again", dir, DBName, legacyDBName)
}

// Default is the data directory a hub uses when none is named: ~/.rulo, or
// ~/.spool when only that one exists, so a hub made before the rename starts
// on its own fleet rather than an empty one (ADR-0074). Note is what to log
// about the choice, empty when there is only the one directory.
func Default() (dir, note string) {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	dir = filepath.Join(home, ".rulo")
	legacy := filepath.Join(home, ".spool") // until 1.1 (ADR-0074)
	switch {
	case !isDir(legacy):
		return dir, ""
	case isDir(dir):
		return dir, legacy + " is there too and is not read; name it with --data-dir to run the fleet in it"
	default:
		return legacy, "the data directory from before the rename; it is read until 1.1, and nothing moves it"
	}
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// Secure creates the data directory private and narrows it, and the files
// Rulo owns inside it, if a previous run or a wider umask left them readable
// to others.
//
// The directory mode is the load-bearing half. Denying traversal to everyone
// else covers what is nested under it — loop homes, transcripts, worktrees —
// without walking a tree that holds whole checkouts on every startup, and
// without fighting the modes git wants inside them.
func Secure(dir string, log *slog.Logger) error {
	if err := os.MkdirAll(dir, DirMode); err != nil {
		return fmt.Errorf("data dir: %w", err)
	}
	// The directory is the half that has to succeed: if the data directory cannot be
	// made private, nothing under it is safe and starting anyway would be a
	// lie about where the secrets are.
	if err := tighten(dir, DirMode, log); err != nil {
		return err
	}
	for _, name := range ownedFiles {
		if err := tighten(filepath.Join(dir, name), FileMode, log); err != nil {
			// A file inside a directory that is already private is reachable
			// by nobody new, so refusing to start over it buys nothing — and
			// server.log is not ours to chmod. One `sudo spool` in a box's
			// history leaves it root-owned; that must not kill every later
			// start.
			log.Warn("could not tighten permissions on the hub's data", "err", err)
		}
	}
	return nil
}

// tighten clears any permission bit outside want, leaving a mode that is
// already at least as narrow alone. A missing path is not a problem: the file
// is one Rulo has not written yet, and it will be created with the right
// mode.
func tighten(path string, want fs.FileMode, log *slog.Logger) error {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", filepath.Base(path), err)
	}
	was := info.Mode().Perm()
	narrowed := was & want
	if narrowed == was {
		return nil
	}
	if err := os.Chmod(path, narrowed); err != nil {
		return fmt.Errorf("chmod %s: %w", filepath.Base(path), err)
	}
	log.Warn("tightened permissions on the hub's data",
		"path", path, "was", fmt.Sprintf("%#o", was), "now", fmt.Sprintf("%#o", narrowed))
	return nil
}
