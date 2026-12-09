---
title: Upgrade
description: "Move a hub to a new release with rulo upgrade, and roll back if it fails."
weight: 3
---

An upgrade installs a new release's binaries, pulls its images, and starts
the hub on the same data directory. The hub migrates its database forward
at its first start. No release migrates it back, so the
backup taken just before that start is the way back. Take it every time.

## With `rulo upgrade`

```bash
sudo /opt/rulo/bin/rulo upgrade --dry-run    # the plan, with the unit's paths; changes nothing
sudo /opt/rulo/bin/rulo upgrade              # the latest release; or vX.Y.Z, or main
```

It does the steps below in their order. It reads the binary,
the data directory and the images from the unit (`--unit`, default
`rulo`, or `spool` when only that one is installed), and checks the new build before anything stops. A release is
checked by its checksum, and by `gh attestation verify` run as you if you
have `gh` 2.49 or later and are logged in; without that it warns, and
`--require-attestation` makes it refuse. Ubuntu's and Debian's own `gh`
packages can be older: install it from cli.github.com's apt repository
([Linux install](https://github.com/cli/cli/blob/trunk/docs/install_linux.md)).
A target that doesn't know a migration the database has applied is
refused. It then stops the hub, installs the target's backup and restore
scripts as `rulo-backup.sh` and `rulo-restore.sh` in `/usr/local/sbin`,
keeping those there as `*.previous`, and turns `spool-backup.sh` and
`spool-restore.sh`, where they are, into links to them, so a backup timer
that names the old path keeps working. It backs up the data directory with
that `rulo-backup.sh --no-volumes` into `/var/backups/rulo`, or
`/var/backups/spool` while only that one exists (`--backup-dir`, which must lie
outside the data directory and is checked before anything stops), installs,
starts, and waits two minutes for the hub to answer at the target
version. If it doesn't, the command rolls the binary, the images, the
data directory and the scripts back, restoring with the target's
`rulo-restore.sh` before the previous one goes back, leaves the volumes, and prints where the
backup and the failed data directory are. Each step prints as it
starts, with the time since the run began.

The scripts run as the unit's `User=`, not as root. The backup
writes into a fresh directory of that user's beside `--backup-dir`, and the
upgrade copies each file it names into `--backup-dir` as root's, mode
`0600`, then removes that directory. A rollback's restore reads copies
handed over the same way. Where the data directory's parent isn't the
hub user's, the restore runs as root, as it makes the directory there;
`--dry-run` says which. A unit with no `User=` runs both as root.

The upgrade's backup leaves out the workstation volumes. The upgrade
changes none, and a rollback restores none, so copying them would only
keep the hub down longer. So it isn't a full backup: keep the
[scheduled one](../backup/) running for the volumes.

A hub with [Langfuse](../../guides/langfuse/) beside it has one more
step once the new hub answers. A `langfuse.env` written before the rename
names the old egress wall, `SPOOL_EGRESS_NETWORK=spool-egress`. The
upgrade rewrites that one line as `RULO_EGRESS_NETWORK=rulo-egress`,
keeping the file's mode and owner. If Langfuse was running, the upgrade
runs its `docker compose ... up -d` again; a stopped one stays stopped.
This is the one file of yours the upgrade edits, and it names the file
when it does. It finds the file through the `langfuse-web` container. It leaves the file alone
when the line names a network of your own, when the compose file beside
it doesn't read `RULO_EGRESS_NETWORK` yet, or when the new wall isn't
there yet, and says which. A failure here only warns: the hub is already
upgraded, and it joins Langfuse to the new wall at each wake anyway.
`--dry-run` shows the rewrite and the compose command. A hub with no
Langfuse gets no step. The step is in the binary that runs the
upgrade, so a hub on v0.9 gets it from its second upgrade on.

After that, the upgrade removes what loops that moved to the new names
left behind. Each old `spool-ws-<loop id>` volume whose loop runs on a
finished copy goes. So does each old wall network, `spool-egress` and
`spool-egress-loop-<loop id>`, that has nothing on it. It names each one
it removes. It keeps the volume of a loop that hasn't moved yet or whose
copy didn't finish, and a network something is still on, and says why.
An old wall named after an egress image of your own is never removed:
the upgrade names it, and once it's empty you remove it with
`docker network rm`. `--dry-run` lists what would go and what stays. Like
the Langfuse step, this is in the binary that runs the upgrade, so the
old volumes stay through a hub's first upgrade from v0.9 as the way back.

Before it builds or pulls, the upgrade tags the images the hub runs as
`rulo-workstation:spool-previous` and `rulo-egress:spool-previous`, and
a rollback tags them back. They stay until the next upgrade moves them;
`docker image rm` them to reclaim the space once the new hub is checked.
A hub run as `spool` runs `spool-workstation` and `spool-egress` instead.
Until 1.1, a hub whose own name's image isn't built runs the other name's
where that one is, so a hub upgraded from v0.9 keeps the images it had.

`main`, or a tag with `--from-source <checkout>`, is built in the
checkout as its owner. A release from v0.6.0 on is downloaded; one
before v0.6.0 ships no binaries, so it needs `--from-source`. An
upgrade run by a `spool` from before v0.9.0, or to a release from
before it, installs no scripts and needs them installed already:
[Installing the scripts](../backup/#installing-the-scripts). A hub upgraded with
`--no-unit` as its own user keeps the scripts it has, since that user
can't write `/usr/local/sbin`.

The build runs in the owner's login shell, which isn't interactive, so it
reads `~/.profile` and not `~/.bashrc`. It loads a Node or Go that nvm,
fnm, volta or asdf installed in its default place, and finds Go in
`/usr/local/go/bin`. Before anything stops, even on `--dry-run` under
`sudo`, it checks that `git`, `make`, `go`, `node`, `npm` and `docker` are
there and that the owner can use docker without sudo. It names whatever is
missing. A tool installed anywhere else needs its `PATH` set in
`~/.profile`. Check what the build sees with:

```bash
sudo runuser -l "$USER" -c 'command -v go; command -v node; command -v npm'
```

The steps [by hand](#by-hand) are the fallback, and the reference for
what the command does.

## With `spool upgrade`

A hub set up before the rename to Rulo runs as `spool`. It upgrades the
same way with its own binary, `sudo spool upgrade`, which does all of the
above under the hub's old names. [Coming from Spool](../from-spool/) says
what keeps its old name.

## A hub with no unit

A hub you started by hand, such as `./bin/rulo` on a Mac with its data
in `~/.rulo`, has no unit to read. Upgrade it as the user who runs it,
**without** `sudo`, with the binary it runs:

```bash
./bin/rulo upgrade --no-unit --dry-run     # the plan; changes nothing
./bin/rulo upgrade --no-unit               # the latest release; or vX.Y.Z, or main
```

`--no-unit` is implied where there is no `systemctl`. `--data-dir` names
the data directory if it isn't `~/.rulo`, or `~/.spool` where only that one
exists.

- **Finding the hub.** The upgrade finds the hub by the one process
  holding its database open, through `lsof`, and reads its flags from its
  command line. On a Mac, `ps` can't show where a path with a space in
  it splits, so the upgrade refuses such a command line: start the hub
  from paths with no spaces. It refuses if that process runs another binary than the
  one you ran, and names the right one.
- **Stopping and starting.** The upgrade stops the hub with SIGTERM, as
  systemd would. It can't start one in your terminal, so it prints the
  command line the hub ran with. Type that where you started the hub
  before. On a terminal that prompt is bold yellow, and a short line
  under it blinks with the time left until the wait runs out; `NO_COLOR=1` turns
  that off. The upgrade waits ten minutes for the hub to answer at the
  target, and rolls back if it doesn't. A rollback asks you the same
  way to start the previous build.
- **Backups.** The backup goes into `rulo-backups` beside the data
  directory, so `~/rulo-backups` for `~/.rulo`, or into `spool-backups`
  while only that one is there, unless you name another with
  `--backup-dir`. The [installed scripts](../backup/#installing-the-scripts)
  are needed as for a unit.
- **No docker.** If your user reaches no docker, as on a hub of bare
  loops only, the upgrade leaves the images alone and says so.

## By hand

The commands assume the layout of [Run it as a service](../service/): a
release installed in `/opt/rulo`, which you own, and the hub run as a
system unit named `rulo`. The binary the unit runs and the data directory
are read from the unit itself (step 1 below), so a hub set up some other
way upgrades the same. Run them as the owner of `/opt/rulo`, who can also
run `docker`. `sudo` marks the lines that need root: the unit, the
scripts, and anything under `/usr/local/sbin` or `/home/rulo`.

## Before you start

1. **Find what the unit runs.** The upgrade replaces that binary and backs
   up that data directory, wherever they are. Run this in the shell you
   upgrade from:

   ```bash
   unit=$(systemctl show rulo -p ExecStart)
   BIN=$(printf '%s' "$unit" | sed -n 's/.*path=\([^ ;]*\).*/\1/p')
   DATA=$(printf '%s' "$unit" | sed -n 's/.*--data-dir[= ]\([^ ;]*\).*/\1/p')
   echo "binary: ${BIN:?no unit named rulo}  data: ${DATA:?no --data-dir in the unit; set DATA by hand}"
   ```

   With the unit above, these are `/opt/rulo/bin/rulo` and
   `/home/rulo/.rulo`. A unit that runs a copy elsewhere, such as
   `/usr/local/bin/rulo`, is why the block below installs the new build
   where `$BIN` is.
2. **Read what changed.** Note the running build with `"$BIN" --version`.
   Read every release's notes between that build and the target on the
   [releases page](https://github.com/enes-alatas/rulo/releases). Then check
   [Release-specific steps](../../reference/release-steps/) for anything
   between your version and the target.
3. **Keep the build you are leaving**, so a rollback needs no download:

   ```bash
   cd /opt/rulo
   cp "$BIN" bin/rulo.previous
   ```

## Upgrading

```bash
v=vX.Y.Z; p=linux_amd64                      # the target tag; linux_arm64 on ARM
base=https://github.com/enes-alatas/rulo/releases/download/$v
dl=$(mktemp -d) && cd "$dl"                  # private to you: nothing swaps the file after the check
curl -fsSLO "$base/rulo_${v}_${p}.tar.gz" -O "$base/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS     # the file is the release's
gh attestation verify "rulo_${v}_${p}.tar.gz" --repo enes-alatas/rulo    # optional: the release workflow built it;
                                             # v0.10.0 and older: --repo enes-alatas/spool
tar -xzf "rulo_${v}_${p}.tar.gz"
for s in rulo-backup.sh rulo-restore.sh; do  # refresh the installed scripts first
  sudo install -m 755 "rulo_${v}_${p}/scripts/$s" "/usr/local/sbin/$s"
done

sudo systemctl stop rulo
sudo /usr/local/sbin/rulo-backup.sh --data-dir "$DATA" --out /var/backups/rulo
sudo install -m 755 "rulo_${v}_${p}/rulo" "rulo_${v}_${p}/rulo-hook" "rulo_${v}_${p}/rulo-github" "$(dirname "$BIN")/"
"$(dirname "$BIN")/rulo" images              # read it: two pulls by digest, two tags
"$(dirname "$BIN")/rulo" images | sh         # run them
cd /opt/rulo && rm -rf "$dl"

sudo systemctl start rulo
```

Each image is pulled by digest, which is its check, and tagged with the
name the hub runs, so the hub replaces the workstations at their next
wake. The images are pulled with the hub stopped, so no loop moves to them
before the new hub starts.

Do not use the control room's **Recreate workstation** for this. It removes
the volume too, and with it the loop's memory and workspace.

The checksum catches a broken download. The attestation also catches a
file and checksums that were swapped together, so run it if you have `gh`.
An image's attestation is checked the same way:
`gh attestation verify oci://<image>@sha256:… --owner enes-alatas`, with the
references `rulo images` prints.

To try a release before upgrading to it, run `scripts/release-smoke.sh
vX.Y.Z` from a clone on a throwaway VM with Docker. It installs the
release the way [From a release](../../start/from-a-release/) does, checks the checksum and attestations, and starts a
hub on its images with a data directory of its own. Never run it on the
fleet's host: it retags the workstation and egress images, and it
refuses a daemon that already runs a hub's containers. The release
workflow runs the same check after every tag.

### From a checkout

A hub built from source upgrades in its checkout instead of from a
download: `git fetch --tags origin && git checkout vX.Y.Z`, then
`make build` and `make image` in place of the download and `images`
lines, with the hub still running, so the outage is only the backup and
the start. A checkout's build is `bin/rulo`, with `bin/spool` a link to it
until 1.1, and `make image` tags the images under both names
(`rulo-workstation` and `spool-workstation`, `rulo-egress` and
`spool-egress`). It installs the backup
scripts from `scripts/spool-backup.sh` and `scripts/spool-restore.sh`
(`git show origin/main:scripts/$s`). Don't fall back to `make server`:
it skips the web UI and embeds whatever older build is left in
`web/dist`.

**To main, between releases.** Check out `main` with
`git checkout main && git pull --ff-only origin main`. `git fetch` alone
moves `origin/main`, not your `main`, so checking out `main` after it
builds the commit you already run. `git describe --tags` then names the
build, such as `v0.5.1-159-g8691220`.

**A target of v0.5.1 or earlier** doesn't notice a rebuilt image. Before
starting it, remove the containers, never the volumes:
`docker rm -f $(docker ps -aq --filter label=spool.loop.id) spool-egress-proxy`.
The hub provisions each from the new image at its loop's next wake, on
the same volume. A later hub replaces them itself at that wake.

## Checking it worked

- `curl -s http://127.0.0.1:8080/api/version` names the target tag, and
  `curl -s http://127.0.0.1:8080/api/health` answers `{"ok":true}`. That
  is the hub's answer. A loop names the build its session started on until
  its next rotation, so a loop still quoting the old build proves nothing.
- `journalctl -u rulo -n 100` shows `runtime ready`, and no `level=ERROR` since the
  start.
- Sign in to the control room. Every loop is listed, and the Fleet page shows
  no loop failing.
- Message one docker loop and wait for its answer. That wake is what
  provisions its container from the new image. `docker ps --filter
  label=spool.loop.id` then lists it again.

## Rolling back

To roll back, return to the previous build and restore the backup taken
during the upgrade. Anything the fleet did after the upgrade (messages,
memory, loop changes) is lost.

Starting the old binary on the migrated database is not supported. The old
binary skips migrations it doesn't know, then reads tables in a shape it was
never written for.

`$BIN` and `$DATA` are the ones step 1 of [Before you start](#before-you-start)
read; read them again in a new shell.

```bash
sudo systemctl stop rulo
cd /opt/rulo
sudo install -m 755 bin/rulo.previous "$BIN"
"$BIN" images | sh                          # the previous release's images

sudo mv "$DATA" "$DATA.failed-upgrade"
docker rm -f $(docker ps -aq --filter label=spool.loop.id) rulo-egress-proxy spool-egress-proxy
docker volume rm $(docker volume ls -q --filter name=spool-ws- --filter name=rulo-ws-)   # by name: a volume may carry no labels
sudo /usr/local/sbin/rulo-restore.sh --data /var/backups/rulo/rulo-data-<ts>.tar.gz \
  --volumes /var/backups/rulo/rulo-volumes-<ts>.tar.gz \
  --keys /var/backups/rulo/rulo-keys-<ts>.tar --data-dir "$DATA"

sudo systemctl start rulo
```

`docker volume rm` destroys the volumes as they stood after the upgrade. Run
it only once you have the backup's data and volumes files in hand. A backup
taken before v0.6.0 has no volumes file: leave out `--volumes`, and the
restore reads the volumes from the data file. Keep
`$DATA.failed-upgrade` until the rolled-back hub is checked, then delete it:
it holds the same credentials as the live directory.

The restore runs from `/usr/local/sbin`, so it works whatever the previous
build is. Don't refresh the installed copy during a rollback.

A rollback to a build from before v0.8.0 refuses the session start of every
cloud loop whose environment was given the newer setup script, which sends
a field the older hub doesn't take. Those loops then don't run until you
paste the setup view's script into each environment again. A rollback that
`rulo upgrade` makes on its own, when the new build doesn't answer,
happens before anyone could paste the newer script, so it needs nothing.
A build from v0.8.0 on drops a hook field it doesn't know, so a rollback to
one of those needs no paste for a field a newer script adds.

If the new hub never started (a failed download, or a stop before `systemctl
start`), the database was not migrated. Putting `bin/rulo.previous` back
where the unit runs it (`$BIN`) and starting is then enough.
