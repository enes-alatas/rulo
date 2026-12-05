//go:build integration

package itest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The text that tells an operator what to type names the command the hub
// was run as (#1848): a fresh install has only rulo, and a host upgraded
// from v0.9 has only spool until 1.1 (ADR-0074), so a fixed word is a
// command that doesn't exist on one of them. A binary under any other
// file name says rulo, never its file name.
var runNameCases = []struct{ runAs, want, other string }{
	{"", "rulo", "spool"},                     // bin/rulo, as a fresh install runs
	{"/usr/local/bin/spool", "spool", "rulo"}, // as a hub upgraded from v0.9 runs
	{"/opt/acme-prod/bin/acme-hub", "rulo", "spool"},
}

func TestTheUsageNamesTheCommandItRunsAs(t *testing.T) {
	t.Parallel()
	hubBin := filepath.Join(repoRoot(t), "bin", "rulo")
	if _, err := os.Stat(hubBin); err != nil {
		t.Fatalf("%s missing — run via `make itest`", hubBin)
	}
	for _, tc := range runNameCases {
		for _, call := range []struct {
			args []string
			exit int
			says []string
		}{
			{[]string{"serve"}, 2, []string{tc.want + ": unknown argument", "usage: " + tc.want + " [flags]", "sudo " + tc.want + " upgrade", "`" + tc.want + " --help`"}},
			{[]string{"user"}, 2, []string{"usage: " + tc.want + " user add", tc.want + " user remove <name>"}},
			{[]string{"--help"}, 0, []string{"Usage of " + tc.want + ":\n"}},
			{[]string{"token", "--help"}, 0, []string{"Usage of " + tc.want + " token:\n"}},
			{[]string{"user", "list", "--help"}, 2, []string{"Usage of " + tc.want + " user list:\n"}},
		} {
			cmd := exec.Command(hubBin, call.args...)
			if tc.runAs != "" {
				cmd.Args[0] = tc.runAs
			}
			cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
			out, err := cmd.CombinedOutput()
			if code := cmd.ProcessState.ExitCode(); code != call.exit {
				t.Errorf("run as %q %v: exit status %d (%v), want %d; output:\n%s", tc.runAs, call.args, code, err, call.exit, out)
			}
			for _, want := range call.says {
				if !strings.Contains(string(out), want) {
					t.Errorf("run as %q %v: output does not say %q:\n%s", tc.runAs, call.args, want, out)
				}
			}
			// the flags' own help mentions the other name's paths
			// (~/.spool), so what must not appear is the other command
			for _, unwanted := range []string{"usage: " + tc.other, "Usage of " + tc.other, "sudo " + tc.other, "`" + tc.other + " ", "acme"} {
				if strings.Contains(string(out), unwanted) {
					t.Errorf("run as %q %v: output says %q:\n%s", tc.runAs, call.args, unwanted, out)
				}
			}
		}
	}
}

// The hub's own hints follow the same name: the operator token's reminder
// at first start, and the API's refusal of a request with no credential.
func TestTheHubsHintsNameTheCommandItRunsAs(t *testing.T) {
	t.Parallel()
	for _, tc := range runNameCases {
		hub := startHubRunAs(t, tc.runAs, t.TempDir(), "127.0.0.1", "", "--runtime", "bare")
		if want := "`" + tc.want + " token --data-dir "; !hub.logged(want) {
			t.Errorf("run as %q: the first start does not say %q", tc.runAs, want)
		}
		if unwanted := "`" + tc.other + " token"; strings.Contains(hub.log(), unwanted) {
			t.Errorf("run as %q: the first start says %q", tc.runAs, unwanted)
		}
		resp, raw := hub.raw("GET", "/api/loops", nil, nil)
		if want := "run `" + tc.want + " token` to print it"; resp.StatusCode != 401 || !strings.Contains(string(raw), want) {
			t.Errorf("run as %q: GET /api/loops with no credential = %d %s, want 401 saying %q", tc.runAs, resp.StatusCode, raw, want)
		}
	}
}
