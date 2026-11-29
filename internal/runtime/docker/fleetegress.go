package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"time"

	"github.com/enes-alatas/spool/internal/egress"
)

// The proxy's file holds the operator's extra hosts (#542) and names every
// docker loop by the proxy's address on its network, with its team's extra
// hosts (#1737). Only a loop it names reaches either list. The hub copies it
// into the proxy whenever the lists or the addresses change, and the proxy
// re-reads it without restarting, so no loop's open tunnel is cut.

// fleetEgressFile is where the proxy reads the file, and --fleet-file says so.
const fleetEgressFile = "/spool-egress-fleet.json"

// rewriteEgressFile puts the file back into a proxy that was just created,
// and so has none. The caller holds egressMu, never egressFileMu.
func (rt *Runtime) rewriteEgressFile(ctx context.Context) error {
	rt.egressFileMu.Lock()
	defer rt.egressFileMu.Unlock()
	if !rt.egressFileWritten && len(rt.fleetEgress) == 0 && len(rt.teamEgress) == 0 {
		return nil
	}
	return rt.writeEgressFile(ctx)
}

// catchUpEgressFile writes the file into a running proxy that may not hold
// what the hub does: one a previous hub run wrote, or one a change of the
// fleet's hosts could not reach when it was made. The caller holds
// egressMu, never egressFileMu.
func (rt *Runtime) catchUpEgressFile(ctx context.Context) error {
	rt.egressFileMu.Lock()
	defer rt.egressFileMu.Unlock()
	if rt.egressFileWritten && rt.fleetIsApplied() && !rt.egressFileStale {
		return nil
	}
	return rt.writeEgressFile(ctx)
}

// nameLoopInEgressFile makes sure the proxy's file names loopID at the
// proxy's address on its network, as it is now, writing it when anything
// it is built from moved. A wake calls it once the loop's network is up and
// before its workstation runs (#1737): a file that can't be written, or
// doesn't name the loop, fails the wake rather than let the workstation
// run under another loop's entry at a reused address.
func (rt *Runtime) nameLoopInEgressFile(ctx context.Context, loopID string) error {
	rt.egressMu.RLock()
	defer rt.egressMu.RUnlock()
	rt.egressFileMu.Lock()
	defer rt.egressFileMu.Unlock()
	if !rt.egressFileWritten || rt.egressFileStale || !rt.fleetIsApplied() || !rt.egressFileLoops[loopID] {
		if err := rt.writeEgressFile(ctx); err != nil {
			return fmt.Errorf("egress: the proxy's file could not name loop %s, so its workstation stays down: %w", loopID, err)
		}
	}
	if !rt.egressFileLoops[loopID] {
		return fmt.Errorf("egress: the proxy is on no network of loop %s, so its workstation stays down", loopID)
	}
	return nil
}

// egressFileMoved marks the file stale: the proxy joined or left a loop
// network, or was replaced, so an address may have moved.
func (rt *Runtime) egressFileMoved() {
	rt.egressFileMu.Lock()
	defer rt.egressFileMu.Unlock()
	rt.egressFileStale = true
}

// forgetEgressLoop rewrites the file once a loop's network is gone, so the
// address the proxy had there names no loop (#1737). A hub that hasn't
// written the file this run leaves it to its first wake, which rewrites it
// whole.
func (rt *Runtime) forgetEgressLoop(ctx context.Context) error {
	rt.egressFileMu.Lock()
	defer rt.egressFileMu.Unlock()
	rt.egressFileStale = true
	if !rt.egressFileWritten {
		return nil
	}
	if err := rt.writeEgressFile(ctx); err != nil && !notFound(err) {
		return fmt.Errorf("egress: the proxy's file still names a removed loop network: %w", err)
	}
	return nil
}

// SetTeamEgress makes teams each loop's team's extra hosts, by loop ID, and
// rewrites the proxy's file at once, so a host added or removed, or a loop
// moved between teams, holds within the loop's next request (#1737). As
// with SetFleetEgress, a hub copies only into a proxy it has written this
// run, and a copy that fails is retried at the next wake.
func (rt *Runtime) SetTeamEgress(ctx context.Context, teams map[string][]string) error {
	rt.egressFileMu.Lock()
	defer rt.egressFileMu.Unlock()
	next := make(map[string][]string, len(teams))
	for loopID, hosts := range teams {
		if len(hosts) > 0 {
			next[loopID] = slices.Clone(hosts)
		}
	}
	if maps.EqualFunc(next, rt.teamEgress, slices.Equal) {
		return nil
	}
	rt.teamEgress, rt.egressFileStale = next, true
	if !rt.egressEnabled() || !rt.egressFileWritten {
		return nil
	}
	if err := rt.writeEgressFile(ctx); err != nil && !notFound(err) {
		return err
	}
	return nil
}

// SetFleetEgress makes entries the operator's extra hosts and copies them
// into the proxy, which every loop then reaches within its next request
// (#542). A hub copies only into a proxy it has written this run, one its
// own docker wakes ensured: until then the list waits for the first of
// them, so a hub with no docker loop never writes into a proxy another hub
// on the daemon may be running. A proxy gone since is no error either, and
// a copy that fails is retried at the next wake; FleetEgressApplied says
// neither has landed.
func (rt *Runtime) SetFleetEgress(ctx context.Context, entries []string) error {
	rt.egressFileMu.Lock()
	defer rt.egressFileMu.Unlock()
	rt.fleetEgress = slices.Clone(entries)
	if !rt.egressEnabled() || !rt.egressFileWritten || (rt.fleetIsApplied() && !rt.egressFileStale) {
		return nil
	}
	if err := rt.writeEgressFile(ctx); err != nil && !notFound(err) {
		return err
	}
	return nil
}

// FleetEgressApplied is when the proxy's file took the current fleet list,
// or zero when it hasn't this hub run: no proxy yet, or a copy that failed.
func (rt *Runtime) FleetEgressApplied() time.Time {
	rt.egressFileMu.Lock()
	defer rt.egressFileMu.Unlock()
	if !rt.fleetIsApplied() {
		return time.Time{}
	}
	return rt.fleetAppliedAt
}

// TeamEgressApplied is the team hosts, by loop ID, the proxy's file last
// took, and when; zero when it hasn't this hub run. A narrowing that failed
// to copy leaves the wider lists here, so the caller compares them with the
// stored ones to say whether the proxy holds those (#1737).
func (rt *Runtime) TeamEgressApplied() (teams map[string][]string, at time.Time) {
	rt.egressFileMu.Lock()
	defer rt.egressFileMu.Unlock()
	if rt.teamAppliedAt.IsZero() {
		return nil, time.Time{}
	}
	return maps.Clone(rt.teamApplied), rt.teamAppliedAt
}

// fleetIsApplied reports whether the proxy's file holds the current fleet
// list. The caller holds egressFileMu.
func (rt *Runtime) fleetIsApplied() bool {
	return !rt.fleetAppliedAt.IsZero() && slices.Equal(rt.fleetApplied, rt.fleetEgress)
}

// writeEgressFile copies the file into the proxy as a one-file tar on
// stdin: the image has no shell to write it with. It names every loop
// network the proxy is on, read from docker as it is now. The caller holds
// egressFileMu.
func (rt *Runtime) writeEgressFile(ctx context.Context) error {
	addresses, err := rt.proxyLoopAddresses(ctx)
	if err != nil {
		return err
	}
	file := egress.ProxyFile{Fleet: rt.fleetEgress}
	named := make(map[string]bool, len(addresses))
	for _, loopID := range slices.Sorted(maps.Keys(addresses)) {
		file.Loops = append(file.Loops, egress.ProxyLoop{Address: addresses[loopID], ID: loopID, Team: rt.teamEgress[loopID]})
		named[loopID] = true
	}
	content, err := json.Marshal(file)
	if err != nil {
		return err
	}
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	if err := writer.WriteHeader(&tar.Header{
		Name: path.Base(fleetEgressFile), Mode: 0o644, Size: int64(len(content)), ModTime: time.Now(),
	}); err != nil {
		return err
	}
	if _, err := writer.Write(content); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	if _, err := rt.commandStream(ctx, queryTimeout, &archive, "cp", "-", rt.egressContainer()+":"+path.Dir(fleetEgressFile)); err != nil {
		return err
	}
	rt.egressFileWritten, rt.egressFileStale, rt.egressFileLoops = true, false, named
	if !rt.fleetIsApplied() {
		rt.fleetApplied, rt.fleetAppliedAt = slices.Clone(rt.fleetEgress), time.Now()
	}
	if rt.teamAppliedAt.IsZero() || !maps.EqualFunc(rt.teamApplied, rt.teamEgress, slices.Equal) {
		rt.teamApplied, rt.teamAppliedAt = maps.Clone(rt.teamEgress), time.Now()
	}
	return nil
}
