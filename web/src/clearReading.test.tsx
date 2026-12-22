import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { api, type LoginPlanUsage, type PlanUsages, type Role } from './api'
import { CapBanners, PlanUsageStrip } from './components/PlanUsage'
import { RingDetails } from './components/LoginRings'

// Reading is out of date (#1871): beside a login's reading, for those who
// may use Resume now, so a plan reset before its window ended stops
// capping on the old reading (#1870).

const now = Date.now()
const until = now + 41 * 60_000
const login = (name: string, over: Partial<LoginPlanUsage> = {}): LoginPlanUsage => ({
  name,
  five_hour: { used_percent: 62, resets_at: until, cap_percent: 90 },
  seven_day: { used_percent: 34, resets_at: now + 86_400_000, cap_percent: 90 },
  as_of: now - 3 * 60_000,
  cap: null,
  ...over,
})
const capped = { cap: { windows: ['seven_day' as const], until } }
// What a clear leaves (#1870): no windows, no cap, and the reason.
const cleared = {
  five_hour: null,
  seven_day: null,
  unknown: 'the reading was marked out of date; the next one replaces it',
}

function render(role: Role, node: React.ReactNode, usages?: PlanUsages) {
  const client = new QueryClient()
  if (usages) client.setQueryData(['plan-usage'], usages)
  client.setQueryData(['session'], { name: 'robin', role, must_change_password: false, via: 'password' })
  client.setQueryData(['loops'], [])
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MemoryRouter>{node}</MemoryRouter>
    </QueryClientProvider>,
  )
}

const banners = (role: Role, usages: PlanUsages, idle?: boolean) =>
  render(role, <CapBanners usages={usages} now={now} idle={idle} />)
const offered = (html: string) => html.match(/>Reading is out of date</g)?.length ?? 0

describe('Reading is out of date in a cap banner', () => {
  it("sits beside Resume now in the fleet's banner", () => {
    const html = banners('admin', { logins: [login('default', capped)] })
    expect(html).toContain('Fleet capped.')
    expect(html).toMatch(/class="cap-actions">.*Reading is out of date.*Resume now/)
  })
  it('names the login it forgets, with several logins', () => {
    const html = banners('admin', { logins: [login('default'), login('ada', capped)] }, true)
    expect(html).toContain('aria-label="Reading is out of date: forget ada&#x27;s plan usage reading"')
  })
  it('is not offered to a member, who cannot use Resume now either', () => {
    const html = banners('member', { logins: [login('default', capped)] })
    expect(html).toContain('Fleet capped.')
    expect(offered(html)).toBe(0)
  })
})

describe('Reading is out of date on the Settings lines', () => {
  it('is offered on a line whose login has a reading, though no cap holds', () => {
    const html = banners('admin', { logins: [login('default')] }, true)
    expect(html).toContain('Not capped')
    expect(offered(html)).toBe(1)
  })
  it('is not offered on a login whose usage is unknown, as after a clear', () => {
    const html = banners('admin', { logins: [login('default'), login('robin', cleared)] }, true)
    expect(html).toContain('robin · ')
    expect(html).not.toContain('forget robin')
    expect(html).toContain('forget default')
  })
  it('is gone with the cap banner and Resume now once the reading is cleared', () => {
    const html = banners('admin', { logins: [login('default', cleared)] })
    expect(html).not.toContain('Fleet capped.')
    expect(html).not.toContain('Resume now')
    expect(offered(html)).toBe(0)
  })
})

// A one-login Fleet's strip (#1998): an early reset leaves the old reading
// whether or not it capped the fleet, so the control is there while it runs.
describe("Reading is out of date on a one-login Fleet's strip", () => {
  const strip = (role: Role, usages: PlanUsages) => render(role, <PlanUsageStrip spentToday={0} />, usages)
  const icon = (html: string) =>
    html.match(/aria-label="Reading is out of date: forget the plan usage reading"/g)?.length ?? 0
  it('is a refresh icon after the windows while the fleet runs', () => {
    const html = strip('admin', { logins: [login('default')] })
    expect(html).toMatch(/7-day.*<span class="plan-clear"><span><button class="panel-action"/)
    expect(icon(html)).toBe(1)
  })
  it('leaves it to the cap banner when the fleet is capped', () => {
    const html = strip('admin', { logins: [login('default', capped)] })
    expect(html).not.toContain('plan-clear')
    expect(icon(html)).toBe(0)
  })
  it('is not offered once the reading is unknown, nor to a member', () => {
    expect(icon(strip('admin', { logins: [login('default', cleared)] }))).toBe(0)
    expect(icon(strip('member', { logins: [login('default')] }))).toBe(0)
  })
})

describe("Reading is out of date in a ring's details", () => {
  const ring = (l: LoginPlanUsage) =>
    render(
      'admin',
      <RingDetails
        login={l}
        cloud={undefined}
        now={now}
        sleeps={[]}
        clearReading={(name) => <span data-clear={name} />}
      />,
    )
  it('sits at the foot of the details of a login with a reading, capped or not', () => {
    expect(ring(login('ada'))).toContain(
      '<div class="login-ring-row login-ring-clear-row"><span data-clear="ada">',
    )
    expect(ring(login('ada', capped))).toContain('data-clear="ada"')
  })
  it('is not drawn for a login whose usage is unknown', () => {
    expect(ring(login('ada', cleared))).not.toContain('data-clear')
  })
})

afterEach(() => vi.unstubAllGlobals())

describe('the clear request', () => {
  it("posts the login's name to the clear route and answers with the plan read", async () => {
    const after: PlanUsages = { logins: [login('ada', cleared)] }
    const fetch = vi.fn(async () => new Response(JSON.stringify(after), { status: 200 }))
    vi.stubGlobal('fetch', fetch)
    expect(await api.clearPlanUsage('ada')).toEqual(after)
    expect(fetch).toHaveBeenCalledWith(
      '/api/plan-usage/clear',
      expect.objectContaining({ method: 'POST', body: JSON.stringify({ claude_login: 'ada' }) }),
    )
  })
  it('sends no body for the default on a hub with one login', async () => {
    const fetch = vi.fn(async () => new Response(JSON.stringify({ logins: [] }), { status: 200 }))
    vi.stubGlobal('fetch', fetch)
    await api.clearPlanUsage()
    expect(fetch).toHaveBeenCalledWith('/api/plan-usage/clear', expect.objectContaining({ body: undefined }))
  })
})
