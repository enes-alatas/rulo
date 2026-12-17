# ADR-0075: A user owns a loop, and the loop reaches them through their chat account

Date: 2026-12-17 · Status: accepted (the operator's direction of 2026-12-16 on #1926: a chat account is a property of a user, a user owns a loop, and a chat account can't own one; he chose decisions 3 and 6 on 2026-12-17, in a direct message to Terra, decision 6 with a clear warning; he accepted the whole on 2026-12-17, at 11c34eec, in a direct message to Quinn, recorded on PR 1932) · Supersedes: ADR-0067 item 7's 2026-12-16 amendment (#1912) · Amends: ADR-0025, ADR-0026, ADR-0050 (decision 3) · Relates to: ADR-0025, ADR-0026, ADR-0029, ADR-0048, ADR-0049, ADR-0050, ADR-0051, ADR-0067, ADR-0074

## Context

A loop's owner is stored as a chat account: `owner_tg_user_id` for
Telegram and `owner_slack_user_id` for Slack, each an allowed sender
(#73). The private chat with that account is cached beside it,
`owner_dm_chat_id` and `owner_slack_dm_channel`, because a Telegram bot
can't open one until the person writes first (ADR-0025). A hub user
(ADR-0048) reaches a loop only through a link to a chat account
(ADR-0050). The control room already names and picks the owner as a
user (#731, #775), but `PUT /api/loops/{name}/owner` turns the user back
into the account their link holds on the loop's surface, and stores
that.

The seams show wherever something other than a chat message acts for a
person:
- A control-room create gives a loop the hub's default owner, which is
  the earliest allowed Telegram sender not linked to a member or an
  admin (`defaultOwnerID`). An ownerless loop adopts the first Telegram
  sender an admin allows, or an owner links (`AdoptOwner`). None of this
  involves a user. A Slack loop gets no owner.
- A management token belongs to a user. A loop an agent creates has to
  derive its owner from that user's links, surface by surface, and fall
  back to the default owner (ADR-0067 item 7, the 2026-12-16 amendment
  for #1912).
- Every loop carries the Telegram owner, whatever it is attached to, so
  a Slack loop holds a Telegram owner it never uses.
- Blocking or deleting the owning sender leaves the loop ownerless
  (`disownLoopsOf`). So does the owning user removing their link, which
  also takes the sender off the allowed list. Their user's ownership
  ends with the account, though nobody chose that.

On 2026-12-16 the operator decided the direction (#1926): a chat
account is a property of a user, a user owns a loop, and a chat account
should not be able to own a loop at all. He placed it before 1.0, after
the management MCP's hub slices. This ADR is the decision he accepts
before any code.

The word "owner" stays two things, as it is today: the *owner* role of
a hub user (ADR-0048), and a loop's owner, the one person it writes to
on `owner_dm`. This ADR is about the second. A member can own a loop.

## Decision

1. **A loop's owner is a hub user, or nobody.** The loop record holds
   `owner_user_id`. Nothing stores a chat account as a loop's owner,
   and a loop has one owner, not one per surface. Owning a loop grants
   what it grants today and nothing more: the loop writes to its owner
   on `owner_dm`, sends them its problem notices, and the owner's user
   reads that conversation (ADR-0050 decision 3).

2. **`owner_dm` reaches the owner through their link on the loop's
   surface, read at each send.** The person the loop writes to is the
   sender the owner's user is linked to on the loop's own surface, while
   that sender is allowed. On Slack the link must also be in the loop's
   workspace.
   - The captured private chat stays a cache of that person's chat, as
     today. When the person changes, because the owner changed or
     relinked or the loop moved to the other surface, the cache is
     dropped, and on Telegram the new person's first message to the bot
     captures theirs.
   - An `owner_dm` message still records the person it was with, so
     ADR-0050's reading rule is unchanged.
   - The loop's catalog names its owner by that person, as it does now,
     and the hub reads it at every turn.

3. **When the owner can't be reached on the loop's surface, the send is
   refused and says why.** That is the case when the owner has no link
   there, the linked sender is blocked, or the Slack link is in another
   workspace. `send_message` to `owner_dm` gets a refusal naming the
   reason and the fix, as "no private chat with the owner yet" does today
   (ADR-0025: reported, never substituted). The control room shows the
   owner as not reachable on that surface. Nothing is delivered
   elsewhere instead.

   *The operator chose this on 2026-12-17* (open question 1 on #1926).
   The alternative was to store such a message for the control room
   alone, where the owner reads it. It is refused instead, because a
   loop told its owner has read a message they never saw is worse than
   a loop told to wait.

4. **A new loop's owner is a user.**
   - **From the control room:** the signed-in user who creates it, unless
     the create names another user (decision 7).
   - **From a management token:** the user who minted the token.
   - **With no user to take it from:** this covers the operator token,
     the control-room session traded for it, which belongs to no user
     for one more release (ADR-0048), and a management token the operator
     token minted. Unless the create names a user, the owner is the
     hub's earliest user with the *owner* role. The first start creates
     that user (ADR-0048 item 3), so a hub always has one. `create_loop`'s
     answer and the loop's change record say so, as they do for the
     interim rule.

   This replaces the default-owner and adopt-ownerless rules
   (`defaultOwnerID`, `AdoptOwner`): allowing a sender, or linking one,
   no longer makes anyone a loop's owner.

5. **The owner changes by naming a user, and only a user's removal leaves
   a loop ownerless.**
   - `PUT /api/loops/{name}/owner` takes `{user}` as now, and stores the
     user. It no longer needs a link on the loop's surface; decision 3
     covers an owner who can't be reached there. The change drops the
     captured chat and is on the loop's change record, as now.
   - Blocking or deleting a sender, or removing a link, leaves the
     ownership as it is; decision 3 covers the reach. Removing a link
     still takes the sender off the allowed list, as it does now.
   - Removing a user leaves their loops with no owner, and the control
     room shows each as needing one.

6. **An existing hub's loops keep reaching the same person.** The
   migration reads each loop's owning account: the one on its own
   surface, or the Telegram one for a loop with no surface.
   - When that account is linked to a user, the loop's owner is that
     user, and `owner_dm` reaches the same person through decision 2.
   - When it is linked to no user, the loop keeps the account as an
     *unclaimed owner*. `owner_dm` keeps reaching that person exactly as
     now. When a user links that account (ADR-0051), that user becomes
     the owner of every loop it held unclaimed, and naming an owner in
     the control room ends the claim too. At 1.1, any claim left is
     dropped and the loop has no owner; this follows ADR-0074's
     "keeps working until 1.1".
   - A claim ends as an account's ownership ends today: when its sender
     is blocked or its row deleted, the claim is dropped and the loop has
     no owner (`disownLoopsOf`). Decision 5 keeps a *user's* ownership
     through the same events, because the user can relink; an unclaimed
     account has no user to come back through.
   - A Slack loop's leftover Telegram owner, and any account that isn't
     on the loop's surface, are dropped.
   - **An unclaimed owner carries a clear warning** (the operator's
     condition, 2026-12-17). While a loop holds one, its page and its row
     on the Fleet page warn that the account owns the loop without
     belonging to any user, and that the claim ends at 1.1, leaving the
     loop with no owner. The warning names the account by its public
     name and the two fixes: its person links it in Settings → Account,
     or an admin names an owner. The hub logs how many loops hold an
     unclaimed owner at each start, until none does.

   *The operator chose this on 2026-12-17, with the warning* (open
   question 2 on #1926). The alternative was to give every such loop the
   hub's earliest *owner*-role user, as decision 4 does for a new loop.
   That's simpler and leaves no chat account in the record. But
   `owner_dm` would then reach that user's account, or nobody, instead
   of the person it reaches today. That breaks #1926's third acceptance
   scenario on most single-operator hubs, where the operator's Telegram
   account owns every loop and is linked to no user. This keeps the
   person and makes the claim temporary.
   No link is made for anyone, since only the person can prove an
   account is theirs (ADR-0051).

7. **The API names the owner as a user.** `POST /api/loops` takes an
   optional `owner`, a user's name, as `PUT /api/loops/{name}/owner`
   does. Both routes are an admin's (ADR-0048). A name that isn't a user
   is refused, and with none the create follows decision 4.
   `create_loop` takes none: decision 4 gives its loop one. A loop's
   view carries `owner_user`, as now, plus whether the owner can be
   reached on the loop's surface and, while one is unclaimed, the
   unclaimed account by its public name. `owner_tg_user_id` and
   `owner_slack_user_id` leave the API; the control room is their only
   reader, and it moves in the same release.

## Amendments to earlier ADRs

These are in the ADRs themselves as amendment blocks. Merged text is
left as it is (#141).
- **ADR-0067 item 7, the 2026-12-16 amendment for #1912** (a created
  loop's owner, surface by surface): superseded by decision 4. A token
  gives a new loop its owner's user, and nothing per surface.
- **ADR-0050 decision 3:** "the loops a user owns" are the loops whose
  `owner_user_id` is theirs. Each `owner_dm` message still records its
  person, so what a member reads doesn't change.
- **ADR-0026 and ADR-0025:** `owner_dm`'s refusals gain decision 3's
  reasons.

## Consequences

- One rule makes an owner, wherever the loop comes from, and a loop's
  owner no longer depends on which senders were allowed first.
- A user who owns loops on both surfaces is one owner, and relinking
  their account moves every loop's `owner_dm` with them, with no per-loop
  edit.
- A loop can be owned by someone it can't yet reach. It says so, and
  the fix is the owner's link, not a change of owner.
- Most existing hubs carry unclaimed owners until the operator links
  their own account, or 1.1 drops the claims. Decision 6's warning
  shows each one, and points to Settings → Account.
- Allowing the first sender no longer gives the ownerless loops an
  owner. A hub set up from scratch owns its loops from the first create,
  through decision 4.
- Code: `internal/store` (the column, the migration, the cache's reset),
  `internal/route` (the `owner_dm` resolution and its refusals), the
  surfaces' capture of the private chat, `cmd/rulo`'s catalog,
  `internal/httpapi` (create, the owner route, the view, `create_loop`),
  and the control room's owner picker and loop page. A tier-2 test
  covers each decision, the migration's two cases included.
