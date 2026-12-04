import { describe, expect, it } from 'vitest'
import type { LoginPlanUsage, PlanUsage } from './api'
import {
  capFields,
  capReach,
  cloudOnlyLogins,
  cloudReading,
  liveReading,
  capGate,
  capIdleStatus,
  cappedLogins,
  capWake,
  defaultUsage,
  capReason,
  capValue,
  loginUsage,
  loopPlanCapped,
  readingFrom,
  ringName,
  usageLogins,
  usedText,
  fullTitle,
} from './planCap'

const now = Date.UTC(2026, 9, 9, 12, 0)
const minutes = (m: number) => now + m * 60000

const usage = (over: Partial<PlanUsage> = {}): PlanUsage => ({
  five_hour: { used_percent: 93.4, resets_at: minutes(41), cap_percent: 90 },
  seven_day: { used_percent: 72, resets_at: minutes(3 * 24 * 60), cap_percent: 90 },
  as_of: minutes(-3),
  ...over,
})

describe('capReason', () => {
  it('names the window over its threshold and when it resets', () => {
    expect(capReason(usage({ cap: { windows: ['five_hour'], until: minutes(41) } }), now)).toBe(
      'The 5-hour window is at 93%, over its 90% threshold. Loops sleep until it resets in 41m; messages wait in their inboxes.',
    )
  })

  it('says a window at or past 100% is full', () => {
    const full = usage({
      five_hour: { used_percent: 109, resets_at: minutes(41), cap_percent: 90 },
      cap: { windows: ['five_hour'], until: minutes(41) },
    })
    expect(capReason(full, now)).toBe(
      'The 5-hour window is full, over its 90% threshold. Loops sleep until it resets in 41m; messages wait in their inboxes.',
    )
  })

  it('waits for the later reset when both windows are over', () => {
    const both = usage({
      seven_day: { used_percent: 95, resets_at: minutes(90), cap_percent: 90 },
      cap: { windows: ['five_hour', 'seven_day'], until: minutes(90) },
    })
    expect(capReason(both, now)).toBe(
      'The 5-hour window is at 93%, over its 90% threshold and the 7-day window is at 95%, over its 90% threshold. Loops sleep until the later one resets in 1h 30m; messages wait in their inboxes.',
    )
  })

  it('says nothing while nothing is capped', () => {
    expect(capReason(usage(), now)).toBeUndefined()
    expect(capReason(usage({ cap: null }), now)).toBeUndefined()
    expect(capReason(undefined, now)).toBeUndefined()
  })
})

describe('capReason for one login of several', () => {
  const capped = usage({ cap: { windows: ['five_hour'], until: minutes(41) } })
  it('names the loops on the login that sleep', () => {
    expect(capReason(capped, now, ['scout', 'gardener', 'scribe'])).toBe(
      'The 5-hour window is at 93%, over its 90% threshold. scout, gardener and scribe sleep until it resets in 41m; messages wait in their inboxes.',
    )
    expect(capReason(capped, now, ['scout'])).toContain('. scout sleeps until it resets in 41m;')
  })

  it('says alone which loops sleep and when they wake, for a ring', () => {
    expect(capWake(capped.cap!, now, ['scout', 'gardener'])).toBe(
      'scout and gardener sleep until it resets in 41m; messages wait in their inboxes.',
    )
  })

  it('says when no loop runs on the login', () => {
    expect(capReason(capped, now, [])).toContain('. No loop runs on it; one moved to it sleeps until')
  })
})

describe("a loop's login cap", () => {
  const cap = { windows: ['five_hour' as const], until: minutes(41) }
  const several = {
    logins: [
      { name: 'default', ...usage() },
      { name: 'ada', ...usage({ cap }) },
    ],
  }

  it("reads the loop's own login, the default for a bare or cloud loop", () => {
    expect(loopPlanCapped(several, { claude_login: 'ada' })).toBe(true)
    expect(loopPlanCapped(several, { claude_login: '' })).toBe(false)
    expect(loopPlanCapped(several, { claude_login: 'robin' })).toBe(false)
  })

  it('reads the default from its entry in logins', () => {
    const one = { logins: [{ name: 'default', ...usage({ cap }) }] }
    expect(defaultUsage(one)).toBe(one.logins[0])
    expect(loginUsage(one, 'default')).toBe(one.logins[0])
    expect(loopPlanCapped(one, { claude_login: '' })).toBe(true)
    expect(defaultUsage(undefined)).toBeUndefined()
  })

  it('lists the capped logins of several, and the default of a hub with one', () => {
    expect(cappedLogins(several).map((login) => login.name)).toEqual(['ada'])
    expect(cappedLogins({ logins: [{ name: 'default', ...usage() }] })).toEqual([])
    expect(
      cappedLogins({ logins: [{ name: 'default', ...usage({ cap }) }] }).map((login) => login.name),
    ).toEqual(['default'])
    expect(cappedLogins(undefined)).toEqual([])
  })
})

describe('capIdleStatus', () => {
  it('says where usage stands', () => {
    expect(capIdleStatus(usage(), now)).toBe('Not capped: 5-hour at 93%, 7-day at 72%.')
    const full = usage({ five_hour: { used_percent: 109, resets_at: minutes(41) } })
    expect(capIdleStatus(full, now)).toBe('Not capped: 5-hour full, 7-day at 72%.')
    const almost = usage({ five_hour: { used_percent: 99.6, resets_at: minutes(41) } })
    expect(capIdleStatus(almost, now)).toBe('Not capped: 5-hour at 99%, 7-day at 72%.')
  })

  it('says a Resume now is holding, until when', () => {
    expect(capIdleStatus(usage({ resumed_until: minutes(41) }), now)).toBe(
      'Resumed: the cap holds off until the window resets in 41m.',
    )
    // a hold whose reset has passed is no hold
    expect(capIdleStatus(usage({ resumed_until: minutes(-1) }), now)).toMatch(/^Not capped/)
  })

  it('says the cap cannot fire on unknown usage, which is how it fails open', () => {
    expect(capIdleStatus({ five_hour: null, seven_day: null, unknown: 'no loop has reported' }, now)).toBe(
      'Usage is unknown, so the cap cannot fire.',
    )
  })

  it('says nothing while the read is loading, rather than calling usage unknown', () => {
    expect(capIdleStatus(undefined, now)).toBeUndefined()
  })
})

describe('the threshold fields', () => {
  it('show an off cap as an empty field', () => {
    expect(capFields(90, 0)).toEqual({ fiveHour: '90', sevenDay: '' })
  })

  it('send an empty field as 0, which is off, and refuse what is not a whole number', () => {
    expect(capValue('')).toBe(0)
    expect(capValue(' 85 ')).toBe(85)
    expect(capValue('8.5')).toBeUndefined()
    expect(capValue('ninety')).toBeUndefined()
  })

  it('save only a change the server can be sent', () => {
    const stored = capFields(90, 90)
    expect(capGate(stored, null).sendable).toBe(false)
    expect(capGate(stored, { fiveHour: '90', sevenDay: '90' }).changed).toBe(false)
    expect(capGate(stored, { fiveHour: '', sevenDay: '90' }).sendable).toBe(true)
    expect(capGate(stored, { fiveHour: '80%', sevenDay: '90' }).sendable).toBe(false)
  })
})

describe('usageLogins', () => {
  const line = (name: string) => ({ ...usage(), name })
  it('gives a ring a login on a hub with more than one', () => {
    const logins = [line('default'), line('ada')]
    expect(usageLogins({ logins })).toEqual(logins)
  })
  it('leaves the strip as it was with one login', () => {
    expect(usageLogins({ logins: [line('default')] })).toBeUndefined()
    expect(usageLogins(undefined)).toBeUndefined()
  })
})

describe('ringName', () => {
  it('keeps a name that fits the ring and cuts a longer one short', () => {
    expect(ringName('default')).toBe('default')
    expect(ringName('research')).toBe('research')
    expect(ringName('research-team')).toBe('researc…')
  })
})

describe('cloudOnlyLogins', () => {
  it('names a login whose loops all run in the cloud', () => {
    const loops = [
      { runtime: 'cloud', claude_login: '' },
      { runtime: 'docker', claude_login: 'work' },
    ]
    expect([...cloudOnlyLogins(loops)]).toEqual(['default'])
  })

  it('leaves a login with a bare or docker loop beside its cloud ones', () => {
    const loops = [
      { runtime: 'cloud', claude_login: '' },
      { runtime: 'bare', claude_login: '' },
    ]
    expect(cloudOnlyLogins(loops).size).toBe(0)
  })

  it('names none before the loops load, or with no loop at all', () => {
    expect(cloudOnlyLogins(undefined).size).toBe(0)
    expect(cloudOnlyLogins([]).size).toBe(0)
  })
})

const login = (name: string, usage: Partial<LoginPlanUsage> = {}): LoginPlanUsage => ({
  name,
  five_hour: null,
  seven_day: null,
  ...usage,
})
const live = { five_hour: { used_percent: 93, resets_at: 1 } }

describe('liveReading', () => {
  it('counts a window not yet reset, or a cap holding', () => {
    expect(liveReading(login('default', live))).toBe(true)
    expect(liveReading(login('default', { cap: { windows: ['seven_day'], until: 1 } }))).toBe(true)
  })

  it('leaves no reading, an unknown one, and windows past their reset', () => {
    expect(liveReading(undefined)).toBe(false)
    expect(liveReading(login('default'))).toBe(false)
    expect(liveReading(login('default', { ...live, unknown: 'none yet' }))).toBe(false)
    expect(liveReading(login('default', { five_hour: { used_percent: 0, reset: true } }))).toBe(false)
  })
})

describe('cloudReading', () => {
  it('is pending for a cloud-only login with nothing live', () => {
    expect(cloudReading(undefined, true)).toBe('pending')
    expect(cloudReading(login('default'), true)).toBe('pending')
    expect(cloudReading(login('default', { five_hour: { used_percent: 0, reset: true } }), true)).toBe(
      'pending',
    )
  })

  // #1738: once the hub reads a cloud-only login (#1285), its figures update
  // like any other's, so no line says they won't.
  it('reads a cloud-only login with a live reading as any other', () => {
    expect(cloudReading(login('default', { ...live, source: 'usage_command' }), true)).toBeUndefined()
    expect(cloudReading(login('default', live), true)).toBeUndefined()
  })

  it('leaves a login that runs a bare or docker loop alone', () => {
    expect(cloudReading(login('default'), false)).toBeUndefined()
  })
})

describe('readingFrom', () => {
  it("names the hub's read after a cloud turn, and nothing for a stream's", () => {
    expect(readingFrom(login('default', { ...live, source: 'usage_command' }))).toBe(
      "read by the hub after a cloud loop's turn",
    )
    expect(readingFrom(login('default', { ...live, source: 'stream' }))).toBeUndefined()
    expect(readingFrom(undefined)).toBeUndefined()
  })
})

describe('capReach', () => {
  it('says nothing until the logins are read', () => {
    expect(capReach(undefined, new Set())).toBeUndefined()
  })

  it('names every login when none is waiting on a cloud turn', () => {
    expect(capReach([login('default'), login('work')], new Set())).toBe(
      'The cap acts on every login here (default and work).',
    )
    expect(capReach([login('default')], new Set())).toBe('The cap acts on the login here (default).')
  })

  it('names a cloud-only login with nothing live as not yet among them', () => {
    expect(capReach([login('default'), login('work')], new Set(['default']))).toBe(
      "The cap acts on work. Not yet on default, which runs only cloud loops: the hub reads its usage after a cloud loop's turn.",
    )
  })

  it('says it acts on none yet when the only login is cloud-only with nothing live', () => {
    expect(capReach([login('default')], new Set(['default']))).toBe(
      "The cap acts on no login here yet: default runs only cloud loops, and the hub reads its usage after a cloud loop's turn.",
    )
  })

  it('counts a cloud-only login with a live reading among them', () => {
    expect(
      capReach([login('default', { ...live, source: 'usage_command' }), login('work')], new Set(['default'])),
    ).toBe('The cap acts on every login here (default and work).')
  })
})

// Claude reports a full window past 100: the plan refuses new requests at
// 100, and use already under way still counts (#1834).
describe('usedText', () => {
  it('says the percent below 100 and full from 100 on', () => {
    expect(usedText(0)).toBe('0%')
    expect(usedText(99)).toBe('99%')
    // a cloud login's /usage reads with decimals: short of 100 is not full,
    // nor does it round up to 100%
    expect(usedText(99.6)).toBe('99%')
    expect(usedText(93.4)).toBe('93%')
    expect(usedText(100)).toBe('full')
    expect(usedText(109)).toBe('full')
  })

  it('titles only a full window, with its exact figure', () => {
    expect(fullTitle(99.6)).toBeUndefined()
    expect(fullTitle(100)).toBe('100%')
    expect(fullTitle(109.4)).toBe('109%')
  })
})
