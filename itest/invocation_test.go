//go:build integration

package itest

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Rulo takes flags, not subcommands, and Go's flag package stops parsing at
// the first non-flag argument instead of complaining. `spool serve --data-dir
// X` therefore used to discard every flag after `serve` and run the default
// fleet — the operator's own — minting and printing that fleet's operator
// token to stdout (#247).
//
// This is tier 2 because the property is about a process: its exit status,
// its stderr, and the directory it did not touch. HOME is redirected so the
// "default fleet" the mistyped command would have reached is a temporary one
// this test can then prove is untouched.
func TestAMistypedSubcommandIsRefused(t *testing.T) {
	t.Parallel()
	hubBin := filepath.Join(repoRoot(t), "bin", "rulo")
	if _, err := os.Stat(hubBin); err != nil {
		t.Fatalf("%s missing — run via `make itest`", hubBin)
	}

	cases := []struct {
		name string
		args []string
	}{
		{name: "a subcommand that never existed", args: []string{"serve", "--data-dir", "IGNORED"}},
		{name: "the flag spelled as a word", args: []string{"version"}},
		{name: "a bare positional", args: []string{"spool.db"}},
		{name: "a directory where --data-dir belongs", args: []string{"token", "IGNORED"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			args := make([]string, len(tc.args))
			for i, a := range tc.args {
				if a == "IGNORED" {
					a = t.TempDir()
				}
				args[i] = a
			}

			cmd := exec.Command(hubBin, args...)
			cmd.Env = append(os.Environ(), "HOME="+home)
			out, err := cmd.CombinedOutput()

			// The credential assertions come first and never Fatalf: they
			// are what the issue is about, and against a binary without the
			// fix the exit status is the *least* interesting thing wrong.
			// Ordered the other way they would be skipped in exactly the
			// case they exist for.
			if _, err := os.Stat(filepath.Join(home, ".spool")); !os.IsNotExist(err) {
				t.Errorf("%s/.spool exists — the default fleet was opened", home)
			}
			if strings.Contains(string(out), "Operator token") {
				t.Errorf("a token was minted and printed by a refused invocation:\n%s", out)
			}
			if strings.Contains(string(out), "rulo listening") {
				t.Errorf("the hub started on a command line it should have refused:\n%s", out)
			}

			// 2 is "your command line is wrong", apart from the 1 a hub that
			// cannot serve exits with
			exit, ok := err.(*exec.ExitError)
			if !ok {
				t.Errorf("spool %s did not exit non-zero: err=%v", strings.Join(args, " "), err)
			} else if exit.ExitCode() != 2 {
				t.Errorf("exit code = %d, want 2; output:\n%s", exit.ExitCode(), out)
			}
			if !strings.Contains(string(out), "unknown argument") {
				t.Errorf("stderr does not name the offending argument:\n%s", out)
			}
		})
	}
}

// A --public-url no link can be built from stops the hub before it opens a
// fleet, and stderr says what is wrong with it (#2049).
func TestAMalformedPublicURLIsRefused(t *testing.T) {
	t.Parallel()
	for value, why := range map[string]string{
		"rulo.example.com":              "http or https",
		"ftp://rulo.example.com":        "http or https",
		"https://:8443":                 "a host",
		"https://rulo.example.com/room": "no path",
	} {
		home := t.TempDir()
		cmd := exec.Command(filepath.Join(repoRoot(t), "bin", "rulo"), "--public-url", value)
		cmd.Env = append(os.Environ(), "HOME="+home)
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(string(out), "--public-url: ") || !strings.Contains(string(out), why) {
			t.Errorf("--public-url %s: %v, want exit 2 saying %q; output:\n%s", value, err, why, out)
		}
		if left, _ := os.ReadDir(home); len(left) != 0 {
			t.Errorf("--public-url %s: the refused hub left %v in its home", value, left)
		}
	}
}

// A hub that cannot serve exits non-zero and says which address it could not
// have: a supervisor reads the exit status, and the operator reads the log
// (#253). Either listener's port being taken fails the start.
func TestAHubThatCannotBindExitsNonZero(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	hubBin := filepath.Join(root, "bin", "rulo")
	if _, err := os.Stat(hubBin); err != nil {
		t.Fatalf("%s missing — run via `make itest`", hubBin)
	}
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	taken := held.Addr().String()

	for _, flag := range []string{"--listen", "--mcp-listen"} {
		t.Run(flag, func(t *testing.T) {
			args := []string{"--listen", "127.0.0.1:0", "--mcp-listen", "127.0.0.1:0",
				"--data-dir", t.TempDir(), "--runtime", "bare",
				"--claude-bin", filepath.Join(root, "bin", "fakeclaude")}
			for i := range args {
				if args[i] == flag {
					args[i+1] = taken
				}
			}
			out, err := exec.Command(hubBin, args...).CombinedOutput()
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
				t.Errorf("spool with %s on a taken port: err=%v, want exit status 1; output:\n%s", flag, err, out)
			}
			if !strings.Contains(string(out), taken) {
				t.Errorf("the log does not name the address it could not bind, %s:\n%s", taken, out)
			}
			if strings.Contains(string(out), "rulo listening") {
				t.Errorf("the hub said it was listening:\n%s", out)
			}
		})
	}
}

// The refusal must not cost a working invocation anything: `rulo token` is a
// real subcommand and the only one.
func TestTokenSubcommandStillWorks(t *testing.T) {
	t.Parallel()
	hubBin := filepath.Join(repoRoot(t), "bin", "rulo")
	dataDir := t.TempDir()

	cmd := exec.Command(hubBin, "token", "--data-dir", dataDir)
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("spool token failed: %v", err)
	}
	if len(strings.TrimSpace(string(out))) == 0 {
		t.Error("spool token printed nothing")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "operator-token")); err != nil {
		t.Errorf("the token was not minted into --data-dir: %v", err)
	}
}
