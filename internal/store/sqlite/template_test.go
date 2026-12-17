package sqlite

import (
	"os"
	"path/filepath"
	"sync"
)

// The package's own tests can't import sqlitetest, which imports this
// package, so openCopy is its Open over the same template scheme: one
// migration per test binary, a copy of it for each test (issue 1962).
var (
	templateOnce  sync.Once
	templateFiles map[string][]byte
	templateErr   error
)

// openCopy opens a database of its own in dir, a copy of the migrated
// template and its hub key, as Open opens any database.
func openCopy(dir string) (*DB, error) {
	templateOnce.Do(func() { templateFiles, templateErr = migrateTemplate() })
	if templateErr != nil {
		return nil, templateErr
	}
	for name, content := range templateFiles {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			return nil, err
		}
	}
	return Open(filepath.Join(dir, "test.db"))
}

// migrateTemplate migrates a database in a directory of its own, closes it
// so the WAL is folded into the file, and keeps the database and its hub
// key in memory, so no template is left on disk.
func migrateTemplate() (map[string][]byte, error) {
	dir, err := os.MkdirTemp("", "sqlite-template-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	database, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		return nil, err
	}
	if err := database.Close(); err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, name := range []string{"test.db", KeyFile} {
		content, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		files[name] = content
	}
	return files, nil
}
