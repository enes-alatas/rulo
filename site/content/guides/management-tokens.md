---
title: Management tokens
description: "The credential your own agent holds to look after the hub through the management MCP, in place of the operator token."
weight: 6
---

A *management token* is the credential an operator's own agent holds to look
after the hub, in place of the operator token. It opens only
the management MCP, below. An admin mints, lists and revokes them in
Settings → Management tokens, or over the API:

- `POST /api/management-tokens` with
  `{"name": "watcher", "scopes": ["read", "run"]}` mints one and answers
  with it once, as plain text. A token's scopes decide which tools it
  sees, below; name at least one, and they can't change later. Copy it
  then: the hub keeps only its hash and can't show it again. It ends in
  90 days; send `"expires_at"` as a Unix time in milliseconds for another
  end, or `0` for none.
- `GET /api/management-tokens` lists them by name, owner, scopes, when
  each was made, when it ends and when it was last used, never by value.
  A token minted before scopes lists none, with `minted_before_scopes`.
- `DELETE /api/management-tokens/<id>` revokes one at once: its owner may,
  even once no longer an admin, and so may any admin. Removing a user
  revokes the tokens they minted.

The operator API refuses a management token on every route (401): it is not
a second operator token.

A token starts `rulo_manage_`. One minted before the rename to Rulo starts
`spool_manage_` and keeps working until 1.1, so an agent set up on an
older hub carries on as it is.

## Pointing an agent at the hub

The management MCP is `/manage/mcp`, streamable HTTP, with the token as a
bearer. It offers a token only the tools its scopes open.

An agent on the hub's own machine, such as Claude Code in a terminal,
uses the operator listener:

```sh
claude mcp add --transport http rulo-manage http://127.0.0.1:8080/manage/mcp \
  --header "Authorization: Bearer rulo_manage_…"
```

An agent in a Claude Code cloud session uses the cloud listener's public
address instead, `https://<your address>/manage/mcp`, with the cloud
listener on (see Cloud loops). The loop listener doesn't serve it.

A token revoked or past its end is refused at the agent's next call. A
bare loop can read a token a local agent keeps in your files, as it can
read the operator token (THREAT-MODEL.md).

## Connecting an agent that signs in

Some agents, such as ChatGPT, connect to an MCP server only by signing
in, with no place to paste a token. Such an agent gets a management
token by an admin's approval instead, and from then on it holds a
management token like any other.

### Switching it on

It is off until an admin switches it on, in Settings → Management
tokens → **Agents can sign in**. Switching it on records the control
room's address as your browser has it, and shows it to you first: an
agent sends you to that address to approve it, and anyone who can reach
the cloud listener can read it there. On a hub whose control room is on
loopback or a private network, the address is published, but nothing
outside your network can open it.

While it is off, the hub serves nothing an agent needs to sign in, so
the agent can't connect at all. If an agent that signs in won't
connect, check this switch first.

Switching it off refuses every sign-in from then on. Tokens agents
already got keep working until you revoke them or they end, as pasted
ones do. To move the control room's address, switch it off and on again
from the new one; agents registered before then sign in afresh.

### Connecting

Give the agent the management MCP's address, with sign-in (OAuth) as
its way in. Settings → Management tokens shows both addresses ready to
copy; a member's Settings shows them under *Management MCP*:

- an agent on the internet, such as ChatGPT, uses the cloud listener's
  public address, `https://<your address>/manage/mcp`, with the cloud
  listener on (see Cloud loops);
- an agent on the hub's own machine uses the operator listener,
  `http://127.0.0.1:8080/manage/mcp`.

The agent registers itself; there is no client id or secret to copy.
It then sends your browser to the control room to approve it, so
connect it from a browser on a machine that can open the control room,
signed in as an admin. A member is told only an admin approves.

### Approving

The page, *An agent asks for a management token*, leads with where the
token will go, the host the agent asked to have it sent to. The name
the agent gave itself comes after it: any agent can give itself any
name, so go by the host, and approve only an agent you have just
connected yourself.

- **Scopes:** none is ticked. The page lists the scopes the agent asked
  for, and it gets only what you tick, in the same scopes as at mint
  (below).
- **Name:** it starts as the agent's name, and you can change it.
- **End:** in 90 days, or never.

Approve sends your browser back to the agent, which then has its token.
Deny sends it back with nothing. Nothing is remembered: the agent's
next sign-in shows the page again.

### After it is connected

- The token is owned by the admin who approved it. The token list marks
  it as given by sign-in, naming the agent and the host it went to.
- There is no refresh token. When the token ends or you revoke it, the
  agent's next call is refused, and it asks you to sign it in again,
  which shows the approval page again.
- Revoke it in Settings → Management tokens, as any token. It is refused
  at the agent's next call.

## What each scope opens

### `read`

- `list_loops`: each loop's name, runtime, state, whether it is paused
  and whether `resume_loop` can resume it, its health (`ok`, `warning`
  or `failing`) and when its latest turn started.
- `get_loop`, by the loop's name: its runtime, containment, model,
  effort, pacing, wake range, fixed wake times, idle timeout, daily
  cap, Claude login and team; the connections it holds, by name and
  kind; and for Telegram and Slack whether it has a bot, with the bot's
  public name.
- `list_teams`: each team's name, description, home channel, Claude
  login and loops.
- `list_connections`: each connection's name and kind, the loop it is
  private to, if any, and the loops and teams that hold it. A revoked
  connection isn't listed.

No read carries a mission, a message, a connection's config or a secret.

### `run`

- `pause_loop` and `resume_loop`, by the loop's name, as the control
  room's Pause and Resume.

An agent resumes only a loop an agent paused. A person's pause, from the
control room or the API, stays theirs to lift, and an agent pausing it
again doesn't change whose it is.

### `configure`

Each tool acts as the control room's own create or edit does.

- `create_loop`, with a name and a mission and, if you like, the settings
  `update_loop` takes, except fixed wake times. It makes a docker loop
  on the hub's default image and limits, in no team, which takes its
  first turn at once. On a hub with no docker it is refused. Its owner
  is you, the user who minted the token; for a token minted with the
  operator token, which belongs to no user, it is the hub's earliest
  owner. The answer says which.
- `update_loop`, by the loop's name: its mission, model, effort, pacing,
  wake range, fixed wake times, idle timeout, daily cap or Claude login,
  never its runtime, image, limits or team. Fixed wake times are up to 10
  times of day the hub wakes the loop at, each with a time zone and, if
  you like, its weekdays; the list you give replaces the one it has. A
  new mission starts the loop on a fresh session at its next quiet
  boundary.
- `get_mission`, by the loop's name: the one tool that reads a mission.
- `create_team`, with a name, a description and a Claude login. Its home
  channel is made under the team's name.

### `credentials`

None of these answers with a value.

- `set_loop_bot`: give a docker loop its Telegram bot token, or its Slack
  app's two tokens, or none of them to detach its bot. It answers with
  the bot's public name.
- `set_loop_team`: move a docker loop into a team, or out of its team.
  In a team the loop holds every connection the team holds, which the
  answer names, reaches the team's egress hosts, runs on the team's
  Claude login when the team names one and the loop names none, and is
  in the team's home channel.
- `create_secret`: make an env-var secret (a name, the variable it sets
  and its value), shared, or private to a docker loop and attached to it.
- `set_secret`: give an env-var secret a new value. Every loop holding it
  starts a fresh session with it at its next quiet boundary.
- `attach_connection` and `detach_connection`: put any existing
  connection on a docker loop or a team, or take it off.

### Docker loops only

`configure` and `credentials` change docker loops only. Every tool that
names a loop refuses a bare loop, which runs as you and can read the
operator token, and a cloud loop, whose session reaches your claude.ai
account. `attach_connection` also refuses a team that holds a bare or a
cloud loop. `set_secret` refuses a secret one of them holds, since a
variable such as `NODE_OPTIONS` would run in that loop's process. `read`
and `run` cover every loop.

A token minted before scopes keeps `list_loops`, `pause_loop` and
`resume_loop`, and gains none that come later.

## Which scopes to give

| Scope | Give it to | If it is stolen, the holder can |
|---|---|---|
| `read` | an agent that reports on the fleet | see every loop's settings and health, and which connections, teams and bots exist, never a mission, a message or a secret |
| `run` | an agent that pauses a loop that misbehaves | pause any loop, and resume one an agent paused |
| `configure` | an agent you trust as yourself | rewrite a docker loop's mission and tell it what to do with everything it holds; make docker loops that spend your Claude plan |
| `credentials` | an agent you trust as yourself | put any connection or secret into a docker loop, swap a secret's value, and point a loop's chat at a bot it holds, where it reads what the loop says |

A token with `configure` and `credentials` reaches every credential the
hub holds. It is your equal in all but what stays with people, below.
Mint those two only for an agent you trust as yourself, and give `read`
and `run` to an agent you trust less.

Whatever the scope, revoke a token you think is out in Settings →
Management tokens. It is refused at the agent's next call.

## Credentials are written, never read back

No tool answers with a bot token, a secret, a loop token or a management
token. A read that stands for a credential says only whether one is set,
plus a bot's public name.

A value an agent writes still passes through the agent's own turn, as
the tool call's input:

- When the agent is a Rulo loop, the hub masks the value in that loop's
  stored turn once the call lands, a refused value included. Someone
  watching the loop live in the control room can see it during the call,
  and a backup made during the call can hold it.
- Wherever the agent runs, its own history and transcripts keep the
  input, outside the hub.

So prefer an agent that runs where you keep your other secrets.
`set_secret` keeps the old value masked, as a rotation from the control
room does.

## What stays with people

No scope opens these:

- users and roles, and a loop's owner;
- minting or revoking management tokens, and rotating the operator
  token or a loop's;
- deleting a loop or a team, killing a loop, sending it a message and
  waking it;
- bare and cloud loops, and custom images;
- creating an `mcp-server` or `github-app` connection (attaching one that
  exists is in);
- the hub's own settings: the egress allowlist, the cloud listener and
  address, plan guardrails, Langfuse, models and fleet rules;
- channels, chat rooms and allowed senders;
- conversations, turns and transcripts.

## Example: an agent sets up a loop in a team

With a token holding all four scopes, an agent can set up a triage loop
on Telegram. You make the bot with BotFather and hand the agent its
token:

1. `create_team` with `{"name": "support", "description": "answers the
   help desk"}`. The team's home channel, `support`, is made with it.
2. `create_loop` with `{"name": "triage", "mission": "…"}`. It makes a
   docker loop, in no team yet, which starts at once.
3. `set_loop_team` with `{"loop": "triage", "team": "support"}`. The
   loop is now in the `support` channel and holds what the team holds.
4. `create_secret` with `{"name": "triage-gh", "variable": "GH_TOKEN",
   "value": "…", "private_to": "triage"}`. The loop's next session has
   `GH_TOKEN`.
5. `set_loop_bot` with the bot's token. The answer names the bot.
6. `list_loops` and `get_loop` with `{"name": "triage"}` to check it is
   `ok`, in the team, with its secret and its bot.

The rest is yours, in the control room: who may message the bot, and
which chat carries the `support` channel.

## The change record

Each pause, resume, create, edit, attach and detach is on the loop's
change record as `manage:<token name>#<token id>`, and an edit names the
settings it changed, never their values.
