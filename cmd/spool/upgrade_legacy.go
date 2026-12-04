package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/enes-alatas/spool/internal/runtime/docker"
)

// What a loop that moved left behind (ADR-0074 D3, #1831): its home's old
// volume, kept as the way back until the next upgrade, and the old wall's
// networks once nothing is on them. The upgrade removes them once the new
// hub answers, so a failed backup, check or start never reaches here, and
// a rollback still has every volume it had.
//
// until 1.1 (ADR-0074)

// legacyLeftovers is what the upgrade found of the docker state from
// before the rename: what it removes, and what it keeps and why.
type legacyLeftovers struct {
	volumes, networks []string
	// kept is each object left, with why, in the order found
	kept []string
}

func (left *legacyLeftovers) empty() bool {
	return left == nil || len(left.volumes)+len(left.networks)+len(left.kept) == 0
}

// findLegacyLeftovers reads the host's volumes and networks from before
// the rename and sorts them. It changes nothing.
func (up *upgrader) findLegacyLeftovers(ctx context.Context, unit hubUnit) *legacyLeftovers {
	left := &legacyLeftovers{}
	up.findLegacyVolumes(ctx, unit, left)
	up.findLegacyNetworks(ctx, unit, left)
	return left
}

// findLegacyVolumes takes an old volume only when the loop's new one holds
// a finished copy: the move writes its marker last. A loop that hasn't
// woken since the rename, or whose copy failed, keeps its old volume, and
// runs on it.
func (up *upgrader) findLegacyVolumes(ctx context.Context, unit hubUnit, left *legacyLeftovers) {
	out, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"volume", "ls", "--format", "{{.Name}}"}})
	if err != nil {
		left.kept = append(left.kept, fmt.Sprintf("every %s* volume: listing volumes failed (%v)", docker.LegacyVolumePrefix, err))
		return
	}
	names := map[string]bool{}
	for _, name := range strings.Fields(out) {
		names[name] = true
	}
	for _, old := range strings.Fields(out) {
		loopID, ok := strings.CutPrefix(old, docker.LegacyVolumePrefix)
		if !ok || loopID == "" {
			continue
		}
		moved := docker.VolumePrefix + loopID
		if !names[moved] {
			left.kept = append(left.kept, old+": its loop hasn't moved yet, and runs on it")
			continue
		}
		done, err := up.homeCopied(ctx, unit, moved)
		switch {
		case err != nil:
			left.kept = append(left.kept, fmt.Sprintf("%s: %s couldn't be checked (%v)", old, moved, err))
		case !done:
			left.kept = append(left.kept, old+": the copy into "+moved+" didn't finish, so the loop runs on it")
		default:
			left.volumes = append(left.volumes, old)
		}
	}
}

// homeCopied says whether volume holds a finished copy of a home, looked
// at read-only (docker.HomeCopiedCheck).
func (up *upgrader) homeCopied(ctx context.Context, unit hubUnit, volume string) (bool, error) {
	_, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: docker.HomeCopiedCheck(volume, unit.WorkstationImage)})
	var exit interface{ ExitCode() int }
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		// test's own "no": docker keeps 125 to 127 for itself
		return false, nil
	default:
		return false, err
	}
}

// findLegacyNetworks takes the old wall's network and its loops' networks
// once nothing is on them. Only a wall named for the product is touched:
// a hub with an egress image of its own named its old wall after that
// image, a name another tool on the host may use, so that one is named
// and left to the operator.
func (up *upgrader) findLegacyNetworks(ctx context.Context, unit hubUnit, left *legacyLeftovers) {
	wall, legacy := docker.WallNames(unit.EgressImage)
	if legacy == wall {
		return
	}
	out, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"network", "ls", "--format", "{{.Name}}"}})
	if err != nil {
		left.kept = append(left.kept, fmt.Sprintf("the networks of %s: listing networks failed (%v)", legacy, err))
		return
	}
	productNamed := strings.HasPrefix(legacy, "spool-egress")
	for _, name := range strings.Fields(out) {
		if name != legacy && !strings.HasPrefix(name, legacy+docker.LoopNetworkInfix) {
			continue
		}
		if !productNamed {
			left.kept = append(left.kept, fmt.Sprintf("%s: named after the egress image, not the product, so it is yours to remove (docker network rm %s) once nothing is on it", name, name))
			continue
		}
		inspected, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"network", "inspect", "--format",
			"{{.Internal}}{{range .Containers}} {{.Name}}{{end}}", name}})
		if err != nil {
			left.kept = append(left.kept, fmt.Sprintf("%s: it couldn't be read (%v)", name, err))
			continue
		}
		fields := strings.Fields(inspected)
		switch {
		case len(fields) == 0 || fields[0] != "true":
			// the hub made its walls --internal: this one is someone else's
			left.kept = append(left.kept, name+": it isn't internal, so the hub didn't make it")
		case len(fields) > 1:
			left.kept = append(left.kept, name+": "+strings.Join(fields[1:], ", ")+" still on it")
		default:
			left.networks = append(left.networks, name)
		}
	}
}

// planLines are the dry run's lines for left.
func (left *legacyLeftovers) planLines() []string {
	if left.empty() {
		return nil
	}
	var lines []string
	if len(left.volumes)+len(left.networks) > 0 {
		lines = append(lines, "once the hub answers, remove what moved loops left behind: "+strings.Join(append(append([]string{}, left.volumes...), left.networks...), ", "))
	}
	for _, kept := range left.kept {
		lines = append(lines, "keep "+kept)
	}
	return lines
}

// removeLegacyLeftovers runs after the new hub answers and the Langfuse
// step. Each removal is named; one docker refuses, as for a volume a
// container took since, is kept and said. Nothing here rolls the hub back.
func (up *upgrader) removeLegacyLeftovers(ctx context.Context, unit hubUnit) {
	left := up.findLegacyLeftovers(ctx, unit)
	if left.empty() {
		return
	}
	for _, volume := range left.volumes {
		if _, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"volume", "rm", volume}}); err != nil {
			up.step("kept %s: removing it failed (%v)", volume, err)
			continue
		}
		up.step("removed %s: its loop runs on its copy", volume)
	}
	for _, network := range left.networks {
		if _, err := up.host.Run(ctx, hostCmd{Name: "docker", Args: []string{"network", "rm", network}}); err != nil {
			up.step("kept %s: removing it failed (%v)", network, err)
			continue
		}
		up.step("removed %s: nothing was on it", network)
	}
	for _, kept := range left.kept {
		up.step("kept %s", kept)
	}
}
