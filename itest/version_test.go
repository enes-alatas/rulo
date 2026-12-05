//go:build integration

package itest

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type versionView struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
	BuiltAt string `json:"built_at"`
	Go      string `json:"go"`
}

// TestVersionEndpointNamesTheBuild: the running binary can say which Spool it
// is, so a bug report and a "runtime update warranted" ping name the same
// build (#222). The suite runs the binary `make server` produced, so the
// linker's values are the ones under test; a build that lost them would still
// answer, with the fallback shape, and the assertions below hold either way.
func TestVersionEndpointNamesTheBuild(t *testing.T) {
	t.Parallel()
	srv := startServer(t, t.TempDir())

	var got versionView
	srv.mustJSON("GET", "/api/version", nil, &got)

	if got.Version == "" {
		t.Error("version is empty: the binary cannot say which Spool it is")
	}
	if got.Go != runtime.Version() {
		t.Errorf("go = %q, want %q — the suite and the server are one build", got.Go, runtime.Version())
	}
	if strings.Contains(got.Version, " ") {
		t.Errorf("version %q has a space in it; it is one token", got.Version)
	}
}

// TestVersionFlagAndEndpointAgree: two readers of one fact. --version is what
// an operator at a terminal asks, /api/version is what the control room asks,
// and they must not be able to disagree.
func TestVersionFlagAndEndpointAgree(t *testing.T) {
	t.Parallel()
	srv := startServer(t, t.TempDir())

	var served versionView
	srv.mustJSON("GET", "/api/version", nil, &served)

	out, err := exec.Command(filepath.Join(repoRoot(t), "bin", "rulo"), "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("rulo --version: %v (%s)", err, out)
	}
	line := strings.TrimSpace(string(out))
	if !strings.HasPrefix(line, "rulo ") {
		t.Fatalf("--version prints %q, which does not name the program", line)
	}
	for _, field := range []string{served.Version, served.Commit, served.BuiltAt, served.Go} {
		if field == "" {
			continue // a fallback build legitimately has nothing to say here
		}
		if !strings.Contains(line, field) {
			t.Errorf("--version prints %q, which omits %q that /api/version serves", line, field)
		}
	}
}

// TestVersionEndpointNamesTheCommandNotTheFile: /api/version says which
// name the hub answers to, rulo or spool, so the control room prints a
// command that exists on its host (#1821). It answers without a sign-in, so
// a binary the operator named after a host or a customer is still reported
// as one of the two words, never by its file name.
func TestVersionEndpointNamesTheCommandNotTheFile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ runAs, want string }{
		{"", "rulo"},                      // bin/rulo, as a fresh install runs
		{"/usr/local/bin/spool", "spool"}, // as a hub upgraded from v0.9 runs
		{"/opt/acme-prod/bin/acme-hub", "rulo"},
	} {
		hub := startHubRunAs(t, tc.runAs, t.TempDir(), "127.0.0.1", "", "--runtime", "bare")
		// as anyone who can reach the port asks it: no token
		resp, raw := hub.raw("GET", "/api/version", nil, nil)
		var served versionView
		if resp.StatusCode != 200 || json.Unmarshal(raw, &served) != nil {
			t.Fatalf("run as %q: /api/version answered %d: %s", tc.runAs, resp.StatusCode, raw)
		}
		if served.Name != tc.want {
			t.Errorf("run as %q: name = %q, want %q", tc.runAs, served.Name, tc.want)
		}
		if strings.Contains(string(raw), "acme") {
			t.Errorf("run as %q: /api/version serves the file name: %s", tc.runAs, raw)
		}
	}
}
