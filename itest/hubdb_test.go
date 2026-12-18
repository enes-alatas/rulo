//go:build integration

package itest

import (
	"database/sql"
	"strings"

	"github.com/enes-alatas/rulo/internal/datadir"

	_ "modernc.org/sqlite"
)

// hubBusyTimeout is the hub's own busy_timeout (internal/store/sqlite), so
// a test waits for the hub's write lock as long as the hub would.
const hubBusyTimeout = "_pragma=busy_timeout(5000)"

// openHubDB opens the hub's database in dataDir for a test that reaches past
// the API, as the only way an itest does (#1956). The hub may be running and
// writing, and a connection with no busy timeout fails SQLITE_BUSY at once
// whenever the hub holds the lock, so every one this opens waits for it.
// params adds query parameters, such as "mode=ro".
func openHubDB(dataDir string, params ...string) (*sql.DB, error) {
	query := append([]string{hubBusyTimeout}, params...)
	return sql.Open("sqlite", "file:"+datadir.DBPath(dataDir)+"?"+strings.Join(query, "&"))
}
