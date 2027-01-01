# ADR-0077: A docker loop's workstation can run under gVisor

Date: 2026-12-31 · Amended: 2027-01-01 (#2096) · Status: accepted (the operator approved the design on #2092 on 2026-12-31, in a direct message to Terra) · Relates to: ADR-0010, ADR-0017, ADR-0018, ADR-0028

## Context

ADR-0010 chose plain Docker for workstations and left a hardened runtime
for later. A plain container shares the machine's kernel, so a kernel flaw
that a loop can reach from inside is a way out of it. That matters most for
a loop that strangers can talk to. gVisor puts a kernel of its own between
the container and the machine's, and Docker can run a container under it
once an operator has installed it.

The trial on #2092 (Docker 29.4.2, gVisor 20261231, Claude Code 2.1.358)
found:
- Claude Code runs turns under gVisor with the hub owning its stdio, and
  the volume, `docker exec`, file copy and power controls work.
- Docker's name lookup doesn't work under gVisor, so a workstation can't
  find the proxy by name. By address, the egress wall works as before.
- `sudo` works only with gVisor's `--allow-suid`. Tools installed outside
  the home survive a restart only with `--overlay2=none`.
- A Docker restart can move the proxy's address, and gVisor keeps sending
  to a neighbour's old hardware address for about 24 seconds.
- Work with many files or processes is slower: a Go build took 26 s, 15 s
  in plain Docker. gVisor's own processes take about 100 MB a workstation.
  Going past the memory limit restarts the whole workstation.

## Decision

1. **A docker loop has a containment,** `standard` (a plain container) or
   `gvisor`. It is a property of a docker loop, not a fourth runtime:
   "runtime" stays bare, docker or cloud. `standard` is the default, always,
   and its workstations are run as before.
2. **gVisor is registered with Docker as `runsc-rulo`, with exactly the
   flags `--allow-suid` and `--overlay2=none`.** The hub reads the
   registration from `docker info` at every wake of a `gvisor` loop. It
   refuses one that is missing, that has any other flag, or that shows no
   path. It accepts known flags instead of refusing known bad ones, because
   many flags weaken gVisor and a flag has several spellings. The check
   catches mistakes; an operator who wants to get round it can.
3. **A `gvisor` loop never runs a turn in plain Docker.** Each wake reads
   what the container really runs under, from Docker and not only from the
   hub's own label. A workstation that isn't under gVisor is stopped first
   and then made again. If it can't be, or the registration is refused, it
   stays off and the wake fails with the reason. There is no fallback.
4. **Each wake writes the proxy's address into the workstation's hosts
   file,** through `docker exec` as root. If the proxy started after the
   workstation, the workstation is restarted first, which ends background
   commands and keeps the home and the installed tools. The write runs the
   loop's own shell, so it is handed no credential, has a time limit, and
   what it prints is neither read nor repeated.
5. **A workstation under gVisor is off while it is put on a network,**
   because gVisor sees only the networks it started on. This is what
   happens when the hub isolates an existing network (ADR-0028, #2093).
6. **The proxy and the hub's short-lived helper containers stay in plain
   Docker.** The proxy runs our code alone, and the helper that moves an
   old home reads the loop's files with no network and runs nothing from
   them.

An admin will choose a loop's containment in the hub's API and the control
room (#2096, #2097). Until those land, every loop is `standard`.

**Amendment (2027-01-01, #2096):** an admin chooses it in the hub's API, as
the design on #2092 says:
- **Choosing.** A docker loop is given a containment when it is created or
  later. A bare or cloud loop has none, and giving it one is refused. So is
  `gvisor` on a machine that fails item 2's check, with what to run, and the
  loop stays as it was. The management tools can't set it; `get_loop` shows
  it.
- **Moving to `gvisor`** stops the old workstation as soon as no Claude
  process runs in it: at once for a sleeping loop, otherwise after the turn
  in flight. This ends its background commands. The next wake makes the new
  one. Until a wake is tried the loop is down for a reason of its own,
  `containment_pending`, which is calm like `not_provisioned` (ADR-0021): it
  raises no alert and opens no problem. A wake that fails ends it.
- **Moving to `standard`** waits for the next wake.
- **Each wake reads the choice from the store.** One that can't read it makes
  no workstation and fails, and the loop says why until it has one.
- **What the API answers.** `containment` is the one chosen, and
  `workstation_containment` is what the workstation runs under now. The
  second is read from the label the hub puts on the container when it makes
  it. Item 3's check before a turn still asks Docker.
- **A refused wake keeps its reason.** A `gvisor` loop that can't start,
  or one moved back that can't, says why until it has a workstation, where
  other loops show what Docker says of the stopped container.

## Consequences

- A loop that faces the public can be given a second level of containment
  without a virtual machine. The machine has to run Linux that gVisor
  supports: kernel 5.9 or later, on AMD64 or ARM64.
- After a Docker restart, or after the hub replaces the proxy, a running
  workstation under gVisor has no way out until its loop's next wake, so a
  background command that needs the network fails until then.
- Another loop's wake can replace the proxy, for example when its image was
  rebuilt. A Claude process already running under gVisor then can't reach
  the model either. The way out opens again only when that process has ended
  and the loop wakes, since the hub looks at the workstation when it starts
  a process, not at each turn. A `standard` loop finds the new proxy by name.
- gVisor is one more thing the operator keeps up to date.
- WSL2 is untested, and Docker Desktop on macOS isn't supported.
