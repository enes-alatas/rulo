# ADR-0026: Loops send through a hub-served MCP tool

Date: 2026-09-15 · Status: accepted (operator interview; implementation pending); the 2026-09-16 refusal of a non-owner's DM superseded by ADR-0049 · Amended: 2026-09-16 (`owner_dm` routing, twice); 2026-09-18 (undelivered sends); 2026-09-20 (item 1 is a Surface rule); 2026-09-22 (a resend names the failure it replaces); 2026-09-23 (item 1: `group` is a hub conversation); 2026-09-29 (`owner_dm` on Slack is opened, not captured); 2026-09-30 (item 2: `attach` sends a file); 2026-09-30 (item 2: Slack carries files); 2026-10-01 (item 1: `group` holds named channels); 2026-10-03 (a loop dismisses a lost send, and is reminded until it does); 2026-10-14 (item 3: a `[doing]` trailer says what the loop is working on); 2026-10-30 (item 5: a crashed turn's batch is said again, three attempts at most); 2026-11-08 (item 3: a fresh session starts with no doing, #1284); 2026-11-14 (dismissing a failed resend dismisses the chain, #1586); 2026-12-11 (the next-wake trailer takes a time of day, #1897); 2026-12-17 (`owner_dm` reaches a user's link, and its refusals, ADR-0075, #1926); 2026-12-18 (the answer names the loops the storm guard dropped, #1969); 2026-12-25 (an operator sets fixed wake times, #1898)

## Context

ADR-0025 settled the product rules for private DMs, shared groups, and explicit
delivery, but deliberately left the loop-facing mechanism open: how a loop
expresses an outgoing message, what happens to its final turn text, how private
and group context stay separate in the runner, and when a send takes effect.
Issue #80 required a human design decision on those contracts. This ADR records
the operator interview of 2026-09-15 that made them.

Today there is no sending interface at all: the final reply text *is* the
message (ADR-0002), the router parses its mentions, and the bridge mirrors it.
None of that can express per-message destinations, reply references, or the
non-delivery guarantees ADR-0025's scenario matrix demands.

## Decision

1. **Conversations are the unit of privacy and addressing.** Every message
   belongs to exactly one conversation: `owner_dm` (the Telegram DM between a
   loop's bot and its configured owner, #73), `group` (the loop's bound
   Telegram group), or `control_room` (a private web thread between the
   operator and one loop). `control_room` is its own conversation, not a view
   of the owner DM: web messages and their answers stay in the web thread,
   Telegram DMs stay in Telegram. Inbound envelopes expose the message's
   conversation and a stable message reference (representation owned by #79).

   **Amendment (2026-09-20, #198):** the three kinds are a Surface rule
   (ADR-0029 §5); Telegram's DM and bound group are one surface's instance of
   the first two, not their definition. A surface supplies `owner_dm` (its DM
   between the loop's identity and the configured owner) and `group` (the room
   the loop is bound to). `control_room` is the web thread and belongs to no
   surface.

   **Amendment (2026-09-23, #284, ADR-0032):** `group` is not a room on a
   surface either. It is the **fleet channel** — a conversation on the hub,
   native to the control room, which exists on a fleet with no surface
   configured at all. A surface supplies `owner_dm` and *mirrors* the fleet
   channel; it does not provide it. Membership is per loop, and a loop
   outside the channel has no `group`: a send to it is refused with a typed
   error inside the turn, as item 2 requires of every refused send.

   The kind is still spelled `group` on the wire, in the tool and in stored
   rows. "Fleet channel" is its name in prose and in the control room; the
   two are allowed to differ, and ARCHITECTURE.md's terminology table says so.

   **Amendment (2026-10-01, #483, ADR-0038):** `group` is the kind of every
   shared conversation, and there may be several: each is a **channel** with
   a name, and a group message names the channel it was said in. The fleet
   channel is the channel named `group`, so every `group` already written
   still means it. The private kinds are in no channel.

2. **Sending is a hub-owned `send_message` tool.** The hub serves it over MCP
   (streamable HTTP) from its existing HTTP server, using the official
   `modelcontextprotocol/go-sdk`; each loop's claude process connects with a
   per-loop token. Fields: `destination` (`owner_dm` | `group` |
   `control_room`), optional `reply_to` (a message reference from an inbound
   envelope), and `text`. Recipients are not a field: per ADR-0025 they derive
   from `@mentions`/`@all` in the text plus the reply target's author. The hub
   validates at call time — a loop's new group message with no recipients, a
   missing owner DM, an unknown or cross-conversation `reply_to` — and returns
   a typed error *inside the turn*, so the model can correct instead of
   falling back. Routing, persistence, storm guards, and mirroring stay in the
   hub; the tool is an entrance to them, not a second authority.

   **Amendment (2026-09-30, #123, ADR-0037):** a fifth field, optional
   `attach`, names one file for the message to carry: a path in the loop's
   workstation, relative to its working directory or absolute. The hub
   reads it through the SandboxRuntime seam's `GetFile`, keeps it as it
   keeps an inbound file (ADR-0037), and records it on the message, so a
   retry sends the file again with the words. A loop may send only a file
   it owns, by operator decision:
   - A bare loop's workstation is the host, so it owns only what is inside
     its working directory. The read goes through an `os.Root` there, which
     refuses `..`, absolute paths outside it, and symlinks that leave it or
     are absolute, at the open itself. A file with a second hard link is
     refused, since that is how a file from outside gets a name inside. A
     working directory that holds the hub's data directory (a home
     directory, say) sends nothing at all.
   - A containerized loop owns its container, and the read runs there as
     the loop's own user.
   - A file whose bytes hold a secret the hub knows is never sent. The
     redactor cannot rewrite a file on its way out, so the send is refused.

   Each refusal is a typed error that stores and sends nothing:
   `attachment_not_owned`, `attachment_not_found` (no such file, or not a
   regular file), `attachment_too_large` (over 20 MB),
   `attachment_contains_secret`, and `attachment_unavailable` (the hub
   keeps no files, or the destination is on Slack, which carries none yet).
   On Telegram, a JPEG or PNG that Telegram takes as a photo goes as one,
   and any other file as a document. Words of up to 1024 UTF-16 units
   (Telegram's measure) are its caption; longer words go first as a
   message, and the file follows them uncaptioned. The file reaches loops
   in the group as an inbound file does.

   **Amendment (2026-09-30, #123):** Slack now carries files, so the Slack
   clause of `attachment_unavailable` above no longer holds: the code means
   only that the hub keeps no files. On Slack, the words always go first
   and the file is uploaded after them, in the same channel and thread. The
   file does not carry the words as its comment, because Slack shares an
   upload in the background and never returns the ts of its post, and that
   ts is how a reply in the message's thread is traced back to it.

3. **The final turn text is a status note, not a message.** It is stored on
   the turn, visible in the control-room timeline, and still carries the
   `[next-wake]` trailer — but it is delivered to no conversation. There is
   exactly one send path. A loop that wants to say something must address it;
   a loop with nothing to say sends nothing (ADR-0025).

   **Amendment (2026-10-14, #751):** the status note may carry a second
   trailer, `[doing: implementing #123]`: one line saying what the loop is
   working on, at most 60 characters, a longer one cut. The hub keeps it on
   the loop, with when it was set, until the loop sets another; `[doing: ]`
   clears it, and a note without one leaves it as it was, the same line
   again included, so its age stays the age of the work. It is read where
   next-wake is, from the note's last five lines, and not from a handoff
   turn's note. The loop record serves it as `doing` and `doing_at` (Unix
   ms), and a change reaches the control room as a loop change. Like the
   note it comes from, it is redacted before it is stored, and cut only
   after, so a long secret is never split before it can match. Enes chose a
   trailer over a field on a tool on 2026-10-12 (#750).

   **Amendment (2026-11-08, #1284): a fresh session starts with no doing.**
   A doing belongs to the session that set it. When the loop begins a
   fresh session (a rotation, a reset, or a session lost and begun again),
   the hub clears the doing, so the row shows none until the new session
   sets its own. A session resumed across a hub restart is the same
   session and keeps its doing. Within a session, a note without the
   trailer still leaves it as it was.

4. **One session per loop; one turn per conversation.** The loop keeps its
   single persistent session (a loop is one coworker brain; ADR-0022 rotation
   is unchanged). The inbox no longer batches across conversations: queued
   envelopes drain as one turn per conversation, ticks as their own turn.
   What this makes mechanical: turn separation, explicit destinations,
   recipient validation, and the no-combined-answer rule. What stays
   behavioral: the model not *quoting* private content in a group send — a
   prompt rule, as for a human coworker. That limit is accepted and stated
   here rather than hidden.

5. **Sends are immediate.** Each tool call persists and delivers right away,
   like chat. A turn that fails after sending does not unsend; a batch
   redelivered after session loss may lead to re-sends, and the recovery
   preamble tells the fresh session what was already sent. No outbox.

   **Amendment (2026-10-30, #1189):** a batch is said again after a crash
   too, not only after session loss. When the claude process dies mid-turn,
   whether killed from outside (a workstation's daemon going away, the OOM
   killer) or ended by a power verb, the turn's batch goes back to the front
   of the queue. Its retry is told what the dead attempt already sent, as
   above. Only sends are told: any other tool call the dead attempt made, a
   push or a file write, may run again, as after session loss. Two kinds of
   batch are not said again. The operator's kill ends a turn on purpose. A
   batch of ticks only needs no repeat, since the next tick comes on its own.
   Every crash that is not a power verb's counts against each envelope the
   batch carried, and an envelope whose turn has died that way three times
   is dropped. That is the one place the hub discards a person's message
   after it reached a turn. It is done so that a message that kills every
   process cannot hold the front of the queue forever. A message that joined
   the batch later keeps its own count and goes back. The drop is recorded
   as a `batch_dropped` event. Telling the sender is #1205. Milo settled
   this scope on #1189 on 2026-10-30.

6. **A per-turn send cap backstops runaway turns.** Exceeding it (default 10)
   returns a typed error for the rest of the turn. It sits on top of the
   per-pair hourly storm guard, which is unchanged.

7. **The operator composer declares its destination.** The per-loop composer
   offers an explicit choice — `control_room` (private, the default) or post
   to `group` — always visible at the point of sending. The silent web→group
   mirror is removed. Activity stays a read-only overview whose messaging
   action links to that composer (ADR-0025 item 9).

## Alternatives considered

- **Structured output block** (messages listed in the final reply, parsed by
  the hub): no tool plumbing, but send errors could only surface after the
  turn ends — incompatible with "visible failure, never fallback" — and
  parsing is fragile.
- **Companion CLI via Bash**: in-turn errors, but requires shell access in
  every runtime and mixes messaging into shell auditing.
- **Hand-rolled MCP stdio server**: keeps stdlib purity, but grows protocol
  code the claude CLI exercises from its side — re-verified on every CLI
  upgrade, the same maintenance trap ADR-0022 rejected for `/compact`.
- **`spool` stdio shim subcommand**: no network path needed, but the binary
  must ship inside every docker workstation image and stay version-matched
  with the hub.
- **Claude Code channels** (research preview): a chat bridge pushing events
  into a running interactive session, with replies through the same channel's
  plugin. The plugin owns polling, pairing, and delivery — a second messaging
  brain, which ADR-0002 rejected and ADR-0025 re-affirmed — and it cannot
  express our destinations, references, or selective group delivery. Worth
  revisiting only as a future way to push messages into an in-flight turn.
- **Per-conversation sessions**: hard context isolation, but fragments the
  loop's working memory, multiplies rotation/handoff, and needs its own
  design for the work-vs-conversation session split. Rejected in favor of
  decision 4's honest split of mechanical vs behavioral guarantees.
- **Outbox committed at turn end**: all-or-nothing retries, but delays every
  delivery behind the slowest turn and adds partial-failure semantics of its
  own.

## Consequences

- **New dependency**: `modelcontextprotocol/go-sdk` (official,
  Anthropic/Google-maintained). Argued here per the stdlib-first rule: it is
  the protocol our own runner's CLI speaks, and hand-rolling it would trade a
  dependency for protocol-tracking work on every CLI upgrade.
- **ADR-0002's "loops need no tools to communicate" is retired**, completing
  the amendment ADR-0025 began. Hub-owned routing and per-loop surface
  identities remain in force.
- **fakeclaude must model MCP tool calls** so tier-2 can drive send scenarios
  end to end — real work, tracked with the implementation in #80.
- **The prompt contract changes** (sending guidance, conversation-scoped
  envelopes, status-note semantics): a `feat` with tier-2 fixtures
  (CONVENTIONS), folded into #45's identity-catalog rewrite.
- **Docker workstations need a network path to the hub** (host gateway); bare
  runtimes use localhost. The per-loop token authenticates the MCP endpoint,
  which must never trust the network alone.
- **Turn count rises slightly**: concurrent traffic from N conversations is N
  turns instead of one batch. Within one conversation, batching remains.
- A lost reply is observable: a turn that answered a human only in its status
  note shows up in the timeline with zero sends. Whether that deserves an
  operator-visible warning is left to implementation experience.
- The scenario matrix in ADR-0025 remains the acceptance bar; this ADR adds
  the interface those tests drive.

**Amendment (2026-09-16, #73): interim `owner_dm` routing.** With no
configured owner identity, `owner_dm` reaches the private Telegram chat of
the DM the current turn answers — pinned at turn start, so a DM arriving
later cannot redirect the reply — and, for a turn with no DM of its own (a
tick, say), the loop's most recent captured private chat. The tool
description and system prompt state exactly this. "Reach the configured
owner regardless of the current exchange" is not expressible until #73
lands; the owner-contact acceptance criterion stays open there.

**Amendment (2026-09-16, #73): `owner_dm` is the configured owner.** This
replaces the interim rule above. Each loop has an owner — an allowlisted
Telegram sender the operator picks, defaulting to the first one allowlisted —
and `owner_dm` always addresses that person, whatever DM the current turn
happens to be answering. The tool's name already promises this, and only a
fixed address lets a loop open a private conversation after a tick. The
turn-start pin is therefore gone: a destination that changed with the
incoming message could never be proactive.

The address itself is captured, not derived. A bot cannot open a private
chat, so a loop can write to its owner only once that owner has written to
*this loop's own bot*; the chat is recorded then. Until it is, an `owner_dm`
send is refused with a typed error naming what is missing — no owner
configured, or no chat captured — and never falls back to the group
(ADR-0025).

What this leaves open: a DM from an allowlisted human who is not the owner.
Delivering it would give the loop no way to answer — a reply to `owner_dm`
would reach the owner instead, putting one person's private message in
another's chat. Until non-owner private conversations are designed, such a
DM is not delivered; the bot answers once, in that chat, saying that only
the loop's owner can DM it for now. Silence would be worse than a refusal a
human can read.

*Superseded by ADR-0049 (2026-10-10, #702): such a DM is now delivered as
that person's own conversation, `dm:<name>`, and the refusal is gone.*

**Amendment (2026-09-29, #230): on Slack the address is opened, not
captured.** "A bot cannot open a private chat" is Telegram's rule, not
Spool's. A Slack app opens the DM with a user itself (`conversations.open`),
so on Slack a configured owner is all `owner_dm` needs. The first send
opens the DM, and the DM is kept for the sends after it. The refusal for a
missing chat is Telegram's alone. The refusal for a missing owner, and
everything else in the amendment above, hold on both surfaces: the owner is
still the configured one, and pinned at send time. It is configured on the
loop's own surface: a Slack loop's owner is its Slack user, never the
Telegram owner a hub with an allowed Telegram sender gives every loop.

**Amendment (2026-09-18, #154): a send that is given up on reaches its
sender.** "Sends are immediate" (item 5) left one hole: an outcome that lands
after the sending turn ended has nowhere to be reported, so a loop whose
message never arrived goes on believing it spoke. Retries and the failure
record (#147) made that visible to the operator and to nobody else.

The sender is now told at its next wake — scheduled or triggered, never a
wake of its own — in one envelope ahead of that wake's envelopes, naming each
lost message's reference, destination and the surface's reason. No outbox
still holds: nothing is resent automatically, because the hub does not decide
that words are still worth saying minutes later. Waking a loop *on* a failure
is deliberately not done here: an outage is many failures, and one wake each
is a storm.

The news is delivered exactly once, marked per message rather than by a
watermark on the loop, and marked only when the turn carrying it completed —
a wake that dies still owes it. A handoff turn does not carry it: that
session is ending, and the successor is the one that can act on it. The news
is not spent there but deferred, because the mark is only written when a turn
completes. (The standing-instructions note is withheld from a handoff turn
too, for a related but distinct reason; that is ADR-0024's contract, amended
there.)

**Amendment (2026-09-22, #270): a resend names the failure it replaces.**
The amendment above leaves the decision to resend with the loop, and that is
still right — but the resend was an unrelated new message, so the failure it
answered stayed on the operator's list until they cleared it by hand (#269).
The hub asked a human to finish a job that had finished itself.

`send_message` gains one optional field, `resends`, taking a single message
reference: the loop's way of saying *these words are that message, again*.
It is accepted only for a message this loop sent, whose send failed and is
unresolved, and only to the destination it was lost going to — anything else
is a named refusal (`resends_not_failed`, `resends_wrong_destination`) and
the message is not sent, so the loop corrects the call rather than discovers
afterwards that it said something twice. The destination is part of the
claim: words that arrive somewhere else did not replace the ones that were
lost.

The failure resolves when the *new* send gets through, not when the call is
accepted — the surface's outcome is the only thing that knows the words
arrived.

A resend can fail too, and then there are two failures for one set of words.
The loop is told about the new one and may resend that in turn, so what the
hub holds is a chain: each link claims the failure it was sent to replace,
the claim is stored on the row rather than carried with the send, and the
send that finally arrives resolves every link at once. The alternative was
worse than untidy: the first failure has already been reported, and a loop
is told about a lost message exactly once, so a claim that did not outlive
its own send would leave that failure unreportable to the loop and
unresolvable by anything but a human hand — the outcome this amendment
exists to remove, reached by a longer road.

A resolved failure names the message that got through, so it stays readable
rather than merely closed; on a chain that is the send that finally arrived,
not the next attempt.

This does not add an outbox and does not resend anything: the loop still
decides, and the hub still does not decide that words are worth saying
minutes later. What changes is that the loop's decision now finishes the job
instead of leaving half of it for the operator.

**Amendment (2026-10-03, #561): a loop can dismiss a lost send, and is
reminded until it does.** The two amendments above give a loop one way to
deal with a lost message, saying it again, and tell it once. A loop that
decided the words were stale, or wrote a fresh message instead, left the
failure on the operator's list, and nothing told it again that the failure
was still open.

`send_message` gains `dismiss`, a single message reference, sent with the
destination the message was lost going to and no text. It is accepted under
`resends`' rule: this loop's own send, failed and unresolved, to that
destination; anything else is a named refusal (`dismiss_not_failed`,
`dismiss_wrong_destination`, `dismiss_carries_nothing_else`). The failure
resolves at once as `dismissed_by_loop`: it never arrived, as with the
operator's dismissal, but the sender decided, so the sender is not told of
it. A dismissal says nothing, wakes nobody and spends no send budget.

The news is no longer told once. It rides with the loop's next turn rather
than its next wake, and while the failure is unresolved it rides with the
next two turns as well, each line marked as a reminder and the last as the
last. A failure is told three times at most (`SendFailureTellings`); one the
loop neither resent nor dismissed by then is one it left to the operator,
and the control room says so. Leaving it is not a resolution: it stays on
the operator's list. Turns rather than wakes because a wake can run several
turns; no failure wakes a loop, so the storm the #154 amendment ruled out is
still ruled out. One failure is told once and not reminded of: one the
operator dismissed, since it is no longer the loop's to deal with. Nor is a
failure a later send claims to resend, so a resend that fails again is named
by its own failure alone, and a further resend resolves the whole chain.

**Amendment (2026-11-14, #1586): dismissing a failed resend dismisses the
chain.** The amendment above names a failed resend by its own failure
alone, so the loop never hears of the failures before it again. A further
resend resolved them. A dismissal of the resend didn't: it closed the last
link and left the earlier ones open, out of the loop's reach and on the
operator's list. In #1586 that kept a loop's undelivered-send problem open
for hours, and alerted its owner after every acknowledgement.

A loop's dismissal of a resend now resolves every failure in its chain as
`dismissed_by_loop`, the way a resend that arrives resolves them as
`resent`. None of them names a resend, since nothing arrived. The
operator's own dismissal of a resend walks the chain the same way, as
`dismissed`, so both ways of dealing with the words close what they stood
for (the operator's decision on #1590).

**Amendment (2026-12-11, #1897): the next-wake trailer also takes a time
of day.** A duration counts from the end of the turn and is clamped to the
loop's range, so a loop whose work belongs to a time of day had to work
out the hours left each turn, and was still late whenever its longest wake
was shorter than the gap.

The trailer now has a second form, `[next-wake: 07:00 Europe/Berlin]`: the
next moment after the turn's end at which the clock in that zone reads
07:00. The zone is an IANA name, loaded as the tz database names it. A time
with no zone, `[next-wake: 07:00]`, is in the hub's own time zone, which
the prompt names. The duration form is unchanged, and a reply with both
takes the first. The operator approved this form on 2026-12-11.

- **The longest wake does not bound it.** The ask is always less than a
  day ahead in the zone's calendar, a day of 23 or 25 hours across a
  daylight-saving change included, so it is never more than 25 hours on.
  The loop's range still clamps a duration ask (the operator's decision
  on 2026-12-11, which said 24 hours; the operator accepted 25 across the
  autumn change the same day).
- **The shortest wake still does.** A time nearer than the loop's
  shortest wake is woken at the shortest wake instead. Otherwise a loop
  asking each turn for the next minute would wake every minute, past the
  floor the range sets (the operator's decision on 2026-12-11).
- **Across a daylight-saving change it stays that clock time.** A loop
  asking for 07:00 every morning wakes at 07:00 local time, 23 or 25 hours
  after the day before. A time the clocks skip that day, such as 02:30 in
  Berlin on the day they go forward, is woken where Go's calendar puts it,
  the same span after the change: 03:30. A time that comes twice, as the
  clocks go back, is the second.
- **Nothing is silently turned into something else.** An unknown zone and
  a time that is no time of day, such as `25:00`, are read as no trailer,
  so the loop's interval applies. Those two cases, a skipped time and one
  nearer than the shortest wake are told to the loop at its next wake,
  whatever wakes it, as a `[your next-wake · …]` note ahead of the work:
  what it asked for, what was wrong, and what the hub used instead. The
  note is spent when a turn carrying it completes. It is held in memory, so
  a hub restart before the next wake loses it. Text in the trailer that
  matches neither form, such as `7am`, is no trailer, as before.
- **A message still wakes the loop earlier.** The loop asks again at the
  end of that turn; its tick names both forms, so it is reminded each wake.
- **The control room shows the ask as the loop's next wake**, which it
  already reads from the schedule.

The hub binary embeds Go's copy of the tz database (`time/tzdata`, from the
standard library), which is used only when the host has no zone files, so
a zone that loads on one host loads on every host.

**Amendment (2026-12-17, #1926, ADR-0075): the owner is a user, reached
through their link.** The owner of the 2026-09-16 amendment is no longer a
sender. A loop's owner is a hub user, and `owner_dm` reaches the sender
that user is linked as on the loop's surface, read at each send. The
captured Telegram chat, and the Slack DM opened at the first send, are a
cache of that person, dropped when the person changes. The refusals gain
ADR-0075 decision 3's reasons: the owner has no link on the loop's
surface, the linked sender is blocked, or the Slack link is in another
workspace. Each names the reason and the fix, and nothing is delivered
elsewhere. Until 1.1, a loop whose owning account was linked to no user
keeps it as an unclaimed owner, which `owner_dm` reaches as before
(ADR-0075 decision 6).

**Amendment (2026-12-18, #1969): the answer names the loops the storm
guard dropped.** A channel message whose delivery the per-pair storm
guard refuses is still stored and still answered with its ref, but that
answer used to be the ref alone, so the hub reported a send that reached
nobody as sent, and a loop handing out work kept posting into nothing.
The answer to a message now adds `dropped`, the names of the loops it
addressed that the guard kept it from, and `dropped_why`, which says it
was the storm guard and its hourly cap, and that the loop can put what is
left into fewer messages or send it later. Both are absent when every
addressed loop got the message, so an answer is unchanged for every send
the guard lets through. The message is not refused: the loops it did
reach have it, and the `storm_drop` event on the sender's timeline is
kept beside the answer. What the guard counts is unchanged (#1971).

**Amendment (2026-12-25, #1898): an operator can set fixed wake times.**
The trailer leaves a loop's wakes to the loop, so an operator who wanted
one awake at 07:00 each working day had to write that into its mission and
trust it to ask every turn. An admin now gives any loop, self-paced or on
an interval, up to 10 fixed wake times: a time of day, a time zone, and the
weekdays it comes on, or every day. The operator approved the design on
2026-12-25.

- **A fixed time only adds a wake.** The loop's next wake is its own ask or
  the next fixed time, whichever comes first. The hub keeps the two apart,
  so editing or removing a fixed time leaves the wake the loop asked for,
  and an ask never moves a fixed time.
- **The loop's range does not bound it.** The shortest and longest wake
  limit what the loop asks for, not what its operator sets.
- **The loop is not told its fixed times** (the operator's decision on
  2026-12-25). Its prompt is the same with them as without, and the turn
  one starts reads as any other tick. If a wake has a job of its own, the
  operator writes that in the mission.
- **One that falls during a turn waits for it.** The next turn starts as
  soon as that one ends, where an ordinary tick is dropped: the running
  turn began before the time, so it can't stand in for it.
- **Paused, capped or switched off, it is skipped,** as a tick is, and not
  made up later. One that came due while the hub was down is: the loop is
  woken once, within a minute of the start.
- **Daylight saving follows the 2026-12-11 amendment's rule** for a loop's
  own clock-time ask. The weekday is the one in the time's own zone.
- **An agent can set them too,** with `update_loop` (ADR-0067 item 7),
  under `configure`, which already sets the loop's wake range. `get_loop`
  returns them.
