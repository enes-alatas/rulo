import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider, QueryObserver } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes } from 'react-router'
import App from './App'
import { api, type EgressRequest } from './api'
import { EGRESS_DIALOG } from './egressRequests'
import Settings from './pages/Settings'

// What says outside the Egress section that a request waits (#2071): a mark on
// the Settings icon of every page, and a notice at the top of Settings.

const request = (id: string): EgressRequest => ({
  id,
  version: 1,
  team: '',
  state: 'pending',
  created_at: 1,
  hosts: [],
})

function signedIn(role: 'admin' | 'member', waiting: EgressRequest[]) {
  const client = new QueryClient()
  client.setQueryData(['session'], { name: 'robin', role })
  client.setQueryData(['loops'], [])
  client.setQueryData(['egress-requests', 'pending'], waiting)
  return client
}

const show = (client: QueryClient, at = '/') =>
  renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[at]}>
        <Routes>
          <Route element={<App />}>
            <Route path="/" element={<p>the fleet</p>} />
            <Route path="/settings" element={<Settings />} />
          </Route>
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  ).replaceAll('<!-- -->', '')

// The destinations that carry the mark, each as its link reads aloud.
const marked = (html: string) =>
  [...html.matchAll(/<a [^>]*class="nav-item[^>]*>(.*?)<\/a>/g)]
    .filter(([, inside]) => inside.includes('nav-mark'))
    .map(([, inside]) => [...inside.matchAll(/>([^<]+)/g)].map(([, text]) => text).join(''))

const notice = (html: string) => html.match(/<div class="waiting-notice">.*?<\/div>/)?.[0]

// A member's Settings shows the hub's address, read from the page's own.
beforeEach(() => vi.stubGlobal('window', { location: { origin: 'http://hub.example' } }))
afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('while a request waits', () => {
  it('marks Settings alone, in both bars, on a page that is not Settings', () => {
    const said = 'Settings, 1 egress request waiting'
    expect(marked(show(signedIn('admin', [request('er_1')])))).toEqual([said, said])
  })

  it('says how many at the top of Settings, and opens the Egress dialog', () => {
    const html = show(signedIn('admin', [request('er_1'), request('er_2')]), '/settings')
    expect(notice(html)).toContain('2 egress requests waiting')
    expect(notice(html)).toContain(`href="${EGRESS_DIALOG}"`)
    expect(html.indexOf('waiting-notice')).toBeLessThan(html.indexOf('Account'))
  })

  it('shows neither to a member', () => {
    const html = show(signedIn('member', [request('er_1')]), '/settings')
    expect(marked(html)).toEqual([])
    expect(notice(html)).toBeUndefined()
  })
})

describe('once none waits', () => {
  it('shows neither', () => {
    const html = show(signedIn('admin', []), '/settings')
    expect(marked(html)).toEqual([])
    expect(notice(html)).toBeUndefined()
  })

  // What a decision does on the request's page: the lists are read again.
  it('drops the mark when the requests are read again, with no reload', async () => {
    const client = signedIn('admin', [request('er_1')])
    expect(marked(show(client))).toHaveLength(2)
    vi.spyOn(api, 'egressRequests').mockResolvedValue([])
    const stop = new QueryObserver(client, {
      queryKey: ['egress-requests', 'pending'],
      queryFn: () => api.egressRequests('pending'),
      staleTime: Infinity,
    }).subscribe(() => {})
    await client.invalidateQueries({ queryKey: ['egress-requests'] })
    stop()
    expect(marked(show(client))).toEqual([])
  })
})
