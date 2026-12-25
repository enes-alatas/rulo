import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { api, type EgressView } from './api'
import { filterHosts, tickAll, tickedHosts } from './egress'
import { EgressDialog } from './components/EgressSection'

// Removing many hosts at once on Settings → Egress (#2060). The ticking and
// the one confirmation are pressed in the browser smoke.

const view = (extra: string[]): EgressView => ({
  enforced: true,
  built_in: [{ reason: 'Claude', hosts: ['api.anthropic.com'] }],
  extra,
  teams: [{ team: 'docs', extra: ['pkg.docs.example', 'cdn.docs.example'] }],
})

function render(data: EgressView, team = '') {
  const client = new QueryClient()
  client.setQueryData(['egress'], data)
  client.setQueryData(['loops'], [])
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <EgressDialog onClose={() => {}} opensOn={team} />
    </QueryClientProvider>,
  )
}

const boxes = (html: string) =>
  [...html.matchAll(/type="checkbox" aria-label="([^"]+)"/g)].map(([, name]) => name)

function answer(body: unknown) {
  const fetch = vi.fn(async (_path: string, _init: RequestInit) => new Response(JSON.stringify(body)))
  vi.stubGlobal('fetch', fetch)
  return fetch
}

afterEach(() => vi.unstubAllGlobals())

const hosts = ['index.crates.io', 'static.crates.io', 'files.example.net', 'cdn.example.net']

describe('the ticked hosts', () => {
  it('go in one request, from the hub or a team, and their rows with them', async () => {
    for (const team of ['', 'docs']) {
      const fetch = answer(view(['cdn.example.net']))
      const after = await api.removeEgressHosts(hosts.slice(0, 3), team)
      expect(
        fetch.mock.calls.map(([path, init]) => [path, init.method, JSON.parse(init.body as string)]),
      ).toEqual([
        ['/api/settings/egress/hosts/remove', 'POST', { hosts: hosts.slice(0, 3), ...(team && { team }) }],
      ])
      const html = render(after)
      for (const host of hosts.slice(0, 3)) expect(html).not.toContain(host)
      expect(html).toContain('<code>cdn.example.net</code>')
    }
  })

  it('are only those the filter shows', () => {
    const shown = filterHosts(hosts, 'crates')
    expect(tickAll([], shown)).toEqual(['index.crates.io', 'static.crates.io'])
    // one ticked before the filter hid it stays ticked, and stays
    const ticked = tickAll(['files.example.net'], shown)
    expect(ticked).toContain('files.example.net')
    expect(tickedHosts(ticked, shown)).toEqual(['index.crates.io', 'static.crates.io'])
  })

  it('are none after Select all is pressed with every one ticked', () => {
    expect(tickAll(['static.crates.io'], hosts)).toEqual(hosts)
    expect(tickAll(hosts, hosts)).toEqual([])
    expect(tickAll([...hosts], filterHosts(hosts, 'crates'))).toEqual([
      'files.example.net',
      'cdn.example.net',
    ])
  })
})

describe('one host', () => {
  it('goes from its row as before, by the route for one', async () => {
    const fetch = answer(view([]))
    await api.removeEgressHost('index.crates.io')
    expect(fetch.mock.calls.map(([path, init]) => [path, init.method])).toEqual([
      ['/api/settings/egress/hosts/index.crates.io', 'DELETE'],
    ])
  })

  it('alone on its list has its Remove and no box', () => {
    const html = render(view(['index.crates.io']))
    expect(html).toContain('>Remove</button>')
    expect(html).not.toContain('type="checkbox"')
  })
})

describe('the boxes', () => {
  it("are on the operator's hosts, or the team's, and no built-in one", () => {
    expect(boxes(render(view(hosts)))).toEqual(hosts.map((host) => `Select ${host}`))
    expect(boxes(render(view(hosts), 'docs'))).toEqual(['Select pkg.docs.example', 'Select cdn.docs.example'])
  })
})
