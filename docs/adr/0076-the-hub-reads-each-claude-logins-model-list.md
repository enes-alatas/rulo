# ADR-0076: The hub reads each Claude login's model list from Anthropic

Date: 2026-12-22 · Status: accepted (the operator chose the source on 2026-12-22, on #2005, and accepted this ADR with both of item 6's answers on 2026-12-22, in a direct message to Terra, recorded on PR 2010) · Relates to: ADR-0033, ADR-0058, ADR-0059, ADR-0060

## Context

A hub learns of a new model only from a Rulo release. The dropdowns offer
the four family aliases, which the pinned Claude Code resolves (ADR-0033),
and the operator's custom entries. Any other id has to be typed in by
hand. The context window a loop's percentage is measured against comes
from a table in the release (`internal/loop/models.go`). A model that
table lacks shows its tokens with no percentage. The operator wants a new
model offered as soon as it exists (2026-12-22).

The measurement on #2002 (Claude Code 2.1.352, 2026-12-22) found:
- The CLI has no command that lists models. `-p /model` names the
  built-in aliases only, signed in or not, and the init event carries
  the one model in use.
- Anthropic's documented list, `GET /v1/models`, answers a claude.ai
  login's own token, with or without the OAuth beta header. Per model it
  gives the id, a display name, `max_input_tokens`, a `lifecycle` and,
  for a deprecated model, `retires_at`. It carries no price.
- The CLI's own account response (`/api/claude_cli/bootstrap`) also
  lists models, and marks the ones that need a newer CLI. It is
  undocumented.
- The list is what the account can reach, not what the pinned CLI can
  run. On 2026-12-22 it held Opus 5.6 and Sonnet 5.6, which need Claude
  Code 2.1.354.

The operator chose the documented list on 2026-12-22.

## Decision

1. **The hub reads `GET /v1/models` with each Claude login's own
   token.** The token is the one the hub already keeps for that login:
   the default's is the hub's Claude token (a sign-in, else the stored
   setup-token, ADR-0058); another login's is its sign-in (ADR-0060). The
   call goes to the API base the Claude proxy forwards to
   (`--cloud-api-base`), follows no redirect, and reads at most 1 MiB a
   page, four pages, 15 seconds a page. It is the one call the hub makes
   with a token to learn models. The CLI's undocumented account response
   is never read for this.

2. **The host CLI's own login is never read.** A bare loop runs on the
   login in the operator's `~/.claude` or Keychain, which the hub doesn't
   hold. Its dropdown offers the aliases and the custom entries, as
   before. Each login's entry says which login was read, `checked:
   "stored"`, in the login check's words (ADR-0044). Reading the host
   login would need an ADR of its own.

3. **When:** for each login, once its last good read is a day old,
   looked at hourly from the hub's start, so a read that fails is tried
   again within the hour. A login with no token is never sent to the
   API. An operator with a manage role can read a login now: `POST
   /api/models/read`, with `{"claude_login": name}`, or no body for the
   default.

4. **What is kept, and what isn't trusted.** Per login: the last good
   read's time and models, and a fixed code for why the newest read
   failed (`signed_out`, `refused` for a 401 or 403, `unreachable` for
   anything else). A failed read keeps the last good list. The API's
   answer text is never kept or shown; the log gets the status only. A
   model is kept only if:
   - its id is lowercase letters, digits and `._:@-`, starting with a
     letter or digit, at most 200 characters (no leading dash, no
     whitespace), and isn't already on the list;
   - it isn't retired, meaning deprecated with its `retires_at` passed.

   Its display name is made one plain line of at most 100 characters,
   or the id if nothing is left. Its window is kept only when it is
   between 1 and 100 million tokens, else unknown. A list keeps at most
   200 models. A list belongs to the login it was read for: one read
   for a removed login of the same name, or for another account than
   the one signed in now, reads as never read and gives no window. A
   login signed out since keeps its list.

5. **What the list changes.**
   - `GET /api/models` gains `read_daily` and `logins`: each login's
     name, `read_at`, `error`, `checked` and `models`, the default first.
     Each model has its `id`, `display_name`, `context_window` and
     `priced`. The dropdowns offer them (#2006).
   - A model the release's context table lacks takes its listed window,
     under its exact id, so its loop shows a percentage with no release.
     The table wins wherever it has the model.
   - **Prices never come from the list.** `priced` says whether the
     release's price table has the id; a model it lacks keeps an
     unknown cost (ADR-0059).
   - A listed model that needs a newer Claude Code than the hub pins is
     offered all the same. The CLI's own refusal reaches the operator,
     as a refused model does today.

6. **The operator can turn the lists off:** `PUT /api/settings` with
   `model_list_read_daily: false`. Off, the hub reads no list, by day or
   on request (`409 model_lists_off`), offers none, and takes no window
   from one. The lists already read are kept for when they are turned
   back on. They are on by default. The operator chose both on
   2026-12-22: the switch ships with 1.0, and the lists start on.

## Consequences

- **A new model is offered within a day of Anthropic listing it,** with
  its window, and without a release. Its cost stays unknown until a
  release prices it, and the room says so.
- **The hub sends a login's token to one more endpoint,** a documented
  read-only one on the same API the proxy already forwards to: at most
  hourly per login on its own, plus each read-now a manage-role operator
  asks for, which has no floor. THREAT-MODEL.md says so.
- **The list can offer a model the pinned CLI can't run yet.** The
  refusal comes at the loop's first turn, not in the dropdown. Reading
  the CLI's undocumented account response could mark those models; this
  ADR chooses not to.
- **The context table stays the release's.** A listed window can't
  overwrite one the table has, so a wrong or hostile list can't make a
  known model's percentage lie. It can set the window of a model the
  table lacks, which was unknown before.
- **Tier 2** drives a stand-in list: a read with the stored setup-token,
  a listed model's window on a loop's view, a retired model left out, a
  failed read keeping the list, and the switch turned off.
