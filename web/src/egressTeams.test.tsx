import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { api, ApiError, type EgressView } from './api'
import { scopeHosts } from './egress'
import { EgressDialog } from './components/EgressSection'

// A team's own extra hosts on Settings → Egress (#1765): the dialog takes a
// scope, All and each team, as the fleet rules page does (ADR-0066).
const view = (over: Partial<EgressView> = {}): EgressView => ({
  enforced: true,
  built_in: [{ reason: 'Claude', hosts: ['api.anthropic.com'] }],
  extra: ['index.crates.io'],
  changed_at: 1000,
  applied_at: 2000,
  teams: [
    { team: 'docs', extra: ['pkg.docs.example', '.registry.example.dev'], changed_at: 1500 },
    { team: 'release', extra: [] },
  ],
  teams_applied_at: 2000,
  ...over,
})

function renderDialog(data: EgressView, opensOn = '') {
  const client = new QueryClient()
  client.setQueryData(['egress'], data)
  client.setQueryData(['loops'], [])
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <EgressDialog onClose={() => {}} opensOn={opensOn} />
    </QueryClientProvider>,
  )
}

// The hub's answer to one request, as fetch gives it.
function answer(status: number, body: unknown) {
  const fetch = vi.fn(async () => new Response(JSON.stringify(body), { status }))
  vi.stubGlobal('fetch', fetch)
  return fetch
}

afterEach(() => vi.unstubAllGlobals())

describe('the Egress dialog under a team', () => {
  it("lists the team's own hosts and says only its loops reach them", () => {
    const html = renderDialog(view(), 'docs')
    expect(html).toContain('aria-label="Hosts for"')
    expect(html).toContain('aria-pressed="true">docs</button>')
    expect(html).toContain('Team docs&#x27;s hosts')
    expect(html).toContain('<code>pkg.docs.example</code>')
    expect(html).toContain('<code>.registry.example.dev</code>')
    expect(html).not.toContain('<code>index.crates.io</code>')
    expect(html).toContain('Only team docs&#x27;s docker loops reach these, on top of the hosts under All.')
    expect(html).toContain('Applied to team docs&#x27;s running docker loops')
  })

  it("lists the hub's own under All, with no team's line", () => {
    const html = renderDialog(view())
    expect(html).toContain('aria-pressed="true">All</button>')
    expect(html).toContain('<code>index.crates.io</code>')
    expect(html).not.toContain('pkg.docs.example')
    expect(html).not.toContain('Only team')
  })

  it('falls back to All for a team the hub no longer has, and offers no picker without teams', () => {
    expect(renderDialog(view(), 'gone')).toContain('aria-pressed="true">All</button>')
    expect(renderDialog(view({ teams: [] }))).not.toContain('Hosts for')
    expect(renderDialog(view({ teams: undefined }))).not.toContain('Hosts for')
  })

  it("reads applied from the stamp's presence alone, however old it is", () => {
    // older than docs's changed_at: what a team with no loops leaves, since
    // the proxy had nothing new to copy for it
    const html = renderDialog(view({ teams_applied_at: 1200 }), 'docs')
    expect(html).toContain('Applied to team docs&#x27;s running docker loops')
    expect(html).not.toContain('Applying')
    expect(html).toContain('aria-label="Filter team docs&#x27;s hosts"')
    expect(renderDialog(view())).toContain('aria-label="Filter your hosts"')
    expect(renderDialog(view({ teams_applied_at: undefined }), 'docs')).toContain(
      'Not applied yet: the filter doesn&#x27;t have the teams&#x27; hosts.',
    )
  })
})

describe("adding and removing a team's host", () => {
  it("adds under the team's scope: its list has it, All and other teams don't", async () => {
    const after = view({
      teams: [
        { team: 'docs', extra: ['pkg.docs.example', '.registry.example.dev', 'cdn.example.org'] },
        { team: 'release', extra: [] },
      ],
    })
    const fetch = answer(200, after)
    const got = await api.addEgressHost('cdn.example.org', 'docs')
    expect(fetch).toHaveBeenCalledWith(
      '/api/settings/egress/hosts',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ host: 'cdn.example.org', team: 'docs' }),
      }),
    )
    expect(scopeHosts(got, 'docs')).toContain('cdn.example.org')
    expect(scopeHosts(got, '')).not.toContain('cdn.example.org')
    expect(scopeHosts(got, 'release')).not.toContain('cdn.example.org')
  })

  it('adds under All with no team in the request, as before', async () => {
    const fetch = answer(200, view())
    await api.addEgressHost('index.crates.io')
    expect(fetch).toHaveBeenCalledWith(
      '/api/settings/egress/hosts',
      expect.objectContaining({ body: JSON.stringify({ host: 'index.crates.io' }) }),
    )
  })

  it("removes under the team's scope, leaving the hub's list as it was", async () => {
    const after = view({
      teams: [
        { team: 'docs', extra: ['pkg.docs.example'] },
        { team: 'release', extra: [] },
      ],
    })
    const fetch = answer(200, after)
    const got = await api.removeEgressHost('.registry.example.dev', 'docs')
    expect(fetch).toHaveBeenCalledWith(
      '/api/settings/egress/hosts/.registry.example.dev?team=docs',
      expect.objectContaining({ method: 'DELETE' }),
    )
    expect(scopeHosts(got, 'docs')).not.toContain('.registry.example.dev')
    expect(scopeHosts(got, '')).toEqual(view().extra)
  })

  it('passes on a refused entry under a team as under All', async () => {
    const refusal = { error: "this would open the hub's own machine", code: 'egress_host_invalid' }
    for (const team of ['', 'docs']) {
      answer(400, refusal)
      await expect(api.addEgressHost('host.docker.internal:8080', team)).rejects.toEqual(
        new ApiError(400, refusal.error, 'egress_host_invalid'),
      )
    }
  })

  it("passes on the hub's team_not_found for a team it no longer has", async () => {
    answer(404, { error: 'team "gone" not found', code: 'team_not_found' })
    const refused = api.addEgressHost('pkg.example.dev', 'gone')
    await expect(refused).rejects.toBeInstanceOf(ApiError)
    await expect(refused).rejects.toMatchObject({
      status: 404,
      code: 'team_not_found',
      message: 'team "gone" not found',
    })
  })
})
