# ADR-0047: Above the plan cap, every loop sleeps until the window resets

Date: 2026-10-09 · Status: accepted (operator decisions of 2026-10-08, recorded on #650) · Amended: 2026-10-22 (item 10: a loop's own daily USD cap, #652); 2026-11-18 (item 5: the plan's own limit holds a loop as a cap does, #1649); 2026-12-07 (item 3: the operator can say a reading is out of date, #1870); 2026-12-19 (item 7: a lift starts no turn for an empty inbox and lets its loops go an interval apart, #1982); 2026-12-20 (item 5: a refused turn is told once and moves no tick, #1977) · Relates to: ADR-0017, ADR-0022

## Context

Every loop runs on the operator's one Claude login, so the fleet draws on
one plan. Since #647 the hub keeps the plan's usage: how much of the
five-hour and the seven-day limit window is used, and when each resets.
A loop's claude process reports it in its stream's rate-limit event, and
`GET /api/plan-usage` serves it. Seeing the number does not protect the
plan. A fleet that spends a window to the end leaves the operator's own
Claude unusable until it resets.

The operator wants a guardrail: past a threshold, the fleet stops spending
until the window resets, and nothing is lost. Enes answered the eight
design questions on 2026-10-08 (#650).

The reading this rests on is undocumented: the CLI's `unifiedWindows` in its
`rate_limit_event`. A CLI release may drop or rename it, so the cap has to
survive the reading going away.

## Decision

1. **Two thresholds, one per window.** The settings
   `plan_cap_five_hour_percent` and `plan_cap_seven_day_percent` are each
   an integer from 0 to 100, and 0 turns that window's cap off. A window
   whose used share is at or above its threshold is *over*, and any window
   that is over caps the fleet.

2. **Both default to 90%.** The cap is on out of the box, with no setup.

3. **The measured value is the hub's plan usage, as last observed.** A
   window that has reset since the observation counts as unused. A window
   no observation has carried counts as unused too. The cap is checked
   whenever the hub's view of the cap can change: a new observation, a
   threshold change, a Resume now, and a reset.

   **Amendment (2026-10-22, #1052):** an observation comes from a loop's
   own stream, which is within that loop's reach (THREAT-MODEL), and the
   hub keeps one record for the whole fleet. So within a window that has
   not reset, an observation can only raise the usage, and none moves the
   reset. A window whose reset is already past, or further off than the
   window's span plus 15 minutes, is refused, as is a negative usage. One
   reading can then neither lift the fleet's cap nor hold it past its
   window; a loop can still cap the fleet each window it reports in
   (THREAT-MODEL).

   **Amendment (2026-12-07, #1870; operator decision of 2026-12-07): the
   operator can say a reading is out of date.**
   - **Why.** A plan's limit can be reset before its window ends; Anthropic
     reset the operator's seven-day limit by hand on 2026-12-07. The lower
     reading that follows looks like one a loop made up, so the rule above
     drops it, and the old reading caps its login's loops until the old
     reset.
   - **The control.** `POST /api/plan-usage/clear` takes the body Resume
     now takes, a `claude_login`, the default with none, needs the same
     role, and answers as it does. It clears that login's stored windows
     and ends its Resume now hold. Until its next observation the login's
     usage is unknown, which never caps (item 4), and `GET
     /api/plan-usage` gives the reason in `unknown`.
   - **The next reading.** The first observation made after the clear is
     the login's value, lower or not; one made before it is dropped. From
     then on the rule above holds again. A reset further off than the
     window's span plus 15 minutes is still refused.
   - **Where the trust comes from.** The signed-in operator, never a
     loop's stream: a loop can still raise its login's usage, and cannot
     lower it. A loop whose turn runs right after the clear can supply the
     first reading, and so set its login's usage for that window; it could
     already cap the login (THREAT-MODEL), and an operator who doubts the
     new reading clears it again.
   - **Not chosen:** the hub reading the usage for itself, outside any
     loop's reach. It would rest on an undocumented endpoint.

4. **Unknown usage never caps.** With no observation, or with every
   observed window reset, nothing is over. The Fleet page says the usage
   is unknown. If a CLI release stops reporting the windows, the cap fails
   open. It never fails closed, because a fleet that stops for a reading
   it cannot get has stopped for nothing.

5. **A cap is a sleep.** A capped loop takes no turns:
   - ticks are dropped, as they are for a paused loop;
   - messages wait in the stored inbox, and an operator's message waits too
     rather than waking the loop;
   - the workstation stays up, and the session is kept.

   The loop's state is `capped`, with `capped_until` saying when it wakes.
   Pause, a switched-off workstation, a refused model and a down workstation
   all outrank `capped`, since each is something the operator must undo
   for that loop. A loop in its turn when the cap takes hold stays `busy`
   until that turn finishes.

   **Amendment (2026-11-18, #1649, #1650; operator decision of 2026-11-18):
   the plan's own limit holds a loop as a cap does.**
   - **A turn the usage limit refuses holds its loop.** The refusal is
     read off the CLI's stream: a `rate_limit_event` with status
     `rejected`, or an assistant message with error `rate_limit`, and
     an errored result. The loop is then `capped`, as in this item, until
     the reset the event names; `capped_until` says when. The plan cap's
     thresholds don't enter into it, so it holds with the cap off too. It
     holds only the loop whose turn was refused.
   - **A refusal with no reset waits for the operator.** When the event
     names no reset, or one more than seven days and 15 minutes off (the
     plan's longest window with the slack a window's reset gets), no
     timer is set: a guessed retry would only be refused again, and only
     the operator can tell when the limit has reset. The loop opens the
     `usage_limit` problem (ADR-0053), which tells the owner to continue
     it once the limit has reset, and `capped_until` is 0.
   - **What lifts it.** The reset it named; for one with no reset,
     Acknowledge on its `usage_limit` problem; and for either, moving the
     loop to another Claude login, since the limit is the login's. A
     login whose limit is still spent refuses the next turn, which holds
     the loop again. Resume now doesn't lift it, and neither does a
     threshold the operator raises.
   - **Why.** A refused turn stays in the session: the CLI writes the
     turn's prompt to the session file before it calls the API. A loop
     that kept taking turns through the limit woke from it to every tick
     of the outage at once. Each tick came with its own
     standing-instructions note, stale by then.
   - **The refused work waits.** Its batch goes back to the front of the
     queue with its latest tick alone, as a refused login's does (#420).
     A standing-instructions note it carried is in the session already,
     so it counts as told. The turn after the reset gets a note only if
     the instructions changed while the loop was held, rendered as they
     stand when that turn runs.

   **Amendment (2026-12-20, #1977): a refused turn is told once, and
   moves no tick.**
   - **Why.** A loop held by the usage limit read the refused turn's tick
     twice after the reset, once from the session and once put back, and
     once per refusal when the limit refused it again. A refusal also
     rescheduled the loop's next tick at the interval from the refusal,
     cutting a longer ask short. On 2026-12-17 and 18 loops read seven
     ticks in one turn, six with the same stamp, each behind the same
     reaction note, and a `90m` ask came due after 53 minutes; both fit
     these causes.
   - **Only its messages wait.** The refused batch's ticks are not put
     back, contrary to this item's "with its latest tick alone"; the
     refused batch's tick the 2026-12-19 amendment under item 7 counts as
     missed is no longer put back to be dropped. Every note it carried
     counts as told, as the standing-instructions note already did: lost
     sends, reactions, votes and poll closes, ended background commands
     and a handoff note. All of them are in the session. The turn after
     the reset gets a note only for news since.
   - **The next tick stays put.** A refused turn asked for no wake, so the
     loop's next tick stays where its last turn put it.
   - **Unchanged:** the refused batch's messages still go back, though the
     session holds them too, as this item settled.

6. **It takes hold at the next quiet boundary.** The turn in flight
   finishes, and the next one does not start. That includes a rotation's
   handoff turn, which spends the plan like any other. Usage is observed
   during a turn, so the fleet can overshoot a threshold by the turns
   already running. No turn is killed part-way.

7. **The loops wake once every window that is over has reset.** That is the
   latest reset among those windows, called the cap's *until*. A loop woken
   at an earlier reset would be capped again by its first turn. Each loop
   then hears what waited in its inbox, or takes a tick if nothing did. The
   hub's own timer wakes them; the tick scheduler is unchanged.

   **Amendment (2026-12-19, #1982; the operator approved the direction on
   2026-12-18): a lift starts no turn for an empty inbox, and lets its
   loops go an interval apart.**
   - **Why.** Loops on one Claude login share its reset, so a lift let
     every loop it held take a turn at the same moment: 16 loops started
     16 turns together. After a hold of hours each turn's prompt cache has
     expired, so each re-read its whole context at full price. On
     2026-12-18 the operator's usage went from 90% to full as soon as the
     fleet was continued.
   - **Nothing waiting, no turn.** A loop the lift finds with nothing
     waiting takes no tick, contrary to this item and item 10. Its missed
     ticks were dropped, and it wakes at its next one, as if it had slept
     through the hold. A refused batch's tick, put back when the usage
     limit held the loop (item 5), counts as a missed tick too.
   - **The rest go an interval apart.** A loop the lift finds with messages
     waiting asks the hub for a slot. The first goes at once, and each
     next one 30 seconds after the slot before it. That is long enough for
     a first turn to report its plan usage, so a cap that turn crosses
     holds the next loop before it starts. The order is the order the
     loops reach the lift, which for loops sharing one reset is not
     promised.
   - **Until its slot the loop is still `capped`.** Its `capped_until` is
     the slot, its ticks are dropped and what it is told waits, as under
     item 5. A cap that takes hold again before the slot holds it as usual,
     and the next lift gives it a new slot.
   - **Every lift goes through it.** A reset, a raised threshold, Resume
     now, an out-of-date reading cleared, the day turning under a daily
     cap, and a loop moved off its login. One loop lifted alone finds the
     slots free and goes at once, unless another lift just let loops go.
   - **Except Continue.** The operator's Acknowledge on a loop's
     `usage_limit` problem (item 5) lets that one loop go at once.
   - **Not chosen:** ordering the loops by their oldest waiting message.
     It needs every loop's lift gathered before any goes, for a fairness
     no one asked for.

8. **The operator can lift the cap two ways.**
   - Raising a threshold, or setting it to 0, re-checks the cap, and the
     loops wake if nothing is over any more.
   - **Resume now** (`POST /api/plan-cap/resume`) holds the cap off until
     its current *until*, without changing the thresholds. The hold is
     stored, so it survives a restart. A window that goes over later and
     resets after the hold ends caps the fleet again. Resume now with
     nothing capped changes nothing.

   **Amendment (2026-11-19, #1651; the operator's ask of 2026-11-18):
   Cap again undoes a Resume now.**
   - **Cap again** (`POST /api/plan-cap/cap-again`) ends a login's stored
     Resume now hold. It takes the body Resume now takes, a
     `claude_login`, the default with none, and answers as it does.
   - The cap then holds again until its own *until*, as before the
     Resume now. Its loops are capped at their next quiet boundary, as in
     item 6, and no pause is recorded on them.
   - It applies only while a Resume now is what keeps the cap from
     holding: a window over its threshold and not yet reset, and a hold
     that lasts until it has. Otherwise it changes nothing, so a second
     press is harmless.
   - `GET /api/plan-usage` adds `resumed_cap` on each login, null or
     `{windows, until}`: the cap a Resume now holds off. It is not null
     exactly while Cap again applies, so the control room offers Cap
     again then. A login under its thresholds has a null `resumed_cap`,
     even while its `resumed_until` lasts.

9. **The API.**
   - `GET /api/plan-usage` adds `cap`, which is null or `{windows, until}`,
     and `resumed_until` while a hold lasts. Each window also carries its
     threshold as `cap_percent`.
   - `GET/PUT /api/settings` carries the two thresholds. In the PUT, null
     leaves a threshold alone, and the two are independent.
   - The loop view carries `capped_until`, which is 0 for a loop that is
     not capped.

10. **A loop's own daily USD cap (added 2026-10-22, #652).** One loop can
    be boxed in whatever the plan's usage, by a cap on what it spends in a
    day.
    - **The setting.** `daily_cap_usd` is on the loop. It is a number of
      dollars from 0 to 100,000, and 0 is no cap, the default. `POST
      /api/loops` and `PATCH /api/loops/{name}` take it.
    - **The measured value.** The loop's spend today is the sum of the
      `cost_usd` of its turns started since the hub's local day began.
      The day is the one the loop view's `cost_today_usd` sums. The
      actor reads the spend again after each turn that records a cost,
      and when the day turns. A spend it can't read caps nothing, as
      unknown plan usage doesn't (item 4).
    - **A cap is the same sleep.** At or over its cap, the loop sleeps
      at its next quiet boundary in the state `capped`, as items 5 and 6
      say. The cap caps only that loop.
    - **It wakes when the day turns,** at the first instant of the hub's
      next local day, or when the cap is raised or removed. Either way it
      hears what waited, or takes a tick if nothing did, as in item 7.
      Resume now lifts the plan cap only.
    - **Both caps can hold.** The loop wakes once neither does, and
      `capped_until` is the later of the two times. The loop view adds
      `daily_cap_reached`, true while the loop's own cap holds, so its
      page can say which cap it is under.
    - **A cloud loop's cap counts the estimate** (the operator's call,
      2026-10-22, to try it and see). Its `cost_usd` is the hub's
      estimate from token counts its own session reports, and the loop
      has a shell where that transcript is written (ADR-0059), so it can
      understate its spend. A turn on a model the hub's price table
      lacks has no cost and adds nothing to the day.
    - **It is a cost guard,** not a hard ceiling. The overshoot is the
      turn in flight, as in item 6. That turn's own cost is what crosses
      the cap, so a loop can end its day above it by that turn's cost.
      It stops a runaway loop, not one working against it: on bare and
      docker the figure is the CLI's own report, from a process within
      the loop's reach, and on cloud it is an estimate from a transcript
      the loop can write (THREAT-MODEL).

## Consequences

- A fresh hub caps itself at 90% of either window. An operator who wants
  no cap sets both thresholds to 0.
- The cap protects the plan from Spool, not from the operator. Their own
  Claude use counts towards the same windows, and the cap stops only the
  loops.
- The overshoot is bounded by the turns in flight. A fleet of many busy
  loops can still pass the threshold by several turns' worth.
- Per-loop budgets leave VISION's parking lot. The plan cap is the fleet
  half, and a per-loop USD cap is a later child of #646.
- If the undocumented field goes away, the cap goes quiet rather than
  wrong, and the Fleet page's unknown reading is the operator's only sign.
