import { describe, it, expect } from 'vitest'
import { toEntries } from './timeline'
import type { LoopEvent } from './api'

let nextId = 0

function ev(type: string, session: string, payload: unknown, subtype = ''): LoopEvent {
  nextId += 1
  return {
    id: nextId,
    loop_id: 'iris',
    session_id: session,
    turn_id: `t${nextId}`,
    ts: nextId,
    type,
    subtype,
    payload: JSON.stringify(payload),
  }
}

const result = (session: string, total: number, isError = false) =>
  ev('result', session, { total_cost_usd: total, duration_ms: 5, is_error: isError })

// A fresh spawn is stored under the id the hub minted for the session, and the
// CLI's init line may then replace it (`handleEvent` in internal/loop),
// leaving the results that follow under a different id from the spawn that
// opened them. The fixture spawns under 'minted' for that reason: keying the
// fresh-start allowance to the spawn's own session would find nothing.
const spawn = (resume: boolean, session = 'minted') => ev('spool', session, { pid: 1, resume }, 'proc_spawn')

// Costs are compared at the four decimals the footer prints: a difference of
// two floats carries a binary remainder (9.37 - 9.08 is 0.28999999999999915)
// that no reader can see and no assertion should turn on.
const costs = (events: LoopEvent[], hole?: { from: number; to: number }) =>
  toEntries(events, hole)
    .filter((e) => e.kind === 'result')
    .map((e) =>
      e.kind === 'result' ? [e.costUsd === null ? null : Number(e.costUsd.toFixed(4)), e.costBasis] : [],
    )

// A cloud turn's result, priced by the hub: its own estimate, or null.
const cloudResult = (session: string, cost: number | null) =>
  ev('result', session, { cost_estimated: true, turn_cost_usd: cost, duration_ms: 5 })

describe('toEntries result costs', () => {
  it("takes a cloud turn's estimate as its own cost, and null as unknown", () => {
    expect(costs([cloudResult('c1', 0.0421), cloudResult('c1', null), cloudResult('c1', 0.013)])).toEqual([
      [0.0421, 'estimate'],
      [null, 'estimate'],
      [0.013, 'estimate'],
    ])
  })

  it("leaves a session's reported total alone across an estimated turn", () => {
    expect(costs([spawn(false), result('s1', 0.1), cloudResult('s1', 0.05), result('s1', 0.25)])).toEqual([
      [0.1, 'turn'],
      [0.05, 'estimate'],
      [0.15, 'turn'],
    ])
  })

  // #195: the CLI's total_cost_usd is the session's running total under
  // --resume, so three twelve-cent turns used to read 0.12 / 0.24 / 0.37.
  it('prices each turn at its increment over the session total', () => {
    expect(costs([spawn(false), result('s1', 0.121), result('s1', 0.248), result('s1', 0.369)])).toEqual([
      [0.121, 'turn'],
      [0.127, 'turn'],
      [0.121, 'turn'],
    ])
  })

  // A total that did not grow means the turn spent nothing — an errored turn
  // repeats the previous figure — never that the loop earned money back.
  it('never reports a negative cost', () => {
    expect(costs([spawn(false), result('s1', 0.5), result('s1', 0.5, true)])).toEqual([
      [0.5, 'turn'],
      [0, 'turn'],
    ])
  })

  // Each session bills from zero, and sessions interleave in the window only
  // in the sense that a new one follows an old one; the old one's total must
  // not become the new one's baseline.
  it('starts a new session from zero', () => {
    expect(costs([spawn(false), result('s1', 9.08), spawn(false), result('s2', 0.29)])).toEqual([
      [9.08, 'turn'],
      [0.29, 'turn'],
    ])
  })

  // The window opens on the newest events: the oldest turn loaded for a
  // resumed session has no baseline in it. Reporting the running total and
  // saying so beats guessing a baseline that would misprice the turn.
  it('marks a turn whose session began before the window', () => {
    expect(costs([result('s1', 9.08), result('s1', 9.37)])).toEqual([
      [9.08, 'session'],
      [0.29, 'turn'],
    ])
  })

  // A resumed spawn does not open a session at zero — the total it carries on
  // reporting includes everything spent before the restart.
  it('does not treat a resumed spawn as a fresh session', () => {
    expect(costs([spawn(true), result('s1', 9.08), result('s1', 9.37)])).toEqual([
      [9.08, 'session'],
      [0.29, 'turn'],
    ])
  })

  // The fresh-spawn allowance belongs to the session that spawn opened, not
  // to whichever session reports next: after it is spent the window is back
  // to having no baseline.
  it('spends the fresh-spawn allowance on one session only', () => {
    expect(costs([spawn(false), result('s1', 0.4), result('s2', 5.0), result('s2', 5.5)])).toEqual([
      [0.4, 'turn'],
      [5.0, 'session'],
      [0.5, 'turn'],
    ])
  })
})

// A hole is the stretch the window jumped over: events the page was never
// handed, between two it holds (LoopDetail's `record.hole`). Evidence read
// across one is evidence about turns that are missing, not about this turn.
describe('toEntries result costs across a hole', () => {
  it('does not spend the fresh-spawn allowance across the hole', () => {
    const opened = spawn(false)
    const turn = result('s1', 0.37)
    // Without the hole this is the session's first turn and 0.37 is its own
    // cost; with it, turns fell between the spawn and this one and 0.37 is
    // what they and this one cost together.
    expect(costs([opened, turn], { from: opened.id, to: turn.id })).toEqual([[0.37, 'session']])
  })

  it('does not subtract a baseline read across the hole', () => {
    const before = result('s1', 1.0)
    const after = result('s1', 9.0)
    expect(costs([before, after], { from: before.id, to: after.id })).toEqual([
      [1.0, 'session'],
      [9.0, 'session'],
    ])
  })

  it('trusts a baseline that lies on its own side of the hole', () => {
    const opened = spawn(false)
    const first = result('s1', 0.4)
    const second = result('s1', 0.9)
    expect(costs([opened, first, second], { from: second.id, to: second.id + 100 })).toEqual([
      [0.4, 'turn'],
      [0.5, 'turn'],
    ])
  })
})

describe('toEntries dropped batch', () => {
  const notes = (events: LoopEvent[]) =>
    toEntries(events)
      .filter((e) => e.kind === 'note')
      .map((e) => (e.kind === 'note' ? e.text : ''))

  // The one sign a message was given up on, so it must not render as nothing.
  it('says the message was dropped and not delivered', () => {
    const one = ev('spool', 's1', { envelopes: 1, attempts: 3 }, 'batch_dropped')
    const two = ev('spool', 's1', { envelopes: 2, attempts: 3 }, 'batch_dropped')
    expect(notes([one, two])).toEqual([
      "message dropped after the loop's process died 3 times running it; not delivered",
      "messages dropped after the loop's process died 3 times running them; not delivered",
    ])
  })
})

// A Rulo hub types the engine's own events rulo, and the history a hub kept
// from before the rename has them typed spool: the timeline reads both alike.
describe('toEntries engine events under either name', () => {
  const retype = (events: LoopEvent[], type: string) =>
    events.map((e) => (e.type === 'spool' ? { ...e, type } : e))
  it('shows events typed rulo as it shows those typed spool', () => {
    const history = [
      spawn(false),
      result('s1', 0.5),
      ev('spool', 's1', { envelopes: 1, attempts: 3 }, 'batch_dropped'),
      spawn(true, 's1'),
      result('s1', 0.75),
    ]
    const old = toEntries(history)
    expect(old.some((e) => e.kind === 'note')).toBe(true)
    expect(toEntries(retype(history, 'rulo'))).toEqual(old)
  })
  it('reads a history that holds both names as one', () => {
    const mixed = [
      spawn(false),
      result('s1', 0.5),
      { ...ev('spool', 's1', { envelopes: 1, attempts: 3 }, 'batch_dropped'), type: 'rulo' },
    ]
    expect(toEntries(mixed)).toEqual(toEntries(retype(mixed, 'spool')))
  })
})

describe('toEntries model notes', () => {
  const notes = (events: LoopEvent[]) =>
    toEntries(events)
      .filter((e) => e.kind === 'note')
      .map((e) => (e.kind === 'note' ? e.text : ''))

  // #289: without its copy a spool subtype renders nothing, and a loop that
  // stopped taking turns would show no reason in its own timeline.
  it('says a refused model holds the loop', () => {
    const refused = ev('spool', 's1', { model: 'claude-nosuch-1', detail: 'x' }, 'model_unrecognized')
    expect(notes([refused])).toEqual([
      'model claude-nosuch-1 not recognized; the loop holds until its model is changed',
    ])
  })

  it('names the default when the refused model is the default', () => {
    const refused = ev('spool', 's1', { model: '', detail: 'x' }, 'model_unrecognized')
    expect(notes([refused])).toEqual([
      'the default model not recognized; the loop holds until its model is changed',
    ])
  })

  it('says a turn on a replaced model runs again on the new one', () => {
    const retry = ev('spool', 's1', { model: 'haiku', refused: 'claude-nosuch-1' }, 'model_retry')
    const toDefault = ev('spool', 's1', { model: '', refused: 'claude-nosuch-1' }, 'model_retry')
    expect(notes([retry, toDefault])).toEqual([
      'model claude-nosuch-1 was replaced mid-turn; retrying on haiku',
      'model claude-nosuch-1 was replaced mid-turn; retrying on the default',
    ])
  })

  it('says an edit that releases a held loop checks the new model', () => {
    const release = ev('spool', 's1', { model: 'haiku' }, 'model_retry')
    const toDefault = ev('spool', 's1', { model: '' }, 'model_retry')
    expect(notes([release, toDefault])).toEqual([
      'model changed to haiku; checking it with a turn now',
      'model changed to the default; checking it with a turn now',
    ])
  })
})

describe('toEntries background wakes', () => {
  const notified = (payload: unknown) => ev('system', 's', payload, 'task_notification')
  const envelope = (text: string, trigger: string) => ev('envelope', 's', { text, trigger })
  const inbound = (events: LoopEvent[]) =>
    toEntries(events)
      .filter((e) => e.kind === 'inbound')
      .map((e) => (e.kind === 'inbound' ? [e.who, e.body, e.trigger] : []))

  it("shows a command's exit as what woke the loop, above its reply", () => {
    const events = [
      notified({
        task_id: 'b1',
        status: 'completed',
        summary: 'Background command "sleep 20" completed (exit code 0)',
      }),
      ev('assistant', 's', { message: { content: [{ type: 'text', text: 'It finished.' }] } }),
    ]
    expect(toEntries(events).map((e) => e.kind)).toEqual(['inbound', 'assistant'])
    expect(inbound(events)).toEqual([
      ['background command', 'Background command "sleep 20" completed (exit code 0)', 'background'],
    ])
  })

  it('says the status when the CLI gave no summary', () => {
    expect(inbound([notified({ task_id: 'b1', status: 'failed' })])).toEqual([
      ['background command', 'A background command failed.', 'background'],
    ])
    expect(inbound([notified({ task_id: 'b1' })])).toEqual([
      ['background command', 'A background command exited.', 'background'],
    ])
  })

  it('shows both a message and an exit taken into one turn', () => {
    expect(
      inbound([
        envelope('[message from enes via web · control_room]\n\nhow is it going?', 'message'),
        notified({
          task_id: 'b1',
          status: 'completed',
          summary: 'Background command "make test" completed (exit code 0)',
        }),
      ]),
    ).toEqual([
      ['message from enes via web · control_room', 'how is it going?', 'message'],
      ['background command', 'Background command "make test" completed (exit code 0)', 'background'],
    ])
  })

  it('keeps the rest of system out of the conversation', () => {
    expect(
      toEntries([
        ev('system', 's', { tasks: [] }, 'background_tasks_changed'),
        ev('system', 's', { session_id: 's' }, 'init'),
      ]),
    ).toEqual([])
  })
})
