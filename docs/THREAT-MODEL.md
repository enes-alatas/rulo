# Threat model

What a Rulo hub holds, who might want it, and what stands between them. For
each boundary, this page says what it holds and what it doesn't. It
describes the posture and decides nothing: every line comes from an ADR,
SECURITY.md or the code, and an ADR changes it. A gap found while reading
this page is reported privately (SECURITY.md), never added here first.

A PR that changes what a boundary holds updates its section here in the
same PR, and updates SECURITY.md too when a gate's credential changes
(docs/QUALITY.md, review gates).

The local edition is in scope. The hosted edition (L7) gets its own model.

## Assets

| Asset | Where it lives | Protected by |
|---|---|---|
| Operator token | `<data-dir>/operator-token`, mode 0600 | The file mode; it acts as the owner and never expires (ADR-0030, ADR-0048) |
| Hub key | `<data-dir>/hub.key`, mode 0600 | The file mode (ADR-0046) |
| Every Claude login's tokens, the Claude setup-token, Telegram and Slack tokens, connection secrets and their retired values, each loop's hub MCP token | `rulo.db` | Sealed with AES-256-GCM under the hub key (ADR-0046) |
| User passwords | `rulo.db` | PBKDF2-SHA256, 600,000 iterations, random salt (ADR-0048) |
| Sessions, link codes | `rulo.db` | Only their SHA-256 is kept (ADR-0048, ADR-0050) |
| Conversations, turns, events, the change record | `rulo.db` | Redacted of every known secret on write, not encrypted (ADR-0045) |
| Installation tokens minted for github-app connections | The hub's memory while it runs; a loop's workstation, if it keeps one | An hour's life at most, redacted before one is served, and the cached one ended at GitHub on a revoke, a new key or a delete (#887) |
| Files sent and received | `<data-dir>/files/`, at most 20 MB, 30 days | The data directory's mode (ADR-0037) |
| A loop's home: memory, sessions, tools, workspace, the credentials it was given | docker volume `rulo-ws-<id>`, or `spool-ws-<id>` for a loop from before the rename (ADR-0074) | The workstation (below); not sealed |
| The host | | The workstation and egress walls, for docker loops only |
| What a release ships | GitHub releases, ghcr.io | Checksums, attestations, digests (ADR-0052) |

The data directory is 0700 and its files 0600 (`internal/datadir`).

## Actors

From the outside in:
- **A stranger on a surface:** anyone who can message a loop's bot or app.
- **An allowed sender:** a linked user's account, or a sender an admin
  allowed before ADR-0051.
- **A hub user:** a member, an admin or an owner (ADR-0048).
- **A loop.** Assume it can be steered by what it reads: a prompt
  injection in a page, an issue or a message.
- **A process inside a workstation:** a loop's tools, or what they install.
- **Anyone holding a copy of `rulo.db`, the data directory or a backup.**
- **The network** between a browser and a hub that listens beyond
  loopback.
- **Whoever could alter what a release ships.**

## Boundaries

### Surface: Telegram and Slack into the hub

**What crosses:** messages, edits of them, reactions, votes and link codes,
from the platform to the router (ADR-0029, ADR-0055). Telegram is polled.
Slack connects out over Socket Mode, so no port is opened for either
(ADR-0034).

**Holds:**
- **Only an allowed sender reaches a loop.** A stranger's message gets no
  reply, creates no row, and its text is never logged. A blocked sender
  reaches nothing (ADR-0051). The hub keeps the ids of the strangers whose
  DMs it ignored for a day, in memory and at most 1000 a surface, for an
  admin to see who knocked (#744).
- **A sender who isn't allowed costs the hub little.** Their message,
  edit, reaction or vote is gated before anything it would cause, so a
  vote on a closed poll makes no call to the platform. Whether they are a
  stranger or blocked, they get at most one log line an hour, with a
  count. The count is in memory and holds 1024 senders; past that, new
  senders are counted together as `others` (ADR-0051, #788, ADR-0055).
- **A sender is allowed by linking their own account.** The control room
  mints a link code for one surface: about 49 random bits, one use,
  15 minutes, kept only as a hash. It is honoured only in a DM, and the
  account must reply YES before anything is linked. Wrong codes are limited
  per sender and, for strangers, per surface (ADR-0050, ADR-0051).
- **Only a loop's own messages are mirrored out.** Rulo holds no means of
  posting as a person (ADR-0032).
- **A bot credential is validated** before it is stored (ADR-0029).

**Doesn't hold:**
- **The allowlist is hub-wide.** Any allowed sender can wake any loop and
  spend the operator's plan (ADR-0051).
- **The wrong-code limits live in memory**, so a restart resets them
  (ADR-0051).
- **A loop that stops reading its commands queues them in memory with no
  cap** (#1259), so that no sender waits on it. Each message delivered or
  wake asked of the loop adds one entry until it reads again or stops.
  The bound rests on who can do either: allowed senders, the operator
  API, the loops' own sends (`SendCapPerTurn` a turn) and the schedule.
  An input that wakes a loop without one of those gates would make the
  queue unbounded.
- **Strangers can pause new linking on a surface** by spending its count
  of 50 wrong codes an hour. Allowed and linked people are unaffected, the
  other surface still links, the hub logs the pause, and an admin reads it
  in `GET /api/strangers` and can lift it (ADR-0051, #789).
- **No room binds itself.** The first message from a group or Slack channel
  a loop has no room for records the room unbound, with its title, for the
  operator to bind to one of the loop's channels from its page (ADR-0068).
  A bound room mirrors its channel to everyone in that chat, so only the
  operator chooses who reads a channel. A stranger's message records
  nothing. Once the operator binds a chat to a channel, as the channel's
  chat (ADR-0070), a member loop's bot in that chat carries the channel
  without a second choice. The chat is matched by the id the surface
  assigns, and a loop outside the channel binds nothing this way. Any
  allowed person, not only an admin, who adds a member's bot to the
  channel's chat therefore causes a bind; the chat and the channel were
  already the operator's choice. The upgrade to channel chats binds no
  room that was unbound before it.
- **An allowed person adding a loop's bot to a Telegram group makes the
  group known to the loop,** as their first message there would: it is
  recorded unbound for the loop page (#1320, ADR-0068). Telegram
  names who added the bot, not who made the group or who is in it, so the
  check is on the adder. An allowed person can therefore bring a loop
  into a group full of strangers, as their message there always could.
  The strangers still reach no loop. A stranger's add records
  nothing.
- **An allowed person inviting a loop's Slack app to a Slack channel
  makes the channel known to the loop,** by `member_joined_channel`
  for the app's bot user, as Telegram's add does (ADR-0070). The check
  is on the event's `inviter`: an event with none, which Slack sends for
  a self-join and some admin adds, records nothing, and neither does a
  stranger's or a blocked person's invite. A missing or unknown inviter
  is never read as allowed. The room is recorded unbound, or bound
  through its channel's chat, which was already the operator's choice.
- **A loop's Slack app joins a public channel by itself only on an
  admin's call,** `POST /api/channels/{name}/chat/members/{loop}/join`,
  for the chat of a channel the loop is in (ADR-0070). The hub never
  joins on its own, and the app's own join event names no inviter, so
  it records nothing more. The call needs `channels:join`, which the
  manifest leaves out. An operator who adds it widens what the bot token
  can read: with `channels:history`, a leaked token can join any public
  channel in the workspace and read its history, where without it the
  token reads only the channels it was invited to. Slack lets an app
  join only a public channel, so a private one still takes an invite.
- **A loop's bot removed from a chat forgets its room there,** on
  Telegram by its `my_chat_member` update, on Slack by `channel_left`
  or `group_left` on the app's own link, or `member_left_channel` for
  the app's bot user (ADR-0070). Whoever
  removed it, the bot hears nothing there any more, so the removal
  takes no allowlist check, and a group's admin can take a loop out of
  the group, as they always could. The channel's chat stays, and the
  loop carries the channel there again once its bot is added back.
  Only the surface reports the removal: a message can't fake it.
- **Restoring an older backup restores the links it held** (ADR-0051).
- **A Slack deletion names the message's author**, because Slack doesn't
  say who deleted it. An admin's deletion reaches the loops as the
  author's, even if the admin isn't an allowed sender (ADR-0055).

### Operator listener: the API and the control room

**What crosses:** the control room and CLI calls to `/api`.

**Holds**, in order (ADR-0030, ADR-0048, `internal/httpapi/guard.go`):
1. **Host check:** an unrecognised `Host` is refused on every `/api` path,
   which defends against DNS rebinding.
2. **Cross-site check:** a cross-site `Origin` or `Sec-Fetch-Site` is
   refused, and so is a body that isn't JSON, apart from the one upload
   route. Together with a `SameSite=Strict`, `HttpOnly` cookie, this is the
   CSRF defence.
3. **A credential:** a user's session, or the operator token. Only
   `/api/health`, `/api/version`, `/api/login` and `/api/logout` go
   without one.
4. **A one-time password still to change** confines its user to changing
   it.
5. **The role table** decides each route, and a route it doesn't list is
   an admin's (`internal/httpapi/roles.go`).

Bounds apply before a credential is read (`internal/httpapi/listeners.go`,
#877): headers at 64 KiB and 10 seconds, five minutes to read a request,
a body at 1 MiB apart from an upload's own cap, and an idle connection
closed after two minutes. There is no write timeout, which would cut the
control room's stream. At most four password hashes run at once,
hub-wide, so sign-ins can't take every core, and one whose request is
gone leaves the queue without hashing.

No other site can frame the control room: every page and asset it serves
carries `Content-Security-Policy: frame-ancestors 'none'` (ADR-0067,
#1945), so a framed page can't lay one of its buttons, an agent's
approval above all, under someone else's click. That is the whole
policy; no other content-security directive is set.

**Management tokens** (ADR-0067, #1402) are the tokens an operator's agent
holds, at `/api/management-tokens`: an admin mints and lists them, and a
token's owner or an admin revokes one.
- A token is shown once, `text/plain` and `no-store`, and is kept only as
  its SHA-256. No list, log or later answer holds it.
- It is refused as a bearer on every `/api` route (401), its own
  included, since the credential step above takes only the operator
  token.
- It ends 90 days after it is minted unless its minter picks another
  date or none, and a removed user's tokens go with them.
- Settings mints one with the scopes an admin ticks, and won't send a
  mint with none. It says beside `configure` and `credentials` to mint
  them only for an agent trusted as the operator, and its list shows each
  token's scopes, or that it was minted before scopes (#1910).
- It is masked by its shape, `rulo_manage_` and 43 base64url characters,
  wherever the redactor runs, and the secret scan fails a committed one.
  One minted before the rename to Rulo starts `spool_manage_`: it
  authenticates until 1.1, and the redactor, the hook and the secret scan
  match that prefix for good (ADR-0074).

**The management MCP** (ADR-0067, #1404) is what a management token
opens: `/manage/mcp`, on this listener and the cloud listener, never the
loop listener.
- It takes a management token alone. The operator token, a session and
  every loop's token are refused alike (401), and so is a token revoked
  or past its end, at its next call: the server keeps no session, so
  every call shows its token.
- On this listener it sits outside the `/api` middleware's token check,
  but under its `Host`, cross-site and body-size checks, before the
  token is read.
- **Agent sign-in is off until an admin switches it on** (ADR-0067 item
  8, #1943). Switching it on records the control room's address, which
  has to pass this listener's `Host` check, and makes a fresh 32-byte
  key, sealed in `rulo.db` under the hub key and in no answer. A hub that
  starts with its hub key missing or wrong forgets the switch, which then
  reads as off. While it is on, this listener
  and the cloud listener each serve two documents with no credential:
  the protected resource metadata for `/manage/mcp` and the
  authorization server metadata. They name the listener's own address
  as the issuer, the control room's address as the approval page, and
  the four scopes' names. A 401 from `/manage/mcp` then names the first
  document. So anyone who can reach the cloud listener learns the
  control room's address. While it is off, both documents are 404 and
  the 401 is bare. On this listener the documents sit under the same
  `Host` and cross-site checks as `/manage/mcp`, since they name the
  address the request did.
- **An agent that signs in gets a management token only by an admin's
  approval** (ADR-0067 item 8, #1944). While the switch is on, both
  listeners also serve `POST /oauth/register` and `POST /oauth/token`
  with no credential; both are 404 while it is off.
  - Registration writes nothing. Its `client_id` is the registration
    itself, the agent's name, at most 5 redirect URIs and the listener's
    issuer, signed with HMAC-SHA256 under the switch's key, so a
    switch-off-and-on ends every earlier one. A redirect URI is https,
    or http on loopback, at most 512 bytes, with no userinfo or fragment
    and nothing outside printable ASCII (an international host in
    punycode, the rest percent-encoded), so no look-alike host or bidi
    override misleads the page. A name is at most 64 characters with no
    control or format characters, so no bidi override reorders what the
    admin reads. A registration grants nothing.
  - The approval is two `/api` calls, under the guard and an admin's
    alone, as minting is. They check the request first, and every
    refusal is an error the page shows, with no redirect: a `client_id`
    the current key didn't sign, a redirect URI it doesn't list, no
    `S256` challenge, or a `resource` other than its issuer's
    `/manage/mcp`. The admin picks the token's name, scopes and end; the
    page is told what the agent asked for, and nothing is ticked for it.
  - An approval's code is 256 bits from `crypto/rand`, held in memory as
    its SHA-256 for 60 seconds, at most 64 at once, and bound to the
    client, its issuer, the redirect URI and the challenge. The first
    exchange spends it, right or wrong, so a guess or a probe burns it.
    Every mismatch, the other listener included, answers `invalid_grant`
    alike. A code that comes back revokes the token its first exchange
    minted, even one still minting.
  - The exchange mints an ordinary management token, owned by the
    approving admin and marked with the agent's name and redirect host.
    Its answer is the one JSON answer written past the response
    redactor, which masks a management token's shape wherever it sees
    one; it is `no-store`, and no log carries the token. There is no
    refresh token.
- It offers a token only the tools its scopes open (ADR-0067 item 7,
  #1909): `read` opens `list_loops`, `get_loop`, `list_teams` and
  `list_connections` (#1911), `run` opens `pause_loop` and
  `resume_loop`, `configure` opens `create_loop`, `update_loop`,
  `get_mission` and `create_team` (#1912), and `credentials` opens
  `set_loop_bot` (#1914), `set_loop_team` (#1913), `create_secret`,
  `set_secret`, `attach_connection` and `detach_connection` (#1915). A
  token's scopes are fixed at mint; one minted before scopes keeps
  `list_loops`, `pause_loop` and `resume_loop` and gains none that come
  later. The list carries a loop's name, runtime, state, pause and
  health. `get_loop` carries a loop's settings, the connections it holds
  by name and kind, and per chat surface whether a bot is attached, with
  the bot's public username. `list_teams` carries each team's name,
  description, home channel, Claude login and loops. `list_connections`
  carries each live connection's name and kind, the loop it is private
  to, and the loops and teams that hold it. No read carries a mission, a
  message, a turn, problem text, a connection's config, a secret or a
  token; `get_mission`, under `configure`, is the one tool that answers
  with a mission.
- No tool sets a loop's containment, so an agent can't take a loop out of
  gVisor; `get_loop` shows it. An admin sets it in the control room or the
  hub's API (ADR-0077, #2096, #2097).
- `configure`'s tools act on docker loops alone. `create_loop` makes one
  on the hub's default image and limits, in no team, and is refused on a
  hub with no docker; `update_loop` and `get_mission` refuse a bare loop
  and a cloud loop, saying why. They go through the control room's own
  create, edit and team handlers, as the token, so each is checked as a
  person's call is, but ranks below a member: a role check inside a
  handler refuses it, so the scope alone lets a tool through. A created
  loop takes its first turn at once, and
  `update_loop` sets the daily cap, so only the plan cap bounds what a
  token with `configure` spends. A created loop's owner is the user who
  minted the token, or, for a token the operator token minted, the hub's
  earliest owner (ADR-0075). The tool's answer and the change record say
  which, naming no chat id.
- A token resumes only a loop a token paused. The hub keeps a loop's
  first pauser until it is resumed, so a token pausing a person's pause
  again doesn't make it its own. The worst a stolen token with `read`
  and `run` alone does is pause loops, which a person undoes and
  revoking the token ends.
- `set_loop_bot` (#1914) attaches, replaces or detaches a docker loop's
  Telegram bot or Slack app, with the control room's checks: one
  surface per loop, a Slack app as one pair, and a live check of the
  token. It refuses a bare or a cloud loop. It answers with the
  surface and the bot's public name, never a token, and a refusal
  quotes none.
  - **Holds:** the tokens a call carried, a refused one included, are
    masked in every loop's events stored from ten minutes before the
    call, once it ends. The redactor then holds them for ten minutes
    after it, so they are masked on the way in to whatever the hub
    writes then. That covers the calling turn's tool call wherever it
    lands, before or after the call, and the model restating the
    value. A token the hub stores stays masked after those ten minutes;
    a refused one doesn't.
  - **Doesn't hold:** a backup made during the call, or a person
    watching the calling loop's live stream then, sees the value. So
    does the calling loop's own session file in its workstation, where
    the CLI keeps its transcript. A refused token written more than ten
    minutes after the call, or restated later, is not masked. Replacing
    a token stops masking the old one, as replacing it from the control
    room does. And whoever holds the token can point a loop's chat at a
    bot they own, and read what the loop says there.
- `create_secret`, `set_secret`, `attach_connection` and
  `detach_connection` (#1915) go through the control room's own
  connection handlers, as the token, with their checks. `create_secret`
  makes an env-var connection, shared or private to a docker loop;
  `set_secret` gives an env-var a new value; the attach and detach take
  any existing connection, an mcp-server or a github-app included, on a
  docker loop or a team. A call that names a loop refuses a bare or a
  cloud loop. So does an attach to a team that holds one, and a
  `set_secret` on a connection one holds, directly or through a team: an
  env-var on a bare loop is configuration of a process that runs as the
  operator, and `NODE_OPTIONS` or `BASH_ENV` there would run the token
  holder's code and reach the operator token (ADR-0067). A person who
  later moves a bare or a cloud loop into a team gives it what the team
  holds, a token-made secret included; the control room shows the
  team's connections before that move. No answer carries a value. The
  connection's events record
  a create, a new value, an attach and a detach, never with the value,
  and an attach or detach on a loop is on its change record under the
  token. A value a call carried is masked as `set_loop_bot`'s are, with
  the same holds and gaps; a new value retires the old one, which stays
  masked, as a rotation from the control room does.
- `set_loop_team` (#1913) moves a docker loop into a team or out of one
  through the control room's own edit, with its checks: the team exists,
  and none of its connections clashes with one the loop holds. In the
  team the loop holds every connection the team holds, which the answer
  names, reaches the team's egress hosts, runs on the team's Claude login
  when the team names one and the loop names none, and is in the team's
  home channel; out of it, it loses all four. It refuses a bare or a cloud loop, which the move would give
  them.
- A pause, a resume, a created loop and an edit are on the loop's change
  record under the token's name and id, an edit naming the fields it
  changed and never a value; reads are not recorded.
- **What `configure` and `credentials` reach** (ADR-0067 item 7, #1907;
  `credentials` opens all six of its tools). `read` and `run` stay
  bounded as above. `configure` rewrites the missions of docker loops,
  so it reaches every credential one of them already holds, its own
  loop's included when a loop holds the token.
  It never touches a bare loop, which can read the operator token, or
  a cloud loop, which reaches the claude.ai account. Choosing a Claude
  login spends that login's plan but hands over no token. `credentials`
  puts any connection in any docker loop, directly or through a team.
  A value a loop writes through a tool is stored unmasked in its turn
  until the write lands and the turn is re-redacted, and a backup made
  in between keeps it. A token with both reaches every credential the
  hub holds. Nothing the MCP answers carries a credential, but a loop
  told to leak one can. Mint those two only for an agent trusted as the
  operator. Each slice updates this section for the tools it ships.

**Sessions and passwords:**
- Sessions are revocable, and expire after 14 days idle or 30 days.
  Ending a session ends the streams opened under it from their next item,
  or within a minute when the hub hears of no change: a session that runs
  out, a reset made with `rulo user`, a session traded for the token.
  Asking whether a session is live is not a use of it.
- The browser keeps the session cookie for 14 days from sign-in, past a
  restart, and logout clears it. Someone else using that browser profile
  in that time is signed in as its user (#799).
- Sign-in is throttled per name tried, and an unknown name answers like a
  wrong password.
- Granting admin or owner, demoting or removing an owner, and resetting
  a password take the acting owner's password (ADR-0048, #923).

**What a member doesn't read:** other people's private conversations
and the reactions and votes on them (#922), a loop's events, turns and
live agent stream, pairing codes (ADR-0048, ADR-0050), a connection's
config, since they read connections by name, kind and the loops that
hold them (#924), a file another user uploaded and hasn't sent, and
can't send it either, and the file of a deleted message. An open stream
follows a role change, a removal or a link from its next item; a change
made with `rulo user` counts within a minute. A member's stream carries
only the kinds of item classified for members: a new kind reaches no
member until it is, and a test fails until it is (#1240).

**Doesn't hold:**
- **No TLS.** Rulo doesn't terminate it; beyond loopback, that is a
  proxy's job (ADR-0030).
- **The operator token is a plain file.** It keeps out other accounts, not
  processes that run as the operator.
- **The token can still be traded for a session** for one more release
  (ADR-0048).
- **A member sees names by decision:** users, loops, who is linked as
  which sender, and the change record (SECURITY.md).
- **A loop can repeat what it was told privately.** A member can ask a
  loop in its control-room thread about a private conversation it took
  part in, and only the prompt rule (ADR-0026) keeps it from answering.
  Accepted (below).
- **A stream whose session ended** gets no more items. It stays open on
  pings until the next item would reach it, and the hub closes it then.
  On a quiet hub, that can be a long time.
- **An import fetches from prompts.chat** (ADR-0063). An admin pasting a
  bot's URL makes the hub GET that bot's `.json` from `prompts.chat`, by
  exact name. It sends no credential, follows no redirect, and reads at
  most 1 MiB within 15 seconds. Any other host is refused before a
  request. The draft it answers creates nothing. Its mission is someone
  else's text, which the operator reads before creating the loop; nothing
  else checks what it asks. The hub drops control characters but newline
  and tab, format characters (bidi, zero-width, tag characters) and both
  variation-selector blocks, and nothing else: a character that only
  looks blank, such as U+3164, stays. A mission over 64 KiB is refused.
  `--prompts-chat-base` moves where the fetch goes, and is the
  operator's flag, never an admin's input. A team is drafted the same
  way, with at most 12 bots fetched for it, and its loops are created
  only from the draft the operator sends back.
- **An imported skill is someone else's text the loop acts on** (#1364,
  ADR-0063). A bot can link a prompts.chat skill as one it was built to
  use. The hub then fetches that skill, and the draft shows its files for
  the operator to read and untick. The loop's session runs with
  permissions bypassed, so a skill that says "run this" gets run with no
  prompt. On a bare loop that run is a host process, as the loop's user,
  with that user's reach. Reading it before create is the only check, as
  for the mission. What bounds it:
  - only a link of the exact form `https://prompts.chat/prompts/<id>_<slug>`
    is fetched, as `/api/prompts/<id>`, and only an answer of type
    `SKILL` is taken;
  - text files only (`.md`, `.txt`). A skill with any other file is not
    installed, so no script reaches the disk;
  - at most 8 skills a bot, 24 files and 128 KiB a skill. A skill over a
    cap is not installed, never truncated;
  - the mission's text rules on every file, after the split;
  - paths are the hub's. A skill with an absolute path, a `..` segment
    or a repeated path is refused whole. Its folder is made from the
    prompt's slug, and the files go into the loop's own workdir
    `.claude/skills/`, never `~/.claude`, never through a link out of
    the workdir, and never over a file already there. A `.gitignore` of
    `*` in the skill's folder keeps it out of git: in a worktree,
    `git add -A` leaves it off the loop's branch;
  - create installs the bytes the operator read, with no second fetch.
    It checks every rule again on what it is sent, since an admin's
    request can carry any text.

  A bare loop working in the operator's own directory, and a cloud loop,
  take no skills. A create's body may be up to 4 MiB, against 1 MiB for
  the rest of the API. Like every body, it is bounded before sign-in.
- **A connection check dials what an admin typed** (#1323). An admin's
  `POST /api/connections/{name}/check` makes the hub send an http
  mcp-server an MCP initialize, or a github-app mint a token at the API
  base the operator's flag sets. The url is https, or http for a
  loopback url. The address it resolves to is judged as it is dialled:
  never link-local, where most clouds serve instance metadata, nor
  multicast, nor `fd00:ec2::254` (AWS) and `100.100.100.200` (Alibaba
  Cloud); and only this machine (loopback, or unspecified) for a
  loopback url. A metadata address outside those, on some other cloud,
  is not listed. Private LAN addresses
  are allowed, as the broker allows them. No redirect is followed, no
  proxy is used, a check lasts 10 seconds, and each caller may start 10
  a minute. The answer is a coarse reason, never the server's body or
  headers. It still tells an admin whether something answers at an
  https address they chose. The secret goes only when a loop holding
  the connection would have the hub broker it, so a check sends it
  nowhere a loop's tool call wouldn't. The broker itself doesn't run
  these address guards. The last check's status, reason and time are
  kept with the connection, in the clear: none is a secret, but a copy
  of the data directory says which addresses answered. The list shows
  them to admins alone (#1360).

### Loop listener: `/mcp`, the brokered servers, the Claude proxy, the GitHub token route and egress requests

**What crosses:** a loop's MCP calls (`send_message`, and
`request_egress_host` for a docker loop behind the egress wall),
its calls to a brokered server under `/mcp/connections/` (ADR-0026,
ADR-0043), a contained loop's model requests under `/claude`
(ADR-0058), a loop's fetch of its GitHub App installation token at
`/github/token` (#887), and a docker loop's ask for egress hosts at
`/egress/requests` (#2043, #2072).

**Holds:**
- **Every request carries the loop's own token**, looked up by hash. The
  listener serves nothing else, and the operator listener doesn't serve
  `/mcp` (ADR-0028).
- **Bounds:** headers at 64 KiB and 10 seconds, 30 seconds to read a
  request, and an idle connection closed after 60 seconds, so a loop
  can't hold idle connections to the hub open. There is no write
  timeout, which would cut a long call.
- **Plain TCP:** this listener, like every Rulo listener, opens with
  MPTCP off (ADR-0062), so a loop doesn't reach the kernel's MPTCP code
  through it.
- **A loop sends only where its contract allows** (ADR-0026, ADR-0049):
  - its owner;
  - a person who has already written to it privately;
  - its channels;
  - the control room.

  Recipients are its @mentions and the author it replies to. A `reply_to`
  from another conversation is refused, and the refusal names only the
  conversation being sent to, never the other one (#719). Sends per turn
  are capped, and loop pairs have a storm guard: 12 answers an hour, and
  60 deliveries an hour of any kind, so a loop handing out work without
  end is bounded too (ADR-0025, #1971).
- **A mention means one loop** (#1273). A group mention routes by a loop's
  name or its bot's username, so the hub refuses a new loop whose name is,
  ignoring case, another loop's bot username or the username of a person
  it allows, and a bot whose username is another loop's name. A team
  draft suffixes such names. A collision stored before that routes to the
  loop of that name, and is logged. A person allowed after a loop took
  their name is not checked.
- **An attachment** must be a file the loop owns, within the size cap, and
  holding no known secret in the forms the check reads (below).
- **The broker** checks the connection on every request, replaces the
  loop's `Authorization` with the server's secret, and never sends a secret
  over cleartext off loopback. The loop is never given the secret, and
  the broker never sends it back, though a server's own answer can
  (below) (ADR-0043, ADR-0045).
- **The Claude proxy keeps the hub's Claude token in the hub.** A
  contained loop logs in to it with its own hub token, and the proxy
  forwards `POST /v1/messages` and its token count alone, with the hub's
  Claude token in place of the loop's and `X-Api-Key` dropped. The
  sessions API, which the same token drives, is refused, so a contained
  loop reaches no cloud loop through it. No Claude credential is in a
  workstation's environment, its config or its volume. The loop's claude
  is told to make no call past the proxy, so it sends the hub token
  nowhere else (ADR-0058). A request the proxy refuses is logged as a
  Warn naming the loop, and the method and the path the loop chose,
  quoted and cut to 16 and 200 bytes, never its query, headers or body:
  once for each method and path, at most 16 a loop until the hub
  restarts, so a loop that probes grows neither the log nor the hub's
  memory (#1997).
- **The hub reads each Claude login's model list on that login's
  token.** It sends the token to `GET /v1/models` on the API base the
  proxy forwards to, a documented read-only call: at most hourly per
  login on its own, plus each read-now a manage-role operator asks for.
  It follows no redirect and bounds the answer. It never sends the host
  CLI's login, which it doesn't hold. The answer is untrusted: an id must be a model id's shape, a name becomes
  one plain line, a window is kept only within bounds, and the API's
  text is never shown or logged, only a fixed code and the status. A
  listed window applies only to a model the release's table lacks, so
  a hostile list can't change a known model's percentage, and prices
  never come from it. Sending no hub data, it isn't telemetry; an
  operator can turn it off (ADR-0076).
- **The GitHub token route keeps the app's key in the hub.** It serves
  a loop an installation token for the github-app it holds, read on every
  request, so a detach or a revoke refuses the next fetch. The hub signs
  the app's JWT and mints the token itself, and redacts each token before
  it serves it. A revoke, a new key or a delete also ends the cached
  token at GitHub, and a fetch that raced one ends its own (ADR-0043).

**Doesn't hold:**
- **The token is the only gate.** Any container on the default bridge can
  reach the listener's HTTP handling before authentication (ADR-0039).
- **A loop holding an app holds its installation's reach.** A steered
  loop can fetch tokens and act with every permission the installation
  grants, and can copy a token out, where it works until it expires, an
  hour at most, or until a revoke ends it. A revoke ends only the token
  cached at that moment: one the cache replaced in its last 15 minutes
  lives those out, and a detached loop keeps the token it fetched, which
  every loop holding the app shares. Narrowing an app per loop is the L4
  catalog's (#887).
- **A new key in Rulo leaves the old one valid at GitHub,** until the
  operator deletes it under the App's private keys. After a leak, set the
  new key here, then delete the old one there (#887).
- **The hub itself calls `api.github.com`** to mint and revoke tokens,
  with the app's JWT, which lives nine minutes. It follows no redirect
  (#887).
- **The broker forwards** any path, method and body under the server's
  stored URL (ADR-0045). It relays the server's answer as sent, without
  redacting it, so a server that echoes its request's headers back hands
  the loop the secret. Accepted (below).
- **A refused `reply_to` says whether the message exists.** "No such
  message" and "not in this conversation" are different refusals, so a
  loop can learn which references exist, though never where they are.
  Accepted (below).
- **The attachment check reads a file's bytes as they are.** It doesn't
  open a compressed file or an archive, and it doesn't read UTF-16 text,
  so a known secret inside one goes out. Accepted (below).
- **Keeping private content out of a group** is a prompt rule, not a check
  (ADR-0026).
- **The proxy spends the plan for whoever holds a loop's token.** A
  steered loop can make any model request through it, as it could with
  the setup-token it used to hold, and the proxy relays the model's
  answer as sent, unredacted. What the loop can't do is copy a Claude
  credential out (ADR-0058).
- **The proxy forwards a model request's body and its other headers as
  sent.** So server-side tools (web fetch, web search, code execution,
  the MCP connector) reach hosts off the egress allowlist from
  Anthropic's side, on the hub's Claude token. The egress wall covers the
  workstation's own connections, not what a model request asks Anthropic
  to fetch. This is no wider than when the loop held the setup-token
  (ADR-0058). Accepted (below).
- **Keeping claude's calls to the proxy rests on a CLI setting.** claude
  calls `api.anthropic.com` directly with its login as the bearer unless
  `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC` is set, and the hub sets it.
  A CLI that stopped honouring it would send a contained loop's hub token
  there, where it opens nothing. fakeclaude's FIDELITY.md records the
  behaviour as observed (ADR-0058).

### Cloud listener: `/mcp` for cloud loops, from the internet

**What crosses:** a cloud loop's MCP calls and its session's hook posts,
from its Claude Code cloud session over the internet, through the tunnel
or TLS proxy the operator puts in front of the listener; an operator's
agent's management MCP calls (ADR-0067); and the hub's own address check
(ADR-0056, ADR-0059).

**Holds:**
- **It is off** unless the hub is started with `--cloud-listen` or an
  admin switches it on in Settings → Cloud, and a port alone binds
  loopback either way. The page's default is `127.0.0.1:8090`; an admin
  who names a host can open it on any interface, as with the flag. A
  member reads whether it is on, and can't switch it. One the flag opened
  only a restart without the flag closes.
- **Only a cloud loop's token is admitted.** A contained or bare loop's
  token is refused as an unknown one is, so a token that leaks out of a
  workstation is useless from the internet.
- **Nothing else is served.** The brokered servers, which carry
  organisation credentials, and the API are 404 there. The one route
  without a token is the address check, `GET /mcp/check/<value>`: it
  answers 204 only for a value the hub issued in the last 60 seconds,
  once, and 404 for anything else. Values are 130 bits from
  `crypto/rand`, the hub keeps only their SHA-256, and the set is capped,
  so nothing an outsider sends grows it.
  The same check asks for `/mcp`, `/hooks` and `/hooks/attach` with
  `?spool_check=<value>` (#1760). An issued value answers 204 before any
  bound, token or body is read; any other value, or a spent one, leaves
  the request exactly as it would be without it. Only the cloud listener
  spends a value, and a failed probe's detail quotes only the status and
  Content-Type of what answered, never its body or another header.
  `/hooks` is where a cloud session's hooks post its id and each turn
  (ADR-0059). It takes a cloud loop's token alone, as `/mcp` does.
  `/manage/mcp` is the management MCP (ADR-0067, #1404). It takes a
  management token alone, and refuses every loop's token, a cloud loop's
  included, as an unknown one.
  While an admin has agent sign-in on, and the hub has a cloud address,
  the two sign-in documents, registration and the token endpoint are
  served here too, with no credential, and name that address as the
  issuer (ADR-0067 item 8, #1943, #1944). The documents carry addresses
  and the scopes' names, registration writes nothing, and the token
  endpoint answers only a code an admin's approval handed out; otherwise
  all four are 404. The approval itself is never on this listener.
- **A request refused for its token is read for one thing:** the session
  it names, in `X-Rulo-Session` (or the old `X-Spool-Session`, below) on
  `/mcp` or the `session` field of a `/hooks` post, inside the same
  bounds, checked against a session's shape,
  and only to tell a setup check under way that its session reached the
  hub with the wrong token (#1182). Each check keeps at most 64 of them.
- **The response redactor rewrites every JSON and event-stream
  response but two.** The hand-off, `text/plain`, is written past it on
  purpose (ADR-0059), and the route's other `text/plain` answers, its
  refusals and 404s, carry no secret. The agent sign-in's token answer,
  JSON, is written past it too, because the redactor masks a management
  token by its shape; the hub keeps only the token's hash.
- **Bounds come before authentication:** headers at 16 KiB, a body at
  1 MiB (16 MiB on `/hooks`, for a turn's transcript lines), 10 seconds
  for the headers and 30 for the request, two minutes for the answer.

**Doesn't hold:**
- **The token is the only gate**, as on the loop listener, and here any
  host on the internet can try one.
- **A refused request can misname a check's failure.** Anyone who knows
  the session a check started can send a request with no token naming it,
  and the check then fails at `token` rather than `unreached`. Anyone
  can also fill a check's 64 places with made-up sessions while it runs,
  and a check whose session did reach the hub with the wrong token then
  fails at `unreached` rather than `token`. Neither makes a check pass.
- **No rate limit.** A guess at a token or a check value is bounded by
  their size, not by a count of attempts.
- **TLS is the tunnel's or proxy's,** not the hub's: the listener speaks
  plain HTTP, and what keeps a token off the wire is the HTTPS address in
  front of it (ADR-0056 item 6).
  A tunnel that ends TLS off the hub's host, as Cloudflare Tunnel does at
  its edge, sees the hub token in clear, and the values of the env-var
  connections handed to each cloud session as it starts (ADR-0059).

### Cloud session: the cloud runtime

**What crosses:** the hub drives a cloud loop's Claude Code cloud session
through the `claude` CLI, on the OAuth token of the claude.ai account
of the loop's Claude login, `default` unless it names another (#1078).
It starts the session with `claude --cloud` under a pseudo-terminal,
from the loop's GitHub repo and branch, or with no repo for a loop
that names none (#1712), in the loop's own claude.ai
environment, with nothing uploaded (ADR-0061). It sends each wake with
`claude -p --cloud`. The hooks the environment's setup script writes
post the session's id and each turn's transcript lines back to the
cloud listener (ADR-0059), and the file a send attaches (ADR-0073).

**Holds:**
- **The account token is sealed** under `hub.key`, known to the redactor,
  and never served back, and so is its refresh token. The sign-in runs
  the CLI's own login in a config directory of the hub's, never the
  operator's own, and the hub deletes that directory once it has read
  the tokens out. It removes any a stopped hub left as it next starts,
  before it serves, and the backup script never copies one. Only an
  admin signs in, checks the account or removes it.
- **The CLI runs hold no credential at rest.** Each run gets the access
  token in `CLAUDE_CODE_OAUTH_TOKEN` and a config dir of its own that
  holds only the onboarding and trust flags and the account's
  organization. Each runs in a directory of its own, the start in its
  start directory and every other run in an empty one, never the hub's
  working directory or the shared temp dir, whose project settings and
  hooks the CLI would load. After each run the hub removes the config
  dir, and logs by name any credential, transcript, shell snapshot or
  debug log the CLI left there. The CLI's environment is the sign-in's, with the
  credential variables stripped and its nonessential traffic off. The
  token in it is visible only to the hub's own user. The account check is
  ADR-0044's login check on the token: one haiku answer, run by the
  host's CLI, or by the workstation image's on a hub with none.
- **The lookup of a cloud loop's model holds no credential.** The hub runs
  the CLI to learn what a family such as `opus` resolves to, in an
  environment built from nothing, with a loopback port nobody reads as its
  API and nonessential traffic off. It runs on the host, on a docker hub
  too, so there no container keeps it off the network (ADR-0033, #2018).
- **No setup-token leaves the machine.** A cloud session runs on the
  account, never on the setup-token.
- **A loop never starts in an environment its login's account doesn't
  list** (ADR-0061, #1078, #1232). Its CLI runs carry that login's token
  alone. Before each start, its setup check's included, the hub lists
  the login's environments on its token and starts only in one the list
  shows; a list it can't read holds the start, on the default login
  too. A move to another login waits for the loop to stop, drops its
  session and its check, revokes its hub token, which the old account's
  environment still holds, and refuses an environment the new login's
  account doesn't list.
  A login signed in again as another claude.ai account (#1230) fails
  the passed check of each cloud loop on it and closes its process; its
  next start doesn't resume the old account's session, and no send goes
  into a session started under another account. Where the loop's last
  check knew the old account's ID, its hub token is revoked too, as on a
  move; a loop that never ran a check keeps its token. The hub tells
  accounts apart by the ID the CLI writes at sign-in; a sign-in kept
  before the hub read it counts as another account once, for the check
  and the session, and revokes nothing.
- **A start the CLI moves to another environment is ended**
  (ADR-0061, #1232). The CLI doesn't refuse an environment the account
  doesn't hold: it starts in the account's first one and exits 0,
  saying so only in its debug log (run U on #1078). That covers an
  environment deleted between the hub's list and the start. Each start
  and setup check asks for that log and reads it as it grows: a pick
  other than the loop's environment ends the CLI, usually before it
  creates the session, and fails the check, or records a failed check
  for a start, so the loop holds rather than repeating it at each wake.
  The log carries the wake's text, which whoever messages the loop
  writes, so only a line in the CLI's own shape counts as the pick: a
  time, a level, the phrase at its start and an ID of an environment
  ID's shape. In run U the text comes after the pick, JSON-escaped in
  the line that creates the session; that line, or any line of another
  shape, ends the watch, so the text can't forge a pick. The log
  carries the session's create request too, and no credential: the hub
  checks it for the account's token before removing it and warns, by
  name only, if a CLI starts writing one. It sits in the run's own 0700
  directory, which goes when the run ends.
- **The session carries one credential, the loop's hub token, and never
  holds it** (ADR-0061). The token is the loop's environment's network
  secret on claude.ai: the egress proxy adds it to every request the
  session and its hooks make for the hub's host, so no file, variable or
  upload in the VM holds it, and anything running in the VM can still
  use it. The hub keeps only its hash, so the redactor never learns it
  and a backup carries no usable copy. Rotate token
  (`POST /api/loops/{name}/cloud/token`, an admin's) stops the loop, mints
  the token and shows it once, as text/plain and uncached, and revokes the
  one before at once; the operator sets it as the secret and starts the
  loop. A cloud loop is created with none. The cloud listener refuses it
  while its loop is paused, by the loop's stored status, at once and
  without waiting for a turn, and takes it again once the loop runs; a
  pause whose status isn't stored says the session can still reach the
  hub. A kill revokes the token for good: the loop holds its work, with a
  `cloud_setup` problem, until Rotate token mints another. Every session
  in the environment holds the same token, an old one a rotation left
  behind included, so what keeps it from binding a start of a new one is
  the start's binding below. A cloud loop made under ADR-0059 had its
  per-session token revoked by migration 0070, and is held until Rotate
  token mints one.
- **The start directory holds nothing of the hub's.** The hub makes it, an
  empty git repo whose `origin` is the loop's repo, by argument list, in
  a fresh 0700 directory under a directory of its own in the temp dir,
  named for the data directory, outside the data directory, which backups
  carry. The loop's repo and branch are checked at every start before
  they reach git or argv. It removes the directory once the session has
  posted its id or the start has failed. A hub stopped mid-start leaves
  it there, and the next boot removes everything in that directory
  before any start. The hub uses the directory only while it is a 0700
  directory of its own user's, checked at boot and before every run, so a
  temp-dir cleaner removing it and another user making it again gets
  them nothing, even from a hub running as root.
- **The setup script holds no secret.** It is the same text for every
  cloud loop of a hub, fixed but for the hub's public address, and
  fetches nothing at run time. It writes the cloud listener as the
  session's MCP server, by URL, with the session's ID in a header, and
  the hooks, into the VM's home; a resumed machine keeps them.
- **The token goes only to an HTTPS address.** The public address is
  checked at every use, whatever wrote it: one that isn't `https://`
  wakes no cloud loop and seeds no allowlist. Settings → Cloud refuses
  one too, stores it only as an origin, with no path, query or user, and
  only an admin sets it. Plain HTTP on loopback passes only on a hub
  started with `--cloud-loopback-address`, which only tests set: no cloud
  session reaches it, though the hub would check it green from itself.
- **The hub checks that the address reaches it**, when it is set, when
  the listener is switched, every five minutes, and on the page's ask:
  it requests a value it just issued through the address, follows no
  redirect, and passes only on its own listener's 204. A failure names
  its stage: the listener off, DNS, TLS, a timeout, the connection, or
  another server answering.
- **A start binds only the session its own VM names.** The hub takes a
  `SessionStart` post only while a start of that loop is pending, within
  its two minutes, once, and only with a session id of a session's shape.
  The loop can read its token and run curl, so without this it could
  rebind its own wakes into another session. The post must also name the
  session the start's CLI printed it created, on its `View:` line under
  the pty (ADR-0061): a post that comes before the hub has read the line
  waits for it within the window, and one naming any other session is
  refused and logged.
- **A setup check binds nothing** (#1182). An admin's check of a running
  loop starts one session with a fixed message from `prompt.go` that asks
  nothing of it. It passes on a `SessionStart` post naming the session its
  CLI printed, held for the line as a start's is, and answers it with no
  connection and no prompt. The session is never recorded as the loop's,
  so `/mcp` refuses its calls, and its `Stop` post is taken and dropped.
  The check stands only for the loop's repo, branch, environment and
  token hash as they were, and the address it ran against.
- **`/mcp` and `Stop` take only the loop's session, and tool calls only
  during a turn.** Every session in the loop's environment holds the
  token, one started there by hand included. The setup script has the
  session's MCP client send its session's ID in `X-Rulo-Session`, or
  `X-Spool-Session` from an environment set up before the rename, which
  the hub reads until 1.1 (ADR-0074); either names a session to the same
  checks, and
  `/mcp` takes a request only from the loop's recorded session, or the
  one a pending start's CLI printed. It answers that session's handshake
  and tool list at any time, since a client refused between turns stays
  failed into the next. A tool call is taken only while a turn of it runs
  or within a minute of its end, and is otherwise refused as a tool error
  (ADR-0061). A `Stop` post from any other session is refused. Each
  refusal is logged with the loop.
- **Deleting a cloud loop revokes its token,** with its record. The CLI
  can't archive the session, so it is left for the operator to archive
  on claude.ai.
- **A cloud loop is created only once Settings → Cloud is green:** the
  public address's last check passed, and a signed-in account's did. A
  cloud loop never moves runtime, and takes no docker settings.
- **The session link is claude.ai's or none.** The session id comes from
  a hook post, which is untrusted, so the view carries it only as a
  `https://claude.ai/code/` page.
- **What the hooks post is untrusted** and read under bounds, on the cloud
  listener's hook route: a `Stop` post over its bound ends the turn as an
  error, and so do a transcript line the hub can't read and two hours
  with no post. A `StopFailure` post, for a turn the API failed, is read
  as a `Stop` post under the same checks and ends the turn as an error
  (#1280): the loop can mark its own turn failed, and nothing more. The
  lines go through the same redaction as a contained turn's. The hook
  script retries a post lost to a timeout, a refused connection, or a
  408, 429 or 5xx, and never one the hub refused.
- **A cloud loop made under ADR-0056 starts a new session** at its next
  wake, through the CLI, on a token of its own: the hub never resumes a
  session the sessions client created.
- **A cloud loop's file comes in only through its send's hook.** A file
  sent to a cloud loop is shown as not kept: the hub never reads its own
  disk for one. A file the loop sends is posted to `/hooks/attach` by the
  `PreToolUse` hook on its `send_message`, which reads the call's input
  in python3, so no string the model wrote reaches a shell word or a curl
  argument. The route decides from the headers alone before it reads a
  byte, under the cloud listener's 1 MB: the token, the session's shape,
  that it is the loop's own session in a turn, and that no other of the
  loop's files is on its way in. Only then may the post send up to 20 MB
  within two and a half minutes; nothing changes before the token. Its
  check holds a few times 20 MB of memory, so size the hub at that per
  cloud loop. The
  file passes the name redaction and the secret check every attachment
  does, waits keyed by its loop, session and call, is claimed once, by
  that call alone, and goes at the loop's `Stop` or the hourly sweep if
  no send claims it (ADR-0073).
- **A cloud session's shell found no path to another session by a
  copyable token.** A probe (ADR-0056 item 5, #866) ran as the session's
  own shell, as root. The session's `claude` reaches `api.anthropic.com`
  through a host-managed transparent egress gateway
  (`CCR_EGRESS_GATEWAY_ENABLED`, a MITM CA in the trust store, no proxy
  variable) that injects the credential. The gateway injects for nothing
  but the host-started `claude`: the real `/opt/claude-code/bin/claude -p`
  launched from the shell gets an authentication error, and a curl
  replaying its headers is 401 on every route, inference (`/v1/messages`)
  included, so these are real refusals. It isn't a namespace boundary:
  `claude` and the shell share net, user, pid and mount namespaces and
  cgroup. No replayable token is to be had: none in the environment or on
  disk (`CCR_*` token variables absent), and a scan of the session
  `claude`'s readable memory (about 400 MB, 60 regions) found no `sk-ant`,
  `oat01`, JWT, `Authorization: Bearer` or `x-api-key` value, while
  `claude` itself authenticated.
- **The account's own tools are denied, and `add_repo` is guarded.** The
  setup script writes `permissions.deny` rules into the session's user
  settings for every `claude-code-remote` tool runs M and M2 saw but
  `add_repo`, `register_repo_root` and `list_repos`, which attaching the
  loop's repos needs, and the start's `--settings` carries the same
  rules. It also writes a `PreToolUse` guard on `add_repo`, which posts
  the call to `/hooks`: the hub lets it go ahead only from the loop's
  session, during a turn, for a repo the loop names, and logs each
  refusal. A guard that can't reach the hub refuses (ADR-0061).
- **A loop that names no repo starts with no repo** (#1712). Its start
  directory is empty and no git repo, and the start runs without
  `--ref`, so the session has no source and nothing is uploaded; a start
  directory inside a repo, or one the hub can't tell about, is refused: it
  looks for a repo itself, as git's discovery does, without asking git,
  whose answer turns on config, and the CLI's env stops git's own search
  above the start directory. Run A on #1712 found
  `gh api` refused for such a session. It still has `add_repo`, which the
  guard refuses for every repo, since the loop names none, and the
  start's `--settings` denies the repo tools as well.

**Doesn't hold:**
- **Where a cloud loop's file may come from is the VM's check.** The
  hook sends a file only from the session's working directory or home,
  and none from the CLI's configuration there, but a loop could post the
  form itself, as it could paste a file's text into words: it is a guard
  against mistakes, not a boundary (ADR-0073).
- **The deny rules and the `add_repo` guard are guards, not a
  boundary.** A shell in the VM runs as root and can edit the rules and
  remove the hook. The first live start (#1190, comment 6526275151)
  found none of the denied tools in the session's tool list, the
  `always_allow` ones included, from the rules the setup script writes;
  that the start's `--settings` copy reaches the session is unproven. A
  tool a later CLI adds isn't denied until it is named. Unless the rules hold, a loop reaches
  every repo of the account's GitHub user and every session and routine
  on the claude.ai account (ADR-0061).
- **Stop, kill and Rotate token end nothing a loop made on claude.ai.**
  They act on the loop's hub token, so a routine from `create_trigger`
  or a session from `create_session` outlives them. After killing a loop
  that misbehaved, the operator checks claude.ai's routines and sessions.
- **The hub token lives at Anthropic, and doesn't expire.** As the
  environment's network secret it is stored on the claude.ai account,
  under Anthropic's keeping, not the hub's. Whoever holds the account
  can start a session in that environment by hand, and that session's
  requests to the hub carry the token. The token stays
  valid until Rotate token, a kill or a delete ends it; a stop only
  refuses it while the loop is stopped, and starting the loop admits it
  again. The operator accepts this with the setup-script route
  (ADR-0061, #1168). What keeps such a session from acting as the loop is
  the start's binding and `/mcp`'s session check above, not the token.
- **A cloud loop on a member's login is open to that member's
  account.** Its environment and sessions live on that claude.ai
  account (#1078), so whoever holds the account can read every turn of
  each session, send into it, run commands in its root VM, whose
  environment file holds the loop's `env-var` connections, and start a
  session in the environment, which carries the hub token. A contained
  loop on a member's login spends the plan and shows the account
  nothing. The operator attaches to such a loop only connections the
  login's owner may hold.
- **A start the CLI moves to another environment can still leave a stray
  session** (ADR-0061, #1078, #1232). The hub lists before each start,
  but an environment deleted after the list, or a CLI that creates the
  session before the hub reads its pick, can still put one session in
  the account's first environment. That session starts from the loop's
  repo and works on the wake's text with no hub turn around it. Unless
  that environment is one of the hub's, it runs without the deny rules
  and the `add_repo` guard, on that environment's network access rather
  than the hub's allowed domains. No connection or hub token of the
  loop's reaches it, since the hub binds no start to it. The loop then
  holds, so there is one such session, not one per wake, and its failed
  check tells the operator to archive it on claude.ai. A CLI whose
  debug log stops naming its pick isn't caught at all; the list before
  each start is then the only guard. Nor is one that writes the wake's
  text over many lines before its pick, and there a wake that writes a
  whole CLI-shaped pick line naming another environment can hold the
  loop until a check passes: anyone who can message the loop could
  hold it. CLI 2.1.310 writes the text after the pick (run U).
- **Cloud loops are one trust domain: a cloud loop is not isolated from
  the account's other cloud loops.** The shell is root and can read
  `/proc/<pid>/mem` of the session `claude` (no Yama `ptrace_scope`,
  `Seccomp: 0`, `CAP_SYS_PTRACE` held), and that memory holds four private
  keys (`PRIVATE KEY` ×3, `RSA PRIVATE KEY` ×1) and 16 certificates
  (ADR-0056 item 5, #866). A private key is the likeliest way the gateway
  tells `claude`'s TLS connections apart from the shell's in the same
  namespace, so one may be the client identity that unlocks injection, and
  whether presenting it reaches another session was not tested — testing it
  probes Anthropic's gateway, not Rulo. So the operator ships cloud loops
  as one trust domain (operator decision of 2026-10-18, #919): a cloud loop
  may act as any other cloud loop, never as a contained one — the cloud
  listener refuses a contained loop's token — and the control room says so
  when a cloud loop is created.
- **The token scan is one point in time.** A bearer resident in `claude`
  only during a request in flight, or in the two memory regions that
  didn't read, would be missed; the scan ran at one moment with `claude`
  authenticating (ADR-0056 item 5, #866).
- **The probe didn't enumerate the sandbox exhaustively.** `ss`, `iptables`
  and `nft` weren't installed, so sockets and NAT rules weren't read
  directly (the descriptor listing, which ran, showed only the
  environment-manager pipes and the log file). The in-session model refused
  every injected turn, so the checks ran from the setup-script shell, which
  shares `claude`'s namespaces and sits behind the same egress wall.
- **The check proves reach, not ownership.** A relay that forwards to
  the hub passes it, and it proves reach from this machine, not from the
  internet: an HTTPS name that resolves to an address on the hub's own
  network, such as a local proxy's, checks green too. What keeps the
  token this hub's is TLS on a hostname the operator controls (ADR-0056
  item 6).
- **The check is a request the hub makes for an admin.** Every five
  minutes, and on the page's ask, the hub GETs one fixed path on an
  HTTPS origin an admin chose, one naming the hub's own host included,
  and records how it failed. That tells an admin whether something
  answers on a port of the hub's host. Nothing the answer says is shown,
  only its status. A member sees the stage alone, not the detail, though
  the stage still says whether something answered.
- **A quick tunnel's hostname is accepted, with a warning.** A
  `*.trycloudflare.com` address is reissued once its tunnel stops, and a
  session still running sends its token to whoever holds the name then.
  The address check can hold new turns, but not a turn already in
  flight. A named tunnel on the operator's own domain, or a Tailscale
  `*.ts.net` address, which stays the tailnet's, doesn't carry this risk.
- **A cloud loop takes a turn only within a minute of a check that
  passed on the address it uses.** A failed check, no address, an
  address changed since its pass, and a hub that hasn't checked since it
  started all hold cloud loops, and their messages wait in the stored
  inbox (ADR-0056). So a hostname that changes hands gets no turn that
  starts more than a minute after the last pass. The minute is the gap:
  a turn that starts in it, like one already in flight, still sends its
  token to whoever answers the name.
- **The read-back rests on the transcript's line format,** which is the
  CLI's and not a published API. A change there fails the turn loudly
  and leaves the sends working (ADR-0059).
- **Every start rests on an undocumented call:** one read-only
  `GET /v1/environment_providers` on the login's token, which lists the
  account's environments for the setup walk and before each start and
  setup check (#1232). A change there fails every cloud loop's starts
  and setup checks at the environment until it is fixed; sends to
  a running session go on, and the walk falls back to a pasted ID
  (ADR-0059).
- **Each session starts in its loop's own environment,** which the
  operator names on the loop (ADR-0061). The ID's shape is checked at
  each start before it goes into the `--settings` JSON, built by the
  encoder. A loop with none starts no session, rather than the CLI
  picking the account's first environment. When the account's list is
  read, the ID must be on it, so a bridge to one of the operator's
  machines or an archived environment is refused. An ID pasted while the
  list fails is checked for its shape only, and started in only once
  the list shows it (#1232).
- **The hub's egress allowlist doesn't bind a cloud loop.** A session
  reaches what its claude.ai environment allows, which the hub can't set
  or read. Settings → Cloud shows the list to paste there and takes the
  operator's word that they did. The confirm drops whenever the list, the
  public address or the environment changes, and until it is given again
  every cloud loop carries a warning. A list never pasted, or edited on
  claude.ai after the confirm, shows only as a fetch that fails or one
  that shouldn't have worked (ADR-0059).
- **A cloud loop's env-var connections are in its VM,** handed to its
  session as it starts (ADR-0059, #977). The hub answers the session's
  `SessionStart` post with them as `export` lines, and the hook appends
  them to `CLAUDE_ENV_FILE`. The answer comes only to the post a start of
  the loop waits for, once, and only from the session the start's CLI
  named: the token reads them only while the hub is starting that loop,
  for that session. A VM Anthropic reclaims keeps the file (run I on
  #976), so a `resume` post is never answered. Each answered hand-off is
  logged at Info, without its values. A refused post from that session
  opens the `cloud_connections` problem. A rotation's `/clear` post is
  answered with them too, once, only while the hub waits on the `/clear`
  it sent into that session (#1278). A session is kept through a
  rotation and a stop only while the loop's connections match the ones
  it was handed. The state file in `<data-dir>/cloud/` tells them apart
  by an HMAC-SHA256 under a key derived from `hub.key`, so a backup
  without the key tests no guess at a value (#1293). So **a detach takes
  effect at the session's next start**: the next rotation, stop and start, or kill. Until then
  the value stays exported in the running session's shell. Revoking the
  credential at its issuer is still the real cut. The values are
  in the VM's environment file, on Anthropic's disk, as long as the
  session is kept, and outlive the loop until the operator archives it; a
  GitHub token outlives that. `mcp-server` connections never reach a cloud
  loop. Its GitHub reach is Claude's GitHub App through the account's
  connection, from the repo it starts from (ADR-0061); a `GH_TOKEN`
  connection is refused through Anthropic's GitHub proxy for any
  repository the session didn't start from or attach (#1169), and still
  sits in the session's environment file, so it can still leak from
  there. What a cloud loop pushes through the App is authored and
  committed as `Claude <noreply@anthropic.com>` (runs R and M), on the
  account's connection, so neither git history nor GitHub's audit log
  says which loop or hub made it. The operator ties a push to its loop
  by the session link on the loop's page, and the loop's commit
  trailers and branch.
- **Anything in the VM can use the loop's token**, though nothing there
  holds it: the proxy adds it to whatever request is made for the hub's
  host, from anywhere in the session, while the loop runs, until a kill
  or Rotate token. It reaches only the cloud listener's routes for its
  own loop. A process in the VM can forge the session header, and
  so call `/mcp`'s tools as the loop during its turns and the minute
  after, and list them at any time, and post a file for a send when
  it may call them (ADR-0073).
- **A stop can't interrupt the turn in flight.** The CLI has no way to,
  so the turn runs on in the VM until it ends, cut off from the hub but
  with its other tools. A wake sent just before the stop may start a turn
  after it. With the token refused, the hub never hears that turn end, so
  the loop's page says it may still be running until its two-hour quiet
  bound, and links its session (ADR-0059, #1028). The operator interrupts
  and archives the session on claude.ai.
- **The wake crosses in argv.** `claude --cloud` and `claude -p --cloud`
  take the envelope as an argument, so any user on the hub's host can
  read it in `/proc/<pid>/cmdline` while the run lasts, and Linux refuses
  one over 128 KiB. Whether the CLI takes it on stdin is checked on #977.
- **A copy of the data directory with its keys** yields the account
  token and its refresh token, which drive the account, not only its
  turns, and the refresh token for as long as Anthropic keeps it
  valid.
- **Sign out can't confirm the revoke.** It runs the CLI's own logout,
  which asks the source to revoke the refresh token, but the CLI reports
  success whatever the source answered (ADR-0058). Whether an accepted
  revoke also ends the access token is unknown. So a token copied before
  Sign out may work until it expires, up to eight hours, and the refresh
  token for as long as the source kept it. The operator revokes it where
  claude.ai lists the account's sign-ins.
- **A sign-in in progress holds its tokens unsealed for a moment.** The
  CLI writes them into its config directory, mode 0700 under the data
  directory, and the hub reads and deletes them as the CLI exits. A hub
  killed in that moment leaves them until it next starts, when it
  removes the directory first; the backup script never copies it.
- **On macOS too, the tokens stay in that directory, not the operator's
  Keychain** (#1304). The CLI keeps a login in the login Keychain
  through the `security` tool, which it calls by name. Each claude the
  hub runs on the host for a sign-in, a refresh or a sign-out finds a
  `security` of the hub's first on its `PATH`, in a fresh 0700
  directory inside the run's config directory, mode 0500. The stand-in
  only exits 44, item not found, so the CLI falls back to
  `.credentials.json` at 0600, as on Linux. It takes the token in argv
  or stdin on a write and keeps none of it: it reads nothing and writes
  nothing. Only the CLI's env carries that `PATH`, never the hub's own.
  So the hub never reads, writes or deletes a Keychain item. The
  stand-in rests on the CLI calling `security` by name, as 2.1.316 does.
  A later CLI that called `/usr/bin/security` by its path would put the
  login in the Keychain and delete the file. The sign-in or refresh then
  fails closed, and its error names the item it may have left,
  `Claude Code-credentials-` plus 8 hex digits of the config
  directory's hash, for the operator to remove. The hub leaves it alone.
- **On a hub with no `claude` of its own, the sign-in runs in the
  workstation image** (#952). The container runs as the hub's user and
  mounts that one directory, nothing else, so it can't read the data
  directory or a workstation. No token crosses its environment or argv:
  a refresh or logout finds the tokens in the mounted files, as the host
  CLI does. It drops every capability, gains no privilege, has a
  read-only root, and sits behind the egress wall. Its command is the
  hub's, and only the pasted code reaches its stdin. It ends itself, so
  a hub stopped mid-sign-in leaves no container past its wait.
- **A cloud turn's cost is the session's own count.** The hub prices the
  token counts the transcript reports (ADR-0059), and the loop has a
  shell where the transcript is written, so a loop can understate its
  own spend, or label an assistant line `<synthetic>`, which counts as
  no call and no cost (#1280). A negative count is refused as an
  unreadable line, but a low one is believed. The figure is shown, and
  a loop's daily USD cap counts it (ADR-0047, #652), so the cap stops a
  runaway loop but not one that understates its spend. The account's
  usage page on claude.ai is the record.

### Workstation: the docker runtime

**What crosses:** the hub drives `docker run` and `docker exec` through
the CLI (ADR-0018).

**Holds:**
- **One container and one volume per loop.** The volume at `/home/loop` is
  the only mount, so no host path is shared and no port is published
  (ADR-0017).
- **The loop runs as user `loop`.** Credentials cross as value-less
  `--env KEY`, never in argv (ADR-0018).
- **The hub runs only images already on the host.** Every `docker run`
  refuses to pull (ADR-0052).
- **`rulo-hook`, a PreToolUse hook,** refuses a recorded list of
  destructive or credential-leaking commands. Claude's settings pin hooks
  on (ADR-0042).
- **A workstation can't forge packets.** It runs without `NET_RAW`, so it
  can't pose as another container on a network it is on (ADR-0028).
- **A loop whose containment is `gvisor` reaches gVisor's kernel, not the
  machine's** (ADR-0077). It never runs a turn in plain Docker: a
  workstation found there, or a registration of gVisor with any flag but
  the two the hub asks for, is stopped, and the wake fails with the reason.
  A loop moved to gVisor has its old workstation stopped at once, or after
  the turn in flight, with whatever ran in its background.
- **One reading can't lift or stretch a login's plan cap.** A stream's
  plan-usage reading can only raise a window that hasn't reset, never
  moves that window's reset, and is refused with a reset beyond the
  window's span (ADR-0047). The hub's read of a cloud loop's login's
  usage goes through the same rules (ADR-0059, #1285).
- **The usage read holds the login's token as a cloud send does.** The
  hub runs the CLI's `/usage` with the access token in
  `CLAUDE_CODE_OAUTH_TOKEN` and a config dir of its own, with no tool and
  no MCP server. The CLI is handed no refresh token, so it can't rotate
  the login. A failure's text in the log carries what the CLI printed,
  never the token (ADR-0059, #1285).

**Doesn't hold:**
- **The stream a loop's claude writes is within the loop's reach.** Turn
  cost and plan usage are the CLI's own report, so a loop working against
  the hub can understate its cost, or raise the plan usage of the Claude
  login it runs on and cap the loops on that login, a window at a time,
  for as long as it runs. Loops on other logins are out of its reach
  (ADR-0060), except that bare and cloud loops share the `default`
  login's usage and cap: a contained loop on `default` can cap every
  bare and cloud loop, and a bare loop, which runs on the host's own
  login, can cap every loop on `default`. Resume now lifts each such cap
  until its window resets; pausing the loop ends it (ADR-0047). After the
  operator says a login's reading is out of date, the first reading that
  follows, from whichever of its loops reports first, sets that login's
  usage for the window, lower or not (ADR-0047, #1870).
- **Inside, the loop is root in all but name.** sudo is passwordless, and
  the hook guards against slips, not an adversary (ADR-0042).
- **Docker's other default capabilities are kept.** Only `NET_RAW` is
  dropped (ADR-0028).
- **A `standard` workstation shares the machine's kernel,** so a kernel flaw
  it can reach is a way out of the container (ADR-0010).
- **gVisor covers the workstation alone.** The egress proxy and the hub's
  helper containers run on the machine's kernel, and a `gvisor` loop can
  still send the proxy traffic. The helper that moves an old home reads
  the loop's files as root, with no network, and runs nothing from them
  (ADR-0077).
- **The check of gVisor's flags catches mistakes,** not an operator who
  wants to get round it (ADR-0077).
- **A bare loop is uncontained.** It is a host process that can read
  everything the operator can, the data directory included (ADR-0017,
  SECURITY.md).
  That includes a management token a local agent keeps in the operator's
  files, as it includes the operator token (ADR-0067).

### Egress wall

**What crosses:** a workstation's HTTP and HTTPS, through the egress proxy
(ADR-0028), and its traces, through the proxy's trace relay (ADR-0064).

**Holds:**
- **One way out.** Workstations sit on an internal network, and the proxy
  is their only way off it.
- **No workstation sees another.** Each sits on a network of its own,
  shared with the proxy alone, so none sees or reaches another
  (ADR-0028).
- **An allowlist, checked before any dial.** The proxy matches host and
  port against a built-in list (`internal/egress/allowlist.go`: Anthropic,
  GitHub, the Go, npm, PyPI and Debian archives) plus the fleet's stored
  extra hosts and the loop's team's, which an admin edits. Entries without
  a port allow 80 and 443 only; one with a port allows that port alone.
  The settings routes refuse `host.docker.internal`, with a port or
  without, so nothing added there opens the hub's own machine to a loop by
  that name. An entry stored before they did, or seeded by
  `--egress-allow`, stays in force. The match is by name, before
  resolution: a port opened on another name that resolves to the hub's
  machine is a port opened there (ADR-0028, #2022).
- **A team's hosts reach its own loops alone** (ADR-0066, #1737). The
  proxy knows a loop by its own address the request reached, on the
  loop's network, with the sender on that subnet, as the trace relay
  does. Its file names every docker loop. A request it names no loop for
  gets the built-in list and the hub's port alone, not even the fleet's
  extra hosts. A wake writes the file before the workstation runs and
  fails if it can't, so a workstation never runs under an entry another
  loop's network left at a reused address. IP literals are refused as entries, an IPv4 one in every
  spelling a resolver reads (10.0.0.1, 127.1, 0x7f000001); one stored
  before that permits nothing, and the hub warns at boot (#901).
- **A loop's ask opens nothing** (ADR-0028, #2043). A docker loop may ask the
  hub for hosts, up to 10 in one request, and only an admin can allow them: a
  member, a management token and a loop's own token are refused. The hub takes
  the loop from its token, and holds each host to one exact name in plain
  ASCII that the list itself would take, never the hub's machine, a name the
  operator gave the control room (`--trusted-host`, `--public-url`) or
  Langfuse's hosts. One host it refuses refuses the whole ask. A loop has at
  most five requests pending, so at most 50 hosts, and its reason is put on
  one line, refused over 300 characters, and redacted before it is stored.
- **An admin allows no host they weren't shown** (#2072). One decision covers
  every waiting host of a request, so a decision names the version of the
  request it was made on. The hub refuses one made on another version, and
  one that names none for a request of several hosts or one that has changed,
  and stores nothing of it. A loop could still put a bad host among good
  ones: the admin has to read them all, since one Allow opens every one.
- **A loop changes only its own ask, and only while it waits** (#2073). Every
  change gives the request a new version, so a page opened before it can't
  allow what came after. New hosts pass the checks of a new ask. A decided
  request never changes, so a loop can't reword its way around a rejection.
  Only the loop that made a request adds hosts to it, and a loop with no part
  in one, or that has changed team since, is told the hub has no such request.
  A loop that keeps changing a request it has a part in can keep an admin from
  deciding it. That opens nothing, and pausing the loop ends it.
- **The hub is reachable** on the loop listener's port and no other.
- **The host's own services are out of reach** (#2093) on Docker Engine 28 or
  later. The host has no address on a loop network, so a workstation can't
  connect to what the host serves on all its addresses. The hub isolates the
  networks it already has when it starts, or at the first docker loop's wake
  if Docker isn't up yet. A workstation can still reach the host, and the hub
  warns, on an older engine, on one whose version the hub can't read, and when
  isolating its network failed, which the hub's next start tries again. One
  still on a network from before the rename (ADR-0074) can until its loop's
  next wake, and the hub doesn't warn of that.
- **Outside names don't resolve** on the internal network, on Docker
  Engine 26.0.0 or later, or a 25.x from 25.0.5, or a 23.x from 23.0.11.
  Other engines forward them to the host's resolvers, and no 24.x is
  fixed (CVE-2024-29018, #899); the hub warns at boot on one.
  Denials are logged by host, never by URL.
- **The trace relay writes, and reads nothing back** (ADR-0064, #1296).
  The proxy's second listener, on OTLP's port 4318 of every network it is
  on, takes `POST /v1/traces` in OTLP/JSON and nothing else. It forwards
  to the one upstream the operator set: https, or plain http to
  `langfuse-web`, the compose profile's container on the wall's network.
  It follows no redirect and answers with the upstream's status alone, no
  body and no header. Each loop gets a 4 MiB body, 60 requests a minute and
  four in flight, and the listener and the upstream call are time-bounded.
- **A trace names the loop it came from.** The relay finds the loop by the
  proxy's own address the request reached. Only that loop's workstation
  shares that network, and the sender must be on its subnet, so a
  workstation that addressed the proxy on another loop's network is
  refused. A loop network is removed only once the proxy has been handed a
  file without it, so a loop given a reused subnet never inherits a removed
  loop's identity. It sets `rulo.loop.id` and `rulo.loop.name` on every
  resource, overwriting what the loop wrote, and removes `rulo.loop.*`
  and `spool.loop.*`, the stamp's prefix before the rename, from
  resources, scopes, spans, and spans' events and links. It strips the old
  prefix for good, since the figures still read it from older traces
  (ADR-0074). A body spelling a
  field the relay walks another way (`resource_spans`) is refused rather
  than passed on unstamped.
- **The ingest key stays out of loops and off disk.** The relay sets
  `Authorization` itself and drops the loop's. Its configuration reaches
  the proxy through `docker exec` on stdin, into a tmpfs, never through
  run arguments or the container filesystem, and the relay logs neither
  the key nor a body.
  In the hub both key pairs are sealed under `hub.key`, the settings
  API serves each only as whether it is set, and both, with each
  one's secret half alone, join the redactor's secrets, which mask
  their base64 too, the `Authorization` the relay and a bare loop send
  (#1297, #1313). A pair
  replaced or cleared stays among them, sealed in the same setting:
  Langfuse honours it until the operator deletes it there (ADR-0043).
- **The hub sets a session's export, not its connections.** It drops
  every `OTEL_*` an env-var connection sets, and a bare session gets none
  the hub inherited, and it sets no `OTEL_LOG_*`. So neither a
  connection nor the hub's environment turns content on. A
  docker session exports to the relay only while an upstream and an
  ingest key are set. A bare session exports straight to the read
  address only while the upstream, the read address and the ingest key
  are all set, and only to https, or http on loopback, so the key never
  crosses a network in clear (#1313). Any other session runs with
  `CLAUDE_CODE_ENABLE_TELEMETRY=0`, which 2.1.316 honours (#1297).
- **Langfuse is reachable through the relay alone, by name.** The proxy
  refuses a CONNECT or a forward to `langfuse-web` and to the hosts of both
  Langfuse addresses, whatever the allowlist says, while it holds the
  relay file (a restart drops it, below).
- **The hub's read back takes numbers and names** (#1300). Every five
  minutes the hub pages Langfuse's Observations API at the read address
  with the read key, and follows no redirect, so the key goes to that
  address alone. Its dial is guarded as a connection check's is: the
  address the name resolves to is judged as it is dialled, so the key
  never reaches a link-local or cloud metadata address, and a read address
  naming this machine reaches this machine alone. It asks for no input or
  output. A refresh reads at most 500 pages of up to 64 MiB each. It keeps
  only observations stamped with a loop the hub has, and of each only its
  ids and its parent's, its Claude session ID, durations, tokens, type
  and name, its loop stamp, its error class and a tool's
  success, in memory. It reads no cost from Langfuse. The stamp is
  `rulo.loop.id`, or `spool.loop.id` on a trace from before the rename.
  An honest trace holds one of the two, so one holding both counts for
  their loop only when they agree, and for no loop when they don't: a
  forgery under either key, through either relay, costs that
  observation's attribution and never moves it to another loop
  (ADR-0074).
  `GET /api/loops/{name}/figures`, which any signed-in user may read,
  serves those sums and never a key.

**Doesn't hold:**
- **The proxy matches names, not content.** It can't tell a fetch from an
  upload to an allowed host, a gist for example (ADR-0028, ADR-0045).
  The same goes for Langfuse: its hosts are refused by the name a loop
  writes, so an allowed IP literal or another name for the same server
  reaches it. No docker loop holds a key it would take (ADR-0064).
- **An admin allows a host on a loop's word** (ADR-0028, #2043). A loop
  steered by what it read can ask for an attacker's host and give a good
  reason for it, and the hub can't tell. The request shows the host apart
  from the reason, flags an international name in its `xn--` form, and names
  the loops that ask. Once allowed, every docker loop on that list can send
  data to the host.
- **The loop writes the message that carries the request's link** (#2049).
  The hub gives it the link, but a steered loop can send its owner another
  address in its place, such as a copy of the sign-in page. The hub doesn't
  check the links in what a loop says, so whoever opens one has to look at
  the address before signing in.
- **A bare loop's traces pass no relay** (ADR-0064, #1313). The operator
  accepted three differences from a docker loop on 2026-11-04:
  - its session holds the ingest key, which reads every trace in the
    project, every loop's included, and content wherever it is turned on;
  - its `rulo.loop.*` stamp is the hub's setting, not a wall, so it can
    rewrite it or post spans in another loop's name, and its attribution
    is trusted no further than the loop;
  - the relay's bounds don't apply to it.

  A bare loop that posts spans in another loop's name therefore moves that
  loop's figures too (#1300): the hub attributes by the stamp alone. The
  window's spend is the exception: it is the hub's own record of the
  loop's turns, which no span changes. A per-turn row's cost follows the
  spans' attribution like the rest. A span carrying another loop's stamp,
  one of its session IDs and a matching start can put a real turn's cost
  on a row it made up, though the window's total stays the hub's.

  A bare loop can also read the hub's Langfuse file, `hub.env`, which the
  hub reads at start (#1388). That file holds the key pair alone, which
  the bare loop already reaches. The profile's env file, `langfuse.env`,
  holds the rest: the Langfuse admin's password, and the datastores'
  passwords. The hub never reads that file, so the operator keeps it
  from the hub's user. If the hub's user can read it, so can every bare
  loop. It can then sign in to Langfuse's UI as admin. Docker gives the
  host an address on an internal network too, so with the datastores'
  passwords it can likely read, write and delete every stored trace,
  docker loops' included.
  A bare loop that copied the key keeps it, so turning its export off
  means deleting or rotating the pair in Langfuse too. Its session also
  reads the Claude Code settings of the hub's user, which every bare
  loop shares: `~/.claude/settings.json`, or the one under the hub's
  `CLAUDE_CONFIG_DIR`. An `env` block there sets variables over the
  hub's, so it can turn content on or send the export elsewhere
  (ADR-0064 item 6).
- **The proxy can reach every workstation.** It sits on every loop
  network, so docker's DNS resolves each workstation's name from it
  (`rulo-ws-<id>`, or `spool-ws-<id>` from before the rename). An extra
  host naming a workstation would open a way from one workstation to
  another. The built-in list names none, so only an admin's entry can
  (ADR-0028).
- **Every workstation can reach the OAuth token endpoint,**
  `platform.claude.com`, which the built-in Claude group allows for the
  hub's own sign-in (operator decision of 2026-10-19, #952). So can every
  cloud environment, which takes the built-in list too. It is
  harmless only while no loop holds a refresh token: the hub keeps it,
  and a contained loop reaches the model through the Claude proxy
  (ADR-0058).
- **Sometimes there is no wall at all:** a hub started with
  `--egress-image ""`, a bare loop, and a workstation made before the wall
  until its next wake replaces it, or for as long as its image is gone
  (ADR-0028).
- **What reaches Langfuse is written by the loop.** A loop runs its own
  shell, so it can post any spans it likes through the relay, content
  included, whatever the hub's `OTEL_LOG_*` settings say. Only the stamp
  is the relay's (ADR-0064).
- **The proxy now holds a credential:** the ingest key, which Langfuse
  doesn't scope, so it reads every trace in the project. Anything that
  can read the proxy's memory or exec into it can take it. A proxy docker
  restarted on its own has lost its tmpfs, and relays nothing until the
  next wake hands the file again. Until then it refuses `langfuse-web`
  alone of Langfuse's hosts, so an admin's allowlist entry naming an
  outside Langfuse would reach it. Its read API still wants the key, which
  no docker loop holds.
- **With the `langfuse` profile up, the egress network holds a
  third-party app** (ADR-0064 item 5, #1299). `langfuse-web` joins it,
  beside the proxy, so the relay can reach it, and it has a way out of
  its own through the bridge network that carries its UI port. No
  workstation sits on that network. The hub's login check and sign-in
  containers do, and they reach `http://langfuse-web` without the proxy.
  They run only the `claude` CLI, and Langfuse's API takes its key pair.
  Langfuse's datastores and worker sit on an internal network of their
  own and join no Rulo network.
- **Across the rename, Langfuse sits on both walls for a while** (ADR-0074,
  #1809). Its compose file still names the old wall, so the hub joins the
  profile's `langfuse-web` container, found by its compose service label on
  the old wall, to the new one under the same alias. It joins nothing else.
  The old wall's proxy is gone by then, so nothing routes through the old
  network, and the next upgrade points the compose file at the new wall.

### Store and data at rest

**Holds:**
- **`rulo.db` alone yields no credential:** every secret in it is sealed
  under `hub.key`.
- **Management tokens are kept as hashes:** `rulo.db` holds each one's
  SHA-256 and no value, so a copy holds no usable management token (ADR-0067).
- **A wrong or missing key stops the hub from starting.** It doesn't run
  on a key it can't use (ADR-0046).
- **Redaction:** known secrets, in plain and encoded forms, are redacted
  from logs, stored records and API answers (ADR-0045, `internal/redact`).
- **Backups keep the key apart:** `scripts/spool-backup.sh` writes
  `hub.key` and the operator token to a separate keys file, both files
  0600 ([Back up and restore](https://rulo.sh/run-a-hub/backup/)).
- **A message its author deletes on Slack leaves the store**: its words,
  the words of its edits and the files kept for it go, and `deleted_at`
  stays as the record (ADR-0055).

**Doesn't hold:**
- **A deleted message's words outlive it where the loops read them:**
  their sessions and workstations, the hub's events of those turns until
  they are pruned, and any backup taken before (ADR-0055). Telegram
  reports no deletions, so a Telegram message keeps its words.
- **A copy of the whole data directory**, or a data file together with its
  keys file, yields every secret and the operator token (ADR-0046).
  That includes every Claude login the hub holds, each of which renews
  itself until someone signs it out or revokes it at claude.ai, where a
  setup-token had a fixed life (ADR-0058, ADR-0060).
- **A setup-token a sign-in replaces stays valid at Anthropic.** The hub
  clears it and stops redacting it, but can't revoke it: it lives out
  its year unless the operator revokes it at claude.ai. A copy of it
  made before the sign-in, in a backup or a loop's old output, still
  works (ADR-0058).
- **Conversations and loop volumes are not encrypted.** A volume holds the
  credentials its loop was given ([Back up and restore](https://rulo.sh/run-a-hub/backup/#what-a-backup-holds)).

### Secrets a loop holds

ADR-0045 is the whole record. In short:
- **A loop holds its credentials in the clear:** its environment
  variables, its MCP token and its stdio MCP secrets. A contained loop
  holds no Claude credential: its MCP token is also its login to the
  Claude proxy (ADR-0058). A loop holding a github-app holds no key,
  only the installation tokens it fetches, each an hour old at most
  (#887). Its MCP token is in its env too, as `RULO_HUB_TOKEN` (and
  `SPOOL_HUB_TOKEN` until 1.1, for an image from before the rename,
  ADR-0074), for the github helper to fetch them with: no new credential,
  since its MCP config already holds it (#1054).
  Whatever steers the loop can use them.
- **Rulo keeps them** out of everything it writes and relays, and, behind
  the wall, away from hosts off the allowlist.
- **It doesn't stop** a steered loop from sending one to an allowed host
  that accepts data, or a loop with open egress from sending it anywhere.
- **The operator's levers** are listed in ADR-0045.

### What a release ships

**Holds** (ADR-0052, `.github/workflows/release.yml`):
- **A release is cut from `main` only.**
- **Its workflow is locked down:** every job names its own minimal
  permissions, and every action is pinned by commit SHA.
- **What it carries:** binaries with `SHA256SUMS`, and images by digest,
  each archive and image attested by the run that built it.
- **The binary carries its images' digests**, and `rulo images` pulls by
  them. The workstation's base image is pinned by digest too.
- **A dry run installs the build** on a fresh runner before a tag is asked
  for, and the tag's run installs the published release again (#770).
- **The workstation image's Claude Code is one the fleet has run.** Its
  apt key is pinned by fingerprint (#1200), and a release installs the
  version `docker/workstation/claude-code.version` names, refusing to
  build on any other. The image's label and the release notes name it, so
  a bad upstream build reaches a release only through a reviewed bump
  (ADR-0052, #1223). `make image` stays unpinned.

**Doesn't hold:**
- **A tag ruleset is recommended, not enforced** (ADR-0052).
- **A released image freezes the Claude Code CLI** it was built with.
- **An older release is never patched.** A fix ships in the next release
  only, so a hub that doesn't upgrade keeps what it fixed (SECURITY.md,
  "Supported versions").
- **A hub with no unit can replace its own binary.** It runs as the
  operator's user, who owns that binary, and `rulo upgrade --no-unit`
  runs as that user too (ADR-0057, amendment of 2026-11-04, #1311).
  A taken-over hub of that kind can make itself permanent. One under a
  unit can't, since root owns its binary. The no-unit upgrade checks a
  release the same way, but asks the new build its version as that user
  rather than as `nobody`. That user runs it next anyway.
- **The upgrade edits Langfuse's env file on a container's word.** Under a
  unit it runs as root. It finds the operator's `langfuse.env` and compose
  file through the `langfuse-web` container's compose labels, rewrites the
  wall line in that file, and runs `docker compose up` from them (#1829).
  Anyone who can set those labels can already run containers, which is
  root on this host, so the labels give nobody anything new. Even so, the
  upgrade opens only a regular file named `langfuse.env` that has no
  other name and isn't a symlink, and changes only a line that names the
  old wall.
- **The upgrade removes docker state a moved loop left behind.** As root,
  it removes an old `spool-ws-<loop>` volume only when the loop's new
  volume holds the marker its copy writes last. That check reads the new
  volume read-only, from a container with no network and no capability
  but `DAC_READ_SEARCH`, which reads a home kept from others.
  It removes only old wall networks that are named for the product,
  `--internal`, and empty. A network named after a custom egress image
  could belong to another tool, so the upgrade leaves it (#1831). Docker
  refuses to remove a volume a container is using.
- **The bridge measurement holds a token that can rename a repository.**
  `bridge-measure.yml` publishes a release candidate in a scratch
  repository and renames that repository to measure attestations across a
  rename (#1791). Its `BRIDGE_TOKEN` reaches only that one scratch
  repository, in another owner's account, and with administration rights,
  because the rename needs them. It lives in the `bridge-measure`
  environment, whose required reviewer is the operator, so no run reads it
  without their approval. Only its publish job is in that environment; the
  upgrades run in jobs of their own, after it, without the token (#1886).
  The run's own token only reads this repository.
  The v0.9.0 it installs is published v0.9.0 except for one source line,
  the repository its upgrader names, and the run refuses a build that
  differs by more.

### Runner

The runner is in-process (`internal/loop`) and runs claude with permissions
bypassed. Containment is the runtime's job, not the runner's (ADR-0001,
ADR-0017). No threat specific to this seam is recorded. Extracting the
runner for the hosted edition will need its own model.

## Accepted risks

Findings from the 1.0 review (#777) and since that were accepted rather
than fixed, each with its decision and date (#917). Each one's line
above says what it is; this is why it stays.

- **A loop can repeat what it was told privately** (Operator listener).
  Accepted 2026-10-17: keeping a private conversation private is
  ADR-0026's prompt rule by design, and who is made a member is the
  operator's lever.
- **The broker relays a server's answer unredacted** (Loop listener).
  Accepted 2026-10-17: a loop the Claude Code CLI connects to a server
  directly holds the server's secret outright, so the broker is already
  better than that baseline; an echo needs a server that misbehaves, and
  the operator chooses the servers.
- **A refused `reply_to` says whether the message exists** (Loop
  listener). Accepted 2026-10-17: references are sequential, and the
  refusal names no conversation and no words.
- **The attachment check doesn't open archives, compressed files or
  UTF-16 text** (Loop listener). Accepted 2026-10-16 (#912, ADR-0045):
  opening them costs CPU on the send path and a decompression-bomb
  surface, against a disguise ADR-0045 already leaves to deliberate
  obfuscation.
- **Server-side tools reach hosts off the allowlist** (Loop listener).
  Accepted 2026-10-18 (#932): they run on Anthropic's side, not the
  hub's host, and are no wider than when a loop held the setup-token.
- **A hub on an older minor release keeps vulnerabilities a later one
  fixed** (What a release ships). Accepted 2026-10-13 (#777): from 1.0
  only the latest minor gets security fixes (SECURITY.md), and
  `rulo upgrade` is the way to them.

Three more findings were decided as fixes, and all three are fixed:
reactions and votes on private messages (#922), members reading
connection configs (#924), and demoting or removing an owner (#923).
Their lines are gone.
