# Rulo — Quality Baselines & Gates

*Living document (ADR-0013). Numbers here are contracts: tests assert them, PRs that
break them don't merge. Change a number via ADR, not by editing it quietly.*

## Philosophy

- **The orchestrator must be negligible.** Awake loops are dominated by their `claude`
  processes (~100–200MB each); Rulo's own overhead — CPU, RAM, latency — should be
  lost in their noise.
- **Crash-only.** `kill -9` at any moment must lose no accepted work; recovery is a
  normal boot, not a special mode.
- **Boring beats clever.** Optimizations need a failing baseline test first.

## Scale envelope (local edition)

Design and test target: **100 defined loops, 15 concurrently awake**, 10 control-room
clients. This covers a solo power user and a small team's org server (L5). Hosted
scale arrives via runner extraction (ADR-0004), not by inflating this envelope.

## Performance baselines

| Metric | Baseline |
|---|---|
| Idle CPU (all loops asleep) | ~0% — no busy polling anywhere (long-poll + timers only) |
| Idle RSS at full envelope (orchestrator only) | < 100 MB |
| Wake overhead: inbound message → stdin write (excl. claude startup) | p95 < 500 ms |
| Boot recovery at full envelope (orphans, dangling turns, overdue ticks) | < 3 s |
| Control-room API response (localhost) | p95 < 100 ms — except the routes that wait on a container lifecycle operation: the four workstation power endpoints (`POST /api/loops/{name}/workstation/{restart,poweroff,poweron,recreate}`), with `recreate` on a cold image the worst case (ADR-0021), and the three that rotate a loop (`POST /api/loops/{name}/rotate`, `POST /api/loops/{name}/rehome`, and a `PATCH /api/loops/{name}` that changes the mission), which wake a sleeping loop to ask it — and a wake starts its workstation |
| SSE fan-out | 10 clients, no visible lag |
| UI initial load (localhost) | < 1 s |
| Events retention | raw claude events pruned after 30 days (configurable); messages/turns kept forever; stream deltas never stored |
| Attachment retention | files kept 30 days, then removed; the attachment row stays (ADR-0037) |

The perf smoke (`TestPerfSmokeAtTheScaleEnvelope` in `itest/perf_test.go`, #4)
asserts the first four rows against fakeclaude. It builds the envelope, 100
loops with 15 held awake, and measures the hub process, from `/proc`: idle CPU
counts the subprocesses it has reaped, and leaves out the claude processes
still running, which are the loops' cost.
Idle CPU and RSS are sampled once the fleet has settled. Wake overhead is
sampled over three bursts of 15 asleep loops messaged at once, as a message
to every loop in a channel wakes them. Boot recovery is measured after
a `kill -9` with every awake loop mid-turn and every tick overdue. It runs in
about 10s, so it is an ordinary tier-2 test that runs on every `itest` run,
not a separate step anyone has to remember. Its budgets are the table's
numbers, set as constants at the top of the file. Measured on its first runs
(2026-09-30, local, three runs):

| Metric | Measured | Budget |
|---|---|---|
| Idle CPU at the envelope | 0.00% of one core over 5s | < 1% |
| Idle RSS at the envelope | 70–75 MB | < 100 MB |
| Wake overhead, bursts of 15 | p50 21–27 ms, p95 56–92 ms | p95 < 500 ms |
| Boot recovery after a `kill -9` | 65–80 ms | < 3 s |

The first run found the wake baseline broken: a burst's p95 was 551 ms until
the store stopped waiting on an fsync per commit (ADR-0035).

The same phases run on docker workstations in
`TestPerfSmokeOnDockerWorkstations` (`itest/perf_docker_test.go`, #445). The
test stands up a hundred workstations, so it takes minutes and a daemon whose
address pools hold a hundred networks ([Run it as a service](https://rulo.sh/run-a-hub/service/)). It runs from
`make perf-docker` and the `perf` workflow, weekly on main and on dispatch,
never on a PR. ci-health posts a failed run on main to the pinned issue. It
skips under `make itest`. The hub runs at the default 45s liveness
interval, and the idle window is 95s so that it spans two sweeps. The reaped
subprocesses that idle CPU counts are, on docker, the sweep's
docker CLI calls. The test also logs what the baselines leave out, the
workstations' own cost. Measured on its first run (2026-10-25, ubuntu-26.04
runner, docker 29.4.2,
[run 40225841142](https://github.com/enes-alatas/spool/actions/runs/40225841142)):

| Metric | Measured | Budget |
|---|---|---|
| Idle CPU at the envelope | 0.07% of one core over 95s, plus 0.18% in its docker CLI calls | < 1% |
| Idle RSS at the envelope | 38 MB | < 100 MB |
| Wake overhead, bursts of 15 | p50 1.54 s, **p95 1.91 s** (#1133) | p95 < 500 ms |
| Boot recovery after a `kill -9` | **6.5 s** (#1134) | < 3 s |
| An asleep workstation | 0.5 MB, 0.00% CPU | — |
| An awake workstation, between turns | 2.3 MB, 0.00% CPU, running fakeclaude: claude itself is the loop's cost | — |
| The daemon's containerd shim, per workstation | 11.7 MB RSS (1.2 GB for 101 containers) | — |

The two misses are serial docker CLI calls: every wake checks the egress wall
under one runtime-wide lock before it starts, and the boot reaps every
workstation in turn. Each is a bug against the baseline, not a new budget for
docker. Both are fixed, below, and the `perf` workflow now runs weekly
(#1135).

The wake miss is fixed (#1133). A burst shares the reads its wakes make alike,
and a wake makes its reads side by side. A workstation running on its loop
network has that network left unread, and claude's exec writes the MCP config
itself. A warm wake used to make nine docker CLI calls, one after another,
before claude's exec. It now makes one of its own, plus the burst's shared
reads. Bursts of 15 measured p50 172–302 ms and p95 308–428 ms over three
runs (2026-10-26,
[40256584704](https://github.com/enes-alatas/spool/actions/runs/40256584704),
[40256589744](https://github.com/enes-alatas/spool/actions/runs/40256589744),
[40256594588](https://github.com/enes-alatas/spool/actions/runs/40256594588)).

The boot miss is fixed (#1134). The boot used to make two docker CLI calls
for each of the hundred workstations, one loop after another: an inspect,
then a `pkill` exec into each running one. It now reaps up to 16 loops side
by side. A docker reap execs `pkill` only where the store recorded a claude
running, with no inspect before it, so the envelope's boot makes 15 calls,
one per awake loop. Running the reaps side by side alone measured 3.1–3.9 s.
The CLI calls cost CPU on a 2-vCPU runner, so the fix had to make fewer of
them. Boot recovery measured 1.44–2.08 s over three runs (2026-10-26,
[40337307322](https://github.com/enes-alatas/spool/actions/runs/40337307322),
[40337313480](https://github.com/enes-alatas/spool/actions/runs/40337313480),
[40337318451](https://github.com/enes-alatas/spool/actions/runs/40337318451)).

Workstation liveness polling honours the idle-CPU baseline by construction: the
docker runtime answers per-loop `Health` reads from a short-TTL cache filled by
one batched `docker ps` sweep, so the fleet costs one subprocess per cache
window regardless of loop count (ADR-0018).

## Reliability baselines

- Accepted inbound messages are persisted **before** the surface is acked (e.g.
  Telegram offset advance) — asserted in tier 2.
- SIGTERM drains: in-flight turns finish (bounded), then processes close cleanly.
  The surfaces then stop and fail every send they still held, before the store
  closes (ADR-0036).
- Crash-only covers the process, not the machine. The store commits to its WAL
  without waiting on an fsync (`synchronous=NORMAL`, ADR-0035), so a killed or
  crashed hub loses nothing it committed. A machine that crashes or loses power
  can lose the commits since the last checkpoint, never the database's
  consistency.
- Every recovery behavior (orphan pid cleanup, dangling-turn interruption, overdue-tick
  jitter, session-lost preamble) has a tier-2 test.

## Security baselines

- Listener binds localhost by default; exposing is an explicit operator act.
  One stated exception (ADR-0039): with no `--mcp-listen`, a docker hub's loop
  listener binds the docker bridge's gateway, which the network is not routed
  to by default: beyond this machine and its containers, a same-link host
  reaches it only by routing the bridge subnet through this machine, and a
  host firewall can drop that.
- Secrets (bot tokens, connection creds) never appear in API responses, **logs** or
  stored transcripts. This is enforced, not remembered: `internal/redact` holds every
  secret value Rulo knows and every log line, store write and JSON/SSE response
  passes through it (#150). Its reach is Rulo's own secrets — the operator's Claude
  token, each loop's bot and hub-MCP tokens, every connection's secret, the operator
  token and the hub key — and it matches them
  literally and in their base64, hex and percent-encoded forms. A credential a loop
  invents, or one disguised past those, is outside it; ADR-0045 states the whole
  posture.
- Message bodies are logged at debug level only — loops carry private team chatter.
- `govulncheck` gates CI on a change to Go, and `npm audit --omit=dev
  --audit-level=high` on a change to `web/package-lock.json` (#737).
- **Advisories, the same day** (#737). The `advisories` workflow scans `main`
  daily: govulncheck (the standard library and toolchain included, which
  Dependabot does not watch) and npm audit of the control room's runtime
  dependencies. Each new advisory Rulo's code calls, or the room ships,
  becomes one `chore` issue, filed once (`scripts/advisories.sh`); only an
  issue the workflow or a maintainer wrote counts as the filing (#1457).
  Dependabot alerts are read alongside it. The routine, each the day it
  appears:
  1. The chore issue is triaged and placed like any other.
  2. A PR the same day: the Dependabot PR where one exists, adopted and
     reviewed like any PR; otherwise the bump by hand, `go get
     <module>@<fixed>` or the `toolchain` line, or `npm update` / an
     `overrides` entry in `web/`.
  3. Whether the advisory makes Rulo exploitable is assessed in private and
     goes to the operator directly. The issue and the PR say what is bumped,
     never how it would be reached.
  A scan that cannot run (the database unreachable, a report that isn't
  one) fails the workflow, and `ci-health` posts it to the pinned issue.
- **A newer Claude Code, the same week** (#1454). The `claude-code-watch`
  workflow reads Anthropic's apt repo every Monday. When it serves a newer
  CLI than `docker/workstation/claude-code.version`, it files one `chore`
  issue with the bump checklist (`scripts/claude-code-watch.sh`), once per
  version, and only issues the workflow or a maintainer wrote count. The
  bump is a reviewed PR after a loop has run the new CLI, and it ships in
  the next release. A check that cannot run fails the workflow, and
  `ci-health` posts it to the pinned issue.
- **No telemetry, ever.** The binary never phones home. This is a product promise.
  An operator's own Langfuse, opt-in and self-hosted, isn't that: loops'
  traces go to a host the operator set, and nowhere else (ADR-0064).
- `bypassPermissions` containment story is documented per SandboxRuntime.
- **The threat model stays current** (#780). A PR that changes what a
  boundary holds, or doesn't, updates that boundary's section of
  `docs/THREAT-MODEL.md` in the same PR. When a gate's credential
  changes, it updates SECURITY.md's trust model too. A reviewer holds the
  PR to it as to a doc of record: SECURITY.md went stale once by being
  left out (#778).

## Maintainability & extensibility gates

**CI (mechanical, blocking):**
- `gofmt`, `go vet` (also as darwin, since macOS is supported and CI runs on
  Linux), `golangci-lint`; `eslint`, `prettier`; build incl. web.
- Test tiers 1 + 2 (CONVENTIONS.md), Go and web both — `make test`, `make itest`,
  and `npm test` in the web steps of `checks`. The docker workstation suites in tier 2
  run against a real daemon: CI runners always have one; locally they skip
  with a notice when none is reachable. They run in series with each other and
  beside the rest of tier 2, which runs `ITEST_PARALLEL` (4) tests at a time
  (#182).
- **A red Go test step names its failures on the job page** (#839): a step
  of tier 1 or tier 2 that fails is followed by `scripts/test-failures.sh`,
  which annotates each failed test with its first message, each panic (a
  timeout with the tests it caught running) and each build error, at most
  10 per step. That is how anyone without the job log, a loop included,
  finds a flaky test. `scripts/test-failures-test.sh` keeps it honest under
  the workflow rules step.
- **Every other red gate says why on the job page too** (#1373): a script
  gate or self-test step runs as `bash scripts/gate-annotate.sh <name> --
  <command>`, which on failure adds one `::error` annotation with the last
  15 lines the command printed, unless the command printed its own. A new
  gate step uses the wrapper; `scripts/gate-annotate-test.sh` covers it.
  Steps that run the base branch's script in a job holding a write token
  (pr-guards' label step) stay as they are.
- **The browser smoke** (`make ui-smoke`, a step of `checks`, #356): a tier-1 web
  gate that opens the room as it ships. `make build` is served by `bin/rulo` on
  a hub `cmd/uifixture` seeded (`scripts/fixture-hub.sh`), and headless Chromium
  walks it: login, Fleet, a channel's chat, a loop page with no "Loading…"
  left, Rules, Settings, the old Access address landing on Settings → Users
  and access, the Activity route, the global stream's connection, and last
  the walk's writes: a team made from Fleet's List popup, which turns the
  page to its cards (#1484), then a loop dragged into it, one moved there
  from its Move to… menu with the focus left on its circle, and one whose
  move the hub is made to refuse, which stays put (#1485). Each check is a
  text or role query, never pixels. A failure keeps the Playwright trace
  as the `smoke-trace` artifact.
  It runs on a change to `web/`, `cmd/uifixture/` or `scripts/fixture-hub.sh`.
  On its first CI run it took 47s: 6s to build, 35s to install Chromium, 6s to
  walk.
- **Workflow rules** (`checks` job, `scripts/workflow-lint.sh`): every
  workflow with a trigger other than `pull_request`/`push` declares a
  `workflow_dispatch`; no job runs `actions/checkout` under an effective
  grant missing `contents: read`; no workflow interpolates an event body,
  `env:` included; every workflow but `ci`, `pr-guards` and `ci-health`
  appears in the sentinel's `workflows:` list; a job whose `run:` calls
  `gh` against the actions, issues or pulls API names that scope in its
  effective grant; every `uses:` names an action by full commit SHA (a
  local `./` action excepted, a `docker://` image by digest), since a tag
  can be moved to new code that runs with the job's token; and a file the
  parser cannot read is a finding, never a pass. One rule per incident
  (#203, #207, #209, #210, #220, #707), stdlib shell. Dependabot keeps the
  pins current with one grouped `ci:` PR a week, and the workstation image's
  base digest with a `chore:` PR (`.github/dependabot.yml`, #767).
- **A one-half feat names its other half** (`pr-guards`, #634): a `feat` PR
  that changes `internal/` but not `web/`, or the reverse, fails its
  `other-half` check without an `Other half:` line in its body
  (CONVENTIONS.md). Its own workflow, because `ci` does not re-run on a body
  edit, and adding `edited` there would cancel a running itest each time.
  `scripts/other-half-test.sh` keeps the refusals honest under the workflow
  rules step.
- **A security-sensitive PR is labelled** (`pr-guards`, #742): a PR that
  changes a path in `.github/security-review-paths` gets
  `needs-security-review`, and its merge request waits for the security
  review (CONVENTIONS.md). The job never fails a PR for matching; it is red
  only when it cannot decide. The list and matcher come from the base branch,
  so a PR cannot drop itself from the list, and
  `scripts/security-paths-test.sh` checks the list against the PRs that
  needed it (#741 first) under the workflow rules step.
- **A fork PR runs with less** (ADR-0031): a pull request from a fork gets a
  read-only `GITHUB_TOKEN` and no secrets, so `issue-guards` and `ci-health`
  cannot do their work on one — both answer by writing to the board, which a
  read-only token refuses. What still gates a fork PR is `ci` itself: the
  `changes`, `checks` and `itest` jobs run as they do for anyone. So for a
  contribution from outside, the redaction guard is a reviewer reading the
  diff, and it is the reviewer who is the mechanism rather than the workflow.
  One workflow does act on a fork PR, on `pull_request_target`:
  `community-pr` labels it `community` and `needs-security-review` and posts
  a fixed comment, running only the base branch's code (ADR-0069).
  workflow-lint rule 7 holds any `pull_request_target` workflow to that.
  GitHub blocks that event on a public repository unless an Actions
  policy allows it (since 2026-12-02). The repository's policy
  `community-pr` allows `pull_request_target` and `workflow_dispatch` for
  `.github/workflows/community-pr.yml` only, set by the operator on
  2026-12-03. It lives in Settings, not in git: renaming that file, or
  adding another `pull_request_target` workflow, needs the policy changed
  too, or its runs end in `startup_failure`.
  And `community-stale`, on a schedule, marks an outside PR that waits on
  its author `stale` after 7 quiet days and closes it after 7 more, with
  fixed comments and nothing of the PR's text (#1690, CONTRIBUTING.md).
- **Failures of non-PR workflows are reported** (`ci-health`, #210): a run
  of any workflow but `ci` that does not conclude `success`, `cancelled`,
  `skipped`, `neutral` or `stale` posts to the pinned "CI health" issue
  (#216) with its conclusion, run link and head SHA — so a timed-out run and
  one that never started are reported, and so is a conclusion GitHub adds
  later. A successful run does not start the job at all (#232): the sentinel
  woke for every success to conclude there was nothing to say, and that was
  a billed minute each time. Not a gate — nothing blocks on it —
  but the sweep triages a new comment the tick it appears (CONVENTIONS.md).
- **Architecture tests**: a hand-rolled Go test walks the import graph and fails on:
  adapters importing each other; hub packages importing adapter internals; a seam
  importing anything but its own protocol (its implementations included);
  non-plain-data types crossing the Runner seam. Stdlib-only, lives in the repo.
- `govulncheck`.

**What runs where.** Three checks report on a pull request, and branch
protection (#1) requires all three:

- `changes` — which parts of the tree the event touched. It reports a check
  because the other two are `needs: changes`, and a job whose dependency
  failed is *skipped*, which counts as passed (see below). Requiring it is
  what stops a broken filter from producing a green PR that ran nothing.
- `checks` — tier 1 + lint + govulncheck, web, the secret scans, the
  workflow rules, the skills gate (ADR-0065).
- `itest` — tier 2, and before it the docker runtime's suite with its
  workstations under gVisor (`make itest-gvisor`, #2099). The job installs
  the gVisor version `ci.yml` pins and names it in the run's summary.

`race` (#1269) runs tier 1 under Go's race detector (`make race`) on a pull
request that sets the tier-1 filter, in parallel with `checks`. It needs a C
compiler, which CI's runner has and a loop's workstation may not. It is
informational for now: branch protection does not list it, and the merge
queue's call skips it. Listing it there is the operator's setting, once it
has run green on PRs for a while.

`other-half` (the `pr-guards` workflow, #634) reports on every PR as well. It
blocks a merge only once branch protection lists it, which is the operator's
setting.

They are three rather than six because GitHub bills a started job a whole
minute however little it does (#181, #232). While the repo was private that
came out of a capped allowance. It has been public since 2026-09-21, so the
minutes are free, but a job is still runner time and wall time on every PR.
Inside `checks`, each area keeps its own path filter as a step condition;
`itest` is filtered at job level, so it is skipped outright when nothing it
covers changed.

`checks` runs even when `changes` failed, so a broken filter cannot silence
the secret scans — before the fold they were the one job with no `needs:`.
The rest of that job then fails fast rather than reading an empty filter and
deciding each area has nothing to do. The mapping:

| touched | tier 1 + lint + govulncheck | tier 2 (itest) | web | browser smoke | workflows | skills | docs site |
|---|---|---|---|---|---|---|---|
| `cmd/`, `internal/`, `itest/`, `go.mod`, `go.sum`, `Makefile` | yes | yes | no | only `cmd/uifixture/` | no | no | no |
| `web/` | no | no | yes | yes | no | no | no |
| `scripts/` | no | no | no | only `scripts/fixture-hub.sh` | yes | only `scripts/skill-tier1-gate.sh` | only `scripts/site-*` |
| `.claude/skills/` | no | no | no | no | no | yes | no |
| `site/` | no | no | no | no | no | no | yes |
| `docs/`, `README`, anything else | no | no | no | no | no | no | no |
| `.github/workflows/` | yes | yes | yes | yes | yes | only `ci.yml` | only `ci.yml` and `site.yml` |

The secret scans are in no row: they run on every pull request whatever it
touched, because a credential can be added to any file.

A change to `ci.yml` runs everything: the gates must prove themselves
under the gates they are changing. A change to another workflow runs all
but the skills gate, whose ~1 GB image only `ci.yml` pins, and, but for
`site.yml`, the docs site's build. The docs site column is its build with
the Hugo `site/hugo.pin` names, checked by SHA-256, and
`scripts/site-origins.sh` failing on any load from another origin in the
output, then `scripts/site-pages-test.sh` building both trees Pages serves
as `site.yml` builds them (ADR-0071), and `scripts/site-stubs-test.sh`
checking the redirect stubs that send links from before the site moved to
the same page (ADR-0074).

`itest` is also skipped when the exact content it covers already passed it
on the same PR (#314). A green run leaves an Actions cache marker keyed on
one hash of the covered tree — `cmd/`, `internal/`, `itest/`, `docker/`,
`.github/workflows/`, `go.mod`, `go.sum`, `Makefile`, `.golangci.yml` — as
it stands in the PR merged into its base; the next run hashes the same and,
on a hit, skips with a job-summary line naming the marker it trusted. A
reworded commit, a docs-only fold or a rebase onto a main that moved only
outside those paths re-proves nothing, so it runs nothing; any covered byte
changed is a new key and a full run. A PR reads markers of its own runs and
of `main`, never another PR's. Markers evict after seven days unused, which
costs a re-run.

A push to `main` runs tier 1 only — `itest` is skipped there, not just
filtered. Rebase-merge (ADR-0016) lands commits a PR already proved green,
so re-running tier 2 re-proves nothing unless the base moved. That case is
closed by the merge queue (ADR-0054, #819): its required `queue` check runs
these gates on the PR rebased onto the `main` it lands on, in place of
branch protection's "require branches to be up to date". The tier-1 steps
on `main` stay the smoke that would catch a mechanical mismerge.

**"CI green" therefore means**: every check reported success or `skipped`,
and every check whose paths the change touched actually executed. A
docs-only PR is green on a `checks` job that ran the secret scans and
nothing else, and a skipped `itest` — the intended answer, not a gate that
was evaded. A skipped job is a reported conclusion, which branch protection
counts as passed; a workflow skipped at file level would instead leave its
check pending forever, which is why the filtering happens inside the
workflow and not in its `paths:`.

**CI (informational, never blocking):**
- Diff coverage of changed lines, in the `checks` job's summary on every PR
  (`scripts/diff-coverage.sh`, #2): of the Go statements the PR adds or edits
  outside test files, how many ran under tier 1, partly or not at all, and the
  line ranges to look at, per file. Tier 1 only, so a line only `itest`
  reaches reads as not run. Reviewer judgment + the tier-2-test-required
  convention carry the real weight; no numeric gate to Goodhart.

**Review (human):**
- A PR touching an event-driven workflow links a green dispatched run from its
  branch in Verification (CONVENTIONS.md "Proving an event-driven workflow").
  This one cannot be mechanical: PR CI cannot fire an issue or schedule event,
  so the run is evidence only a person can go and produce. The reviewer checks
  the link the way they check CI.
- Seam interface changes and new shipped dependencies cite an ADR in the PR
  description; a dev-only dependency is argued there without one, after the
  same interview (CONVENTIONS.md "Dependencies").
- Envelope/prompt format changes are `feat` and update the tier-2 fixtures.
- **fakeclaude fidelity** (ADR-0009, #168): `cmd/fakeclaude/FIDELITY.md`
  lists every CLI behaviour the fake models, each marked verified (the real
  build, the date, where it was observed), partly, or assumed. A PR that adds
  or changes a fake behaviour adds or updates its line. A PR whose engine
  change rests on an assumed or partly line runs the tier-3 check first, after
  asking, because it spends the operator's plan tokens. A green tier-2 row is
  only as strict as the fake, and #162 had two rows green on a behaviour the
  real CLI does not have.
- A PR that changes rendered layout attaches its `make ui-align` report
  (CONVENTIONS.md, Web, #1549) and says which offsets are meant. The
  reviewer reads the report against those words. It is not a CI gate, as
  some offsets are put in on purpose and a gate would fail them.
- Loop-authored PRs stay under ~400 changed lines; bigger work is split.
- Behavior changes update the relevant living doc in the same PR.
- A PR that removes, renames or re-routes a flow updates the copy describing
  it, or links the other seam's issue in its body (CONVENTIONS.md "Definition
  of done", #793).

## Observability baseline

- All logging via `log/slog`: component-tagged key-value, JSON output behind a flag,
  levels used honestly (info = state changes, debug = mechanics). Loops debugging
  Rulo read these logs — write them for that reader.
- `/api/health` is liveness only (`{"ok":true}`): it answers anyone who can reach
  the port, so facts about the hub are served behind the credential, in
  `GET /api/settings` (ADR-0013 amendment, #258).
- Metrics endpoint (Prometheus): parking lot until the service era.
