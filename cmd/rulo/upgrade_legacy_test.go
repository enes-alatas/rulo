package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// exitStatus is a command's failure with its exit status, as exec gives it.
type exitStatus int

func (status exitStatus) Error() string { return fmt.Sprintf("exit status %d", int(status)) }
func (status exitStatus) ExitCode() int { return int(status) }

// leftoverNetwork is one docker network as the fake host has it.
type leftoverNetwork struct {
	internal bool
	on       []string
}

// leftoverHost is a docker host with the state a hub before the rename
// left: volumes, which new volumes hold a finished copy, and networks.
type leftoverHost struct {
	volumes  []string
	copied   map[string]error // rulo-ws-* volume: nil finished, else the check's failure
	networks map[string]leftoverNetwork
	rmErr    map[string]error
	ran      []string
}

func (host *leftoverHost) Run(_ context.Context, cmd hostCmd) (string, error) {
	line := strings.Join(cmd.Args, " ")
	host.ran = append(host.ran, line)
	switch {
	case line == "volume ls --format {{.Name}}":
		return strings.Join(host.volumes, "\n") + "\n", nil
	case cmd.Args[0] == "run":
		for _, arg := range cmd.Args {
			if volume, ok := strings.CutSuffix(arg, ":/home-copy:ro"); ok {
				return "", host.copied[volume]
			}
		}
		return "", errors.New("no volume mounted")
	case line == "network ls --format {{.Name}}":
		var names []string
		for name := range host.networks {
			names = append(names, name)
		}
		slices.Sort(names)
		return strings.Join(append([]string{"bridge", "host", "none"}, names...), "\n") + "\n", nil
	case cmd.Args[0] == "network" && cmd.Args[1] == "inspect":
		network, ok := host.networks[cmd.Args[len(cmd.Args)-1]]
		if !ok {
			return "", errors.New("no such network")
		}
		return strings.Join(append([]string{fmt.Sprint(network.internal)}, network.on...), " ") + "\n", nil
	case cmd.Args[1] == "rm":
		return "", host.rmErr[cmd.Args[2]]
	}
	return "", errors.New("unexpected: " + line)
}

func (host *leftoverHost) removed() []string {
	var out []string
	for _, line := range host.ran {
		if fields := strings.Fields(line); len(fields) == 3 && fields[1] == "rm" {
			out = append(out, fields[2])
		}
	}
	return out
}

// upgradedHost has three loops: a moved, b not woken since the rename, c
// whose copy was cut short; Langfuse still on the old wall, and b's
// workstation still on its old network.
func upgradedHost() *leftoverHost {
	return &leftoverHost{
		volumes: []string{"spool-ws-a", "rulo-ws-a", "spool-ws-b", "spool-ws-c", "rulo-ws-c", "unrelated"},
		copied:  map[string]error{"rulo-ws-a": nil, "rulo-ws-c": exitStatus(1)},
		networks: map[string]leftoverNetwork{
			"spool-egress":          {internal: true, on: []string{"langfuse-langfuse-web-1"}},
			"spool-egress-loop-a":   {internal: true},
			"spool-egress-loop-b":   {internal: true, on: []string{"spool-ws-b"}},
			"spool-egress-itest":    {internal: true},
			"rulo-egress":           {internal: true},
			"rulo-egress-loop-a":    {internal: true},
			"spool-egress-loop-odd": {internal: false},
		},
	}
}

var leftoverUnit = hubUnit{WorkstationImage: "rulo-workstation", EgressImage: "rulo-egress"}

func TestUpgradeRemovesWhatMovedLoopsLeftBehind(t *testing.T) {
	host := upgradedHost()
	up, out := langfuseUpgrader(host)

	up.removeLegacyLeftovers(context.Background(), leftoverUnit)

	if got, want := host.removed(), []string{"spool-ws-a", "spool-egress-loop-a"}; !slices.Equal(got, want) {
		t.Errorf("removed %q, want %q\n%s", got, want, out)
	}
	for _, said := range []string{
		"removed spool-ws-a",
		"removed spool-egress-loop-a",
		"kept spool-ws-b: its loop hasn't moved yet",
		"kept spool-ws-c: the copy into rulo-ws-c didn't finish",
		"kept spool-egress: langfuse-langfuse-web-1 still on it",
		"kept spool-egress-loop-b: spool-ws-b still on it",
		"kept spool-egress-loop-odd: it isn't internal",
	} {
		if !strings.Contains(out.String(), said) {
			t.Errorf("output lacks %q:\n%s", said, out)
		}
	}
	for _, untouched := range []string{"spool-egress-itest", "rulo-egress", "unrelated"} {
		if strings.Contains(out.String(), untouched+":") || slices.Contains(host.removed(), untouched) {
			t.Errorf("%s was touched:\n%s", untouched, out)
		}
	}
	// the marker is read from the new volume alone, read-only, in a
	// container that can do nothing else
	for _, line := range host.ran {
		if strings.HasPrefix(line, "run ") {
			for _, want := range []string{"--network none", "--cap-drop ALL --cap-add DAC_READ_SEARCH", "--read-only", "--security-opt no-new-privileges", "--pull=never", ":/home-copy:ro rulo-workstation"} {
				if !strings.Contains(line, want) {
					t.Errorf("the check %q lacks %q", line, want)
				}
			}
			if strings.Contains(line, "spool-ws-") {
				t.Errorf("the check mounts an old volume: %s", line)
			}
		}
	}
}

func TestUpgradeDryRunListsWhatItWouldRemove(t *testing.T) {
	host := upgradedHost()
	up, _ := langfuseUpgrader(host)

	lines := up.findLegacyLeftovers(context.Background(), leftoverUnit).planLines()

	if len(host.removed()) != 0 {
		t.Errorf("the dry run removed %q", host.removed())
	}
	plan := strings.Join(lines, "\n")
	for _, said := range []string{"remove what moved loops left behind: spool-ws-a, spool-egress-loop-a", "keep spool-ws-b", "keep spool-egress: langfuse-langfuse-web-1 still on it"} {
		if !strings.Contains(plan, said) {
			t.Errorf("plan lacks %q:\n%s", said, plan)
		}
	}
}

func TestUpgradeKeepsAVolumeItCantCheck(t *testing.T) {
	host := upgradedHost()
	host.copied["rulo-ws-a"] = exitStatus(125) // docker's own: no such image
	up, out := langfuseUpgrader(host)

	up.removeLegacyLeftovers(context.Background(), leftoverUnit)

	if slices.Contains(host.removed(), "spool-ws-a") || !strings.Contains(out.String(), "kept spool-ws-a: rulo-ws-a couldn't be checked") {
		t.Errorf("removed %q:\n%s", host.removed(), out)
	}
}

func TestUpgradeSaysWhenARemovalIsRefused(t *testing.T) {
	host := upgradedHost()
	host.rmErr = map[string]error{"spool-ws-a": errors.New("volume is in use")}
	up, out := langfuseUpgrader(host)

	up.removeLegacyLeftovers(context.Background(), leftoverUnit)

	if !strings.Contains(out.String(), "kept spool-ws-a: removing it failed") || strings.Contains(out.String(), "removed spool-ws-a") {
		t.Errorf("output:\n%s", out)
	}
}

// A hub whose egress image is its own named its old wall after the image,
// a name another tool may hold: it is named, never inspected or removed.
func TestUpgradeLeavesAnOldWallNamedForAnImage(t *testing.T) {
	host := &leftoverHost{networks: map[string]leftoverNetwork{
		"door":        {internal: true},
		"door-loop-a": {internal: true},
		"doorbell":    {internal: true},
	}}
	up, out := langfuseUpgrader(host)

	up.removeLegacyLeftovers(context.Background(), hubUnit{WorkstationImage: "rulo-workstation", EgressImage: "acme/door:2"})

	if len(host.removed()) != 0 {
		t.Errorf("removed %q", host.removed())
	}
	for _, line := range host.ran {
		if strings.HasPrefix(line, "network inspect") {
			t.Errorf("inspected: %s", line)
		}
	}
	for _, said := range []string{"kept door: named after the egress image", "kept door-loop-a: named after the egress image", "docker network rm door"} {
		if !strings.Contains(out.String(), said) {
			t.Errorf("output lacks %q:\n%s", said, out)
		}
	}
	if strings.Contains(out.String(), "doorbell") {
		t.Errorf("named another network:\n%s", out)
	}
}

func TestUpgradeWithNothingLeftBehindSaysNothing(t *testing.T) {
	host := &leftoverHost{
		volumes:  []string{"rulo-ws-a"},
		networks: map[string]leftoverNetwork{"rulo-egress": {internal: true}},
	}
	up, out := langfuseUpgrader(host)

	up.removeLegacyLeftovers(context.Background(), leftoverUnit)

	if out.Len() != 0 || len(host.removed()) != 0 {
		t.Errorf("said %q, removed %q", out, host.removed())
	}
}
