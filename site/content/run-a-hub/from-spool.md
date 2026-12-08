---
title: Coming from Spool
description: "Upgrade a hub set up under Spool's name to Rulo, and what keeps its old name."
weight: 4
---

Rulo was called Spool until v0.9.0. A hub set up under that name upgrades
with its own command and loses nothing: its loops, sessions, logins,
channels and workstations come through.

```bash
sudo spool upgrade --dry-run    # the plan; changes nothing
sudo spool upgrade              # the latest release
```

v0.10.0 is the first Rulo release, the bridge from v0.9. A release built
after the repository takes Rulo's name is signed under that name, and a
v0.9 binary's attestation check fails it. So if a release newer than
v0.10.0 is out, name the bridge, then upgrade again from it:

```bash
sudo spool upgrade v0.10.0      # the bridge
sudo spool upgrade              # then the latest release
```

That is the upgrade on [Upgrade](../upgrade/), run by the hub's own
binary. It installs the new release over the binary the unit runs, under
the name the unit runs it by, so the hub goes on as `spool` with the same
unit, user and paths. The binary answers to the name it is run as: every
subcommand works as `spool …` on that host, and the commands the control
room prints for it say `spool`.

## What keeps its old name

The binary, its unit, user and paths, and the data directory keep their
names. Until 1.1, all of these keep working:

- **The binary and its unit.** `spool`, `spool-hook` and `spool-github`
  where the unit names them, the unit `spool`, its user, and its install
  directory. `rulo upgrade` finds the unit `spool` when no `rulo` one is
  installed.
- **The data directory and database.** `~/.spool` and `spool.db`, used
  wherever no `~/.rulo` or `rulo.db` exists. Nothing moves a live data
  directory. A data directory holding both `spool.db` and `rulo.db` is
  refused, by the hub, the upgrade and the backup, since either could be
  an empty one beside the fleet: move the one that isn't your fleet
  aside, with its `-wal` and `-shm` files.
- **The images.** A hub run as `spool` pulls and runs `spool-workstation`
  and `spool-egress`.
- **The backup scripts and units.** The upgrade installs the scripts as
  `rulo-backup.sh` and `rulo-restore.sh`, and leaves
  `/usr/local/sbin/spool-backup.sh` and `spool-restore.sh` as links to
  them, so `spool-backup` units go on working. `--backup-dir` stays
  `/var/backups/spool` while only that one exists, and the scripts read
  `SPOOL_DATA_DIR` where `RULO_DATA_DIR` isn't set.

These stay for good, because backups and history outlive the hub that
wrote them:

- **Backups.** A restore reads `spool-data-`, `spool-volumes-` and
  `spool-keys-` files as well as `rulo-` ones, and `--keep` counts both as
  one history. The backup and restore match workstation volumes of both
  names.

## What moves at each loop's next wake

The docker state takes the new names under a running hub. When a loop
next wakes, the hub stops its workstation, copies the loop's home from
the `spool-ws-<loop id>` volume to `rulo-ws-<loop id>`, and starts it
again as `rulo-ws-<loop id>` behind the `rulo-egress` wall. That first
wake after the upgrade takes as long as the copy. The hub takes the old
wall's proxy down when it starts, so a workstation still behind the old
wall has no way out until its loop wakes.

A Langfuse beside the hub is joined to the new wall by the hub at each
wake, so its traces keep arriving. Its `langfuse.env` names the old wall
until an upgrade run by a Rulo build rewrites that one line
([Upgrade](../upgrade/)).

The hub checks for free disk before a copy. When there isn't enough, it
leaves the loop on its old volume and says so in its log. The old
`spool-ws-<loop id>` volume is kept as the way back, and deleting the
loop removes both. The next upgrade run by a Rulo build removes the old
volume once the loop runs on a finished copy, along with the old wall's
empty networks ([Upgrade](../upgrade/)).

## Moving to the new names

Nothing needs to move before 1.1. A new install follows
[Run it as a service](../service/), with the new names throughout.
