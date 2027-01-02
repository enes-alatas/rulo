---
title: Run a loop under gVisor
description: "Stronger containment for a loop that faces the public: when to choose it, how to install it, and what it costs."
weight: 5
---

A docker loop's workstation is normally a plain container, which shares your
machine's kernel. A flaw in that kernel could let a loop out of its container.
[gVisor](https://gvisor.dev/) puts a kernel of its own between the two. You
install it once on the machine, and an admin chooses it loop by loop.

## When to choose it

We strongly recommend it for a loop that people outside your team can
message, or that reads what they write, such as public issues. The hub can't
tell which loops those are, so the choice is yours. Every loop starts as
Standard, the plain container.

## Where it runs

On Linux, with kernel 5.9 or later, on AMD64 or ARM64. WSL2 is untested, and
Docker Desktop on macOS isn't supported.

## Install it

On Debian or Ubuntu, add gVisor's apt repository and install `runsc`, its
program. For other systems, see
[gVisor's install page](https://gvisor.dev/docs/user_guide/install/).

```bash
sudo apt-get update && sudo apt-get install -y ca-certificates curl gnupg
curl -fsSL https://gvisor.dev/archive.key | sudo gpg --dearmor -o /usr/share/keyrings/gvisor-archive-keyring.gpg
echo "deb [arch=$(dpkg --print-architecture) signed-by=/usr/share/keyrings/gvisor-archive-keyring.gpg] https://storage.googleapis.com/gvisor/releases release main" | sudo tee /etc/apt/sources.list.d/gvisor.list
sudo apt-get update && sudo apt-get install -y runsc
```

Then register it with Docker under the name the hub looks for. The reload
leaves running containers alone.

```bash
sudo runsc install --runtime runsc-rulo -- --allow-suid --overlay2=none
sudo systemctl reload docker
docker info --format '{{(index .Runtimes "runsc-rulo").Args}}'    # [--allow-suid --overlay2=none]
```

The first command prints `Runtime runsc-rulo not found: adding` the first
time. That is normal.

The hub needs exactly these two flags:

- `--allow-suid` lets a loop use `sudo` to install tools. It makes the loop
  root inside gVisor, not on your machine.
- `--overlay2=none` keeps the tools a loop installs when its workstation
  restarts.

It refuses a registration with any other flag, because some weaken gVisor.
`--network=host`, for example, would hand the loop's network traffic back to
your machine's kernel.

## Choose it for a loop

An admin picks it under **Containment** in the new-loop form, or later on the
loop's page, under **Workstation**. For a loop you already have:

- **Moving to gVisor** stops the old workstation at once, or after the turn in
  flight, and its background commands end. The loop's next wake makes the new
  one.
- **Moving back to Standard** waits for the next wake.
- Either way the loop keeps its home, and tools installed outside it are lost.

Until the loop has moved, its page says so.

The hub checks the registration when you choose gVisor and each time it
starts the loop. If gVisor is missing or has other flags, the loop doesn't
start, and the hub says what to run. It never falls back to a plain container.

## Keep it updated

gVisor publishes releases often, and `apt` brings them:

```bash
sudo apt-get update && sudo apt-get install --only-upgrade runsc
```

A running workstation stays on the old version until it restarts. After an
update, press **Restart** under **Workstation** on the page of each loop that
uses gVisor. It ends the turn in flight and any background commands, so do it
while the loop is asleep.

## What it costs

- **Speed.** Work with many files or processes is slower. In our trial, a Go
  build took 26 seconds instead of 15, and committing a large source tree 8.7
  instead of 3.1.
- **Memory.** About 100 MB more for each workstation.
- **A harsher memory limit.** In a plain container, a process that goes past
  the limit is killed and the workstation carries on. Under gVisor the whole
  workstation restarts, which ends the turn and any background commands. The
  home is kept.
- **The network after a Docker restart.** A running workstation has no way out
  until its loop's next wake, so a background command that needs the network
  fails until then.
- **The network after the hub replaces its egress proxy,** as it can after an
  upgrade. A loop that is awake then can't reach Claude either, and its turns
  fail. Press **Restart** under **Workstation** to bring it back. A loop that
  is asleep needs nothing: its next wake finds the new proxy.

## What it doesn't cover

Only the workstation runs under gVisor. The egress proxy, which the loop can
send traffic to, stays on your machine's kernel. gVisor also changes nothing
about [what containment does not do](../../security/containment/#what-containment-does-not-do):
a loop can still misuse a credential you gave it.
