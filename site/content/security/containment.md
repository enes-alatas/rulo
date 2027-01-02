---
title: What contains a loop
description: "What keeps a loop from your machine, what it does not stop, and how the hub keeps its secrets."
weight: 1
---

What keeps a loop from your machine, what it does not stop, and how the hub keeps its own secrets. [Security in brief](../in-brief/) has the short version.

{{< diagram name="containment" alt="What contains a loop. Each docker loop runs in a container of its own, on an internal network that no other loop is on. Its one way out is the egress proxy, which forwards only to the hosts on your allowlist and to the hub's loop listener, the one hub port a workstation reaches; that port serves the MCP endpoint, the brokered MCP servers, the Claude proxy and the GitHub token route. Your listener, with the control room and its API, is not reachable from any workstation. The cloud listener serves cloud sessions through your tunnel. A bare loop has no box: it runs under your account, with your files and your network." >}}

## The workstation

Rulo runs every loop with `--permission-mode bypassPermissions`: a loop is
never asked to confirm anything it does. What contains it is its **workstation**,
the runtime it runs in, and not the workspace directory you point it at. A
workspace is a working directory; it stops nothing.

With Docker reachable, a loop gets a container of its own, on an internal
network of its own that no other loop is on, with no route off it except an allowlist of the hosts a loop needs
(`rulo-egress-proxy`), and the single hub port that serves the MCP endpoint.
You add hosts to that allowlist under **Settings → Egress**. A change reaches
every docker loop within seconds, with nothing restarted.
A team can also hold hosts of its own, which only that team's loops reach,
on top of the hub's. Pick the team at the top of the same dialog to see and
edit them.
A loop that is refused a host can ask for it with its `request_egress_host`
tool, which takes up to 10 hosts, each with its own port if it needs one, and
one reason for them all. They become one request, which an admin allows or
rejects as a whole, and the loop tells its owner. If a teammate already waits
for one of the hosts, the loop joins that request for it. The hosts stay closed
until an admin allows them, and the decision wakes the loop.
While the request waits, the loop can change its hosts and its reason with the
same tool, or take the request back, and the link stays the same. An admin who
has the request open can't allow or reject the old version by mistake. Once an
admin has decided it, the loop can't change it.
An http MCP server you attach to a loop is reached through the hub, which adds
its credential, so the loop calls the server without ever holding its secret.
It cannot reach your control room API, your files, or the rest of your network.
On a Docker Engine older than 28 it can reach services on your machine that
listen on all its addresses; the hub warns at boot, and
[Run Rulo as a service](../../run-a-hub/service/) says what to do.

## A stronger box: gVisor

A workstation is a plain container, which shares your machine's kernel, so a
flaw in that kernel could let a loop out. An admin can run a docker loop under
gVisor instead, which puts a kernel of its own in between. We strongly
recommend it for a loop that people outside your team can message, or that
reads what they write, such as public issues. It costs some speed and memory,
and you install it on the machine first:
[Run a loop under gVisor](../../run-a-hub/gvisor/).

| | Standard | gVisor |
|---|---|---|
| Kernel | your machine's | gVisor's own |
| Network | only through the allowlist | the same |
| Setup | none | install once on the machine |
| Speed | normal | slower with many files or processes |
| Extra memory | none | about 100 MB per loop |
| Past the memory limit | the process is killed | the whole workstation restarts |

## Bare loops

**Without a reachable Docker daemon, `--runtime auto` refuses to start** and
tells you the two ways on: install or start Docker, or ask for host
subprocesses deliberately with `--runtime bare`. That second one is real Claude
Code with permissions bypassed, running under your own user account, with your
network and your files, badged *uncontained* in the control room. It is a
reasonable thing to choose and a bad thing to be given, which is why nothing
chooses it for you: a daemon being down is not consent.

To keep Docker as the default and still allow a deliberately bare loop
alongside contained ones, start with `--allow-bare`; without it the control
room refuses to create one. A bare loop can later move into a container of
its own: **Move into a docker container**, on its page under **Workstation**,
keeps its name, bots, channels, mission, schedule, connections and history,
and starts a fresh session there from a handoff note. There is no moving it
back.

## What containment does not do

Two things containment does not do. It does not stop a loop misusing a
credential you gave it: a token in a loop's environment is a token that loop
has. And the hub port a workstation can reach is still a port on your machine;
what protects that is the per-loop credential on it, not the network.

## MCP servers

A loop reaches Rulo's own MCP server, which carries its tool for sending messages and, for a docker loop, one for asking for an egress host, plus any MCP server you attach to it as a connection. MCP servers and connectors on your Claude account are never passed to a loop (`--strict-mcp-config`).

## The hub's listeners

Rulo serves two listeners, and a third when you ask for it. `--listen` is yours: the control room and its API. `--mcp-listen` belongs to the loops: it is the one port a containerized workstation is allowed to reach, and it serves the MCP endpoint, the loops' brokered MCP servers (`/mcp/connections/`), the Claude proxy, the GitHub token route and the route a loop asks for an egress host on. Keep them apart. A workstation that could reach the API port could read every conversation and create an uncontained loop. `--cloud-listen`, off unless set, is for loops in Claude Code cloud sessions, which reach it over the internet through your tunnel or TLS proxy.

Without `--mcp-listen`, the hub chooses where the loop listener goes, on `--mcp-port` (8081). With Docker workstations on Linux, it binds the Docker bridge's address (usually 172.17.0.1). Your workstations can reach that address. Your network is not routed to it by default: a host on the same link reaches it only by routing the bridge subnet through your machine, and a host firewall can drop that. With Docker Desktop, whose engine runs in a VM and forwards workstations to your machine's loopback, or with bare loops only, it binds 127.0.0.1. The hub logs which it chose and why. An explicit `--mcp-listen` always wins. `--listen` stays on localhost.

## The first sign-in

On first start, Rulo creates the user `admin` and prints its one-time password once. The control room signs in with a username and password, asks for a new password in place of a one-time one, and then holds a session cookie. `rulo user` adds, resets, lists and removes users. The first start also prints an **operator token** and stores it in the data directory: it is for the CLI and scripts, sent as a bearer header, and `rulo token` prints it again. Every `/api` route except health and version requires a session or the token. Binding to localhost is not a boundary, because any other local process, and any page in your browser, can reach that port too.

## The hub key

Rulo also mints a **hub key**, `hub.key` in the data directory, and seals every secret it stores under it: connection secrets, bot tokens, the setup-token. A copy of the database alone holds none of them. Back up `hub.key` separately from the database: a backup holding both is as sensitive as the secrets, and without the key the secrets are gone. If the key is lost, the secrets can't be recovered without it, and the hub won't start until you restore it, or start it once with `--forget-secrets`, which revokes the connections, unbinds the bots and clears the setup-token so you can enter them again. [Back up and restore](../../run-a-hub/backup/) has a backup and restore that keeps the two apart and covers the workstation volumes too.
