package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNameOfAnswersToSpoolOnlyWhenRunAsSpool(t *testing.T) {
	for arg0, want := range map[string]string{
		"spool": "spool", "/usr/local/bin/spool": "spool", "/opt/spool/bin/spool": "spool",
		"rulo": "rulo", "/usr/local/bin/rulo": "rulo", "/opt/spool/bin/rulo": "rulo",
		"/tmp/go-build1/b001/exe/main": "rulo", "spool-hook": "rulo",
	} {
		if got := nameOf(arg0); got != want {
			t.Errorf("nameOf(%q) = %q, want %q", arg0, got, want)
		}
	}
}

// A host upgraded from v0.9 keeps spool-hook beside spool, a fresh one has
// rulo-hook beside rulo, and either binary finds whichever is there.
func TestBesideBinFindsTheHelperUnderEitherName(t *testing.T) {
	for _, layout := range []struct{ bin, present, want string }{
		{"spool", "spool-hook", "spool-hook"},
		{"rulo", "rulo-hook", "rulo-hook"},
		{"rulo", "spool-hook", "spool-hook"},
		{"spool", "rulo-hook", "rulo-hook"},
		{"spool", "", "spool-hook"},
		{"rulo", "", "rulo-hook"},
	} {
		dir := t.TempDir()
		if layout.present != "" {
			if err := os.WriteFile(filepath.Join(dir, layout.present), nil, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if got := besideBin(filepath.Join(dir, layout.bin), "hook"); got != filepath.Join(dir, layout.want) {
			t.Errorf("bin %s with %q present: got %s, want %s", layout.bin, layout.present, filepath.Base(got), layout.want)
		}
	}
	dir := t.TempDir()
	for _, name := range []string{"rulo-hook", "spool-hook"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got := filepath.Base(besideBin(filepath.Join(dir, "spool"), "hook")); got != "spool-hook" {
		t.Errorf("with both present, spool found %s; want its own name first", got)
	}
}

// A checkout's build is bin/rulo, or bin/spool from before the rename;
// with both, the one the last build wrote.
func TestCheckoutBuildTakesTheNewerBinary(t *testing.T) {
	for _, layout := range []struct {
		present []string
		want    string
	}{
		{[]string{"spool"}, "spool"},
		{[]string{"rulo"}, "rulo"},
		{nil, "spool"},
		{[]string{"spool", "rulo"}, "rulo"},
		{[]string{"rulo", "spool"}, "spool"},
	} {
		checkout := t.TempDir()
		stamp := time.Now().Add(-time.Hour)
		for _, name := range layout.present {
			path := filepath.Join(checkout, "bin", name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, nil, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, stamp, stamp); err != nil {
				t.Fatal(err)
			}
			stamp = stamp.Add(time.Minute)
		}
		if got := checkoutBuild(checkout); got != layout.want {
			t.Errorf("built in order %v: got %s, want %s", layout.present, got, layout.want)
		}
	}
}
