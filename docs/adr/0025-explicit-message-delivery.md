# ADR-0025: Private DMs and shared groups with explicit delivery

Date: 2026-09-14 · Status: accepted (operator agreement; implementation pending) · Amended: 2026-09-15 (sending contract); 2026-09-16 (native replies); 2026-09-17 (`@all` eligibility); 2026-09-20 (item 4 is a Surface rule); 2026-09-21 (inbound replies resolve by author); 2026-09-23 (item 2: the group is the hub's, and the mirror is asymmetric); 2026-10-01 (items 2 and 7 hold per channel, ADR-0038); 2026-11-13 (item 9: Activity is the figures page); 2026-12-17 (an unreachable owner is a refusal, ADR-0075, #1926); 2026-12-18 (the storm guard counts answers to loops, as a trial, #1971)

## Context

While reviewing PR #75, the operator clarified the intended behavior:

> AgentA dms owner. Only owner gets that message and answers directly go to the agent.

> Owner dms an agent. Only that agent gets that message and answers on dm.

> AgentB mentions AgentA on the group and owner can see that message on group but only the AgentA get the message from group.

The operator also confirmed that implicit reply addressing means Telegram's native
Reply action referencing a specific message, never an inference from message order.
The resulting action plan was approved for execution. This ADR records that product
agreement; it does not delegate the remaining tool/API or session design decisions.

ADR-0023 and PR #75 use a coordination/human-facing distinction to suppress group
coordination, and allow a mixed DM/group turn's answer to reach both. Neither matches
this agreement. Visibility to the owner and delivery to a loop are separate concerns.

## Decision

1. **Owner–loop DMs are private conversations in both directions.** A loop can
   initiate a DM to its configured owner, including after a scheduled wake.
   The owner's answer returns to that loop in the same DM. A DM to a loop
   reaches only that loop; mentions inside it do not fan private content out to
   other loops or the group. Publicly addressing the owner in a group is a
   different destination from privately messaging the owner.

2. **The group is shared with humans and selectively delivered to loops.**
   Every message posted there, including loop-to-loop coordination, is visible
   to the owner in that group. Only addressed loops receive it as input or wake
   because of it. Unaddressed loops receive no ambient group context under this
   model. Surface membership/visibility alone does not subscribe a loop.
   Ambient follow is deferred; it is not silently enabled by this change.

   **Amendment (2026-09-23, #284, ADR-0032):** "the group" is a conversation
   on the hub — the fleet channel — not a room on a surface, and membership
   in it is per loop rather than given by who is in a platform's room. An
   attached surface mirrors it, and the mirror is asymmetric: everything
   posted in the mirrored room comes inward, whoever wrote it, while only
   *loop-authored* messages go outward. Nothing the operator authors leaves
   the hub, and Spool holds no means of posting as the operator on any
   platform — a security-posture decision of the operator's, recorded with
   his reasoning in ADR-0032 item 4.

   What this does to this item's promise that group traffic stays visible to
   the human: it stays visible in the control room, which is where the
   conversation now is. A reader of the mirrored room sees the fleet's half
   and not the operator's.

3. **Every loop-authored group message has recipients.** A new message uses
   explicit mentions or `@all`. A native reply implicitly addresses the
   referenced message's author; additional mentions add recipients. The author
   can be a human, in which case that implicit recipient wakes no loop.
   The original message's other recipients are not automatically inherited.
   Deduplicate recipients across reply addressing, mentions, and broadcast.
   Unaddressed human group chatter can remain visible without waking loops.
   Enforce the recipient requirement for loop sends, not just in prompt prose.

4. **Replies carry explicit message references.** Preserve the identity of the
   incoming message and its conversation. A loop chooses an explicit reply
   target; the hub uses it for delivery and the surface adapter renders the
   corresponding native reply. Never infer a target from proximity, the latest
   message, or a turn's trigger. Invalid, unavailable, or cross-conversation
   targets must not silently redirect delivery or become unrelated broadcasts.
   Surface references and internal identities must be mapped durably; exact
   identifiers and recovery behavior are implementation-design work.

   **Amendment (2026-09-20, #198):** this item is a Surface rule and binds
   every adapter (ADR-0029 §5): rendering the native reply and durably
   recording the platform id it minted are the surface's, while choosing the
   target stays the hub's. Mirroring to the message's destination rather than
   to who can see the room is likewise a Surface rule.

5. **Destination and recipients are explicit for each outgoing message.**
   A loop can emit separately addressed messages, including multiple messages
   during a turn. Scheduling origin does not restrict its audience.
   A final turn result must not be blindly broadcast to every conversation
   represented in the inbox. The exact loop-facing mechanism (tool, structured
   output, or another hub-owned interface) is not selected by this ADR.

6. **Keep private and group processing separate.** Do not combine DM and group
   input into one generated answer and send it to both. Preserve separate
   conversations when different DMs or group messages arrive concurrently.
   The runner's shared session/context model needs an explicit isolation design;
   splitting output destinations alone is not proof that private content stays
   out of group answers. This ADR requires the privacy outcome without selecting
   per-conversation sessions or another mechanism.

7. **`@all` is deliberate broadcast for humans and loops.** It expands to
   eligible loops for the group delivery, excluding the sending loop.
   Keep storm protection on loop-origin deliveries. Exact eligibility for
   paused/offline loops and multiple groups must be settled in #74 before
   implementation; never make DM text a broadcast. This replaces `@fleet`
   as the agreed broadcast token. Fleet rules remain the mechanism for durable
   rulings, including for future loops.

8. **The hub owns messaging.** Persist, resolve recipients, and deliver internally.
   Surfaces provide human I/O and native reply rendering; they are not the
   transport between loops. Retain per-loop surface identities. Amend ADR-0002's
   final-reply-as-message and no-messaging-tools constraints to allow the explicit
   sending contract above; no second routing authority is introduced.

9. **Activity is an operator overview.** Keep it read-only, with an explicit
   operator messaging action. UI filtering must not suppress group coordination
   on the surface or decide loop delivery. The composer must make destination
   clear; its exact web-only/DM/group UX remains to be designed. A loop detail
   page is not by itself a privacy guarantee. This local single-operator model
   does not introduce multi-user control-room access rules.

   **Amendment (2026-11-13, #1560): Activity is the figures page.** The
   operator retired the overview of messages: Activity shows the loops'
   figures from the operator's Langfuse (ADR-0064) and nothing under them, so
   it has no message rows, no rows of the change record and no channel
   filter. Messages are read where they are said, on a channel's page and on
   a loop's page, and a loop's page keeps its composer, its changes and its
   undelivered messages. The page sends nothing, so it stays read-only, and
   the messaging action went with the rows it sat on. The rest of this item
   stands for every page that shows messages. ADR-0026's "Activity stays a
   read-only overview" and ADR-0048's "Activity stays the message list"
   describe the page before this amendment. The hub's activity and changes
   routes are unchanged.

## Consequences

- Supersedes ADR-0023 in full. Its historical decision remains intact.
- Group traffic is not automatically reduced: coordination remains visible.
  Selective delivery avoids waking unrelated loops; storm guards still matter.
  Loops may end an exchange without sending another reply.
- A group update addressed only to the owner is visible in the group and wakes
  no unrelated loops. Mentioning the owner does not implicitly select a DM.
- Native replies replace mandatory written mentions when they identify a recipient.
  Explicit sending and references replace the assumption that one turn is one
  undirected chat message.
- Store, Surface, Runner, prompt, and API contracts require follow-up design.
  Verify real Telegram reference/ingest behavior, including replies observed by
  a different bot, before fixing the representation. Existing dedup assumptions
  are not a substitute for that verification.
- No implicit fallback from an unavailable owner DM to the group. Missing owner
  identity/chat and delivery failures must be surfaced without changing audience.
- Slack inherits the product semantics later; this work targets Telegram first.

## Acceptance scenarios for implementation

| Scenario | Required outcome |
|---|---|
| Loop A proactively DMs its owner after a tick | Owner receives it in A's DM; no group copy or other-loop delivery. |
| Owner DMs A, including text naming B | Only A receives the DM; its answer stays in that conversation. |
| B posts `@A review this` in the group | Owner sees it; only A receives it as input. |
| A natively replies to B without mentions | Owner sees the native reply to the exact message; B receives it. |
| A replies to B and mentions C | B and C each receive it once; other loops receive nothing. |
| A replies to an owner's group message without mentions | Owner sees the reply; no unrelated loop wakes. |
| Human or loop posts `@all` in the group | Eligible loops receive it once, excluding the sending loop; storm rules apply. |
| Unaddressed human group chatter | Remains visible; no loop input, wake, or deferred ambient delivery. |
| Unaddressed new loop group message | Rejected as an invalid send; not silently broadcast. |
| DM and group inputs arrive together | Separate replies and destinations; no combined private/group answer. |
| Different DM conversations arrive together | No shared answer fan-out across private conversations. |
| Reply target is missing or belongs to another conversation | No guessed reply, silent destination change, or broadcast fallback. |
| Restart occurs around a send/reply mapping | Durable references and retry handling do not misroute or duplicate loop delivery. |

Tests must assert non-delivery as well as positive delivery. New engine behavior
requires tier-2 fixtures; prompt changes stay in `internal/loop/prompt.go`.
Real-surface checks require the separately authorized tier-3 workflow.

## Tracking and open design

Umbrella: #44. Documentation: #77. DM privacy: #37. Owner DM capability: #73.
Identity catalog and prompt guidance: #45. Broadcast: #74.
Dedicated issues track message references/native replies and explicit sending with
conversation handling. PR #75 must be realigned before merge.

The open implementation contracts are the sending interface, session/context
isolation, reference mapping/failure recovery, broadcast eligibility, and operator
composer destination UX. The decisions above are settled and must not be weakened
by those implementation choices.

**Amendment (2026-09-15, #80):** ADR-0026 settles the sending interface,
session/context isolation, send timing, and composer destination UX. Still open:
reference mapping/failure recovery (#79) and broadcast eligibility (#74).

**Amendment (2026-09-16, #79): native replies are best-effort, references
are not.**
Telegram numbers `message_id` per bot conversation (ADR-0020), and bots never
receive other bots' messages. Production data confirms it: before the ingest
election, the same group message was stored by several bots under different
ids. Two consequences fix the shape of #79.

A native reply can only be rendered by a bot that holds **its own** id for the
target. Passing another bot's id would be a foreign number in that chat, so it
is never done. A loop can therefore thread under its own DM always, under a
human's group message whenever its poller saw that message, and under another
loop's group post never — that post reached no other bot.

Delivery does not degrade with the rendering. The reference is internal: the
message's own id, durable across restarts, distinct for identical-looking
text, and never "the latest message". It is what selects the reply target,
addresses that message's author, and rejects an unknown or cross-conversation
target in-turn. When no native anchor exists the message is posted plainly
with a one-line quote of what it answers, so the group still reads as a
conversation. The matrix row "A natively replies to B ... renders against the
exact source message" is met as delivery and as a visible quote, not as a
Telegram reply; the platform cannot do the latter.

Inbound has the mirror-image limit. A human's native reply to a loop's post
reaches the ingesting bot with an id it does not hold, so the only thing left
to identify the target by is the post's text — and that answer chooses who is
woken, not merely how the message looks. The match is therefore exact or
nothing: two loops that posted the same words resolve to neither, and the
message is delivered as an ordinary one. An unaimed message is a smaller
failure than one aimed at the wrong loop.

**Amendment (2026-09-21, #243): the text was never the only thing left.**
The paragraph above is right that the id is unusable and wrong that
identification then rests on the text alone. Telegram embeds the target's
*sender* too, and a bot belongs to exactly one loop — so the author of the
post being replied to is known before any text is compared, and the text
only has to pick between that loop's own messages.

Two consequences. The match is scoped to the author and no longer has to be
exact-or-nothing: where one loop said the same words twice, the newest is
the answer, because either choice wakes the loop that wrote both. And the
text compared has to be the text as *sent* — a loop's reply to a peer goes
out with the quote line this ADR prescribes, which the stored row does not
carry, and a message too long for one Telegram message is quoted by the
part the reply was aimed at. Both are undone before the lookup — the
second only for a message's first part, which is a prefix of the row the
store holds. A reply to a later part of a split message resolves to
nothing and arrives unaimed, as it did before this amendment.

The property the exact-or-nothing rule protected is kept, not traded away:
no loop is woken about a message it did not write. What ends is the silence
this cost in the common case — a human's reply to a loop's reply, the most
ordinary shape in a group of loops, reached nobody at all.

**Amendment (2026-09-17, #74): `@all` eligibility.** Item 7 left eligibility
for paused and offline loops, and the scope across multiple groups, to be
settled before implementation. The operator settled it: `@all` in a group
reaches the loops bound to *that* group which are neither paused nor
archived, minus the sender. A loop whose workstation is off stays eligible —
its delivery queues and arrives when the machine is back, exactly as a direct
mention does — while a paused loop is out, because pausing is the operator
saying to leave it alone. A composer post from the control room has no
originating group chat and so reaches every eligible loop.

`all` is a reserved loop name; creation is refused, so the token never
competes with a real name. Storm protection is unchanged and applies per
recipient pair, which is what keeps a broadcast from being a way around it.
A broadcast satisfies the recipients requirement by construction: `@all` is
explicit addressing even in a fleet where it currently reaches nobody.

**Amendment (2026-10-01, #493, ADR-0038): per channel.** "The group" in items
2 and 7 is now each channel a loop is in, the fleet channel being the one
named `group`. Recipients, `@all` and reply targets resolve inside the
channel a message is said in, never across two. ADR-0038's item 4 amendment
records the destination syntax and the envelope header.

**Amendment (2026-12-17, #1926, ADR-0075): an unreachable owner is a
refusal.** "Missing owner identity/chat" now includes an owner, a hub
user, with no usable link on the loop's surface: none there, a blocked
sender, or a Slack link in another workspace. The send is refused with
the reason and the fix, and nothing is substituted, as this ADR
requires. ADR-0026's amendment of the same date records the reasons.

**Amendment (2026-12-18, #1971): the storm guard counts answers, as a
trial.** Item 7 keeps storm protection on loop-origin deliveries without
saying what it counts. As built, the guard allows 12 deliveries per
ordered loop pair per hour and counts every one, whatever caused it. That
stops loops answering each other without end, which is what it is for. It
also stops a loop handing out work to its team, which is not a storm: on
2026-12-17 a coordinating loop had 18 deliveries dropped in 25 minutes
across four teammates (#1969). The operator chose to try counting only
the deliveries that answer another loop:

- **A delivery sent by a turn a loop woke counts toward the 12.** A
  delivery from A to B counts when the turn of A that sent it was woken
  by a message from another loop, any loop, B or not. A batch with a
  loop's message in it counts as woken by one, whatever else is in it.
  Every delivery in a relay, and around a ring of any length (A to B to
  C to A), is sent by such a turn, so each pair is stopped where it is
  now, at 12 an hour, whatever the number of messages a turn sends.
- **A delivery sent by any other turn does not.** A turn woken by a
  tick, a person or the control room is the loop acting on its own or
  for a person: a lead handing out work. A lead woken by a teammate's
  report is answering a loop, and what that turn sends counts, as now. A
  turn a background command's exit wakes counts as the turn that started
  the command did, so a loop cannot step out of the count by waiting on
  a command. A tick does not inherit: a loop woken by another loop can
  end its turn with a short next-wake and answer from the tick,
  uncounted, because a tick that inherited a teammate's wake would count
  a lead's own hand-outs after every report. That answer is bounded all the same: the turns it
  wakes on the other side are woken by a loop, so their answers count,
  and a pair that answers each other only from ticks is held to the
  tick pacing below and the hard cap.
- **A hard cap stays behind it.** Every delivery from A to B, counted or
  not, counts toward a cap per pair per hour, which the operator set at
  60. Uncounted deliveries come only from turns no loop woke, so they
  are already paced by ticks and by people: a
  loop's ticks come at most one per its shortest wake interval, and a
  turn sends at most 10 messages (`SendCapPerTurn`). Beyond the guard,
  each recipient's daily cap and the plan cap bound what any of it
  spends.
- **A drop is told as now** (ADR-0026's amendment of 2026-12-18). The
  answer names the loops, and `dropped_why` and the `storm_drop` event
  also say which limit it was: the answer limit or the hard cap.

**It is a trial.** What is watched is the `storm_drop` events by limit
on the operator's hub: whether answer-limit drops ever stop real work,
and whether uncounted sends ever reach the hard cap. Either can send the
rule back to counting every delivery, or on to another option from
#1971, by a later amendment; nothing else about delivery depends on it.
