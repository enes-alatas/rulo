package docker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/enes-alatas/spool/internal/runtime"
)

// A loop's home moves from the volume a hub before the rename made,
// spool-ws-<loop>, to rulo-ws-<loop> when its workstation is next made
// (ADR-0074). Docker has no volume rename, so the home is copied, with the
// workstation stopped, and the old volume is kept as the rollback until
// the next upgrade removes it.
//
// until 1.1 (ADR-0074)

// homeCopiedMarker is the file a copy of a home ends with, relative to the
// home: a new volume without it holds a copy that was cut short, which is
// never run on and is copied again.
const homeCopiedMarker = ".rulo/home-copied"

// moveTimeout bounds one home's copy. A home of many gigabytes takes
// minutes; one that takes longer than this is left on its old volume, and
// the copy is tried again at the next hub run.
const moveTimeout = 30 * time.Minute

// moveNoRoom is the move script's exit status when the disk can't hold a
// copy of the home, as moveScript spells it: EX_TEMPFAIL, since freeing disk lets the next try
// through.
const moveNoRoom = 75

// moveScript copies the old home at /from into the new volume at /to. It
// leaves a complete copy alone, and clears a partial one before copying
// again. It checks the disk first, keeping a tenth of the home and 64 MiB
// spare. Inside the copy, .spool/files moves to .rulo/files and leaves a
// link, since past envelopes quote paths under the old one, and the stale
// MCP config from before the rename, which holds the loop's hub token, is
// dropped. The marker is written last, after a sync. It uses only what
// ADR-0018 has every workstation image carry: sh and coreutils.
const moveScript = `set -e
[ -e /to/` + homeCopiedMarker + ` ] && exit 0
rm -rf /to/..?* /to/.[!.]* /to/*
need=$(du -sk /from | cut -f1)
free=$(df -Pk /to | tail -n 1 | tr -s ' ' | cut -d ' ' -f 4)
if [ "$free" -le $((need + need / 10 + 65536)) ]; then
	echo "the copy needs ${need} KiB and ${free} KiB are free" >&2
	exit 75
fi
cp -a /from/. /to/
owner=$(stat -c %u:%g /from)
mkdir -p /to/.rulo
chown "$owner" /to/.rulo
if [ -d /to/.spool/files ] && [ ! -L /to/.spool/files ]; then
	if [ -d /to/.rulo/files ]; then
		cp -a /to/.spool/files/. /to/.rulo/files/
		rm -rf /to/.spool/files
	else
		mv /to/.spool/files /to/.rulo/files
	fi
	ln -s ../.rulo/files /to/.spool/files
	chown -h "$owner" /to/.spool/files
fi
rm -f /to/.spool-mcp.json
sync
touch /to/` + homeCopiedMarker + `
chown "$owner" /to/` + homeCopiedMarker

// moveHome copies loopID's home from its old volume into the new one, and
// reports whether the loop now runs on the new one. The workstation is
// gone by now. newExists is whether the new volume was there before this
// try.
//
// A copy that can't be made leaves the loop on its old volume, saying why,
// and is tried again at the next hub run (moveDue), but only while the old
// volume is known to hold the current home: when the new one is made by
// this try, or when the script ran and answered, which it gets past the
// marker only when the home never moved. Once a move is done the old
// volume is a stale snapshot, kept as the rollback, so a helper that fails
// before the script can answer, beside a new volume that may hold the
// moved home, fails the wake with an error instead, and the wake retries.
func (rt *Runtime) moveHome(ctx context.Context, spec runtime.Spec, newExists bool) (bool, error) {
	rt.markMoveTried(spec.LoopID)
	from, to := legacyContainerName(spec.LoopID), containerName(spec.LoopID)
	helper := "rulo-move-" + spec.LoopID
	stay := func(err error, detail ...any) (bool, error) {
		if newExists {
			return false, fmt.Errorf("moving the workstation home to %s: %w", to, err)
		}
		slog.Default().Warn("workstation stays on its volume from before the rename",
			append([]any{"loop", spec.LoopName, "volume", from, "err", err}, detail...)...)
		return false, nil
	}
	// one a hub stopped mid-copy left running would write on under this one
	if _, err := rt.command(ctx, startTimeout, "rm", "--force", helper); err != nil && !notFound(err) {
		return stay(err)
	}
	if !newExists {
		volumeArgv := append([]string{"volume", "create"}, labelArgs(spec)...)
		if _, err := rt.command(ctx, queryTimeout, append(volumeArgv, to)...); err != nil {
			return stay(err)
		}
	}
	slog.Default().Info("moving workstation home to its new volume", "loop", spec.LoopName, "from", from, "to", to)
	started := time.Now()
	// Root for cp -a to keep every owner, but nothing more: no network, no
	// privilege to gain, a read-only root filesystem, and the old home
	// read-only. The image's own entrypoint, if it has one, is skipped.
	_, err := rt.command(ctx, moveTimeout, "run", "--pull=never", "--rm", "--name", helper,
		"--network", "none", "--cap-drop", "NET_RAW", "--user", "0:0",
		"--security-opt", "no-new-privileges", "--read-only", "--entrypoint", "sh",
		"--volume", from+":/from:ro", "--volume", to+":/to",
		workstationImage(spec, rt.defaultImage), "-c", moveScript)
	if err == nil {
		slog.Default().Info("moved workstation home to its new volume", "loop", spec.LoopName, "volume", to,
			"took", time.Since(started).Round(time.Second))
		return true, nil
	}
	// killing the client leaves the container copying (ADR-0018)
	_, _ = rt.command(context.Background(), startTimeout, "rm", "--force", helper)
	var failure *cliError
	if !errors.As(err, &failure) || !scriptAnswered(failure.exitCode) {
		return stay(err)
	}
	if failure.exitCode == moveNoRoom {
		slog.Default().Warn("workstation stays on its volume from before the rename: not enough free disk to copy it",
			"loop", spec.LoopName, "volume", from, "detail", failure.stderr)
		return false, nil
	}
	slog.Default().Warn("workstation stays on its volume from before the rename", "loop", spec.LoopName, "volume", from, "err", err)
	return false, nil
}

// scriptAnswered is whether a docker run's exit status is its script's:
// docker keeps 125 to 127 for failing to run it, and a client killed by
// its timeout has none (-1).
func scriptAnswered(exitCode int) bool { return exitCode > 0 && exitCode < 125 }

// moveDue reports whether a workstation running on volume should be made
// again so its home moves: it is on the old volume, and this hub run has
// not tried the move yet. A move that failed is tried once a run, so a
// full disk costs each such workstation one restart per hub start, not one
// per wake.
func (rt *Runtime) moveDue(loopID, volume string) bool {
	if volume != legacyContainerName(loopID) {
		return false
	}
	rt.namesMu.Lock()
	defer rt.namesMu.Unlock()
	return !rt.moveTried[loopID]
}

func (rt *Runtime) markMoveTried(loopID string) {
	rt.namesMu.Lock()
	defer rt.namesMu.Unlock()
	if rt.moveTried == nil {
		rt.moveTried = map[string]bool{}
	}
	rt.moveTried[loopID] = true
}

// HomeCopiedCheck is the docker command line, without "docker", that
// exits 0 when volume holds a finished copy of a home and 1 when it holds
// none, for the upgrade to tell a loop that moved (#1831). It reads the
// volume read-only from a container that can do nothing else: no network,
// a read-only root, no privilege to gain, and of root's capabilities only
// DAC_READ_SEARCH. That one it needs: the volume's root is the loop's
// home, which its owner may keep from everyone else (0750 from useradd,
// or a loop's own chmod 700 ~). The image's entrypoint is skipped.
//
// until 1.1 (ADR-0074)
func HomeCopiedCheck(volume, image string) []string {
	return []string{
		"run", "--pull=never", "--rm", "--network", "none",
		"--cap-drop", "ALL", "--cap-add", "DAC_READ_SEARCH",
		"--security-opt", "no-new-privileges", "--read-only", "--user", "0:0", "--entrypoint", "sh",
		"--volume", volume + ":/home-copy:ro", image,
		"-c", "test -e /home-copy/" + homeCopiedMarker,
	}
}
