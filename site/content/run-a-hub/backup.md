---
title: Back up and restore
description: "Back up the data directory and volumes on a schedule, and restore from a backup."
weight: 2
---

The commands here assume the layout of [Run it as a service](../service/):
the hub runs as a system unit named `rulo` with its data directory at
`/home/rulo/.rulo`, and you run them as the owner of `/opt/rulo`, with
`sudo` on the lines that need root. A hub you start by hand (`./bin/rulo`,
data in `~/.rulo`) is stopped and started however you run it, and gets its own
`--data-dir`.

## What a backup holds

A hub's state is in two places: its data directory (`--data-dir`, default
`~/.rulo`, or `~/.spool` on a hub from before the rename) and one docker volume per contained loop, `rulo-ws-<loop id>`,
or `spool-ws-<loop id>` for a loop made before the rename, which holds the
loop's sessions, memory, workspace and the tools it installed.
A backup that copies only the directory brings every docker loop back with
no memory.

The backup script, installed as `rulo-backup.sh`, writes three files:

| File | Holds | Keep it |
|---|---|---|
| `rulo-data-<ts>.tar.gz` | the data directory without its two credentials or an unfinished cloud sign-in (`rulo.db`, `files/`, `homes/`, `worktrees/`) | with your backups |
| `rulo-volumes-<ts>.tar.gz` | every `rulo-ws-*` and `spool-ws-*` volume, and a manifest naming each volume's loop; none with `--no-volumes` | with your backups |
| `rulo-keys-<ts>.tar` | `hub.key` and `operator-token` | **apart** from the data file, e.g. in a password manager or on another host |

The script names its files after the name it runs as: as
`rulo-backup.sh`, the names above; as `spool-backup.sh`, where a hub
from before the rename installed it, `spool-data-`, `spool-volumes-` and
`spool-keys-`. Either way it backs up the `rulo-ws-*` volumes as well as
the `spool-ws-*` ones, and reads `spool.db` where a hub has it. The
restore script reads the files of either name, and `--keep` counts both
as one history, so backups from before and after the rename sit side by
side in the same directory.

Every secret in the database is sealed under `hub.key`. The data
file without the keys file holds them only as ciphertext, and grants no API
access. Keep the two apart and a leaked copy of either is not enough. The
volumes file is still sensitive: a workstation volume holds whatever its
loop holds, its own GitHub token included. All three files are written 0600.

Install `pigz` (`sudo apt install pigz`) and the backup and the restore
compress on every core; without it, `gzip` uses one. A backup from
before v0.6.0 holds its volumes inside the data file, and the restore still
reads it that way.

A volume is found by its name, `rulo-ws-<loop id>` or `spool-ws-<loop id>`,
not by its labels. A
volume made by hand, as when loops move over from another machine, has no
labels, and the hub runs on it all the same. The backup lists such a
volume as `no loop labels` and takes its loop id from the name. A restore
creates it with the labels, so later backups list it by its loop. A
script from before that change skipped such volumes without a word.

## Installing the scripts

Run the scripts from a copy installed in `/usr/local/sbin`. Each release
archive carries its own pair under `scripts/`. Install them from the
release the hub runs, in the directory the [From a release](../../start/from-a-release/)
block unpacked it in:

```bash
cd /opt/rulo && v=vX.Y.Z; p=linux_amd64         # the release the hub runs; linux_arm64 on ARM
sudo install -d -m 700 /var/backups/rulo    # where the backups below are written
for s in rulo-backup.sh rulo-restore.sh; do
  sudo install -m 755 "rulo_${v}_${p}/scripts/$s" "/usr/local/sbin/$s"
done
```

`rulo upgrade` does this for you: it installs the target's own two
scripts before its backup. The block above is for a first install and an
upgrade by hand ([Upgrade](../upgrade/)).

The scripts need nothing else from the release. The commands below call
them from `/usr/local/sbin`.

## Taking one

The hub must be stopped. The database runs in WAL mode, so a copy taken under a
running hub can miss its latest commits, and a loop that is awake is writing
to its volume. The script refuses when a process holds the database open. It
stops running workstation containers for the copy and starts them again
afterwards. It reads volumes through the local workstation image named as
the script is, `rulo-workstation` for `rulo-backup.sh`, or the other name's
where only that one is built, and never pulls one.

Run it as the hub's user or as root. The open-file check sees only the
caller's processes, so run as anyone else it would pass against a running
hub.

```bash
sudo systemctl stop rulo                   # or stop the hub however you run it
sudo /usr/local/sbin/rulo-backup.sh --data-dir /home/rulo/.rulo --out /var/backups/rulo
sudo systemctl start rulo
```

Loops are paused while the copy runs: seconds for a small fleet, longer once
volumes hold installed toolchains. Move the keys file off the host.

## Nightly, with a timer

Two units run the backup each night, with the hub as the system unit
`rulo` above.

`/etc/systemd/system/rulo-backup.service`:

```ini
[Unit]
Description=Rulo backup

[Service]
Type=oneshot
Environment=RULO_BACKUP_KEEP=7
EnvironmentFile=-/etc/default/rulo-backup
ExecStartPre=/usr/bin/systemctl stop rulo
ExecStart=/usr/local/sbin/rulo-backup.sh --data-dir /home/rulo/.rulo \
    --out /var/backups/rulo --keep ${RULO_BACKUP_KEEP}
# Runs when the backup fails too, so the hub is never left stopped.
ExecStopPost=/usr/bin/systemctl start rulo
```

`/etc/systemd/system/rulo-backup.timer`:

```ini
[Unit]
Description=Nightly Rulo backup

[Timer]
OnCalendar=*-*-* 03:15:00
# A night the box was off runs once at the next boot.
Persistent=true

[Install]
WantedBy=timers.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now rulo-backup.timer
sudo systemctl start rulo-backup.service     # one backup now, to check it works
systemctl list-timers rulo-backup.timer      # the last and next run
systemctl status rulo-backup                 # the last result
journalctl -u rulo-backup -n 50              # the script's output, and its reason when it fails
```

The backup runs as root. A failed one leaves the hub running and
`rulo-backup` failed, and the reason is in the journal. To keep a
different number of backups, put `RULO_BACKUP_KEEP=14` in
`/etc/default/rulo-backup`. No upgrade writes that file. Stop the timer
before an upgrade, `rulo upgrade` too, or a restore
(`sudo systemctl stop rulo-backup.timer`), and start it again after, so
the backup doesn't start the hub partway through.

A hub set up before the rename keeps its `spool-backup` units: they name
`/usr/local/sbin/spool-backup.sh`, which the upgrade keeps as a link to
`rulo-backup.sh` until 1.1, so they go on working. Swap them for the units
above before then. A nightly line in root's crontab, from before v0.9.0,
does the same without a record of the last run. To swap it for the units, delete the line
(`sudo crontab -e`) and install the units as above.

`--keep 7` deletes all but the newest seven backups in `--out` once the new
one is written. Pick the count your disk holds: each backup takes
about the data directory plus the workstation volumes, compressed, and
`rulo upgrade` refuses to start when `/var/backups/rulo` lacks room for
its own copy of the data directory. A backup there is the data, keys and volumes files
that share a timestamp, and each goes whole. A failed run deletes nothing,
and no file the script didn't name is touched. Each `rulo upgrade` also
leaves its backup in `/var/backups/rulo`, under the same names, so the
nightly run counts it and in time deletes it like the others. Copy one off
the host first if you want it kept. Without `--keep`, the script deletes
nothing.

A hub with only bare loops, or no docker on the host, passes `--no-volumes`.
A bare loop's sessions live under the hub user's `~/.claude/projects/`, which
this script does not copy.

## Restoring

```bash
sudo /usr/local/sbin/rulo-restore.sh --data rulo-data-<ts>.tar.gz \
  --volumes rulo-volumes-<ts>.tar.gz \
  --keys rulo-keys-<ts>.tar --data-dir /home/rulo/.rulo
sudo systemctl start rulo                  # or start the hub however you run it
```

A backup that wrote no volumes file (one taken with `--no-volumes`, or on a
docker hub with no workstation volume yet) restores without `--volumes`.

Run as root, restore gives every file it writes to the owner the backup
recorded, the hub's user, keys included. Restore never overwrites
anything. The data directory must be missing or empty, and no volume the
backup names may exist yet. All checks run before anything is written. To
restore over a broken hub, move its data directory aside, and remove
each volume the refusal names along with the workstation container that
mounts it. Docker refuses to remove a volume a container still uses, even
a stopped one. Find the container by the volume, not by its name: a
workstation made again since the rename is `rulo-ws-<id>` on the loop's
`spool-ws-<id>` volume.

```bash
docker ps -aq --filter volume=<volume> | xargs -r docker rm -f
docker volume rm <volume>
```

The containers need nothing more: the hub provisions one on a loop's next
wake and reuses the restored volume. On a new host, pull the images first
with `rulo images | sh`.

Check it worked:

- The hub starts. A sealed database with a missing or wrong `hub.key` makes
  it exit 1 at once, saying so.
- `sudo curl -H "Authorization: Bearer $(sudo cat /home/rulo/.rulo/operator-token)" http://127.0.0.1:8080/api/loops`
  returns your loops.
- A docker loop answers a message and remembers what it knew.
- Access is what the backup held, not what you last set. Any user, link,
  allowed sender or block changed after the backup was taken is back to its
  old state, so a person removed since then can reach the loops again. Check
  Settings → Users and access before you let the fleet run.

**Lost the keys file?** Restore without `--keys`. The hub refuses to start
until `hub.key` is back. Starting it once with `--forget-secrets` gives up
every sealed secret instead: connections are revoked, bots unbound and the
setup-token cleared, so you enter them again. A new
`operator-token` is minted at that start. Under the systemd unit its
stdout goes nowhere, so read the token with `rulo token`.

A restored `worktrees/` points at each loop's source repository by path. If
that repository moved, run `git worktree repair` in it.
