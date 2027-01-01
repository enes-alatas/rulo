# Rulo — Architecture

*Living document: describes current truth and the committed direction. Decisions and
their reasoning live in `docs/adr/`; this file states the result. Product direction
lives in `docs/VISION.md`.*

## Principles

1. **Plain `claude` CLI underneath, always.** Loops are `claude` subprocesses speaking
   stream-json over stdin/stdout under the operator's own Claude login and plan limits.
   No Agent SDK, no direct API. (ADR-0001) Besides loops, the hub runs the CLI
   only for auxiliary runs (`--version`, alias resolution) that hold no
   credential and reach no API (ADR-0033), and for the login check: one
   haiku answer under the operator's login, when the hub's Claude token
   changes (a Claude login signed in, a setup-token saved) or the operator
   asks. (ADR-0044, ADR-0058)
2. **The hub owns all messaging.** The committed model uses explicit destinations,
   recipients, and reply references. Group coordination is visible to the owner;
   only addressed loops receive it. DMs stay in their private conversation.
   Surfaces provide mirrors and human I/O — never loop-to-loop transport.
   The existing final-reply routing requires migration. (ADR-0002, ADR-0025)
3. **Modular monolith with seams.** One binary, one process, four formal interface
   boundaries inside. We extract processes only when the hosted service forces it,
   and the seams are drawn so that extraction is a move, not a rewrite. (ADR-0004)
4. **Simple until proven otherwise.** Stdlib-first, hand-rolled over frameworks,
   every dependency argued for in its PR.
5. **Stack: Go core, React control room, SQLite state.** Re-derived from the vision,
   not inherited from the prototype — reasoning in ADR-0011, ADR-0012, ADR-0003.

## Terminology (ubiquitous language)

Use these words exactly — in code, UI, docs, and prompts. Don't introduce synonyms.

| Term | Meaning |
|---|---|
| **Rulo** | The product's name from 1.0: "Rulo" in prose, `rulo` in the binary, paths and identifiers. It was Spool before; old names an operator set or installed keep working until 1.1, and which ones stay for good is ADR-0074's inventory. |
| **loop** | The product's core noun: a mission-driven agent on a persistent Claude Code session. Never "bot" (reserved for chat-platform bot identities) or "agent" in user-facing text. |
| **mission** | The loop's standing purpose, set at creation, restated in its system prompt. |
| **fleet rule** | An operator-defined rule the loops in its scope follow: a hub rule binds every loop, a team's binds that team's loops (ADR-0066). Enabled rules render into the system prompt as the `FLEET RULES` section ahead of the mission, the hub's then the team's, and win where they conflict with the mission; a hub rule wins over a team's (ADR-0024). |
| **workspace** | The loop's working directory (`none` \| plain dir \| git worktree). A loop-level concept only. |
| **org** | The tenant: the people sharing a hub's loops, teams, and connections. Implicit and single in the local edition; explicit from L5 on. (When Slack's own "workspace" term must appear, say "your Slack workspace" — our tenant is always *org*.) |
| **team** | A named set of loops on one hub, with channels and settings of its own: a loop is in at most one team or none, a team channel takes only the team's loops, and a setting resolves from the loop to its team to the hub, "all" meaning the hub. A team is not a tenant and has no people of its own; the fleet stays every loop, and no channel is fleet-wide. Being built under #1289. (ADR-0066, ADR-0068) |
| **owner / admin / member** | Org roles: each loop has one responsible human owner; admins manage everything but users, which only owners manage; members talk to loops and read the fleet, less its owner DMs (ADR-0048). |
| **turn** | One request→result cycle of a claude session. |
| **turn cost** | What one turn spent: `cost_usd`, and the only cost column that may be summed. The CLI reports the session's running total instead, which is kept beside it as `session_cost_usd` (#191). A cloud turn reports no cost, so the hub estimates it from each call's tokens and model by its own price table and sets `cost_estimated`; a call on a model the table lacks leaves `cost_usd` null, unknown rather than free (ADR-0059). |
| **plan usage** | How much of the Claude plan's five-hour and seven-day limit windows is used, and when each resets. One record per Claude login, which every loop on that login reports into (ADR-0060): the newest such a loop's claude process reported in its stream's rate-limit event, or, for a login one of whose cloud loops ended a turn, what the hub read by running the CLI's `/usage` on that login, at most every five minutes and only on a sign-in with the `user:profile` scope (ADR-0059, #1285), kept by the hub (which, within a window that has not reset, only lets it rise; ADR-0047) and read at `GET /api/plan-usage`, which says unknown, with why, until a loop on that login has reported one (#647). Not *turn cost*, which is what Rulo's own turns spent. |
| **plan cap** | The guardrail on each Claude login's *plan usage*: a threshold per window, 90% by default and 0 for off, the same for every login. While any of a login's windows is at or over its threshold, every loop on that login is **capped** (ADR-0060); bare loops follow the `default` login's cap, and a cloud loop its own login's, whose usage the hub reads for it (#1285). A capped loop sleeps at its next quiet boundary, keeps its workstation, and holds its inbox. It is let go once every window of its login over its threshold has reset, or when the operator raises a threshold, presses Resume now for that login, or moves the loop to a login that isn't capped. A lift starts no turn of its own: a loop with messages waiting takes them at a slot 30 seconds after the loop let go before it, so the loops of one reset don't all start at once, and stays capped until then; a loop with nothing waiting wakes at its next tick (#1982). Cap again puts back a cap that Resume now held off. When the plan's limit was reset before its window ended, the operator says the login's reading is out of date: its usage reads unknown until the next reading, which is taken as it comes (#1870). Unknown usage never caps. A loop is also capped, alone, at its own *daily cap*, and when the plan's own usage limit refuses one of its turns, until that limit resets, or until the operator continues it when the refusal names no reset; moving the loop to another login lifts either (ADR-0047). |
| **daily cap** | One loop's own limit, in USD, on its *turn cost* in the hub's local day, 0 for off. At or over it, only that loop is **capped**, as under the plan cap, until the hub's day turns or the operator raises or removes the cap; Resume now does not lift it. Unknown spend never caps. On a cloud loop it counts the hub's estimate, and a turn of unknown cost adds nothing. It stops a runaway loop, not one working against it, since the cost it counts comes from within the loop's reach (ADR-0047). |
| **wake / sleep** | A loop's process lifecycle: asleep (no process) → awake (spawned, `--resume`). An awake loop's process closes after its idle timeout, or, while a background command the loop started runs, at the end of the hold, 4 hours after the end of the last turn the hub started. That command's exit is a **background wake**: a turn the CLI starts itself (ADR-0072). |
| **tick** | A scheduled wake with no inbound message. |
| **fixed wake time** | A time of day, with its time zone and weekdays, that an admin sets for the hub to wake a loop at, whatever the loop asked for. The turn it starts is a tick like any other. (ADR-0026, #1898) |
| **trailer** | A suffix line on a loop's status note that the hub reads: `[next-wake: 45m]` schedules the loop's next wake, or `[next-wake: 07:00 Europe/Berlin]` at a time of day (#1897), and `[doing: …]` sets its doing. (ADR-0026) |
| **doing** | The one line a loop sets with a `[doing: …]` trailer to say what it is working on, at most 60 characters. The hub keeps it on the loop, with when it was set, until the loop sets another or clears it, or a fresh session starts with none (#1284), and serves it on the loop record. It is not the status note, which is a turn's whole reply. (ADR-0026) |
| **envelope** | The bracketed header + body format in which messages/ticks are delivered to a loop. |
| **attachment** | A file that crosses a surface with a message: kept once by the hub for 30 days, and shown to a loop in its envelope as a path it can read in its workstation (ADR-0037). A loop sends one with `send_message`'s `attach`, and only a file it owns (ADR-0026); the operator sends one from the control room by uploading it first (ADR-0037). |
| **conversation** | The unit of privacy and addressing a message belongs to: `owner_dm` (a loop's DM with its owner on its attached surface), `dm:<name>` (its DM with any other allowed sender, one per person), `group` (a channel the loop is in, which it addresses as `channel:<name>`), or `control_room` (its web thread, which every user of the hub reads). (ADR-0026, ADR-0032, ADR-0038, ADR-0048, ADR-0049) |
| **channel** | A conversation several loops and people share, held by the hub: a name, an optional description, and the loops the operator put in it. The kind on the wire is `group`, and a group message names its channel. A loop sends to every one as `channel:<name>`; `group` names no channel and stays a reserved name. A surface's room mirrors a channel; it never creates one. (ADR-0038, ADR-0068) |
| **room** | A chat on a surface as one loop's bot knows it — a Telegram group or a Slack channel — bound to one of the loop's channels or, until the operator binds it, to none. A bound room carries its channel both ways for that loop; an unbound one carries nothing. A chat carries one channel, whichever loops bound it. A room is bound through its channel's chat. (ADR-0038, ADR-0070) |
| **channel's chat** | The one Telegram group or Slack channel a channel is bound to, once, on the channel (`PUT /api/channels/{name}/chat`). Each member loop whose bot is in it carries the channel there with no choice per loop; a loop outside the channel binds nothing by it. A channel has one chat at most, and while it has one, every member has a bot on its surface. (ADR-0070) |
| **fleet channel** | Retired. It was the channel named `group` that every hub had and every loop was in unless taken out. The v0.8.0 upgrade makes it the ordinary channel `fleet`, or drops it when it holds nothing, and no channel is fleet-wide any more. Don't use the term for a current channel. (ADR-0032, ADR-0068) |
| **send** | A loop's explicit outgoing message: destination, optional reply reference, text — expressed through the hub-served `send_message` tool. A send with `react` puts one emoji on the message it replies to instead, and says nothing. A send with `poll` is a poll, its text the question; one with `vote` is the loop's choice in the poll it replies to, and one with `close_poll` closes the loop's own poll. (ADR-0026, ADR-0040, ADR-0041) |
| **status note** | A turn's final reply text: stored on the turn and shown in the timeline, carries the trailers, delivered to no conversation. (ADR-0026) |
| **surface** | A chat platform adapter (Telegram today, Slack at L3), attached to a loop after the loop exists and detachable; at most one per loop, and a loop may have none. The web control room is not a surface; it talks to the hub directly. (ADR-0029, ADR-0032) |
| **mirror** | An attached surface's two-way relay between each of its rooms and the channel the room is bound to — and, for DMs, between each DM and its `owner_dm` or `dm:<name>`. Asymmetric in the channel: everything posted in the room comes inward, whoever wrote it; only *loop-authored* messages go outward. Nothing the operator authors leaves the hub. DM traffic stays in its DM. (ADR-0025, ADR-0032) |
| **reaction** | One reactor's emoji on one hub message: a loop's, or a person's on a surface. Not a message: no recipients, no mirror state. Only the author of the message reacted to is told, and only if it is a loop; the news rides with its next turn rather than waking it, except a reaction from the owner in `owner_dm`. (ADR-0040) |
| **poll** | A loop's message with a ballot: two to ten options, single or multiple choice, and an optional close time the hub keeps. A **vote** is one voter's whole choice in it, a loop's or a person's on a surface, and replaces their previous one. Only the poll's author is told: a vote and the close's tally ride with its next turn rather than waking it, except the owner's vote in `owner_dm`. (ADR-0041) |
| **correction** | What a person's edit or deletion of a message on a surface becomes: a message of its own, from them, in the original's conversation, that names the message it corrects (`edited ref:N` or `deleted ref:N` in its header) and carries the new words, or none for a deletion. It reaches every loop the original reached and wakes them as a message does, except a loop that has not read the original yet, whose waiting envelope is corrected in place instead. The original is marked edited or deleted, and keeps its words through an edit but not a deletion. (ADR-0055) |
| **hub notice** | Something the hub itself tells a person, prefixed `Rulo:` and carried on a loop's surface identity: to its owner's DM, except for the drop notice. It is not a message: no row records it, and the loop's timeline notes that it went out. At most once per condition. The owner is told by the login notice that a refused Claude login stopped their loops, and again when it works, and by the problem notice when a *problem* with a loop opens and when it clears. The drop notice tells the person whose message a loop dropped, as a reply to it in the chat it came from, which may be a channel's room (#1205). (ADR-0029 item 8, ADR-0053) |
| **health check** | The hub watching each loop for symptoms that it is broken: today N errored turns in a row (`turn_errors`), a turn running past a time limit (`turn_stuck`), a wake that starts no turn past a grace period (`wake_missed`), a loop's send left undelivered past a grace period (`send_failed`), a workstation down past a grace period (`workstation_down`), and for a cloud loop the public address failing its check (`cloud_address`, ADR-0056), its session refused its connections (`cloud_connections`, ADR-0059), or its own setup unfinished, a passed setup check included (`cloud_setup`, ADR-0061); and a turn the plan's usage limit refused naming no reset, which holds the loop until the operator acknowledges it (`usage_limit`, ADR-0047). Each loop's actor is its check, save for `wake_missed` and `turn_stuck`, which the scheduler checks every 30 seconds from outside every actor, since an actor that has stopped answering can't report itself (#1260). (ADR-0053) |
| **problem** | What the health check opens for one loop and one symptom: at most one open per symptom, from `since` until the signal clears or the operator acts on the loop (Acknowledge, or a workstation power control). The owner hears of it once when it opens and once when it clears. The loop record serves the open ones, and `health` sums them up for Fleet: `ok`, `warning` or `failing`. (ADR-0053) |
| **visibility** | Who can see a message in its destination conversation; separate from which loops receive it as input. The former coordination/human-facing mirror gate is superseded. (ADR-0025) |
| **follow** | Deferred opt-in subscription to un-addressed channel chatter. Not enabled in ADR-0025's selective-delivery model. |
| **workstation** | A loop's persistent sandbox: its home dir, tools, clones. Long-lived — survives sleeps, restarts, and pauses; dies with the loop, or when the operator switches it off or rebuilds it (ADR-0017, ADR-0021). |
| **containment** | What a docker loop's workstation runs under: `standard`, a plain Docker container that shares the machine's kernel, or `gvisor`, a container behind gVisor's own kernel. A docker loop's property, not a runtime: "runtime" is bare, docker or cloud. An admin chooses it, and the workstation takes it at the loop's next wake (ADR-0077). |
| **power controls** | The operator's switches on a workstation: restart, power off, power on, recreate. They act on the loop's *machine*, not the loop — pause is the switch for the loop itself, and the two compose (ADR-0021). |
| **runner** | The subsystem that executes loops (actors + claude processes + sandboxes). |
| **hub** | Everything that isn't the runner or a surface: routing, scheduling, store, API. It serves three listeners: the *operator listener* (`--listen`) carries the API, the control room and the *management MCP*, the *loop listener* (`--mcp-listen`, or where the hub chooses: ADR-0039) carries the MCP endpoint, the loops' brokered MCP servers, the *Claude proxy*, the GitHub token route and the route a docker loop makes an *egress request* on, and nothing else. Workstations may reach the loop listener and no other port of the operator's machine (ADR-0028, #238). The third, the *cloud listener* (`--cloud-listen`, or an admin's switch in Settings → Cloud), is off unless set (ADR-0056). Loops in Claude Code cloud sessions reach the hub through it over the internet, and it carries `/mcp` for cloud loops alone, the *management MCP* and the address check, and nothing else. |
| **user** | A person who signs in to the control room with a username and password, and holds one of the org roles. The hub's first start creates owner `admin` with a one-time password, printed once and changed at first sign-in, and `rulo user` adds, resets, lists and removes the rest, as an owner does on the API (ADR-0048). A user links their own identity on each surface by sending a code from the control room to a loop's bot or app in a DM, and then reads the private conversations that are theirs (ADR-0050). A loop's owner is a user, and the loop reaches them at that user's link on its surface, read at each send; when they can't be reached there, `owner_dm` is refused and says why (ADR-0051, #731, ADR-0075). Until 1.1, a loop whose owning account was linked to no user keeps that account as its *unclaimed owner*, which `owner_dm` reaches as before; the account's user takes the loop when it links (ADR-0075). |
| **change record** | The hub's append-only list of who changed which loop or acted on it through the API: a user's name, or `operator` for the operator token, with the action and the loop's name as it was. The loop shows who made it and who changed it last. Activity shows no messages or changes since #1560: a message names its author where it is read (ADR-0048, ADR-0025). |
| **operator token** | The credential the human running Rulo presents to the API: minted at first start into `<data-dir>/operator-token`, and the owner's credential for the CLI and automation. For one more release the control room can also trade it for a `SameSite=Strict` session cookie, which belongs to no user (ADR-0048). Distinct from a loop's hub MCP token in every way — different file, different check, different listener — and never given to a loop (ADR-0030). |
| **loop MCP** | The hub's MCP server at `/mcp`, how each loop talks to the hub: `send_message` and the rest of its tools (ADR-0026). The loop listener serves it to bare and contained loops, and the cloud listener to cloud loops alone. Not the *management MCP*. |
| **loop token** | The credential of the *loop MCP*: a loop's hub token (the code's hub MCP token). A cloud loop holds it as its environment's secret, shown once and kept only as a hash (ADR-0061). It opens that loop's own `/mcp`, and the *management MCP* refuses it. |
| **management MCP** | The hub's MCP server at `/manage/mcp`, how an operator's own agent manages the hub: it reads the loops, a loop's settings, the teams and the connections, pauses a loop and resumes one an agent paused, creates and edits a docker loop and creates a team, gives a docker loop its chat bot and moves it into or out of a team, creates and sets secrets and attaches and detaches connections, and nothing else (ADR-0067, #1404, #1911, #1912, #1913, #1914, #1915). It offers a token only the tools its scopes open (ADR-0067 item 7, #1909). Served on the operator and cloud listeners, never the loop listener, and it takes *management tokens* alone. |
| **management token** | The credential of the *management MCP*, which an operator's own agent holds in place of the operator token: `rulo_manage_` and 43 base64url characters, or `spool_manage_` for one minted before the rename, which works until 1.1 (ADR-0074). An admin mints them with one or more scopes, `read`, `run`, `configure` and `credentials`, fixed from then on, and lists them at `/api/management-tokens`; one minted before scopes keeps the first three tools (ADR-0067 item 7). Its owner or an admin revokes one; the hub keeps only its SHA-256, and it ends 90 days on unless its minter picks otherwise (ADR-0067). No route of the API takes it. |
| **Claude login** | A claude.ai account the hub signs in to with the CLI's own login, held under a name, and the Claude credential it runs loops on: cloud loops through the `claude` CLI, contained loops through the *Claude proxy*. A hub holds several. A loop runs on the one it names. A contained loop that names none runs on its team's, if its team names one. Every other loop runs on the one named `default`. Each is its signer's own subscription, and has an owner, the user who added it. Sealed, refreshed by the hub before it expires, and never in a workstation. Sign out asks the source to revoke it, which the hub can't confirm, and keeps the login. Until `default` is signed in, a stored setup-token stands in for it (ADR-0056, ADR-0058, ADR-0059, ADR-0060, ADR-0066). |
| **Claude proxy** | The loop listener's `/claude`: a contained loop's claude sends its model requests there, logged in with the loop's own hub token, and the hub forwards them to Anthropic's API on the token of the *Claude login* the loop names, else its team's, else the default's, read at each request. It forwards model requests alone (ADR-0058, ADR-0060, ADR-0066). |
| **trace relay** | The egress proxy's second listener, on OTLP's port: a docker loop's claude exports its traces there, and the relay forwards them to the operator's Langfuse with the ingest key the loop never holds, stamped with the loop whose network they came in on. It takes trace uploads alone and answers with a status alone, so a loop writes spans through it and reads nothing back (ADR-0064). |
| **egress request** | A docker loop's ask for hosts off its egress allowlist, up to 10 with one reason, kept by the hub until an admin allows it for the loop's team or for the hub, or rejects it, all its hosts together. The loop asks with its `request_egress_host` tool, naming them in one call, and may change or take back its own part while the request waits. It opens nothing by itself. A teammate asking for one of the hosts joins it there, and a loop that is deleted or changes team withdraws its part. The decision wakes each asking loop, told of each host in a note ahead of its turn. (ADR-0028, #2072, #2076, #2073) |
| **connection** | An org-level tool credential/config attachable to loops, of a kind: an `env-var`, an `mcp-server`, or a `github-app`, whose key the hub keeps and whose installation tokens a loop fetches from the hub (ADR-0043). |
| **control room** | The web UI. |
| **storm guard** | The rate limit on loop→loop delivery, per ordered loop pair per hour: 12 answers, the deliveries a turn a loop's message woke sends, and 60 deliveries of any kind (ADR-0025, a trial since #1971). A recipient it refuses is not listed in the message's `delivered_to` — that field names the loops a message reached, not the ones it addressed — and the refusal is recorded as a `storm_drop` event on the sender, and named in the answer to its `send_message` (`dropped`). |

## Shape

```
 surfaces                      hub                              runner
┌───────────────────┐   ┌──────────────────────────┐   ┌─────────────────────────┐
│ surface/telegram  │   │ route    (mentions, storm │   │ loop actors (state      │
│ surface/slack(L3) │ ⇄ │           guard)          │ ⇄ │  machine, turns)        │
└───────────────────┘   │ sched    (ticks, trailers)│   │  └─ claude procs via    │
┌───────────────────┐   │ bus      (in-proc pub/sub)│   │     SandboxRuntime:     │
│ web control room  │ ⇄ │ httpapi  (REST + SSE)     │   │     bare | docker       │
└───────────────────┘   │ store    (sqlite | pg)    │   └─────────────────────────┘
                        └──────────────────────────┘
```

Current implementation (ADR-0025, ADR-0026): inbound (surface/web) →
`route.Ingest` → persist with its conversation → deliver only to addressed
loops (mentions, or the private conversation's loop; unaddressed group chatter
wakes nobody) → loop turn — one turn per conversation, never batching private
and group input into one answer. A loop sends through the hub-served
`send_message` MCP tool — immediate, validated in-turn, capped per turn — to
`owner_dm`, `dm:<name>` (ADR-0049), `channel:<name>` (recipients from
@mentions), or `control_room`; the bridge
and web deliver each send by its conversation, and the final reply text becomes
a status note delivered nowhere. Every channel lives on the hub, with an
attached surface mirroring it, and has a chat page of its own in the control
room, opened from Channels (ADR-0032, #1443); a new loop joins its team's home
channel when the team has one, and no channel otherwise (ADR-0068); every
channel answers the same pair by name
(`GET`/`POST /api/channels/{name}/messages`, ADR-0038, #549); the
operator's words never leave the hub; and every
message's `mirror` says whether it is on the surface too (`not_mirrored`,
`pending`, `mirrored`), its failures staying on the send fields.

Still open under #44: native-reply references (#79), `@all` broadcast
eligibility (#74), and a configured owner identity replacing the captured-DM
interim address (#73).

## The four seams

Interfaces owned by the hub; adapters implement them and never import each other.
Dependencies point inward: adapters → hub interfaces, never hub → adapter internals.

| Seam | Interface (owner) | Implementations |
|---|---|---|
| **Surface** | `surface.Surface` — start, stop, validate a loop credential, follow loop config changes; the adapter delivers inbound to the router and mirrors outbound off the bus (ADR-0029). One optional capability beside it, `surface.ChatJoiner`, which the hub asks for by type assertion: a loop's bot joining a chat by itself on the operator's click, Slack's only (ADR-0070) | `telegram` (today), `slack` (L3) |
| **SandboxRuntime** | `runtime.Runtime` — provision/start/exec/stop a loop's workstation, own claude's stdio inside it, watch workstation liveness, copy a file into it or read one out (`PutFile`, `GetFile`, ADR-0037, ADR-0026) | `bare` (direct subprocess; local edition only, opt-in with `--runtime bare`, badged *uncontained*), `docker` (long-lived named container + volume per loop, driven through the docker CLI; the default whenever the daemon is reachable — ADR-0017, ADR-0018), `cloud` (a Claude Code cloud session per loop on Anthropic's machines, driven through the `claude` CLI and the hooks its environment's setup script writes; no workstation of the hub's and no `PutFile` or `GetFile`, a file it sends coming from its send's hook — ADR-0056, ADR-0059, ADR-0061, ADR-0073), `sbx` (possible later hardening, ADR-0010) |
| **Store** | `store.*` interfaces | `sqlite` (today), `postgres` (service era) |
| **Runner** | the narrow command surface the hub uses: deliver, tick, pause, resume, kill, state | in-process (`internal/loop`) today; extractable to a per-host runner process for the hosted service — the seam exists so this is transport substitution, not redesign |

## Package layout (target)

```
cmd/rulo/             wiring, flags
cmd/fakeclaude/       stream-json protocol fake for CI (ADR-0009)
cmd/rulo-egress/      the workstation egress proxy (ADR-0028)
cmd/rulo-hook/        the PreToolUse hook pinned on every loop's claude (ADR-0042)
cmd/rulo-github/      git's credential helper and the gh link for a loop holding a github-app (#1054)
internal/claude/      claude's stream-json protocol: args, stdio, events (runner-internal)
internal/loop/        loop actors, prompts, trailers (runner)
internal/runtime/     SandboxRuntime seam + bare/, docker/, cloud/
internal/surface/     Surface seam + telegram/, slack/; outbound/ records how a send ended
internal/route/       hub: routing, mentions, storm guard
internal/sched/       hub: tick scheduling
internal/bus/         hub: pub/sub
internal/store/       hub: interfaces + sqlite/
internal/httpapi/     hub: REST + SSE
internal/redact/      known secret values out of logs, writes and responses
internal/attach/      the hub's files directory: attachments kept, sized, expired
internal/egress/      the host allowlist a workstation's egress is held to
internal/hook/        the mechanical fleet rules rulo-hook refuses a tool call on
internal/githubhelper/ what rulo-github asks the hub's token route, and how it hands git and gh the token
internal/operator/    the operator's own credential for the API (ADR-0030)
internal/promptschat/ a prompts.chat bot or team read into loop drafts, with the skills it links (ADR-0063)
internal/gitws/       git worktree helper
internal/datadir/     permissions on the data directory
web/                  control room (React/Vite/TS, go:embed)
docs/                 VISION, ARCHITECTURE, CONVENTIONS, adr/
scripts/e2e/          real-claude milestone suites (local only)
```

`internal/redact` is a decorator, not a fifth seam: it wraps the Store the hub
already depends on, the log handler and the HTTP handler, so the secret values
Rulo holds cannot reach a log line, a stored transcript or a response. It has one
implementation and nothing substitutes for it — the seams are the four above.

The SandboxRuntime seam is live with three implementations: `internal/runtime` owns
the interface, `internal/runtime/bare` runs host subprocesses,
`internal/runtime/docker` runs workstations through the docker CLI (ADR-0018), and
`internal/runtime/cloud` runs each loop in a Claude Code cloud session through the
`claude` CLI (ADR-0061): `claude --cloud` under a pseudo-terminal starts it from
the loop's GitHub repo, from an empty start directory whose `origin` is that repo,
with `--ref` naming its branch and `--settings` the loop's own claude.ai
environment, and nothing uploaded; a loop that names no repo starts from an empty
start directory that is no git repo, with no `--ref`, so its session starts empty
(#1712); `claude -p --cloud` sends each wake. The hub
binds a start to the session the CLI's `View:` line names. The environment, which
the operator creates by hand, carries Rulo's setup script, the same text for every
cloud loop of a hub (`cloud.SetupScript`), which writes the cloud listener as the
session's MCP server and the hooks that post the session's id and each turn back to
its `/hooks`, with a guard that holds `add_repo` to the loop's repos and deny rules
for the `claude-code-remote` tools that act on the account, and a hook on the loop's
`send_message` that posts the file a call attaches to `/hooks/attach` ahead of the
call, which claims it (ADR-0073); and the loop's hub token
as its network secret, which the egress proxy adds to every request for the hub's
host: the token never enters the VM.
The token outlives the loop's sessions and the hub keeps only its hash: Rotate token
(`POST /api/loops/{name}/cloud/token`) stops the loop, mints it and shows it once,
the cloud listener refuses it while the loop is paused, and a kill or a move to
another Claude login revokes it until the next Rotate token. Its `/mcp` takes only the loop's own session, which the
session's MCP client names in `X-Rulo-Session` (`X-Spool-Session` from an environment set up before the rename, until 1.1), and its tool calls only during a
turn and a minute after.
A cloud loop whose environment or token isn't set is
held with a `cloud_setup` problem.
The hub answers each start's `SessionStart` post with the loop's env-var
connections as `export` lines, which the hook appends to `CLAUDE_ENV_FILE`, and the
loop's prompt, which it adds to the session's context; a compaction's or a
`/clear`'s post from the loop's session, during a turn, gets the prompt again.
A reclaimed VM keeps the env file. Settings → Cloud switches the cloud listener and sets and checks
the public address (`/api/settings/cloud`), and a cloud loop takes a turn
only within a minute of a check that passed. It also signs in to the
account by running the Claude Code CLI's own login, `claude auth login`, in a
config directory of the hub's with the CLI's nonessential traffic off, and
keeps the tokens sealed. The CLI is the host's, or on a hub with none, the
workstation image's, in a throwaway container behind the egress wall that
sees only that directory.
A cloud loop runs on its Claude login's account, `default` unless it names
another, and its sessions start and take turns on that login's token (#1078).
Its setup walk lists that account's environments, by name (one read-only
`GET /v1/environment_providers`, the call ADR-0059 keeps), for the loop to pick
its own from, or a pasted ID when the list fails. The hub lists them again
before each start, on every login, and starts only in one the list shows;
it reads the CLI's debug log as the start runs, and ends one whose CLI
picked another environment, holding the loop at its setup check (#1232).
Settings → Cloud has no environment step (#1183). Once the steps
are green, `POST /api/loops` takes `runtime: cloud`, with the loop's repo,
branch, further repos, environment and Claude login, which a PATCH changes only
while the loop is stopped; the loop's view carries its current session's page on claude.ai,
and a warning while the list isn't confirmed. A cloud loop never moves runtime.
The session's GitHub reach is Claude's GitHub App through the account's connection,
which covers every repository that GitHub user's installations do (ADR-0061).
Each docker workstation sits on an internal network of its own, shared with
the proxy alone and with no route off it, the host's own address left out on
Docker Engine 28 or later (#2093); its only
way out is `rulo-egress-proxy`, a container running `cmd/rulo-egress` that
forwards to the hosts in `internal/egress`, plus the operator's stored extra
hosts (`/api/settings/egress`) and the loop's team's, and refuses the rest
(ADR-0028, #542, #1737). The
one entry naming the operator's own machine is the hub's loop listener, on its
port alone: the operator listener is on no allowlist, so the API a workstation
would otherwise reach unauthenticated is not a destination it has (#238). A
loop's attached http MCP servers open no host: the hub brokers them on the
loop listener, under `/mcp/connections/<name>`, and adds each server's
secret itself, so the loop never holds it (ADR-0043, #622). Nor does
a contained loop hold a Claude credential: its claude sends its model
requests to the *Claude proxy* on the loop listener, under `/claude`,
logged in with the loop's own hub token, and the hub forwards them to
Anthropic's API with the token of the *Claude login* the loop names, or
for one that names none its team's, or else the default's or the
setup-token (ADR-0058, ADR-0060, ADR-0066). The egress proxy also runs the *trace relay*: a docker loop's
traces go to it on OTLP's port, and it forwards them to the operator's
Langfuse with the ingest key, stamped with the loop whose network they came
in on, so the loop holds no Langfuse key and can't write as another loop
(ADR-0064, #1296). Its settings, two addresses and two key pairs sealed under
`hub.key`, are `/api/settings/langfuse`, which serves each key as whether
it is set. With the bundled compose profile, the hub sets them at start
from the hub's Langfuse file (`hub.env`, the key pair alone), and the API
can't change them while that file is there (#1388). A docker loop's
session exports to the relay while an upstream
and an ingest key are set (#1297). A bare loop's session exports straight
to the read address, with the ingest key in its environment and its own
`rulo.loop.*` stamp, while the read address is set too, since the relay
can't tell one bare loop from another (#1313). The hub reads each loop's
figures back from the read address with the read key every five minutes,
by the `rulo.loop.id` stamp alone (or `spool.loop.id`, on traces stamped
before the rename, ADR-0074), prices them from the hub's own
turns, and serves them at `/api/loops/{name}/figures`. The spend comes
with `cost_turns`, the count of the hub's turns it sums, which is the
divisor of the spend a turn: Langfuse's trace count lags (#1515). The
hub keeps the figures in memory, so a restart reads the last 30 days
again (#1300). Every other session runs with telemetry off. A bare loop
has the host's own network and no wall — one more thing the
*uncontained* badge means. A bare loop can be moved into a workstation
with `POST /api/loops/{name}/rehome`: the move lands at a `rehome`
context rotation, carries the loop's auto-memory and nothing else of the
host's, and goes one way only (ADR-0018, ADR-0022, #624). The loop
view's `rehoming` is true from the request until the move lands or fails
(#632).
The hub's trust model is two credentials on its listeners (ADR-0030). On the
operator listener every `/api` route requires a credential: the operator
token as a bearer header, which acts as the owner, or the session cookie
`POST /api/login` sets. Sessions are rows in the store that sign-out, a
password change and a removal revoke, and one the token opened ends when the
token is replaced. The cookie holds only the session's ID (ADR-0048). There are three exceptions. `/api/health` and `/api/version`
answer before a caller can have a credential. `/api/logout` asks for nothing,
because refusing to end an unproven session protects no one. `/api/login`
needs a user's username and password in the request body, or for one more
release the token, since obtaining the cookie is what it is for. While a
user's one-time password is still to be changed, only `/api/me`,
`/api/me/password` and the routes above answer. Past that, a user's role
bounds what they may call: a member reads the fleet, less its owner DMs and
loops' raw transcripts, and talks to its loops; an admin does everything
else, and an owner also manages the hub's users (ADR-0048). The
same middleware refuses a `Host` this hub does not answer to for every `/api`
path including the open ones, and a cross-site `Origin` or `Sec-Fetch-Site`
or a body that is not `application/json` for the rest. On the loop listener
`/mcp`, every brokered server under `/mcp/connections/`, the Claude proxy under
`/claude`, `/github/token` and `/egress/requests` require the
requesting loop's own token. On the cloud listener `/mcp` requires a cloud
loop's own token and refuses every other loop's, and the address check
`GET /mcp/check/<value>` asks for none: it answers 204 only for a value the
hub issued in the last minute, once, and 404 otherwise (ADR-0056). The
same check probes `/mcp`, `/hooks` and `/hooks/attach` with
`?spool_check=<value>`, which answers 204 for an issued value before any
bound or token, and is ignored otherwise (#1760). Those
three and the address check aside nothing is unauthenticated, and neither
credential is ever handed to the other's audience. The *management MCP*,
`/manage/mcp` on the operator and cloud listeners, takes a management token
alone, and refuses the operator token, a session and every loop's token
(ADR-0067). While an admin has agent sign-in on, both listeners also
serve its two sign-in documents, registration and the token endpoint with
no credential. None grants anything without an admin's approval in the
control room, whose code the token endpoint exchanges once for a
management token (ADR-0067 item 8). Every credential the
store keeps — connection secrets, bot tokens, hub MCP tokens, the Claude
login's tokens, the setup-token — is sealed in `rulo.db` under the **hub key**, `<data-dir>/hub.key`, so a
copy of the database alone carries none of them (ADR-0046).
`docs/THREAT-MODEL.md` puts this together with the workstation and egress
walls, the surfaces and the release: what each boundary holds, and what it
does not.

The Surface seam is live: `internal/surface` owns the interface,
`internal/surface/telegram` is the bridge behind it, and `internal/surface/slack`
is the second adapter. Slack keeps each loop's app connected over Socket Mode
(ADR-0034), hands the router what humans say to it, and posts what its loop
says as the app. Only the
hub-to-surface direction crosses it — inbound goes to the router and outbound
comes off the bus, like any other caller. ADR-0029 records the contract and
which of ADR-0020's, ADR-0025's and ADR-0026's rules every adapter owes. The
one thing the hub says in its own voice, a hub notice, also comes off the bus
(ADR-0029 item 8).
Messaging still awaits the ADR-0025 migration described above. Migrate
opportunistically, not big-bang.

## Evolution notes (so we don't design against ourselves)

- **Multi-tenancy**: `org` appears as a column and a concept at L5, not before. Until
  then the local edition is one implicit org. Nothing today may assume global
  singletons that would break under orgs (e.g. loop names unique *per org* later).
- **Connections are org-level from the start** (ADR-0043, #504): a connection is
  defined once under a name (`GET`/`POST /api/connections`,
  `GET`/`DELETE /api/connections/{name}`), its secret write-only and redacted
  from the moment it is stored; it belongs to the org, so explicit orgs at L5
  scope it without a reshape. It is attached to loops one at a time
  (`PUT`/`DELETE /api/loops/{name}/connections/{connection}`) and can't be
  deleted while attached; a deleted loop takes the ones only it held. A
  connection is shared by the fleet, or private to one owner loop, the only
  one it can be attached to, until `POST /api/connections/{name}/share` shares
  it for good (#600). A shared connection can also be attached to a team
  (`PUT`/`DELETE /api/teams/{team}/connections/{connection}`), and every
  loop in the team then holds it (ADR-0066, #1610). A loop's env is its
  attached env-vars, its own and its team's (#576); a variable for one loop
  is a private env-var (#617).
  Every change to a connection is on an append-only record, listed per
  connection (`GET /api/connections/{name}/events`) and per loop
  (`GET /api/loops/{name}/connection-events`) (#606). Replacing a value
  (`PUT /api/connections/{name}/secret`) retires the old one, which stays
  redacted, and ends each holding loop's session with a `connection` context
  rotation (#609). Revoking one (`POST /api/connections/{name}/revoke`)
  detaches it everywhere, retires its value, refuses it from then on, and
  ends each holding loop's session with a `revoke` rotation (#610).
  An admin checks one (`POST /api/connections/{name}/check`, #1323): the
  hub sends an http mcp-server an MCP initialize and has a github-app mint
  a token, and answers ok, failed, unverified or skipped with a coarse
  reason. The Connections page runs one after each create and rotate, and
  says the answer on the connection's row (#1324). The connection keeps the
  last one, for the value it holds, as `last_check` on an admin's list; a
  new value or a revoke clears it (#1360).
- **Runner extraction**: the hosted service will run runners near customer sandboxes.
  Anything crossing the Runner seam must stay serializable (no passing live channels
  or callbacks across it as its API matures).
- **Config truth**: loop/org definitions live in the DB, written only via UI/API
  (ADR-0006). No config files to reload, ever; declarative export is parking-lot.
- **API versioning**: `/api/*` stays unversioned while private; freeze and version at
  OSS 1.0 (L6).
- **Sandbox posture is per-edition** (ADR-0017): the local edition defaults to
  `docker`, and `bare` is uncontained, badged, and opt-in at startup rather
  than a fallback `auto` can select (ADR-0017, #240); the hosted
  service is sandbox-mandatory — `bare` is absent from its configuration.
- **Down is not always wrong** (ADR-0021): a workstation the operator switched
  off is `workstation_off` — really not running, said calmly — while one that
  died is `workstation_down`, the alert that outranks every other state. The
  difference is intent, which a health poll cannot observe, so it is recorded
  in the DB and survives a restart. Precedence: `workstation_down` >
  `model_unrecognized` > `paused` > `workstation_off` > `capped` (ADR-0047).
- **A refused model holds the loop** (#289): the CLI resolves a model and
  sends it straight to the API, whose 404 is the only check there is, so an
  unknown model is found by the loop's first turn — free, and within seconds
  of saving. The loop is then `model_unrecognized` with the CLI's sentence as
  `model_refusal`, takes no turns, and keeps what it is told for later; an
  edit of the model clears it and wakes the loop, and saving the same model
  again checks it again. A refusal belongs to the model the turn ran on: one
  that lands after an edit replaced that model holds nothing, and the turn is
  retried on the new one. The loop view reports the configured `model` and the
  `resolved_model` its latest turn ran on.
- **The loop view shows what MCP reaches** (#489): each session's init
  lists the MCP servers the CLI connected (the hub's, and each attached
  `mcp-server` connection, ADR-0043) and the tools they gave, and the
  loop view reports the latest one's as `mcp_servers` and `tool_count`, with
  the `mcp_session_id` they belong to. It is the evidence for
  `--strict-mcp-config`, read rather than assumed; held in memory, so absent
  until a session starts in the current hub run.
- **The model list says what each name runs as** (ADR-0033, #332): the
  dropdowns offer the family aliases and the operator's custom entries, and
  each shows the id it resolves to on this hub. The hub resolves them at start
  with a run of the default runtime's CLI that can reach nothing, and a turn
  on the default runtime and image refreshes its alias. A name nothing has
  resolved shows bare. Beside them it offers each Claude login's own model
  list, read daily with that login's token from Anthropic's documented
  list. A listed window fills in for a model the release's context table
  lacks; a price never comes from the list (ADR-0076).
- **Context is rotated before the wall** (ADR-0022): the CLI's auto-compact
  fires only near a full window, deep in the degradation zone, so the runner
  rotates proactively instead — armed at ~40% fill, run at a quiet boundary
  (the end of a wake that leaves no queued work), forced at ~70% — onto a
  fresh session seeded with a loop-authored handoff note. Thresholds are
  operator settings; no Rulo-side `/compact`, ever.
- **One bot ingests a room, every bot delivers** (ADR-0020, ADR-0032): a surface
  where each loop has its own bot identity sees the same human message N times,
  numbered differently per bot. Exactly one bot carries it inward across the
  mirror — for Telegram, the lowest loop ID currently polling that room; for
  Slack, the first app to store it under its channel and ts — while
  the router still fans it out to every mentioned loop and `delivered_to` lists
  them all. Ingest is transport detail; delivery is the hub's. It elects across
  the mirror rather than into the channel, which is the hub's own and has
  no pollers. Any multi-identity surface inherits this rule.
- **GitHub is not a surface** (ADR-0019): loops do GitHub work — branch, PR,
  review, issues — themselves with `git`/`gh` inside the workstation. Rulo models
  the `connection` (the injected credential) and nothing downstream of it: no PR
  or issue model, no GitHub API client, no PR mirroring to chat or the control
  room. Loops coordinate GitHub work with each other over `@mention` routing, not
  any GitHub-aware wiring. Don't reintroduce a GitHub surface; the same holds for
  any other CLI-driven tool a connection injects.
- **Group visibility and loop delivery are separate** (ADR-0025): the owner sees
  group coordination while only explicitly addressed loops receive it. Native
  replies address a specific message's author; mentions add recipients; `@all`
  deliberately broadcasts. Owner–loop DMs stay private, including when inputs
  arrive alongside group traffic. Activity is the loops' figures, read-only, and
  messages are read on a channel's page and a loop's page (#1560). Fleet rules continue to carry durable rulings.
- **Colour means something, or it is white** (ADR-0027): the control room
  spends colour only on system state — orange for work happening or wanted
  soon, green for healthy, red for what is wrong or unsafe. Identity, primary
  action and selection are white. A state the operator chose renders neutral
  when the choice removes exposure (paused, asleep, powered off) and stays red
  when it adds it — a loop running with no wall around it is chosen, and still
  a standing risk.
