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
bearer. It offers a token only the tools its scopes open:

- `read` opens `list_loops`: each loop's name, runtime, state, whether it
  is paused and whether `resume_loop` can resume it, its health (`ok`,
  `warning` or `failing`) and when its latest turn started. It also
  opens:
  - `get_loop`, by the loop's name: its runtime, model, effort, pacing,
    wake range, idle timeout, daily cap, Claude login and team; the
    connections it holds, by name and kind; and for Telegram and Slack
    whether it has a bot, with the bot's public name.
  - `list_teams`: each team's name, description, home channel, Claude
    login and loops.
  - `list_connections`: each connection's name and kind, the loop it is
    private to, if any, and the loops and teams that hold it. A revoked
    connection isn't listed.

  No read carries a mission, a message, a connection's config or a
  secret.
- `run` opens `pause_loop` and `resume_loop`, by the loop's name, as the
  control room's Pause and Resume. An agent resumes only a loop an agent
  paused: a person's pause, from the control room or the API, stays
  theirs to lift, and an agent pausing it again doesn't change whose it
  is.
- `configure` opens the tools that make and edit docker loops. Each acts
  as the control room's own create or edit does:
  - `create_loop`, with a name and a mission and, if you like, the
    settings `update_loop` takes. It makes a docker loop on the hub's
    default image and limits, in no team, which takes its first turn at
    once. On a hub with no docker it is refused. Its owner is you,
    wherever you have linked yourself to a sender the hub allows, and
    otherwise who a loop made in the control room gets; the answer
    says which.
  - `update_loop`, by the loop's name: its mission, model, effort,
    pacing, wake range, idle timeout, daily cap or Claude login, never
    its runtime, image, limits or team. A new mission starts the loop on
    a fresh session at its next quiet boundary.
  - `get_mission`, by the loop's name: the one tool that reads a
    mission.
  - `create_team`, with a name, a description and a Claude login. Its
    home channel is made under the team's name.

  `update_loop` and `get_mission` refuse a bare loop, which runs as you
  and can read the operator token, and a cloud loop, whose session
  reaches your claude.ai account. A token with `configure` reaches every
  credential a docker loop holds, since it can tell the loop what to do
  with them: mint it only for an agent you trust as yourself.
- `credentials` opens `set_loop_bot`: give a docker loop its Telegram bot
  token, or its Slack app's two tokens, or none of them to detach its
  bot. It answers with the bot's public name and never with a token, and
  it refuses a bare or a cloud loop. `create_secret` makes an env-var
  secret (a name, the variable it sets and its value), shared or private
  to a docker loop; `set_secret` gives one a new value; and
  `attach_connection` and `detach_connection` put any existing
  connection on a docker loop or a team, or take it off. A team that
  holds a bare or a cloud loop is refused, and so is a new value for a
  secret one of them holds. None of them answers with a value.
  `set_loop_team` moves a docker loop into a team by the team's name, or
  out of its team. In a team the loop is in the team's home channel,
  holds every connection the team holds, reaches its egress hosts and
  runs on its Claude login if it has one, so this is a credentials tool;
  it refuses a bare or a cloud loop too. Mint `credentials` only for an
  agent you trust as yourself.

A token minted before scopes keeps `list_loops`, `pause_loop` and
`resume_loop`, and gains none that come later.

Each pause, resume, create, edit, attach and detach is on the loop's
change record as `manage:<token name>#<token id>`, and an edit names the
settings it changed, never their values.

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
