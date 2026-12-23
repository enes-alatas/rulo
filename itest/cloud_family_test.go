//go:build integration

package itest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A cloud session keeps the model its family resolved to when it was
// created. A rotation carries it on while the family resolves to the same
// model, and starts a session of its own once an upgraded CLI resolves the
// family to a newer one (#2018). The next rotation carries that one on.
func TestARotationMovesACloudLoopToItsFamilysNewModel(t *testing.T) {
	t.Parallel()
	cli := filepath.Join(t.TempDir(), "claude")
	installCLI(t, cli, "opus=claude-opus-5-5")
	hub := startCloudHub(t, "stratus", "--claude-bin", cli)
	hub.mustJSON("POST", "/api/loops/stratus/pause", nil, nil)
	hub.mustJSON("PATCH", "/api/loops/stratus", map[string]any{"model": "opus"}, nil)
	hub.mustJSON("POST", "/api/loops/stratus/resume", nil, nil)

	say := func(text, model string, sessions int) {
		t.Helper()
		hub.message("stratus", text)
		hub.waitTurn("stratus", 30*time.Second, func(turn turn) bool { return strings.Contains(turn.ResultText, text) })
		if got := resolvedModel(t, hub, "stratus"); got != model {
			t.Errorf("%s: the loop ran on %q, want %q", text, got, model)
		}
		if got := cloudVMs(t, hub); len(got) != sessions {
			t.Errorf("%s: the loop has made %d sessions, want %d", text, len(got), sessions)
		}
		hub.waitState("stratus", "asleep", 20*time.Second)
	}
	rotations := 0
	rotate := func() {
		t.Helper()
		rotations++
		hub.mustJSON("POST", "/api/loops/stratus/rotate", nil, nil)
		within(t, 30*time.Second, "the rotation", func() bool { return strings.Count(hub.log(), "context rotated") == rotations })
		hub.waitState("stratus", "asleep", 20*time.Second)
	}

	say("before the upgrade", "claude-opus-5-5", 1)
	rotate()
	say("rotated, not moved", "claude-opus-5-5", 1)

	installCLI(t, cli, "opus=claude-opus-5-6")
	say("upgraded, not rotated", "claude-opus-5-5", 1)
	rotate()
	say("rotated after the move", "claude-opus-5-6", 2)
	rotate()
	say("rotated again", "claude-opus-5-6", 2)
}

// installCLI puts a claude at path that resolves a family as family says,
// "<family>=<id>", replacing the one there as an upgrade does.
func installCLI(t *testing.T, path, family string) {
	t.Helper()
	script := "#!/bin/sh\nFAKECLAUDE_FAMILY=" + family + " exec '" + filepath.Join(repoRoot(t), "bin", "fakeclaude") + "' \"$@\"\n"
	if err := os.WriteFile(path+".new", []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}
