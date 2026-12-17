// Package sqlitetest opens a fresh store for a test without migrating one:
// it migrates a template database once per test binary and gives each test
// a copy of it (issue 1962). Every migration through the pure-Go SQLite is
// most of a store test's time, and under -race most of the race check's.
package sqlitetest

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/enes-alatas/rulo/internal/store/sqlite"
)

// databaseFile is the name each copy is written under in its directory.
const databaseFile = "test.db"

var (
	templateOnce  sync.Once
	templateFiles map[string][]byte
	templateErr   error
)

// Open opens a database of its own in dir, which a test gets from
// t.TempDir(): a copy of the migrated template and its hub key, opened as
// Open opens any database. No two copies share a file, so a test still
// sees only what it writes.
func Open(dir string) (*sqlite.DB, error) {
	templateOnce.Do(func() { templateFiles, templateErr = migrateTemplate() })
	if templateErr != nil {
		return nil, templateErr
	}
	for name, content := range templateFiles {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			return nil, err
		}
	}
	return sqlite.Open(filepath.Join(dir, databaseFile))
}

// migrateTemplate migrates a database in a directory of its own, closes it
// so the WAL is folded into the file, and keeps the directory's files in
// memory, the database and the hub key it is sealed under, so no template
// is left on disk once the binary exits.
func migrateTemplate() (map[string][]byte, error) {
	dir, err := os.MkdirTemp("", "sqlitetest-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	database, err := sqlite.Open(filepath.Join(dir, databaseFile))
	if err != nil {
		return nil, err
	}
	if err := database.Close(); err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, name := range []string{databaseFile, sqlite.KeyFile} {
		content, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		files[name] = content
	}
	return files, nil
}
