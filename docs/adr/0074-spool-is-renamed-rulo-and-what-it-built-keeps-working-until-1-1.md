# ADR-0074: Spool is renamed Rulo, and what it built keeps working until 1.1

Date: 2026-12-03 · Status: accepted (the operator's decisions of 2026-12-03, recorded on epic #1785 and issue #1786) · Amended: 2026-12-03; 2026-12-04 (§3.4, the egress binary keeps its path until 1.1 and the aux home is renamed outright, #1793); 2026-12-04 (§3.4, a default image falls back to the other name's when only that one is on the host, #1817); 2026-12-04 (§2, `/api/version` names the run name, #1821); 2026-12-04 (§3.4 and D3, how the wall is named and a home is moved, #1808); 2026-12-04 (D3, when the hub joins Langfuse to the new wall, #1809); 2026-12-04 (D3, what the upgrade removes of a moved loop's old state, #1831); 2026-12-05 (§3.5, the hub's other messages that name the product, #1840); 2026-12-05 (§2, the hub's text names the command it runs as, #1848); 2026-12-05 (§3.2, a checkout builds rulo and links the old names, #1802); 2026-12-08 (§3.1, a data directory holding both databases is refused, #1885) · Relates to: ADR-0028, ADR-0048, ADR-0052, ADR-0056, ADR-0057, ADR-0061, ADR-0064, ADR-0073

## Context

The operator decided on 2026-12-03 that the product is renamed **Rulo**
before 1.0. In prose it is "Rulo". The binary, paths and identifiers are
`rulo`, and its homes are rulo.sh and tryrulo.com. The repository is
renamed in place; moving it to an organization is a later decision.

The operator also set the compatibility rule:

- Everything an operator configured or installed under the old name keeps
  working until 1.1.
- From 1.0 on, nothing an end user sees mentions the old name.
- A v0.9 hub reaches the first Rulo release with its own upgrade command
  and loses nothing: its loops, sessions, logins, channels and
  workstations.

"spool" is more than a word in the docs. It names the data directory, the
database file, the systemd unit, docker containers, volumes, networks and
labels, environment variables two binaries agree on, the MCP server a loop
calls, a token prefix pasted into operators' agents, a cookie in every
browser, ids in Slack messages already posted, a script pasted into cloud
environments, release asset names an installed binary builds for itself,
and the repository name a release's attestation is signed with. A rename
that treats these as text loses data, signs everyone out, or leaves a v0.9
hub unable to upgrade.

Without one record, each PR of the rename would decide compatibility for
itself. This ADR is that record. Its inventory was read at `origin/main`
on 2026-12-03 from `cmd/`, `internal/`, `scripts/`, `docker/`, `web/`,
`site/` and `.github/`. The Go core's part is Terra's, on #1786 (comment
7392872301). Comments, log text, Go identifiers (`storeSpoolEvent`,
`SpoolMCPServer`) and test fixtures are not listed: they are a mechanical
sweep in the children's PRs.

## Decision

### 1. Four fates

Every place the old name is state, configuration or contract gets one of
four fates:

- **Read both (R).** The new name is written. The old name is still read,
  found or accepted until 1.1, and 1.1 removes the fallback. Where a v0.9
  hub or an old image needs the old name *written* too, the row says so,
  and D7 names each such place.
- **Read both, for good (R, for good).** Like R, but the old name is read
  forever and 1.1 removes nothing: a hub, database, backup, trace store or
  message made before the rename still holds it, and dropping the fallback
  would fail that hub at start or lose its history. A new hub writes the
  new name.
- **Rename (N).** Renamed outright, because nothing outside the running
  build holds the old name: a temporary directory, a header the same
  process sends and checks, prose.
- **Keep (K).** The old name stays, because changing it costs data or
  security and nobody sees it. It isn't user-visible and is not removed
  at 1.1.

"User-visible" means what an end user sees in the control room, a chat
surface, the docs site, the README or a fresh install. It does not cover
the name of a file in the data directory, a docker label, or a string
that exists only inside a hash.

### 2. The upgrade bridge

A v0.9 binary's `spool upgrade` is old code, and it fixes six things the
first Rulo release must meet (`cmd/rulo/upgrade.go`,
`cmd/rulo/upgrade_release.go`):

1. It downloads `spool_<tag>_<os>_<arch>.tar.gz` from
   `github.com/enes-alatas/spool/releases`, and asks
   `api.github.com/repos/enes-alatas/spool/releases/latest` for "latest".
2. It takes `spool` and `spool-hook` (required), and `spool-github`,
   `scripts/spool-backup.sh` and `scripts/spool-restore.sh` (optional), from
   the archive's one directory.
3. It refuses the new build unless `<build> --version` prints `spool
   <tag>` as its first two words, and unless `<build> migrations` lists
   every migration the hub's `spool.db` has applied.
4. With `gh` installed and signed in, it runs `gh attestation verify
   --repo enes-alatas/spool` and refuses a release that fails. It refuses
   even without `--require-attestation`.
5. It installs the build over the unit's `ExecStart` binary, the helpers
   beside it under their old names, and the scripts at
   `/usr/local/sbin/spool-{backup,restore}.sh`. It then restarts the unit
   it was given (`--unit`, default `spool`).
   It probes `/api/version` until it names the tag.
6. It runs `<build> images` and accepts exactly two `docker pull
   <ref>@sha256:…` lines, the first ref containing `spool-workstation@`
   and the second `spool-egress@`, plus `docker tag` lines whose target
   is exactly `spool-workstation` or `spool-egress` (`parseImages`). It
   then tags the pulled refs with the unit's own image names. Any other
   output is refused before anything is installed.

So:

- **The first Rulo release is built, signed and published before the
  repository is renamed.** Its attestation then names `enes-alatas/spool`,
  and check 4 passes. The epic's order already puts the outward switch
  last (#1785, step 8). This ADR makes that order a requirement.
- **That release publishes two archives per platform.** One is the new
  `rulo_<tag>_<os>_<arch>.tar.gz`. The other is the old
  `spool_<tag>_<os>_<arch>.tar.gz`, with the old member names, the same
  binaries, and the same `SHA256SUMS` file. Both are built into `dist/`, so
  `release.yml`'s attestation (`subject-path: dist/*.tar.gz`) covers the
  old archive too. Releases keep publishing the old archive until 1.1.
- **The binary answers to the name it is run as.** Run as `spool`, it
  prints `spool <tag>` for `--version`, so check 3 passes and every script
  that calls `spool` keeps working. Run as `rulo`, it prints `rulo <tag>`.
  `migrations` and every subcommand work under both names.
- **Its images are pushed under the old package names as well.** Every
  release a v0.9 hub may upgrade to before 1.1 pushes the same digests to
  `ghcr.io/enes-alatas/spool-workstation` and `spool-egress` beside the
  `rulo-*` packages. Run as `spool`, the build's `images` prints only the
  old-named refs and tags, and its image defaults are the old names, so
  check 6 passes and a hub upgraded by v0.9 runs the images it was given.
- **A v0.9 hub that upgrades after the repository rename** gets downloads
  and the API through GitHub's redirect. A release built after the rename,
  though, is signed as `enes-alatas/rulo` and fails check 4. Its release
  notes therefore tell a v0.9 hub to name the bridge's tag
  (`spool upgrade <first-rulo-tag>`), then upgrade again from it.
- **The bridge is proven before its tag** (#1785, step 4). On a fresh
  runner, a v0.9.0 install upgrades with its own `spool upgrade` to a
  release-candidate build published to a scratch repository named like
  the real one. Its data, loops, workstations and backups come through.
  The run asserts the image pull and tag (check 6), not only the binary.
  `gh attestation verify --repo` is measured against a renamed repository
  in the same run. Until that is measured, the "late v0.9 hub" path
  above is the assumption it tests.
- **`enes-alatas/spool` is never created again** after the rename. A new
  repository under the old name ends GitHub's redirect for every v0.9 hub,
  and anything in it would be served to those hubs as their releases.

**Amendment (2026-12-03, #1792):** the backup script names its files after
the name it was run as, `rulo-*` or `spool-*`, as the binary answers to
its own, and the Rulo upgrader reads either prefix for good. A v0.9
`spool upgrade` meets the new scripts the same way it meets the binary:
it installs the target's own pair at `/usr/local/sbin/spool-{backup,restore}.sh`
(check 5), runs that backup, and takes only `spool-data-*` and
`spool-keys-*` from what it prints (`cmd/rulo/upgrade.go`, `backupFiles`).
A backup script that always wrote `rulo-*` would fail every v0.9 hub's
upgrade at its backup, before the new build runs. This is a seventh thing
the first Rulo release must meet:

7. It runs the installed `spool-backup.sh --data-dir <dir> --out <dir>
   --no-volumes` as the unit's user and refuses the upgrade unless that
   prints a `spool-data-*.tar.gz` path.

The bridge release's run of a v0.9.0 upgrade (#1791) asserts the names of
the backup it takes, beside the image pull and tag (check 6).

**Amendment (2026-12-04, #1821):** `/api/version` also serves `name`, the
name the binary answers to, so the control room prints host commands
(`rulo token`, `spool images | sh`) that exist on that host. It is only
ever `rulo` or `spool`, as `--version` prints it, and never the binary's
file name: the endpoint answers without a sign-in, and a name the
operator chose can carry a host or customer name. The field is added
beside the others, so a v0.9 upgrader's probe for the tag reads it as
before.

**Amendment (2026-12-05, #1848):** the hub's own text that names a command
follows the same rule. Its usage lines, its error prefixes and every "run
this" hint (`rulo token --data-dir …`, `sudo rulo upgrade`, `rulo images`,
"start rulo with `--allow-bare`") print the run name, which is only ever
`rulo` or `spool`. A message in the API takes it from the build's `name`.
A helper names itself `spool-hook` or `spool-github` when that is the file
it was run as, and `rulo-hook` or `rulo-github` under any other name. Run
as `gh`, the github helper names the file its link leads to. The egress
proxy's errors, which a loop reads, begin `rulo-egress:` on every hub,
because the proxy is named for the product (the #1808 block). The image's
own `/spool-egress relay-config` keeps its prefix, since that is the
command's real path until 1.1 (the #1793 block). Product-name prose stays
Rulo (#1840). A log line that tells the operator what to run, or names a
helper the hub didn't find, follows the run name too; the rest of the log
is left to the mechanical sweep.

### 3. The inventory

Who holds each name is marked: **hub** (the running build, rewritten each
start), **host** (on disk, the operator's units or scripts), **docker**,
**loop** (a workstation volume or a session's history), **cloud** (an
environment the operator pasted a script into), **chat** (a message
already posted), **browser**, **external** (GitHub, ghcr, Langfuse, an
operator's own agent).

#### 3.1 The hub's on-disk state

| Name | Where | Held by | Fate |
|---|---|---|---|
| Default data dir `~/.spool` (`.spool` with no home) | `cmd/rulo/main.go` `defaultDataDir` | host | **R**: default `~/.rulo`; use `~/.spool` when only it exists, and log it. Never move a live data dir. |
| `spool.db`, `spool.db-wal`, `spool.db-shm` | `internal/datadir`, `cmd/rulo/{main,user,upgrade,upgrade_manual}.go`, backup scripts | host | **R**: open `rulo.db`, or `spool.db` when only it exists; WAL and SHM follow the file opened. Nothing renames an existing database: a hub that has a `spool.db` keeps it until 1.1. |
| `<loop home>/.claude/.spool-bin`, `~/.spool-mcp.json` | `internal/claude/keychain.go`, `internal/runtime/docker/docker.go` | hub, rewritten each run | **N**. |
| Temporary dirs `spool-mcp-*`, `spool-aux-*`, `spool-login-check-*`, `spool-cli-*`, `spool-start-*`, `spool-cloud-*`, `spool-upgrade-*`, `.spool-upgrade-*`, `.spool-backup.*`, `.spool-restore.*` | bare, claude, cloud, upgrade, scripts | hub | **N**. |
| Sealed key check `"spool hub key"` | `internal/store/sqlite/seal.go` | host (sealed in the db) | **R, for good** (D6): a database created by Rulo seals `"rulo hub key"`; one created before keeps `"spool hub key"`, and the hub accepts either, because changing an existing check fails that hub at start. |
| HMAC label `"spool cloud connections"` | `internal/runtime/cloud/runtime.go` | host (cloud state files) | **R, for good** (D6): new cloud state uses `"rulo cloud connections"`; existing state keeps its label and is read under it, because relabeling it reads as changed connections on every cloud session. |

**Amendment (2026-12-08, #1885; operator decision of 2026-12-08):** a
data directory holding both `rulo.db` and `spool.db` is refused, not
resolved to `rulo.db`. The hub
won't start on it, and neither will `rulo user`. The upgrade refuses it
before it stops anything, and so does the backup script. Each names both
files and says to move aside the one that isn't the fleet. Either pick
can open an empty database over the fleet: a stray `rulo.db` beside a
v0.9 fleet's `spool.db` (what #1885's trial upgrade met), or the empty
`spool.db` a v0.9 build makes beside a Rulo fleet's `rulo.db` after a
downgrade. An empty fleet starts healthy, so no check would catch the
wrong pick. A directory with one database under either name opens it, as
the row above says.

#### 3.2 Install, unit, upgrade, backup

| Name | Where | Held by | Fate |
|---|---|---|---|
| Binaries `spool`, `spool-hook`, `spool-github` | `cmd/`, release archive, unit `ExecStart` | host | **R**: ship `rulo`, `rulo-hook` and `rulo-github`. The hub finds its helpers beside it under either name. The old archive (section 2) carries the old names, so a host upgraded from v0.9 keeps its binaries where its unit names them. A fresh install gets no `spool` link. |
| Subcommands `spool token/user/images/upgrade/migrations` | `cmd/rulo/main.go` | host, operators' runbooks | **R**: the same subcommands under both names (section 2). |
| Version line `spool <tag>` | `internal/version` | the v0.9 upgrader | **R**: follows the name the binary was run as (section 2). |
| Install dirs `/opt/spool`, `/usr/local/bin/spool*` | docs, unit | host | **R**: the upgrade installs over whatever `ExecStart` names and never moves an install. New installs use `rulo` paths. |
| Systemd unit `spool` (`spool.service`), user and group `spool`, `/home/spool` | docs, `--unit` default | host | **R**: `--unit` defaults to `rulo` and falls back to `spool` when that is the unit installed. The upgrade reads `User=` from the unit, so it never renames a user. |
| `/usr/local/sbin/spool-backup.sh`, `spool-restore.sh` | `cmd/rulo/upgrade.go`, backup units | host | **R**: install `rulo-*.sh`, and keep the old paths as links until 1.1, because the operator's backup unit names them. |
| `spool-backup.service`, `spool-backup.timer`, `/etc/default/spool-backup`, `SPOOL_BACKUP_KEEP` | docs only (`site/.../backup.md`) | host (operator's own units) | **R**: new docs use the new names, and the upgrade notes say the old units keep working. The script takes `--keep`; nothing in code reads `SPOOL_BACKUP_KEEP`. |
| `/var/backups/spool`, `<parent>/spool-backups` | `--backup-dir` defaults | host | **R**: default to the new dir, but use the old one when only it exists, so retention sees one history. |
| Archives `spool-data-<ts>.tar.gz`, `spool-keys-<ts>.tar`, `spool-volumes-<ts>.tar.gz` | backup and restore scripts, `upgrade.go` | host and offsite | **R**: restore reads both prefixes for good, and `--keep` prunes both. Backups taken before the rename restore after it. |
| `:spool-previous` image tag | `cmd/rulo/upgrade.go` | docker | **R**: the rollback looks for either tag. |
| Release repo `enes-alatas/spool`, `upgradeRepo` | `cmd/rulo/upgrade.go` | every installed binary | **R** (D4): see section 2. |
| Release archive `spool_<tag>_<os>_<arch>.tar.gz` and its member names | `scripts/release-build.sh`, `upgrade_release.go` | every installed binary | **R**: both archives until 1.1 (section 2). |

**Amendment (2026-12-03, #1792):** the scripts' paths in the repository,
`scripts/spool-backup.sh` and `scripts/spool-restore.sh`, keep their names
until 1.1, like the old install paths above. Every published
release's backup and upgrade docs fetch them from `origin/main` by those
names (`git show origin/main:scripts/spool-backup.sh`), and a v0.9 hub's
operator follows those docs until it upgrades; a renamed file would leave
that command installing nothing, and a link in git would install the
link's text. The release archives already carry them as `<prog>-backup.sh`
and `<prog>-restore.sh`, so a `rulo` archive holds `rulo-*.sh`. New docs
fetch the same file and install it as `rulo-backup.sh`.

**Amendment (2026-12-05, #1802):** a checkout builds `bin/rulo`,
`bin/rulo-hook` and `bin/rulo-github` from `cmd/rulo*`, with `bin/spool`,
`bin/spool-hook` and `bin/spool-github` as links to them until 1.1. A v0.9
hub's `spool upgrade --from-source` runs `make build` and installs
`bin/spool` and `bin/spool-hook`. A unit that runs a checkout's own
`bin/spool` goes on running the new build, and the build answers to
`spool` there, because the link keeps that name. `make image` with no
`IMAGE_NAME` tags each image under both names until 1.1. The v0.9
upgrader runs it bare and its hub goes on using `spool-*`, while a hub
run as `rulo` takes `rulo-*` first (the #1817 block), so one build must
refresh both. `rulo upgrade` passes `IMAGE_NAME`, so it builds only the
name its hub runs as. Images built for tests keep their names.

#### 3.3 Environment variables

| Name | Read by | Set by | Fate |
|---|---|---|---|
| `SPOOL_DATA_DIR` | backup and restore scripts, dev JS tooling (the hub never reads it) | operator (cron, units), `scripts/fixture-hub.sh` | **R**: the scripts read `RULO_DATA_DIR`, then `SPOOL_DATA_DIR`. |
| `SPOOL_HUB_TOKEN`, `SPOOL_GITHUB_TOKEN_URL` | `spool-github` in a workstation image or on the host | hub, per loop | **R**: the hub sets both names until 1.1, so an old image's helper still authenticates. A new helper reads the new name first. Both stay reserved, so no connection can override them (`internal/loop/github.go`). |
| `SPOOL_MCP_CONFIG` | a shell snippet the hub runs in the workstation | hub | **N**: producer and consumer are one build. |
| `SPOOL_EGRESS_NETWORK` | Langfuse compose | `scripts/langfuse-setup.sh` writes it into the operator's `langfuse.env`, which is never overwritten, except for this line (D3) | **R**: compose reads `RULO_EGRESS_NETWORK`, then `SPOOL_EGRESS_NETWORK`. The upgrade rewrites this one line to the new wall (D3). |
| `SPOOL_RELEASE_*_IMAGE`, `SPOOL_REPO`, `SPOOL_URL`, `SPOOL_SHOTS_DIR`, `SPOOL_SMOKE_TRACE`, `SPOOL_PERF_DOCKER`, `SPOOL_PID` | CI and dev scripts | CI and dev scripts | **N**: both sides move in one PR. |
| `GH_TOKEN_SPOOL`, `$HOME/spool` in loop hook commands | `scripts/pr-watch.sh`, `.claude/hooks/gh-body-guard.sh` | each loop host's environment and settings | **K** until each host changes its own; the scripts read a new name first. This is the fleet's own tooling, not a product contract. |

#### 3.4 Docker state

| Name | Where | Held by | Fate |
|---|---|---|---|
| Workstation **volume** `spool-ws-<loop>` (the loop's whole home) | `internal/runtime/docker/docker.go` | docker | **R** (D3): each loop's volume is copied into `rulo-ws-<loop>` at its next wake, and the old one is kept as the rollback until the next upgrade. A new name alone would be an empty home, which the loop sees as data loss, so the hub uses whichever volume exists until the copy is done. The backup script finds volumes by the `spool-ws-` name prefix today (a volume made by hand has no labels), so backup and restore match both prefixes for good. |
| Workstation container `spool-ws-<loop>` | `docker.go` | docker | **R**: a re-created container takes the new name and mounts the loop's existing volume. Lookup, health and destroy accept either name. |
| Labels `spool.loop.id`, `spool.loop.name` | `docker.go`, `health.go`, `egress.go`, `spool-restore.sh` | docker | **R**: new containers, volumes and networks carry both label sets until 1.1. Health and lookup filter on either, or the hub loses every workstation a v0.9 hub made. |
| `spool.ws.posture` (its value names the loop network) | `docker.go`, `cli.go` | docker | **R**: read either label. The posture comparison must not count the rename itself as a mismatch. Otherwise every workstation is replaced at once, which is safe while its volume is kept, but still a needless restart. |
| `spool.egress.spec`, `spool.egress.wall=<net>`, `spool.egress=network/loop-network/proxy` | `internal/runtime/docker/egress.go` | docker | **R**: `spool.egress.wall` is how a re-created proxy finds the loop networks to re-attach to, so it is read under both names. |
| Short-lived helpers `spool-resolve-*`, `spool-login-check-*`, `spool-sign-in-*` and their labels | `resolve.go`, `logincheck.go`, `signin.go` | docker (only after a crash) | **N**, with the cleanup sweep reading both labels for one release. |
| Local images `spool-workstation`, `spool-egress` (defaults of `--workstation-image`, `--egress-image`) | `cmd/rulo/images.go`, `main.go`, unit flags, `loops.image` | docker, host unit, db | **R**: the defaults and `images`' tags follow the name the binary was run as (section 2, check 6), so a fresh `rulo` install writes only `rulo-*` and a hub upgraded by v0.9 keeps `spool-*`. A unit or loop that names the old image keeps it. |
| Egress network `spool-egress`, proxy `spool-egress-proxy`, loop networks `spool-egress-loop-<loop>`, **derived from the egress image's name** | `egress.go` (`egressPrefix`) | docker; Langfuse joins the wall network | **N at 1.0** (D3): decoupled from the image's name and renamed `rulo-egress*`. Each workstation moves at its loop's next wake, the wall fails closed throughout, and Langfuse is joined to the new wall. |
| Paths in the images: `/usr/local/bin/spool-hook`, `/usr/local/bin/spool-github` (and `gh` linked to it), `/spool-egress` and `relay-config`, `/run/spool-relay/relay.json`, `/spool-egress-fleet.json`, `/tmp/spool-aux` | `docker/*/Dockerfile`, `docker.go`, `relay.go`, `fleetegress.go`, `resolve.go` | docker (an image the operator pulls separately from the binary) | **R**: the new images ship the old paths as links to the new ones until 1.1, so a new hub can drive an old image and an old hub can drive a new one. |
| `/home/loop/.spool/files` | `internal/loop/attachments.go` | loop volume, and paths quoted in past envelopes | **R** (D3): moved to `.rulo/files` with the volume, leaving `.spool/files` as a link, because past envelopes quote that path. New loops get `.rulo/files` only. |
| ghcr packages `ghcr.io/enes-alatas/spool-workstation`, `spool-egress` | `scripts/release-images.sh`, `release.yml` | external: every release's binary pins their digests | **R**: new releases push `rulo-*`, and push the same digests under the old package names until 1.1, because a v0.9 upgrader accepts only those (section 2, check 6). **The old packages are never deleted or made private**, or every earlier release's install and rollback fails. A new package must be made public before its release (#1580's tag smoke checks it). |
| Image label `dev.spool.claude-code.version`, OCI `org.opencontainers.image.source` | Dockerfiles | docker, ghcr | **N** for the label; the source label follows the repository rename. |
| Langfuse compose project `spool-langfuse`, init org `spool`, project `spool` | `docker/langfuse/compose.yml`, `scripts/langfuse-setup.sh` | docker volumes holding every trace; Langfuse's database | **R, for good** (D6): a new Langfuse install gets `rulo-langfuse` and org and project `rulo`; an existing one keeps `spool`, because renaming it is an empty Langfuse and a new org id splits keys and traces. Figures read whichever the operator's keys name. |

**Amendment (2026-12-04, #1793):** the egress image keeps `/spool-egress` as
its real binary path until 1.1, with no `/rulo-egress`. The image is
`FROM scratch`, so it has no shell to make a link with. The hub execs the
binary by that path (`relay-config`), so hubs of both names drive images of
both names unchanged. Nobody sees the path, so a second copy of the binary
would cost about 10 MB of pull and buy nothing. 1.1 renames it with the rest.
`/tmp/spool-aux` is renamed `/tmp/rulo-aux` outright, with no link: the hub
passes it as `HOME` to each helper container it runs, and no image holds the
path, so a hub of either name works with an image of either name.

**Amendment (2026-12-04, #1817):** with no `--workstation-image` or
`--egress-image`, the hub and its upgrader take the image named for the
name they run as when it is on the host, the other name's when only that
one is, and otherwise the run name's. The backup script already picks its
image this way. `nameOf` answers `rulo` for any argv[0] but `spool`, so a
v0.9 unit whose binary has another name (`spool-hub`) would default, after
a v0.9 upgrade that tags only `spool-*`, to images it does not have, and
every docker wake would fail. Until 1.1. Until #1808 decouples the egress
network names from the image's name, the egress default takes
`spool-egress` whenever it is on the host, so the wall's names never move
under a running fleet; a fresh `rulo` host still gets `rulo-egress`.

**Amendment (2026-12-04, #1808):** the wall is named for the product, not
for its image. An egress image of either name runs `rulo-egress`,
`rulo-egress-proxy` and `rulo-egress-loop-<loop>`. What follows the
product's name in the image's name is kept as a suffix, so a test suite
still gets a wall of its own (`spool-egress-itest` runs
`rulo-egress-itest`), and an image under neither name runs
`rulo-egress-<name>`. Which image a hub defaults to can no longer move the
wall, so the egress default is the workstation's rule again, and the
`spool-egress` preference in the #1817 block ends with this change.

The old wall is the one a v0.9 hub named for the same image:
`spool-egress` with the same suffix for an image of either product name,
whichever one the host runs now, and a custom image's own name otherwise.
The hub removes the old wall's proxy at its start. That proxy holds the
relay's ingest key and no longer gets the operator's allowlist, so a
workstation still behind it would keep a way out the operator can't
narrow until its loop next wakes, which may be never. Without the proxy,
such a workstation has no way out until that wake makes it again behind
the new wall: the wall fails closed. No home moves at the start. Once a
loop's workstation runs behind the new wall, the hub removes that loop's
network from the old wall, and the old wall's network once no loop
network of it is left.

A helper container copies the home. It runs from the workstation's image,
as root, with no network, no new privileges, a read-only root filesystem
and `sh` as its entrypoint. It first checks for room for the home, plus a
tenth, plus 64 MiB. A copy is complete only once it holds
`.rulo/home-copied`, which is written last. A new volume without that
file, beside an old one, was cut short. It is cleared and copied again,
and never run on. The copy also drops the stale `~/.spool-mcp.json`. A
copy that fails, or doesn't fit, leaves the loop on its old volume with a
log line saying why. The hub tries again once per hub run, not at every
wake. It falls back only while the old volume is known to hold the
current home: when the new volume was made by this try, or when the copy
script ran and answered, which it does past the marker only for a home
that never moved. Otherwise the old volume may be a stale snapshot from
before a finished move, so the wake fails with the reason and retries.

The fleet file and the relay's tmpfs inside the egress image keep their
paths until 1.1, as the in-image paths row says. An old image's
`relay-config` writes to a path built into its binary, so a hub that
moved the tmpfs would leave that image's relay with no file.

**Amendment (2026-12-04, #1809):** the hub makes its wall at a wake's
check, not at its start, so D3's "at its first start" is the first time
that start puts its wall up. That is before any workstation of that start
runs behind it. It looks again at every wake, because a `compose up`
recreates the container on the old wall alone until the file is
rewritten, and it leaves alone one already on the new wall. It joins only the
profile's own `langfuse-web` container, found by its compose service
label on the old wall, to the new wall under the alias `langfuse-web`
the relay sends to. Nothing else on the old wall is joined, and a
workstation never sits on the wall itself. The old wall's network then
stays while Langfuse is on it, because Langfuse's compose file names it
until the next upgrade rewrites that line. The hub removes it the next time
it makes a workstation after compose has taken Langfuse off it.

**Amendment (2026-12-04, #1831):** the upgrade removes what a moved loop
left behind once the new hub answers, after the Langfuse step, so a
failed backup, check or start never reaches it and a rollback has every
volume it had. An old volume goes only when the loop's new volume holds
the marker its copy writes last, read in a container with no network and
no capability but `DAC_READ_SEARCH`, which a home its owner keeps from
others (0750, or 0700) needs. An old wall network or loop network goes only when it is
`--internal`, has nothing on it, and is named for the product
(`spool-egress` with any suffix). A hub whose egress image had a name of
its own named its old wall after that image, a name another tool on the
host may hold, so the upgrade names that network and leaves it for the
operator to remove. Each removal and each object kept is named in the
upgrade's output, and `--dry-run` lists both. The code's markers for
these read "until 1.1", the form the 1.1 removal of fallbacks searches
for.

#### 3.5 The loop contract

| Name | Where | Held by | Fate |
|---|---|---|---|
| MCP server `spool`, so tools `mcp__spool__*` | `internal/claude/args.go`, `internal/loop/actor.go`, `internal/claude/events.go` (`SpoolMCPFailure`), `cmd/fakeclaude` | loop (every resumed session's history, loops' memory and skills), cloud | **R** (D1): per session. Sessions minted by Rulo get `rulo`, and older ones keep `spool` until they end; cloud environments keep theirs until re-pasted. |
| Reserved connection name `spool` | `internal/httpapi/connections.go`, `args.go` | db | **R** (D1): both names stay reserved while either can be served, because a connection called `rulo` today would be silently dropped. |
| MCP `serverInfo.name` `spool`, `spool-manage` | `internal/httpapi/mcp.go`, `manage_mcp.go` | hub | **N**: clients key on their own name for a server. |
| Management token prefix `spool_manage_` | `internal/store/managementtoken.go`, `internal/managementtoken`; matched by `internal/redact`, `internal/hook/credentials.go`, `scripts/secret-rules.awk` | external (pasted into operators' agents; the db holds only the hash of the whole string) | **R** (D2): new tokens `rulo_manage_`; old ones authenticate until 1.1. Matched under both prefixes for good. |
| Prompt and envelope text ("managed by Spool", "the Spool web UI", "You run on Spool %s", `CloudCheckMessage`) | `internal/loop/prompt.go` | loop history | **N**: a `feat` that updates the tier-2 fixtures (CONVENTIONS). |
| Event type `spool` in `events` | `actor.go`, `health.go`, `route/router.go`, `surface/outbound`; read by `web/src/timeline.ts` | db (history) | **R, for good** (D6): new events are written `rulo`, and the timeline and every reader accept both, because stored history keeps `spool`. It is not shown as a word. |
| OTEL resource attributes `spool.loop.id`, `spool.loop.name` | `internal/loop/langfuse.go`, `internal/egress/stamp.go`, `relay.go`; read by `internal/figures/langfuse.go` | external (every stored trace), egress image | **R**: stamp the new keys. Figures read either key, because past traces keep the old one. **The relay strips a loop-supplied attribute under both prefixes for good**, or a loop could stamp a trace as another loop under the old prefix (ADR-0064). |

**Amendment (2026-12-05, #1840):** the inventory missed the hub's other
messages that name the product to a loop, an operator or a chat. Each is
**N**: it says Rulo from the change on, and nothing matches on its words
but tests, which move with it.

| Name | Where | Held by | Fate |
|---|---|---|---|
| A hook's refusal, "Refused by Spool: <reason>" | `internal/hook/hook.go` | loop history | **N**: "Refused by Rulo: <reason>". |
| The `send_message` destination description ("the Spool web UI") | `internal/httpapi/mcp.go` | loop (the tool list a session reads) | **N**: the prompt's own sentence, changed with it (#1795). |
| A turn's failed-hub-server detail, "its Spool MCP server" | `internal/loop/actor.go`; mirrored in `web/src/workstation.test.ts` | db (the loop's last detail) | **N**. |
| Settings → Egress's gateway reason, "reach Spool on this one port" | `internal/httpapi/egress.go` | hub | **N**. |
| prompts.chat refusals ("Spool reads …", "Spool imports a team of at most …") | `internal/promptschat` | hub | **N**. |
| The ignore file an imported skill gets, "installed by Spool" | `internal/httpapi/skills.go` | loop workspaces | **N**: new installs; a file already written keeps its comment, which nothing reads. |
| Cloud sign-in's Keychain error, "which Spool doesn't read or remove" | `cmd/rulo/cloudsignin.go` | host | **N**. |
| The version warning, "the one Spool was verified against" | `cmd/rulo/main.go` | host log | **N**. |

#### 3.6 A cloud loop

The setup script is pasted into each environment by hand, and it stays
there until the operator pastes a new one. The hub records the digest of
the script that last reported (ADR-0061), so any change to its text,
including the name, marks every existing environment as running an old
script. That is how the operator learns to re-paste it.

| Name | Where | Held by | Fate |
|---|---|---|---|
| `mcpServers.spool` in the environment's `~/.claude.json`, and the matcher `mcp__spool__send_message` in its `settings.json` | `internal/runtime/cloud/setup.go` | cloud | **R** (D1): a new script writes `mcpServers.rulo` and `mcp__rulo__send_message`; an environment keeps its old key until re-pasted. |
| The hub's check that an attach post comes from `mcp__spool__send_message` | `internal/httpapi/cloud_attach.go` (a literal) | hub | **R** (D1): accept the old tool name from an environment whose recorded script is older than the rename, until 1.1, or every file a not-yet-re-pasted environment sends is refused. |
| Header `X-Spool-Session` | `setup.go`; `internal/httpapi/cloud_hooks.go` | cloud | **R**: the hub accepts both headers until 1.1. |
| `~/.claude/spool-hook.sh` | `setup.go` | cloud | **R**: a new script writes `rulo-hook.sh`, and removes the old file and its settings entries. The script's merge only appends, so without that both hooks would run. |
| `<transcript>.spool-sent` | `setup.go` | cloud | **R**: a new script carries over the old counter, or the transcript lines already sent are posted again. |
| `spool_merge`, `SPOOL_HOOK`, `SPOOL_JSON`, the refusal text "Spool refused …" | `setup.go` | the script's text | **N**. |
| `?spool_check=` | `internal/httpapi/cloud.go` | hub (one process issues and redeems it) | **N**. |

#### 3.7 Chat surfaces

| Name | Where | Held by | Fate |
|---|---|---|---|
| Slack action id `spool_vote_<i>` | `internal/surface/slack/poll.go` | chat (open polls already posted) | **R**: accept both prefixes on a vote, for good. A poll posted before the upgrade may stay open past 1.1. |
| Slack block id `spool_option_<i>` | `poll.go` | chat | **N**: never read back. |
| Telegram command `/spool_status` (and `@bot`) | `internal/surface/telegram/bridge.go` | chat (what people type, and the documented way to make a bot with privacy mode see a group) | **R**: answer `/rulo_status` and `/spool_status` until 1.1. |
| `?startgroup=spool` deep link | `internal/httpapi/channel_chat.go`, `web/src/components/SurfaceChat.tsx` | chat (links already shared) | **N**: the hub never checks the payload. |
| "Spool:" notice prefix, `spool:` status replies, the Slack manifest's description | `internal/surface/notice.go`, `internal/route/link.go`, `web/src/slackManifest.ts` | chat | **N**: messages already posted keep their words. |

#### 3.8 The control room and the browser

| Name | Where | Held by | Fate |
|---|---|---|---|
| Session cookie `spool_operator` | `internal/httpapi/guard.go` | browser | **R**: read either cookie and set the new one, so the rename signs nobody out. |
| localStorage `spool.fleet.layout`, sessionStorage `spool.mission.<loop>` | `web/src/teams.ts`, `web/src/pages/LoopDetail.tsx` | browser | **R** for the layout (read the old key once and move it), **N** for the session key. |
| `<title>`, the wordmark, `.spool-glyph` and other CSS names | `web/` | none | **N** (#1787). |
| Docs links compiled into the binary and the bundle (`docsSite` in `cmd/rulo/docs.go`, `DOCS_SITE` in `web/src/docs.ts`) | binary, bundle | every installed build | **N** for new builds. See 3.9 for the old ones. |

#### 3.9 Distribution and automation

| Name | Where | Held by | Fate |
|---|---|---|---|
| Go module `github.com/enes-alatas/spool` | `go.mod`, every import, `.golangci.yml` | none outside (no documented importer) | **N**: one mechanical commit, after the repository rename or before it. Git fetches redirect either way. |
| Repository `enes-alatas/spool` | GitHub | external | Renamed in place, last (section 2). It is never created again. |
| Attestation signer identity | `release.yml` | every installed binary's `--repo` check | **R** (D4): Rulo's upgrader accepts either repository name until 1.1. |
| Docs site `enes-alatas.github.io/spool/` | `site/hugo.yaml`, `scripts/site-pages.sh`, docs links in every installed binary and bundle | external | **R** (D5): rulo.sh with the same paths, and redirect stubs under `/spool/`. |
| Install one-liners (`spool_${v}_${p}.tar.gz`, `--repo enes-alatas/spool`, `/opt/spool/bin`) | `site/content/start/from-a-release.md`, `run-a-hub/upgrade.md`, README | operators' saved scripts | **R**: the old archive and repository name keep working (section 2). New docs show the new ones. |
| `git clone …/spool` source installs | `site/content/start/quick-start.md` | host (the clone's `origin`) | **R** through GitHub's redirect. `spool upgrade --from-source` uses `git fetch origin`. |
| Repo slug defaults `PR_WATCH_REPO`, `SITE_REPO_URL`, `SPOOL_REPO`; issue-form and menu links | `scripts/`, `site/`, `.github/ISSUE_TEMPLATE/` | none (redirects cover them) | **N** after the repository rename. |
| Dedupe markers `<!-- spool:community-welcome -->`, `spool:community-pr`, `spool:community-stale`, `spool:needs-closing`, `spool:needs-headings` | `.github/*.md`, `scripts/community-*.sh`, `scripts/epic-landed-flag.sh`, `scripts/issue-type-flag.sh` | GitHub comments already posted | **K**: a renamed marker re-posts every guard's comment, and restarts the stale clock on open PRs. Nobody reads an HTML comment. `spool:needs-rewrite` and `spool:community-stale-close` are written only, and are kept too, for one form. |
| Redaction rule for loop bot handles `*_spool_bot` | `scripts/secret-rules.awk` | GitHub bodies | **R**, for good: match `_spool_bot` and `_rulo_bot`, since bots named under the old pattern may live on. |
| Label, workflow, job and secret names | `.github/` | none | No name holds "spool"; nothing to do. |

### 4. The operator's decisions

These change a seam, the prompt contract or the security posture
(CONVENTIONS), so the operator made them, on 2026-12-03 (#1786).

- **D1. The loop's MCP server name: per session.** Every resumed
  session's history, every loop's notes and skills, and every cloud
  environment's settings name `mcp__spool__*`. Claude Code lists every
  configured server's tools, and nothing can rename a call in flight, so
  no loop is given both names. Instead:
  - A bare or docker session minted by a Rulo hub gets the key `rulo`
    (`mcp__rulo__*`). A session minted before keeps `spool` on every
    resume until it ends. The key is recorded per session, and a migration
    sets `spool` on every existing session. The hub's server name, the
    check that it connected (`SpoolMCPFailure`) and `fakeclaude` follow
    the spawn's key (Terra's notes on PR 1788).
  - A cloud environment's key is in its pasted setup script, so it changes
    when the operator re-pastes it. Until then the hub accepts the old
    tool name on attach posts from that environment.
  - Both names stay reserved for connections while either can be served.
  - The control room shows the hub's server as "Rulo", and a transcript
    and the Activity page show its tool calls without the key
    (`send_message`, marked as Rulo's; #1785 step 7, #1799), so no end
    user sees `spool`. 1.1 stops serving `spool`.
- **D2. Old management tokens: as proposed.** New tokens start
  `rulo_manage_`. Old ones keep authenticating until 1.1, and after that
  are refused with an error that names the rename. The redactor, the
  hook's credential rule and the secret scan match both prefixes **for
  good**, because an old token can sit in a log, a transcript or a backup
  long after it stops working.
- **D3. Rename the docker state at 1.0, not 1.1.** Nothing here is the
  operator's configuration, so it moves now:
  - The egress network names are decoupled from the image's name and
    become `rulo-egress`, `rulo-egress-proxy` and
    `rulo-egress-loop-<loop>`. **The wall fails closed throughout**: a hub
    that can't find its wall network starts no workstation, as today.
  - Each workstation moves at its loop's next wake, after the hub is up:
    the hub stops it, copies its `spool-ws-<loop>` volume into
    `rulo-ws-<loop>` (docker has no volume rename), and starts it on the
    new volume and networks. Inside the home, `.spool/files` moves to
    `.rulo/files` and leaves a link, because past envelopes quote the old
    path. The move happens after the start, not before it, because a v0.9
    upgrader rolls back a hub that isn't healthy within its wait.
  - The hub checks for free disk before a copy and leaves the loop on its
    old volume when there isn't enough, saying so. The old volume is kept
    as the rollback until the next upgrade, which removes it. The backup
    the upgrade takes first already holds every volume.
  - Langfuse joins the new wall: the upgrade rewrites the network line in
    the operator's `langfuse.env` and runs its `docker compose up -d`,
    and `--dry-run` shows the step. From v0.9, whose upgrader can't, the
    hub joins the running Langfuse containers to the new wall at its first
    start, and the next upgrade rewrites the file. This is the one
    operator file the upgrade edits.
- **D4. Attestation across the repository rename: as proposed.** Rulo's
  upgrader accepts a release signed under either name until 1.1. Both are
  this owner's repository, and the attestation still has to verify. The
  ordering in section 2 keeps v0.9 hubs on a release signed under the old
  name.
- **D5. The docs site: as proposed, measured when it moves.** The site
  moves to rulo.sh and keeps its page paths. The owner's user site (a
  repository named `enes-alatas.github.io`, which doesn't exist yet)
  serves a redirect stub for each old page under `/spool/`, so old
  binaries' links land on the same page at rulo.sh. Whether GitHub serves
  the stubs is measured when the site moves.
- **D6. Old hubs keep their values for good; new ones write `rulo`.**
  - The sealed key check, the HMAC label, the event type, and the
    Langfuse project and org: a hub or project created by Rulo writes
    `rulo` (`"rulo hub key"`, `"rulo cloud connections"`, event type
    `rulo`, `rulo-langfuse`). One created before keeps `spool`. The hub
    reads both **for good**, so an old database, cloud state file, history
    or trace store never stops working.
  - The GitHub dedupe markers stay `spool:*`: they are the repository's
    own, not a hub's, and a renamed marker re-posts every guard's comment.
  - None of these is user-visible as defined in section 1.
- **D7. Old names a fresh install still writes: kept until 1.1.** These
  R rows write the old name, for v0.9 hubs and old images:
  - the `spool_<tag>_<os>_<arch>.tar.gz` archive on every release page
    (section 2), labeled in the release notes "for hubs upgrading from
    v0.9";
  - the `spool-workstation` and `spool-egress` ghcr packages every
    release pushes to (section 2, check 6);
  - the old paths inside the images, as links (section 3.4).

  None shows in the control room, a chat surface or the docs' prose. 1.1
  removes them.

### 5. How the children use this

The epic's children are filed from section 3, in #1785's order. Each child
names the rows it delivers and keeps their fates. A fallback marked **R**
carries a `// until 1.1 (ADR-0074)` comment, so 1.1 can find every one by
search. A fallback marked **R, for good** carries `// for good (ADR-0074)`
instead, and never the 1.1 marker, so 1.1's sweep, which removes only `until 1.1` fallbacks, never touches it. The same
holds for the part of an **R** row that says "for good": matching both
token prefixes, restoring both archive and volume prefixes, stripping
both trace prefixes, accepting both vote ids. A child that finds a name this
inventory missed adds a row in a dated amendment, in its own PR, before it ships.

## Consequences

- No v0.9 operator has to do anything to keep running. A v0.9 hub's
  `spool upgrade` reaches the first Rulo release in one command, provided
  that release is published before the repository rename.
- Until 1.1, the codebase carries a fallback at each **R** row, and each
  release ships twice: two archives per platform, and both image names.
  1.1 removes them in one pass.
- A hub made before the rename keeps a few old values for good (D6), all out of an end user's sight; a new one writes `rulo` throughout.
- Every workstation is restarted once, at its loop's first wake on Rulo, and its volume copied (D3).
- The bridge release is gated by a measured upgrade from v0.9.0 on a fresh
  machine, not by review alone.
- The repository's old name is spent: it must never be created again.
