import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, parsePath } from 'react-router'
import type { EgressRequest, EgressRequestHost, EgressView } from './api'
import { EgressDialog, EgressSection } from './components/EgressSection'
import { decidedOn, EGRESS_DIALOG } from './egressRequests'
import Settings from './pages/Settings'

// The requests on Settings → Egress (#2047): counted on its summary line,
// listed over the hosts in its dialog, for an admin alone.

const request = (
  id: string,
  host: string,
  { team = '', ...over }: Partial<EgressRequestHost> & { team?: string } = {},
): EgressRequest => {
  const state = over.state ?? 'pending'
  const loops = [{ loop: 'gardener', reason: 'the build needs it', asked_at: 1 }]
  const asked = { host, name: host, ports: ['80', '443'], state, loops, ...over }
  return { id, version: 1, team, state, created_at: 1, hosts: [asked] }
}

const pending = [
  request('er_1', 'mirror.example.dev', {
    team: 'docs',
    loops: [
      { loop: 'gardener', reason: 'the build needs it', asked_at: 1 },
      { loop: 'scout', reason: 'mine did', asked_at: 1, withdrawn_at: 2 },
      { loop: 'archivist', reason: 'so does mine', asked_at: 2 },
    ],
  }),
  request('er_2', 'files.example.net'),
]
const rejected = [
  request('er_3', 'old.example.org', { state: 'rejected', decided_by: 'robin', decided_at: 3 }),
]

const view: EgressView = {
  enforced: true,
  built_in: [{ reason: 'Claude', hosts: ['api.anthropic.com'] }],
  extra: ['asked.example.com', 'typed.example.com'],
  changed_at: 1000,
  applied_at: 2000,
  requests: { 'asked.example.com': 'er_0' },
  teams: [{ team: 'docs', extra: ['pkg.docs.example'], requests: { 'pkg.docs.example': 'er_4' } }],
  teams_applied_at: 2000,
}

function show(
  part: 'summary' | 'dialog' | 'settings',
  {
    role = 'admin',
    team = '',
    lists = { pending, rejected },
    at = '/settings',
    state,
  }: {
    role?: 'admin' | 'member'
    team?: string
    lists?: { pending: EgressRequest[] | Error; rejected: EgressRequest[] | Error }
    at?: string
    state?: unknown
  } = {},
) {
  const client = new QueryClient({ defaultOptions: { queries: { retryOnMount: false } } })
  client.setQueryData(['session'], { name: 'robin', role })
  client.setQueryData(['egress'], view)
  client.setQueryData(['loops'], [])
  for (const [state, list] of Object.entries(lists)) {
    const queryKey = ['egress-requests', state]
    if (list instanceof Error)
      client.getQueryCache().build(client, { queryKey }).setState({ status: 'error', error: list })
    else client.setQueryData(queryKey, list)
  }
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[{ ...parsePath(at), state }]}>
        {part === 'settings' && <Settings />}
        {part === 'summary' && <EgressSection />}
        {part === 'dialog' && <EgressDialog onClose={() => {}} opensOn={team} />}
      </MemoryRouter>
    </QueryClientProvider>,
  ).replaceAll('<!-- -->', '')
}

const links = (html: string) => [...html.matchAll(/href="(\/egress-requests\/[^"]+)"/g)].map(([, to]) => to)

afterEach(() => vi.unstubAllGlobals())

describe('the summary line', () => {
  it('counts the requests waiting for a decision, and says nothing of none', () => {
    expect(show('summary')).toContain('2 requests waiting')
    expect(show('summary', { lists: { pending: pending.slice(1), rejected } })).toContain('1 request waiting')
    expect(show('summary', { lists: { pending: [], rejected } })).not.toContain('waiting')
  })
})

describe('the requests in the dialog', () => {
  it('lists each pending one over the hosts, with who still asks and a link to its page', () => {
    const html = show('dialog')
    expect(links(html).slice(0, 2)).toEqual(['/egress-requests/er_1', '/egress-requests/er_2'])
    expect(html).toContain('gardener, archivist (team docs)')
    expect(html).not.toContain('scout')
    expect(html.indexOf('files.example.net')).toBeLessThan(html.indexOf('Your hosts'))
  })

  it('names every host still waiting in a request of several', () => {
    const several = request('er_5', 'one.example.net')
    const [first] = several.hosts
    several.hosts.push(
      { ...first, host: 'two.example.net:8443' },
      { ...first, host: 'by-hand.example.net', state: 'allowed' },
    )
    const html = show('dialog', { lists: { pending: [several], rejected } })
    expect(html).toContain('<code>one.example.net</code><code>two.example.net:8443</code>')
    expect(html).not.toContain('by-hand.example.net')
    expect(html).toContain('>gardener, ')
  })

  it('folds the rejected ones under the pending ones', () => {
    const html = show('dialog')
    expect(html).toMatch(/aria-expanded="false"[^>]*>.*?Rejected <span class="egress-count">1</)
    expect(html.indexOf('Rejected')).toBeGreaterThan(html.indexOf('files.example.net'))
    expect(html).not.toContain('old.example.org')
  })

  it('keeps the rejected ones in reach when none is pending', () => {
    const html = show('dialog', { lists: { pending: [], rejected } })
    expect(html).toContain('None waiting for a decision.')
    expect(html).toContain('Rejected')
  })

  it('gives no count of pending ones it could not read', () => {
    const html = show('dialog', { lists: { pending: new Error('disk full'), rejected } })
    expect(html).toContain('Could not load the requests: disk full')
    expect(html).toMatch(/Requests <\/h3>/)
    expect(html).not.toContain('None waiting')
    expect(html).toContain('Rejected')
  })

  it('still lists the pending ones when the rejected ones could not be read', () => {
    const html = show('dialog', { lists: { pending, rejected: new Error('disk full') } })
    expect(html).toContain('Could not load the requests: disk full')
    expect(html).toContain('Requests <span class="egress-count">2</span>')
    expect(html).toContain('files.example.net')
  })

  it('takes no room when no loop has asked', () => {
    expect(show('dialog', { lists: { pending: [], rejected: [] } })).not.toContain('Requests')
  })
})

describe('a host that came from a request', () => {
  it("links to it, under All and under its team, and one that didn't has no link", () => {
    const lists = { pending: [], rejected: [] }
    expect(links(show('dialog', { lists }))).toEqual(['/egress-requests/er_0'])
    expect(links(show('dialog', { lists, team: 'docs' }))).toEqual(['/egress-requests/er_4'])
  })
})

// Where a decision, and the link on a request's page, lead (#2070).
describe('the address of the dialog', () => {
  const back = (request?: EgressRequest) =>
    show('summary', { at: EGRESS_DIALOG, state: request && decidedOn(request) })
  const dialog = (html: string) => html.slice(html.indexOf('<dialog'))

  it('opens it over Settings, which alone leaves it closed', () => {
    expect(show('summary')).not.toContain('<dialog')
    expect(back()).toContain('<dialog')
    expect(back()).not.toContain('class="egress-row added"')
    expect(back()).not.toContain('old.example.org')
  })

  it('shows a host just allowed, marked, on the list it went to', () => {
    const allowed = request('er_0', 'asked.example.com', { state: 'allowed', allowed_for: 'hub' })
    expect(dialog(back(allowed))).toContain('class="egress-row added"><code>asked.example.com</code>')
    const forTeam = request('er_4', 'pkg.docs.example', {
      state: 'allowed',
      team: 'docs',
      allowed_for: 'team',
    })
    const html = dialog(back(forTeam))
    expect(html).toContain('class="egress-row added"><code>pkg.docs.example</code>')
    expect(html).toContain('Team docs&#x27;s hosts')
  })

  it('unfolds the rejected requests after a reject', () => {
    const html = dialog(back(rejected[0]))
    expect(html).toMatch(/aria-expanded="true"[^>]*>.*?Rejected/)
    expect(links(html)).toContain('/egress-requests/er_3')
  })
})

describe('a member who is not an admin', () => {
  it('gets no Egress section in Settings, so none of its requests', () => {
    vi.stubGlobal('window', { location: { origin: 'http://hub.example' } })
    expect(show('settings')).toContain('2 requests waiting')
    const html = show('settings', { role: 'member' })
    expect(html).toContain('Settings')
    expect(html).not.toContain('waiting')
    expect(html).not.toContain('Egress')
  })
})
