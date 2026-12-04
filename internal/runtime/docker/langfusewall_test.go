package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// langfuseDocker is a docker whose ps prints the file ps beside it, which
// a test rewrites between wakes, and whose network connect answers
// connectErr ("" for success).
func langfuseDocker(t *testing.T, found, connectErr string) (bin, calls, ps string) {
	t.Helper()
	dir := t.TempDir()
	bin, calls, ps = filepath.Join(dir, "docker"), filepath.Join(dir, "calls"), filepath.Join(dir, "ps")
	connect := ":"
	if connectErr != "" {
		connect = "echo '" + connectErr + "' >&2; exit 1"
	}
	script := "#!/bin/sh\ncat >/dev/null\necho \"$*\" >>" + calls + "\n" +
		"case \"$*\" in\n" +
		"'ps '*) cat " + ps + " ;;\n" +
		"'network connect '*) " + connect + " ;;\n" +
		"esac\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ps, []byte(found), 0o644); err != nil {
		t.Fatal(err)
	}
	return bin, calls, ps
}

// An operator's Langfuse, which its compose file put on the wall from
// before the rename, is joined to the new wall under the alias the relay
// sends to, so traces keep arriving (#1809). Only the profile's
// langfuse-web container already on the old wall is looked for.
func TestLangfuseOnTheOldWallJoinsTheNewOne(t *testing.T) {
	for _, tc := range []struct {
		name, image, legacy, wall string
	}{
		{"spool-egress image", "spool-egress", "spool-egress", "rulo-egress"},
		{"rulo-egress image", "rulo-egress", "spool-egress", "rulo-egress"},
		{"a suite's image", "rulo-egress-itest", "spool-egress-itest", "rulo-egress-itest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, calls, _ := langfuseDocker(t, "spool-langfuse-langfuse-web-1 "+tc.legacy+",spool-langfuse_langfuse\n", "")
			New(Options{Bin: bin, EgressImage: tc.image}).joinLangfuse(context.Background())
			log := readCalls(t, calls)
			look := "ps --all --format {{.Names}} {{.Networks}} --filter network=" + tc.legacy +
				" --filter label=com.docker.compose.service=langfuse-web"
			if callIndex(log, look) < 0 {
				t.Errorf("Langfuse was not looked for on %s by its service; docker was called with:\n%s", tc.legacy, strings.Join(log, "\n"))
			}
			join := "network connect --alias langfuse-web " + tc.wall + " spool-langfuse-langfuse-web-1"
			if callIndex(log, join) < 0 {
				t.Errorf("Langfuse was not joined to %s; docker was called with:\n%s", tc.wall, strings.Join(log, "\n"))
			}
			for _, call := range log {
				if strings.Contains(call, "disconnect") || strings.HasPrefix(call, "network rm") {
					t.Errorf("joining Langfuse took it off a wall: %s", call)
				}
			}
		})
	}
}

// Every wake looks again: a langfuse-web that a compose up recreates on the
// old wall alone while the hub runs is joined at the next wake, and one
// already on the new wall is left alone.
func TestARecreatedLangfuseRejoinsAtTheNextWake(t *testing.T) {
	bin, calls, ps := langfuseDocker(t, "spool-langfuse-langfuse-web-1 spool-egress,rulo-egress,spool-langfuse_langfuse\n", "")
	rt := New(Options{Bin: bin, EgressImage: "rulo-egress"})
	rt.joinLangfuse(context.Background())
	if callIndex(readCalls(t, calls), "network connect") >= 0 {
		t.Errorf("a Langfuse already on the new wall was joined again:\n%s", strings.Join(readCalls(t, calls), "\n"))
	}
	if err := os.WriteFile(ps, []byte("spool-langfuse-langfuse-web-1 spool-egress,spool-langfuse_langfuse\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rt.joinLangfuse(context.Background())
	if callIndex(readCalls(t, calls), "network connect --alias langfuse-web rulo-egress spool-langfuse-langfuse-web-1") < 0 {
		t.Errorf("the recreated Langfuse was not joined at the next wake:\n%s", strings.Join(readCalls(t, calls), "\n"))
	}
}

// No Langfuse is no call beyond the look; an already-connected answer or
// a failed join is no error, and the next wake looks again.
func TestLangfuseJoinIsBestEffort(t *testing.T) {
	for _, tc := range []struct {
		name, found, connectErr string
		connects                int
	}{
		{"no Langfuse", "", "", 0},
		{"already joined", "spool-langfuse-langfuse-web-1 spool-egress\n",
			"Error response from daemon: endpoint with name spool-langfuse-langfuse-web-1 already exists in network rulo-egress", 2},
		{"join fails", "spool-langfuse-langfuse-web-1 spool-egress\n", "Error response from daemon: boom", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, calls, _ := langfuseDocker(t, tc.found, tc.connectErr)
			rt := New(Options{Bin: bin, EgressImage: "spool-egress"})
			rt.joinLangfuse(context.Background())
			rt.joinLangfuse(context.Background())
			connects := 0
			for _, call := range readCalls(t, calls) {
				if strings.HasPrefix(call, "network connect ") {
					connects++
				}
			}
			if connects != tc.connects {
				t.Errorf("network connect ran %d times over two wakes, want %d", connects, tc.connects)
			}
		})
	}
}

// The old wall's network stays while Langfuse is on it, since its compose
// file still names it; that refusal is expected, not a failure.
func TestActiveEndpoints(t *testing.T) {
	refused := &cliError{stderr: "Error response from daemon: error while removing network: network spool-egress id 0123 has active endpoints"}
	if !activeEndpoints(refused) {
		t.Error("a removal refused for active endpoints was not recognized")
	}
	if activeEndpoints(errors.New("no such network")) {
		t.Error("another error read as active endpoints")
	}
}
