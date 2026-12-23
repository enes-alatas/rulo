import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router'
import { MutationObserver, QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { LoginPlanUsage } from './api'
import { PlanUsageStrip } from './components/PlanUsage'
import {
  clearReadingMutation,
  READING_WAIT_MS,
  replacedBy,
  replacedKey,
  type ReplacedReading,
} from './replacedReading'

// The refresh icon on a one-login strip (#2017): the old reading stands in,
// dimmed, and the icon spins until the next one arrives.

const now = Date.now()
const until = now + 41 * 60_000
const reading = (percent: number, over: Partial<LoginPlanUsage> = {}): LoginPlanUsage => ({
  name: 'default',
  five_hour: { used_percent: percent, resets_at: until, cap_percent: 90 },
  seven_day: { used_percent: 34, resets_at: now + 86_400_000, cap_percent: 90 },
  as_of: now - 3 * 60_000,
  cap: null,
  ...over,
})
const cleared: LoginPlanUsage = {
  name: 'default',
  five_hour: null,
  seven_day: null,
  unknown: 'the reading was marked out of date; the next one replaces it',
}

function strip(usage: LoginPlanUsage, replaced?: ReplacedReading) {
  const client = new QueryClient()
  client.setQueryData(['plan-usage'], { logins: [usage] })
  client.setQueryData(['session'], {
    name: 'robin',
    role: 'admin',
    must_change_password: false,
    via: 'password',
  })
  client.setQueryData(['loops'], [])
  if (replaced) client.setQueryData(replacedKey('default'), replaced)
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <PlanUsageStrip spentToday={0} />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe('a reading called out of date', () => {
  it('stays on the strip, dimmed, while the icon spins', () => {
    const html = strip(cleared, replacedBy(reading(71), now))
    expect(html).toContain('71%')
    expect(html.match(/plan-window replaced/g)).toHaveLength(2)
    expect(html).toContain('aria-busy="true"')
    expect(html).toContain('Waiting for the next plan usage reading')
    expect(html).not.toContain('unknown')
  })
  it('gives way to the next reading, and the spinning stops', () => {
    const html = strip(reading(6), replacedBy(reading(71), now))
    expect(html).toContain('6%')
    expect(html).not.toContain('71%')
    expect(html).not.toContain('replaced')
    expect(html).not.toContain('aria-busy="true"')
  })
  it('reads unknown once the wait is over', () => {
    const html = strip(cleared, replacedBy(reading(71), now - READING_WAIT_MS))
    expect(html).toContain('unknown')
    expect(html).not.toContain('71%')
    expect(html).not.toContain('aria-busy="true"')
  })
  it('caps nothing: the banner goes at once, though the old figures stay', () => {
    const capped = reading(95, { cap: { windows: ['five_hour'], until } })
    expect(strip(capped)).toContain('Fleet capped.')
    const html = strip(cleared, replacedBy(capped, now))
    expect(html).toContain('95%')
    expect(html).not.toContain('Fleet capped.')
  })
})

afterEach(() => vi.unstubAllGlobals())

describe('the press', () => {
  const press = async (answer: Response) => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => answer),
    )
    const client = new QueryClient()
    client.setQueryData(['plan-usage'], { logins: [reading(71)] })
    const button = new MutationObserver(client, clearReadingMutation(client))
    await button.mutate(undefined).catch(() => undefined)
    return { client, error: button.getCurrentResult().error }
  }
  it('keeps the old reading apart and takes the hub at its word', async () => {
    const { client } = await press(new Response(JSON.stringify({ logins: [cleared] }), { status: 200 }))
    expect(client.getQueryData(['plan-usage'])).toEqual({ logins: [cleared] })
    expect(
      client.getQueryData<ReplacedReading>(replacedKey('default'))?.reading.five_hour?.used_percent,
    ).toBe(71)
  })
  it('leaves the reading as it was when it fails, with the error to show', async () => {
    const { client, error } = await press(
      new Response(JSON.stringify({ error: 'store is closed' }), { status: 500 }),
    )
    expect(error?.message).toContain('store is closed')
    expect(client.getQueryData(['plan-usage'])).toEqual({ logins: [reading(71)] })
    expect(client.getQueryData(replacedKey('default'))).toBeUndefined()
  })
})
