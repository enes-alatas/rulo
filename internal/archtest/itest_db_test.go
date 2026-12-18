package archtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestItestOpensTheHubDatabaseOneWay holds tier 2 to opening the hub's
// database through openHubDB alone (itest/hubdb_test.go), which gives every
// connection the hub's busy timeout. A direct sql.Open has none, so a write
// while the running hub holds the lock fails SQLITE_BUSY at once, and the
// test flakes (#1956). sqlite.Open, the hub's own open, sets the timeout
// itself and is not matched.
func TestItestOpensTheHubDatabaseOneWay(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(root, "itest", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no itest files found: the check reads nothing")
	}
	for _, file := range files {
		if filepath.Base(file) == "hubdb_test.go" {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for number, line := range strings.Split(string(source), "\n") {
			if strings.Contains(line, "sql.Open(") {
				t.Errorf("itest/%s:%d opens a database with sql.Open: use openHubDB, which waits for the hub's lock (#1956)",
					filepath.Base(file), number+1)
			}
		}
	}
}
