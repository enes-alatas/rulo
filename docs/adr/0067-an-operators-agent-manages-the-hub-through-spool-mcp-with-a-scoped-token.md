# ADR-0067: An operator's agent manages the hub through Spool's MCP server, with a scoped token

Date: 2026-11-08 · Status: accepted (the operator decided on 2026-11-07 that Spool is manageable by agents through an MCP server of its own, with a first cut in 1.0, #1400; he answered the four open questions on 2026-11-08, in a direct message to Milo, recorded on #1408: items 2 and 5 as written, item 4's operator listener, item 2's narrower resume and item 3's 90-day default; he accepts the whole on merge of #1408, per the 2026-11-08 thread there) · Amended: 2026-11-08 (renamed: agent token → management token, `/agent/mcp` → `/manage/mcp`, the operator's decision on #1400); 2026-12-16 (item 7: a token is minted with scopes, and the MCP covers what an operator does except users, #1907); 2026-12-16 (item 7: a created loop's owner, surface by surface, #1912); 2026-12-17 (item 7: the team attach and `set_secret` refuse when they would reach a bare or a cloud loop, #1915); 2026-12-17 (item 7: the #1912 owner amendment superseded by ADR-0075 decision 4, #1926); 2026-12-17 (item 8: an agent gets a management token by its operator's sign-in, #1933); 2026-12-25 (item 7: `update_loop` sets a loop's fixed wake times, #1898); 2027-01-01 (item 7: `get_loop` returns the containment, #2096) · Relates to: ADR-0026, ADR-0030, ADR-0046, ADR-0048, ADR-0056, ADR-0061

## Context

An operator who wants their own agent to look after the hub, for
example to pause a loop or check on the fleet, can give it only the
operator token. That token is the hub's master key: it has no scope and
no end date (ADR-0048 item 6). An agent holding it in a cloud session
keeps it as a network secret on its environment. A prompt-injected
session, or a VM someone else can reach, then holds the whole hub
(#1282).

ADR-0061 removed this shape for loops. Each cloud loop has a token of
its own, scoped to its own `/mcp`, shown once, kept only as a hash and
revocable. The operator role has nothing like it.

The operator decided on 2026-11-07 that Spool should be manageable by
agents, through an MCP server of its own, and that a first cut belongs
in 1.0 (#1400). This ADR decides what that first cut lets an agent do,
the token it holds, and where it is served.

## Decision

1. **A management token is a credential of its own, never the master key.**
   - An admin mints one under a name, under the loop-name rule and
     unique on the hub. The token belongs to the user who minted it,
     its *owner*.
   - It is 32 bytes from `crypto/rand`, written as `spool_manage_` and
     43 characters of unpadded base64url.
   - The hub keeps only its SHA-256, as it does for sessions
     (ADR-0048 item 4) and loop tokens (ADR-0061 item 4). A backup or a
     copy of the database holds no usable token.
   - **A rule matches its shape.** The redactor masks values the hub
     holds, and the hub holds only the hash, so it can't recognise a
     pasted token by its value. #1402 adds a pattern for that shape to
     `internal/redact` and to the secret-scan patterns, each with a
     self-test, so a token pasted into a message or left in a transcript
     is masked and a committed one fails CI.
   - The mint answer shows the token once, `Cache-Control: no-store`,
     and no log carries it. After that it is listed by name, owner,
     when it was made and when it was last used, never by value.
   - **The two credentials never stand in for each other.** The
     operator listener's API refuses a management token on every route
     (401), and the management MCP refuses the operator token, a
     user's session and every loop token. Tests hold both directions.

2. **Its scope is fixed: list the loops, pause one, resume one.**
   - The MCP server offers three tools and nothing else:
     - `list_loops`: each loop's name, runtime, state, whether it is
       paused, its health state (`ok`, `warning` or `failing`,
       ADR-0053) and when it last took a turn. It carries no problem's
       detail text, mission, message, secret or token, so no error
       string from a turn reaches the agent.
     - `pause_loop`: it takes a loop's name and does what the control
       room's Pause does.
     - `resume_loop`: it takes a loop's name and does what Resume does,
       within the bound the operator chooses below.
   - The scope is the server, not a check per route: a call the server
     has no tool for can't be made with the token. There is no scope to
     pick when minting, since 1.0 has one.

     **Amendment (2026-12-16, #1907): a token is minted with scopes.** The
     management MCP grows past these three tools, and a token is minted
     with the scopes whose tools it gets, so "the scope is the server"
     now holds per scope: the server a token opens offers only its
     scopes' tools. A token minted before scopes keeps these three tools
     and gains none. Item 7 has the scopes, the tools and what stays out.
   - Pause and resume are on the loop's change record as any change is,
     naming the token as the actor by its name and its id
     (`manage:<name>#<id>`), so a token minted later under a revoked
     one's name is told apart. Reads are not recorded. A full per-call
     audit is out of scope (#1400).
   - **An agent resumes only what an agent paused** (operator decision
     of 2026-11-08, from the two options Elliot's security read on
     #1408 set out). A person may have paused a loop on purpose: a
     runaway spend, or a leak being contained. A resume would undo
     that, spend plan tokens and restart what was stopped.
     - A paused loop keeps who paused it until it is resumed: pausing a
       loop that is already paused, by an agent or a person, changes
       nothing and keeps the first pauser. So an agent can't re-pause a
       person's pause to make it its own (Elliot's re-check on #1408).
     - `resume_loop` works only on a loop whose current pause is an
       agent's, and refuses any other, saying so.
     - The worst a stolen token does is then pause loops: a denial of
       service the operator undoes and revoking the token ends. It
       reads no mission, message or secret, and changes no config.

3. **It is revoked at once, and ends with its owner.**
   - Its owner or an admin revokes it. The next call with it is refused
     (401), whichever listener it arrives on, and a session already open
     on the server is refused at its next call.
   - Removing a user revokes every management token they own, as it signs
     out their Claude logins (ADR-0060's #1148 amendment).
   - **A token ends 90 days after it is minted** unless its owner picks
     another date or none at mint (operator decision of 2026-11-08). A
     network secret on a cloud environment lives as long as the
     environment does, and a default end bounds one nobody remembers
     better than a column someone has to read.
   - The list shows when each token was last used, written at most once
     a minute per token, so calls on a public listener don't each write
     to the database.
   - There is no rotate. Minting a new one and revoking the old one does
     the same, and rotation through the MCP itself is out (item 5).

4. **The server is served on the cloud listener, and on the operator
   listener for an agent on the same machine.**
   - The path is `/manage/mcp` on both, speaking the same streamable
     HTTP as the loops' `/mcp` (ADR-0026), stdlib only.
   - **On the cloud listener** it reaches an agent in a Claude Code
     cloud session, the case #1282 reports. It sits under ADR-0056
     item 4's bounds, which hold before any token is read. Like `/mcp`,
     it is there only while the operator has the cloud listener on.
     A wrong token costs one hash and one lookup, and 256 random bits
     can't be guessed, so no limiter is added; `/mcp` has none either.
   - **On the operator listener** it reaches an agent on the operator's
     own machine, such as Claude Code in a terminal, without opening a
     public address. It is under that listener's host and cross-site
     checks (ADR-0030), as every route there is.
   - **Never on the loop listener.** Workstations reach that one, and a
     loop's job is not to manage the hub.
   - A bare loop runs as the operator's own user, so it can read a
     token a local agent keeps in that user's files, as it can read the
     operator token in the data directory today (THREAT-MODEL.md: a
     bare loop is uncontained). This ADR doesn't change that.
   - A contained loop reaches the loop listener and its allowlist's
     hosts (ADR-0028), not the operator's files, and holds no management
     token. A cloud loop reaches the cloud listener,
     but the token its proxy adds is a loop token, which `/manage/mcp`
     refuses (item 1).

5. **What stays out until after 1.0, and why.**
   - **Mission edits.** A mission is every turn's prompt. An agent that
     can rewrite it can make any loop do anything the loop can, which is
     the whole hub by another route.
   - **Rotating tokens**, a loop's or the operator's. A hijacked agent
     that rotates holds the hub and locks the operator out.
   - **Users and roles.** Only owners manage users, behind a password
     (ADR-0048's #690 and #923 amendments). A token can't type a
     password.
   - **Connections and secrets.** They are the credentials of
     everything the hub reaches.
   - **Messages, wake and kill.** A message is a prompt into a loop. Wake
     spends plan tokens, and kill revokes a cloud loop's token for good.
     Each widens what a stolen token does beyond a pause the operator
     undoes.

   Each later tool comes with its own scope at mint and an amendment to
   this ADR, with a security read.

   **Amendment (2026-12-16, #1907): most of these come in before 1.0.**
   The operator decided on 2026-12-16 that the management MCP should
   cover what an operator does except managing users (#1906). Item 7
   brings in mission edits, and connections and secrets, under scopes of
   their own, and records what that costs. Users and roles stay out, and
   so does rotating a token, as this item says. Messages, wake and kill
   stay out of the first cut, for the reasons given here.

6. **It ships in three slices, as children of #1400.**
   1. #1402, hub: mint, list and revoke management tokens, and the refusal
      on the operator API.
   2. #1403, web: Settings mints a token, shows it once, lists and
      revokes them.
   3. #1404, hub: the MCP server and its three tools on both listeners.
      #1282 closes when it ships.

   **Amendment (2026-12-16, #1907):** these three slices shipped. Item 7
   lists the slices that follow it, as children of #1906.

7. **A token is minted with scopes, and each scope opens its own tools
   (added 2026-12-16, #1907).** The operator decided on 2026-12-16 that
   an operator's agent should be able to do what an operator does,
   except manage the hub's users (#1906). He answered the open
   questions that day, in a direct message to Milo, recorded on #1907.
   This item decides how, and what a stolen token can then do.
   - **The four scopes.** An admin mints a token with one or more of
     them, and refuses a mint with none:
     - `read`: see how the fleet is set up.
     - `run`: pause and resume loops, as item 2 says.
     - `configure`: create loops and teams, and edit a loop's mission
       and settings.
     - `credentials`: give a loop its chat bot, create a secret, attach
       and detach connections, and move a loop into a team, which gives
       it the team's connections.
   - **A token's scopes are fixed when it is minted.** No call widens
     or narrows them. To change them, mint another token and revoke
     this one. The token list in the control room shows each token's
     scopes beside its name.
   - **A token minted before scopes keeps today's three tools**:
     `list_loops`, `pause_loop` and `resume_loop`, and nothing else. It
     is not read as holding `read` and `run`, because those scopes gain
     tools below that its owner never chose. The token list shows it as
     minted before scopes.
   - **Each tool belongs to one scope.** A tool that would write in two,
     such as creating a loop together with its bot, is two calls. A
     write that gives a loop credentials is a `credentials` tool, even
     where it looks like configuration: moving a loop into a team gives
     it every connection the team holds, so `set_loop_team` is one. So a
     token can do only what its scopes allow, whatever arguments it
     passes.
   - **The tools, first cut:**
     - `read`: `list_loops`, as item 2 describes it. `get_loop`: a
       loop's settings, which are its runtime, model, effort, pacing,
       wake range, idle timeout, daily cap, Claude login and team. It
       also gives the connections the loop holds, by name and kind, and
       for each chat surface whether a bot is attached, with the bot's
       public username. `list_teams`: each team's name, description,
       home channel, Claude login and loops. `list_connections`: each
       connection's name and kind, whether it is shared or private to a
       loop, and which loops and teams hold it. None of these reads
       carries a mission, a message, a turn, problem text, a
       connection's config or any credential.
     - `run`: `pause_loop` and `resume_loop`, unchanged. The rule that
       an agent resumes only what an agent paused still holds.
     - `configure`: `create_loop` (no team: a new loop starts in
       none), `update_loop` (the mission, model, effort, pacing, wake
       range, idle timeout, daily cap and Claude login; never the
       runtime, the image, the limits or the team), `get_mission` and
       `create_team` (name, description and Claude login; its home
       channel is made as the control room makes it). A mission is read
       only under `configure`, because it is every turn's prompt and
       holds what the operator wrote for that loop. A mission edit ends
       the loop's session at its next quiet boundary, as it does from
       the control room.
     - `credentials`: `set_loop_bot` (a Telegram bot token, or a Slack
       app token and bot token, or none to detach), `create_secret` (an
       env-var connection: its name, variable and value, either private
       to a loop or shared), `set_secret` (a new value for an env-var
       connection), `attach_connection` and `detach_connection` (any
       existing connection, on a loop or a team), and `set_loop_team`
       (a loop into a team or out of one).
   - **`configure` and `credentials` act on docker loops only.**
     `update_loop`, `get_mission`, `set_loop_team` and every
     `credentials` tool that names a loop refuse a bare or a cloud loop,
     and the refusal says why. The `read` and `run` tools still cover
     every loop.
     - A bare loop runs as the operator's own user and can read the
       operator token, so rewriting its mission would reach the whole
       hub, for the reason `create_loop` makes no bare loop (below).
     - A cloud loop's mission reaches its session's
       `claude-code-remote` tools, whose denial a root shell in the VM
       can undo (the cloud guide says so). Rewriting it would reach the
       claude.ai account's routines and sessions. A later amendment can
       add cloud loops, with their creation.
     - A connection attached to a team reaches the team's bare and cloud
       loops too. That widens nothing `credentials` doesn't already
       reach: every credential the hub holds.
       **Amendment (2026-12-17, #1915):** it widens something. A
       connection is process configuration as well as a credential. An
       env-var a bare loop holds is set in a process that runs as the
       operator, so a variable such as `NODE_OPTIONS` or `BASH_ENV` runs
       the token holder's code there, and reaches the operator token. On
       a cloud loop it lands in the session on the claude.ai account. So
       `attach_connection` refuses a team that holds a bare or a cloud
       loop, and `set_secret` refuses a connection that a bare or a
       cloud loop holds, directly or through a team. Each refusal says
       why. One path stays with people: a person who later moves a bare
       or a cloud loop into a team gives it what the team holds, a
       token-made secret included. The control room shows the team's connections
       before that move.
   - **Write, never read back** (the operator's answer 2). A credential
     tool takes a value and answers without it. No tool ever answers
     with a bot token, a connection's secret, a loop token or a
     management token. Where a read stands for a credential, it says
     only whether one is set, plus a bot's public username. This bounds
     what the MCP hands back. It does not bound what a loop does with a
     credential it holds; the bullet after next says what that means.
   - **A value written still passes through the caller's turn.** The
     value is in the caller's `tool_use` input. When the caller is a
     Rulo loop, the hub stores that event before the write lands, while
     the redactor doesn't yet hold the value, so it is stored unmasked.
     A control-room viewer watching that loop live sees it during the
     call. So slices 6 and 7 re-redact the calling turn's stored events
     once a write lands, and their tier-2 tests assert that the value
     appears in no hub log line (the MCP server's SDK logger included),
     change record or refusal text, nor unmasked in the calling turn's
     stored events. A backup made during the call can still hold it.
     `set_secret` and `set_loop_bot` drop the old value from the
     redactor, so earlier records of it read unmasked from then on, as a
     change made from the control room does today.
     **Amendment (2026-12-17, #1915):** `set_secret` doesn't. Its new
     value retires the old one as a rotation from the control room does,
     and the old one stays masked.
   - **What `configure` and `credentials` reach.** `configure` rewrites
     a mission, and a mission tells a loop what to do with everything
     it holds. So a token with `configure` reaches every credential
     already held by any docker loop, the only loops it can rewrite,
     the loop holding the token itself and its teammates included. The
     loop can be told to send a value out through anything it can
     reach, its chat included.
     The redactor masks the values the hub holds, but it is a filter,
     not a boundary, and a loop told to re-encode a value gets past it.
     Choosing a loop's or a team's Claude login spends that login's
     plan but hands the loop no token: a docker loop reaches Claude
     through the hub's proxy with its own hub token, and no Claude
     credential enters its workstation.
     `credentials` can put any connection into any docker loop,
     directly or by moving it into a team, and can point a
     loop's chat at a bot whose token its holder has, where it reads
     what the loop says. A token with both scopes reaches every
     credential the hub holds. That makes it the operator's equal in all
     but users, tokens and what stays out below. The scopes don't hide
     this. They let an operator give `read` and `run` to an agent they
     trust less, and keep `configure` and `credentials` for one they
     trust as themselves. THREAT-MODEL.md says so where it describes the
     management token.
   - **`create_loop` makes contained loops only.** Each new loop runs
     in a docker workstation, on the hub's default image and limits.
     - **Not bare.** A bare loop runs as the operator's own user,
       uncontained. An agent that could create one, with a mission of
       its choosing, could run anything as the operator and read the
       operator token in the data directory. That is the whole hub,
       users included, which this item keeps out. Editing an existing
       bare loop's mission would be the same power, so `configure`
       doesn't touch one (above).
     - **Not cloud, in this cut.** Creating a cloud loop answers with
       its loop token, to be set on its environment (ADR-0061). That is
       a credential read back. Its repository and environment would
       also widen what the agent picks. A later amendment can add it.
     - **No image, memory or CPU of the agent's choosing.** An image is
       code the hub has the host's docker run.
     - On a hub with no docker, `create_loop` is refused, and the
       refusal says why.
     - A new loop takes its first turn on creation, as one created from
       the control room does. That is a wake, which a create can't
       avoid. Only the plan cap bounds what a token with `configure`
       spends: `update_loop` sets the daily cap, model, effort and wake
       range, and the plan cap is a hub setting, which stays out.
     - A new loop's owner, the user its `owner_dm` reaches, is the
       token's owner.
       **Amendment (2026-12-16, #1912):** a token's owner is the user
       who minted it, and a loop's owner is a sender, one per surface,
       whom a user reaches through a link. So a created loop is owned, on
       each surface, by the sender the token's owner is linked to there,
       while that sender is allowed. Elsewhere, and for a token the
       operator token minted, it keeps what a loop made in the control
       room gets: the hub's default owner on Telegram, and none on
       Slack. Where it isn't the token's owner, `create_loop`'s answer
       and the loop's change record say so and why, naming no chat id.
       *Superseded by ADR-0075 decision 4 (2026-12-17, #1926): a loop's
       owner is a user. A created loop is owned by the user who minted
       the token, and nothing per surface; for a token the operator
       token minted, by the hub's earliest user with the owner role.*
     - A new loop lands in the channels the control room puts a loop
       with no team in, and a loop moved into a team lands in its
       team's home channel, as it does from the control room. Choosing
       other channels stays out.
   - **What stays out, and why:**
     - **Users and roles**, as item 5 says, and **a loop's owner**, the
       user its `owner_dm` reaches.
     - **Minting or revoking management tokens, and rotating the
       operator token or a loop's.** These stay with people, as users
       and roles do (the operator's answer 4).
     - **Deleting a loop or a team, killing a loop, sending it a
       message, and waking it.** Each comes later under a scope of its
       own (the operator's answer 3).
     - **Bare and cloud loops, and custom images** (above).
     - **Creating an `mcp-server` or `github-app` connection.** The hub
       brokers an http server's calls without consulting an egress
       allowlist (ADR-0043's #1323 amendment), so a server an agent
       names is a way out of the hub. A stdio server is a command run in
       the loop's workstation. A GitHub App is a key to repositories.
       Attaching one that already exists is in.
     - **The hub's own settings:** the egress allowlist, the cloud
       listener and address, plan guardrails, Langfuse, models and
       fleet rules. They belong to the hub, not to a loop, and the
       allowlist is what keeps a contained loop in.
     - **Channels, chat rooms and allowed senders.** These decide who a
       loop hears and who may message it.
     - **Conversations, turns and transcripts**, under any scope. They
       hold private messages.
     - **Rehoming a loop, its workstation's power, rotating its session
       and acknowledging its problems.** These come later, if wanted.
   - **The change record** (as item 2). Every write is recorded under
     the token's name and id, `manage:<name>#<id>`, as a pause is:
     creating a loop, editing one (naming the fields, never a value),
     changing its mission, moving it to a team, and attaching or
     detaching its bot or a connection all go on the loop's change
     record. Creating a secret and giving it a new value go on the
     connection's events, never with the value. Creating a team goes
     where the control room records it. Reads are not recorded.
   - **The slices**, children of #1906. Each is one PR, none starts
     before this item merges, and each lands its tools with tier-2
     tests that a token without the scope doesn't see them:
     1. hub: minting with scopes, and the MCP offering a token only its
        scopes' tools; a token minted before scopes keeps the three.
     2. web: Settings mints a token with scopes and lists them.
     3. hub: the `read` tools.
     4. hub: `create_loop`, `update_loop`, `get_mission` and
        `create_team`.
     5. hub: `set_loop_team`.
     6. hub: `set_loop_bot`.
     7. hub: `create_secret`, `set_secret`, `attach_connection` and
        `detach_connection`.
     8. docs: the management-tokens guide, scope by scope.
     Each hub slice updates THREAT-MODEL.md for the tools it ships.

8. **An agent can get a management token by its operator's sign-in
   (added 2026-12-17, #1933).** Some agents connect to a remote MCP
   server only through an OAuth sign-in, with no place for a header
   (#1933: ChatGPT is one), so they can't take a pasted token. The
   operator answered on 2026-12-17, in a direct message to Milo,
   recorded on #1933: v0.11.0 waits for this, it comes before the
   ownership model (#1926), and only an admin approves an agent, as only
   an admin mints a token, with the same scopes, the same 90-day default
   end and revocation in Settings. This item decides the rest, and he
   accepted it as a whole on 2026-12-17, in a direct message to Milo,
   recorded on PR 1942.
   - **It is off until an admin switches it on.** Settings → Management
     tokens has a switch, *agents can sign in*. Switching it on records
     the control room's address as the admin's browser has it, the
     page's origin, which must pass the operator listener's host check
     (ADR-0030). The approval is a control-room page (below), and the
     hub can't otherwise know the address a browser reaches it at. The
     switch shows that address before it is switched on, because the
     metadata below publishes it.
     - While it is off, nothing in this item is served. `/manage/mcp`
       answers as it does today, and the paths below answer 404, as any
       path a listener doesn't serve does.
     - Switching it off refuses every approval and exchange from then
       on. A token already issued stays until it is revoked or ends, as
       a pasted one does. To move the address, switch it off and on
       again from the new one.
     - *The operator chose this on 2026-12-17*, in a direct message to
       Terra, over a hub that serves the sign-in whenever the cloud
       listener is on.
   - **The hub is its own authorization server.** It follows the MCP
     specification's authorization (OAuth 2.1, with PKCE), with no
     outside identity provider. It is standard library code; the MCP
     SDK the hub already carries has the metadata types, so there is no
     new dependency. It serves:
     - the protected resource metadata (RFC 9728), at
       `/.well-known/oauth-protected-resource/manage/mcp`. It names the
       resource, the `/manage/mcp` address on that listener, the hub as
       its authorization server, and the four scopes. A 401 from
       `/manage/mcp` then carries `WWW-Authenticate: Bearer` with that
       document's address, so an agent finds it from its first call;
     - the authorization server metadata (RFC 8414), at
       `/.well-known/oauth-authorization-server`. The issuer, the token
       endpoint and the registration endpoint are on the listener the
       agent reached. The authorization endpoint is the approval page,
       on the recorded control-room address. It offers the `code`
       response type, the `authorization_code` grant alone, PKCE with
       `S256` alone, and public clients alone;
     - client registration (RFC 7591), at `POST /oauth/register`;
     - the token endpoint, at `POST /oauth/token`;
     - the approval page, at `/oauth/authorize` on the control room.

     On the cloud listener these name the cloud address (ADR-0056 item
     6). On the operator listener they name the address the request
     named, once the host check has passed. That address is the
     listener's *issuer*, and the hub has one per address an agent
     reaches it at.
   - **Registration stores nothing.** Any caller may register, as the
     specification expects of an agent the hub has never seen. The
     `client_id` it answers with is the registration itself, signed
     with a key the hub keeps: the agent's name, its redirect URIs, and
     the issuer of the listener it registered on. So the hub takes back
     only an id it issued, and nothing an outsider sends writes to the
     database or grows a table.
     - **The key** is 32 random bytes, made each time the switch goes on
       and kept in the database with the switch. So switching off and
       on, which moves the address, also ends every registration made
       before. A copy of the database lets its holder sign a `client_id`
       of their own, which is what registering already gives anyone,
       and each still needs an admin's approval. It gains nothing new.
     - **A redirect URI** is `https` with a host, or `http` on
       `localhost` or a loopback address, for an agent on the operator's
       own machine. One carrying userinfo (`https://a.example@b.example/`)
       or a fragment is refused, as OAuth 2.1 requires. Nothing else is
       registered.
     - **Its size is capped**, because the `client_id` carries it into
       every approval URL and onto the page: at most 5 redirect URIs, of
       at most 512 bytes each, and a name of at most 64 characters with
       no control characters. A registration over any cap is refused.

       **Amendment (2026-12-17, #1944):** a name holds no format
       characters either (Unicode `Cf`: the bidi overrides and the
       zero-width characters), because on the page a right-to-left
       override can reorder what the admin reads.

     - Every client is public: no client secret is issued, and PKCE
       stands in for one.
     - A registration grants nothing. An admin's approval is the gate.
   - **An admin approves, in the control room, every time.**
     - The agent sends the operator's browser to `/oauth/authorize` with
       its `client_id`, a redirect URI, its `state`, a PKCE challenge
       and, as the specification asks, the `resource` (RFC 8707). The
       page checks them before anything else. An id the hub didn't
       issue, a redirect URI the registration doesn't list exactly, a
       missing or `plain` challenge, or a resource other than the
       `/manage/mcp` address of the issuer the `client_id` carries is
       shown as an error on the page, and the browser is sent nowhere.
       The resource is compared with that one address, which the hub
       built itself, so a look-alike host or another hub's address
       doesn't match. A request with no `resource` is read as naming it.
     - A browser that isn't signed in gets the sign-in page, then comes
       back. The page learns who is signed in from its own `/api` call,
       never from the navigation that brought it: the agent's redirect
       is a cross-site navigation, which the session cookie, being
       `SameSite=Strict` (ADR-0048), doesn't ride. A same-origin `/api`
       call does carry it, so a signed-in admin is seen as signed in.
       Only an admin approves (the operator's answer 3). A member
       is told so and offered nothing to approve. The operator token's
       session approves as it mints, and the token then has no owner.
     - The page leads with where the token will go: the redirect URI's
       host, taken from the parsed URI and shown in its ASCII form
       (punycode for an international name), with its port if it has
       one, so a Unicode look-alike can't pass for the host it imitates.

       **Amendment (2026-12-17, #1944):** a redirect URI is registered
       in printable ASCII alone, its host in punycode and the rest
       percent-encoded, and one holding anything else is refused at
       registration. So the page has no international name to convert,
       the hub takes no IDNA dependency for it, and no bidi override in
       a path or query reorders the URI the page shows.

       The agent's name comes after it, as plain text, marked as the
       name the agent gave itself, because anyone can register any name.
       Above the approve button the page says to approve only an agent
       the admin has just connected themselves.
     - The admin picks the scopes, in item 7's words, and none starts
       ticked. The scopes the agent asked for are listed as asked, not
       as chosen, so an agent can't ask its way to more than the admin
       ticks. The token's name starts as the agent's name under the
       loop-name rule, and the admin can change it; it is unique on the
       hub, as any token's is. Its end is 90 days away unless the admin
       picks another date or none, as at mint (item 3).
     - Approve sends the browser to the redirect URI with a code, the
       `state` and the issuer (`iss`, RFC 9207). Deny sends it there
       with `access_denied`. Nothing is remembered: the next sign-in
       shows the page again.
     - The `iss` is the issuer the `client_id` carries, the listener the
       agent registered on, and never a value the request names. The
       agent checks it against the issuer it discovered, so it matches
       on either listener, and a page can't be made to echo another.
     - No other site can frame the page: the control room is served
       with `frame-ancestors 'none'`, so the approve button can't be
       laid under someone else's click. The approval is an `/api` call
       under the guard (ADR-0030), so only the control room itself
       makes it.
   - **A code is exchanged once, for a management token.**
     - A code is 256 bits from `crypto/rand`. The hub holds its hash in
       memory for 60 seconds, bound to the client and its issuer, the
       redirect URI, the PKCE challenge and the approval: who approved,
       and the name, scopes and end they chose. So one listener's token
       endpoint refuses a code meant for the other's. The codes held at
       once are capped. A restart drops them, and the agent signs in
       again.
     - The token endpoint takes the `authorization_code` grant with the
       code, the redirect URI, the `client_id` and the PKCE verifier,
       on the issuer the `client_id` carries. Any mismatch, another
       issuer, an unknown code or a late one answers
       `invalid_grant`, alike whatever it was. A code used a second time
       is refused, and the token its first use gave is revoked.
     - The exchange mints the token, and nothing does before it, so an
       approval that is never exchanged leaves nothing behind. It is a
       management token like any other: `rulo_manage_` and 43
       characters (ADR-0074's prefix), kept only as a hash, owned by the admin who approved
       it, with the scopes and end they chose, revoked at once in
       Settings and ended with its owner (item 3). The token list marks
       it as given by sign-in, naming the agent and the redirect host.
     - The answer carries it as `access_token`, with `token_type`
       `Bearer`, `expires_in` up to its end (left out for a token with
       none) and `scope` naming what was granted, under
       `Cache-Control: no-store`. No log carries it, as at mint.
     - **No refresh token.** The management token is the agent's one
       credential, as a pasted one is. When it ends or is revoked, the
       agent's next call gets the 401 above, and its operator signs in
       again. *The operator chose this on 2026-12-17*, in a direct
       message to Terra, over a short-lived token with a refresh token
       (Alternatives).
   - **Where it is served, and what a caller with no approval reaches.**
     - **On the cloud listener**, while that listener and the switch are
       both on: the two metadata documents, registration and the token
       endpoint. This is a third exception to its "nothing else"
       (ADR-0056 item 4), under the same bounds as `/mcp`, applied
       before anything is read. The approval page is never there: it is
       the control room's, where a session is, so no password form
       faces the internet that wasn't facing it already.
     - A caller with no approval reaches two documents, which name
       addresses and the scopes' names, a registration that stores
       nothing, and a token endpoint that refuses every code the hub
       didn't hand an admin's browser. A code can't be guessed, so no
       limiter is added, as for a token (item 4).
     - The metadata tells anyone who asks the cloud listener where the
       control room is. On a hub whose control room is on loopback or a
       private network, that is a name, and nothing more reaches it.
       The switch shows the address before it publishes it (above).
     - **On the operator listener**, the same four paths, for an agent on
       the operator's own machine, under the host and cross-site checks
       `/manage/mcp` has there.
     - **Never on the loop listener**, for item 4's reason.
   - **What stays as it is.** A pasted management token works as it did,
     on both listeners. `/manage/mcp` takes a management token alone,
     however it was got, and refuses every other credential (item 1).
     The scopes, the tools, the rule that an agent resumes only what an
     agent paused, and the change record's `manage:<name>#<id>` are
     unchanged.
   - **What a misused approval costs.** Someone can register an agent
     under the name of one the operator uses, with a redirect URI of
     their own, and send an admin a link to the approval page. The page
     names the redirect's host first and ticks nothing. An admin who
     approves anyway hands them a token with the scopes they ticked, as
     pasting one into the wrong tool would. On a hub with the switch
     off, such a link does nothing.
   - **What stays out:** client ID metadata documents, where the hub
     would fetch a URL an outsider names (a later amendment can add them
     with that fetch's bounds); refresh tokens; the revocation endpoint
     (RFC 7009), since Settings revokes; remembering an approval;
     signing in to the control room with an outside identity provider;
     and OAuth for the loops' own `/mcp`. No tool or scope is added.
   - **The slices**, children of #1933. None starts before this item is
     accepted.
     1. hub: the switch and its address, the metadata, registration, the
        approval's API, the token endpoint, the 401's challenge and
        `frame-ancestors 'none'`. Its tier-2 test runs the whole flow
        with PKCE on both listeners, and each refusal above. It updates
        THREAT-MODEL.md.
     2. web: the switch in Settings, the approval page, and the token
        list's mark.
     3. a live run, after the first two ship: an agent that only signs
        in with OAuth, ChatGPT first, lists its tools on a hub reached
        through its cloud listener. It takes the operator's accounts, so
        it is his. Three things this item rests on are checked only
        here: that the agent takes an approval page on another address
        than the issuer, on plain `http`; that it registers as this
        item says; and that it signs in again when its token ends, with
        no refresh token. A run that fails on any of them reopens this
        item before the guide is written.
     4. docs: the management-tokens guide gains connecting an agent
        that signs in.

     #1933 closes when the guide ships.

## Alternatives considered

- **Scoping the operator token.** It stays the owner's credential for
  the CLI and automation (ADR-0048 item 6), and scoping it would break
  them. A second credential leaves the master key as it is.
- **The agent calls the operator API with its token.** The scope would
  then be a list of routes checked on every request, and every new
  route would have to remember to refuse it. A server holding only the
  three tools can't be widened by forgetting a check.
- **Sealing the token under the hub key** (ADR-0046) instead of hashing
  it. Sealing keeps a value the hub can read back. The hub never needs
  to, so a hash is the smaller exposure.
- **The cloud listener alone.** A local agent would then need the cloud
  listener on and a public address to reach the hub it runs next to.
- **An agent resumes any paused loop.** It is simpler, but a stolen
  token could then undo a pause a person made on purpose, such as one
  stopping a runaway spend. The operator chose the narrower resume.
- **No end date unless one is set at mint**, as the operator token has
  none. A forgotten token on a cloud environment would then live as long
  as the environment. The operator chose a 90-day default.
- **A scope chosen at mint in 1.0.** With one scope there is nothing to
  choose. The field comes with the first tool that needs one.
- **One scope for every tool (added 2026-12-16, #1907).** It is
  simpler, but every agent would then hold what a token with
  `configure` and `credentials` holds, which item 7 shows is close to
  the master key. Scopes let a watching agent hold `read` alone.
- **Reading a credential back (added 2026-12-16, #1907).** An agent
  could then check a value it set, but every value would be one read
  away from a stolen token. The operator chose write-only.
- **Bare loops through `create_loop` (added 2026-12-16, #1907).** A
  hub with no docker could then be set up by an agent, but a bare loop
  is the operator's own user, so the token would hold the whole hub.

- **A sign-in page on the cloud listener (added 2026-12-17, #1933).**
  The agent's address would then be enough, with no control-room
  address to record or publish. But it puts a password form on the
  internet, where only a credential was before, and the throttle per
  username (ADR-0048 item 5) is all that stands in front of it.
- **Short-lived access tokens with a refresh token (added 2026-12-17,
  #1933).** It is OAuth's usual shape, and a leaked access token would
  end sooner. But the refresh token would then be the long-lived
  bearer secret, held where the access token is, and the hub would keep
  a second kind of credential. One management token, bounded as a
  pasted one is, keeps a single thing to list and revoke.
- **Client ID metadata documents in the first cut (added 2026-12-17,
  #1933).** The specification prefers them to registration. They make
  the hub fetch a URL anyone can name, from wherever it runs, which
  needs bounds of its own. Registration that stores nothing covers the
  agents in #1933 without that fetch.
- **Minting at approval (added 2026-12-17, #1933).** An approval whose
  code is never exchanged would then leave a token nobody holds in the
  list. Minting at the exchange leaves nothing.

## Consequences

- An operator's agent can watch the fleet and pause or resume a loop
  without the master key. A leaked management token pauses loops until it is
  revoked or ends, and does nothing else.
- The hub has a third kind of bearer token, beside the operator token
  and loop tokens. Each listener's auth names which kinds it takes.
- The cloud listener serves one more path. Its "nothing else" rule
  (ADR-0056 item 4) gains `/manage/mcp`, which takes management tokens only.
- THREAT-MODEL.md gains the management token: what it reaches, and that a
  bare loop can read a local agent's copy.
- An agent can't edit a mission, rotate a token or touch users,
  connections or secrets until a later ADR scopes each.

**Amendment (2026-12-16, #1907):** once item 7's slices ship, the first
and last consequences above hold only for a token minted with `read` alone,
`run` alone, or both, or for a token minted before scopes. A token with
`configure` edits the missions of docker loops, and a token
with `credentials` sets and attaches secrets and moves loops into
teams. Together they reach every credential the hub holds,
and so does `configure` alone for the credentials loops already hold
(item 7). Neither touches a bare or cloud loop, so users, token
rotation and the claude.ai account stay out under every scope.

**Amendment (2026-12-17, #1933):** once item 8's slices ship, an
operator can give an agent a management token without pasting one: the
agent signs in, an admin approves it in the control room, and the token
it gets is listed and revoked like any other. While item 8's switch is
on, the cloud listener serves four more paths, none of which gives a
caller without an approval more than where to start, and its metadata
names the control room's address.

To approve an agent, the operator needs a browser that can open their
control room. The agent may be hosted anywhere, but the approval page is
the control room's own, so on a hub whose control room is reached only
on that machine or a home network, the approval works from there and
fails from a phone away from it.

**Amendment (2026-12-25, #1898):** item 7's `update_loop` also sets a
loop's fixed wake times (ADR-0026), and `get_loop` returns them.
`create_loop` doesn't take them.

**Amendment (2027-01-01, #2096):** `get_loop` returns a loop's containment,
and no tool sets it (ADR-0077).
