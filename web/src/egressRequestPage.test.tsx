import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes } from 'react-router'
import { api, type EgressRequest, type EgressRequestHost } from './api'
import { asks, covers, decidedOn, decideOrRead, follows, offered, opens } from './egressRequests'
import EgressRequestPage from './pages/EgressRequestPage'

// The page an admin decides a loop's egress request on (#2045).

const loops = [
  { loop: 'gardener', reason: 'the [build](https://evil.example) needs <b>it</b>', asked_at: 1 },
  { loop: 'scout', reason: 'so does mine', asked_at: 2 },
]

// A request of one host, the request's own state being the host's.
function one(over: Partial<EgressRequestHost> & { team?: string } = {}): EgressRequest {
  const { team = 'docs', ...host } = over
  const state = host.state ?? 'pending'
  const asked = { host: 'pkg.example.dev', name: 'pkg.example.dev', ports: ['80', '443'], state, loops }
  return { id: 'er_1', version: 1, team, state, created_at: 1, hosts: [{ ...asked, ...host }] }
}
const pending = one()

function show(request: EgressRequest, role: 'admin' | 'member' = 'admin') {
  const client = new QueryClient()
  client.setQueryData(['session'], { name: 'robin', role })
  client.setQueryData(['egress-request', 'er_1'], request)
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={['/egress-requests/er_1']}>
        <Routes>
          <Route path="/egress-requests/:id" element={<EgressRequestPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const buttons = (html: string) =>
  [...html.matchAll(/<button[^>]*>(.*?)<\/button>/g)].map(([, label]) => label.replaceAll('<!-- -->', ''))

afterEach(() => vi.unstubAllGlobals())

describe('a pending request', () => {
  it('shows the host, what it opens, and each loop with its reason as plain text', () => {
    const html = show(pending)
    expect(html).toContain('>pkg.example.dev</code>')
    expect(html).toContain('ports 80 and 443')
    expect(html).toContain('<b>gardener</b>')
    expect(html).toContain('<b>scout</b>')
    expect(html).toContain('the [build](https://evil.example) needs &lt;b&gt;it&lt;/b&gt;')
    expect(html).not.toContain('href="https://evil.example"')
  })

  it("offers the team's list, picked, and every docker loop's", () => {
    const html = show(pending)
    const radios = [...html.matchAll(/<input type="radio"[^>]*>/g)].map(([tag]) => tag.includes('checked'))
    expect(radios).toEqual([true, false])
    expect(buttons(html)).toEqual(['Allow for team docs', 'Reject…'])
  })

  it('opens the host to every docker loop, and says so, when the loop is in no team', () => {
    const html = show(one({ team: '', loops: loops.slice(0, 1) }))
    expect(html).not.toContain('type="radio"')
    expect(html).toContain('opens it to every docker loop on this hub')
    expect(buttons(html)).toEqual(['Allow for every docker loop', 'Reject…'])
  })
})

describe('a decided request', () => {
  it('shows who allowed it and for whom, with no buttons', () => {
    const html = show(
      one({
        state: 'allowed',
        allowed_for: 'team',
        decided_by: 'robin',
        decided_at: 3,
      }),
    )
    expect(html).toContain('Allowed for team docs by robin')
    expect(buttons(html)).toEqual([])
  })

  it('shows the note of a reject, and can still be allowed', () => {
    const html = show(
      one({
        state: 'rejected',
        decided_by: 'robin',
        decided_at: 3,
        note: 'use the mirror',
      }),
    )
    expect(html).toContain('Rejected by robin')
    expect(html).toContain('use the mirror')
    expect(buttons(html)).toEqual(['Allow after all…'])
  })

  it('says a withdrawn one has nothing to decide, and gives no reason the hub did not', () => {
    const html = show(one({ state: 'withdrawn', decided_at: 3 }))
    expect(html).toContain('No loop asks for it any more, so there is nothing to decide.')
    expect(html).not.toMatch(/deleted|changed team/)
    expect(buttons(html)).toEqual([])
  })
})

describe('who may open it', () => {
  it('shows a member that an admin decides, and nothing of the request', () => {
    const html = show(pending, 'member')
    expect(html).toContain('Only an admin decides that')
    expect(html).not.toContain('pkg.example.dev')
    expect(buttons(html)).toEqual([])
  })
})

describe('a decision', () => {
  const answers = (status: number, body: unknown) => {
    const fetch = vi.fn(
      async (_path: string, _init: RequestInit) => new Response(JSON.stringify(body), { status }),
    )
    vi.stubGlobal('fetch', fetch)
    return fetch
  }

  it('sends the list picked, or the note when there is one', async () => {
    const fetch = answers(200, pending)
    await api.allowEgressRequest('er_1', 'hub', 3)
    await api.rejectEgressRequest('er_1', 'use the mirror', 3)
    await api.rejectEgressRequest('er_1', '', 3)
    expect(fetch.mock.calls.map(([path, init]) => [path, JSON.parse(init.body as string)])).toEqual([
      ['/api/egress-requests/er_1/allow', { for: 'hub', version: 3 }],
      ['/api/egress-requests/er_1/reject', { note: 'use the mirror', version: 3 }],
      ['/api/egress-requests/er_1/reject', { note: '', version: 3 }],
    ])
  })

  it('answers what another admin decided first, and passes any other refusal on', async () => {
    const theirs: EgressRequest = one({ state: 'rejected', decided_by: 'sam' })
    const read = vi.fn(async () => theirs)
    answers(409, { error: 'already decided', code: 'egress_request_decided' })
    await expect(decideOrRead(() => api.allowEgressRequest('er_1', 'team', 1), read)).resolves.toEqual({
      request: theirs,
      came: 'decided',
    })
    answers(200, pending)
    await expect(decideOrRead(() => api.allowEgressRequest('er_1', 'team', 1), read)).resolves.toEqual({
      request: pending,
      came: 'taken',
    })
    answers(500, { error: 'disk full' })
    await expect(decideOrRead(() => api.allowEgressRequest('er_1', 'team', 1), read)).rejects.toThrow(
      'disk full',
    )
    expect(read).toHaveBeenCalledTimes(1)
  })
})

// Back in Settings (#2070): egressRequestList.test.tsx draws the dialog there.
describe('the way back to the Egress dialog', () => {
  it('leads to the list the host went to, or to the rejected requests', () => {
    const allowed: EgressRequest = one({ state: 'allowed', allowed_for: 'team' })
    expect(decidedOn(allowed)).toEqual({ rejected: false, team: 'docs', hosts: ['pkg.example.dev'] })
    expect(decidedOn(one({ state: 'allowed', allowed_for: 'hub' }))).toMatchObject({ team: '' })
    expect(decidedOn(one({ state: 'rejected' }))).toEqual({ rejected: true })
  })

  it('is a link on a request that is decided', () => {
    for (const state of ['allowed', 'rejected', 'withdrawn'] as const)
      expect(show(one({ state }))).toContain('href="/settings?egress"')
  })
})

// The page reads the request again while a step is open on it.
describe('a step left open', () => {
  const rejected: EgressRequest = one({ state: 'rejected' })
  const left = loops.map((ask) => ({ ...ask, withdrawn_at: 4 }))

  it('holds in the state it was opened in', () => {
    expect(offered(pending, 'shown')).toBe('choice')
    expect(offered(pending, 'rejecting')).toBe('note')
    expect(offered(rejected, 'shown')).toBe('allow-after-all')
    expect(offered(rejected, 'allowing')).toBe('choice')
  })

  it('is over once the request is allowed or withdrawn', () => {
    for (const step of ['shown', 'allowing', 'rejecting'] as const) {
      expect(offered(one({ state: 'allowed' }), step)).toBe('nothing')
      expect(offered(one({ state: 'withdrawn', loops: left }), step)).toBe('nothing')
    }
  })

  it('is over once another admin rejects, or no loop asks any more', () => {
    expect(offered(rejected, 'rejecting')).toBe('allow-after-all')
    expect(offered(one({ state: 'rejected', loops: left }), 'allowing')).toBe('nothing')
  })
})

describe('the host', () => {
  it('says what it opens, and when its name may imitate another', () => {
    expect(opens(['5432'])).toBe('port 5432 only')
    expect(opens(['80', '443'])).toBe('ports 80 and 443')
    expect(show(one({ punycode: true }))).toContain('may imitate another')
    expect(show(pending)).not.toContain('may imitate another')
  })
})

describe('a loop that left', () => {
  const left = loops.map((ask) => ({ ...ask, withdrawn_at: 4 }))

  it('is marked while another still asks', () => {
    const html = show(one({ loops: [left[0], loops[1]] }))
    expect(html.match(/no longer asks/g)).toHaveLength(1)
    expect(buttons(html)).toEqual(['Allow for team docs', 'Reject…'])
  })

  it('leaves a rejected request with nothing to allow once none asks', () => {
    expect(buttons(show(one({ state: 'rejected', loops: left })))).toEqual([])
  })
})

// One request for several hosts, decided together (#2075).
describe('a request of several hosts', () => {
  const host = (name: string, over: Partial<EgressRequestHost> = {}): EgressRequestHost => ({
    host: name,
    name,
    ports: ['80', '443'],
    state: 'pending',
    loops: loops.slice(0, 1),
    ...over,
  })
  const three = (over: Partial<EgressRequest> = {}): EgressRequest => ({
    ...pending,
    version: 2,
    hosts: [
      host('pkg.example.dev'),
      host('files.example.dev'),
      host('git.example.dev:8443', { name: 'git.example.dev', ports: ['8443'] }),
    ],
    ...over,
  })
  const byHand = { state: 'allowed', allowed_for: 'hub', decided_by: 'sam', decided_at: 2 } as const
  const oneByHand = three({ hosts: [host('pkg.example.dev', byHand), ...three().hosts.slice(1)] })
  const text = (html: string) => html.replaceAll('<!-- -->', '')

  it('lists each with what it opens, the reason once, and how many one decision covers', () => {
    const html = text(show(three()))
    expect(html).toContain('A loop asks to reach 3 hosts')
    for (const { host: entry, ports } of three().hosts)
      expect(html).toContain(`<code>${entry}</code><span class="approval-hint">${opens(ports)}</span>`)
    expect(html.match(/<blockquote>/g)).toHaveLength(1)
    expect(html).toContain('Your decision covers all 3 hosts at once.')
    expect(buttons(html)).toEqual(['Allow 3 hosts for team docs', 'Reject…'])
  })

  it('marks one allowed by hand, and leaves it out of the decision', () => {
    const html = text(show(oneByHand))
    expect(html).toContain('Allowed for every docker loop by sam')
    expect(html).toContain('Your decision covers the 2 hosts still waiting.')
    expect(buttons(html)).toEqual(['Allow 2 hosts for team docs', 'Reject…'])
    expect(covers({ ...oneByHand, hosts: oneByHand.hosts.slice(0, 2) })).toBe(
      'Your decision covers files.example.dev alone.',
    )
  })

  it('marks an encoded name on its own row', () => {
    const hosts = [host('pkg.example.dev'), host('xn--pkg-example.dev', { punycode: true })]
    const html = show(three({ hosts }))
    expect(html.match(/may imitate another/g)).toHaveLength(1)
    expect(html.indexOf('may imitate another')).toBeGreaterThan(html.indexOf('xn--pkg-example.dev'))
  })

  it('names the hosts a teammate asked for, when not all of them', () => {
    const joined = three({ hosts: [host('pkg.example.dev', { loops }), ...three().hosts.slice(1)] })
    const html = text(show(joined))
    expect(html).toContain('Loops ask to reach 3 hosts')
    expect(html).toContain('<b>scout</b> of team docs says of pkg.example.dev,')
    expect(html).toContain('<b>gardener</b> of team docs says,')
  })

  it('shows every host as allowed after one Allow, and marks them on the list they went to', () => {
    const decision = { state: 'allowed', allowed_for: 'team', decided_by: 'robin', decided_at: 5 } as const
    const allowed = three({
      state: 'allowed',
      hosts: oneByHand.hosts.map((h) => (h.state === 'pending' ? { ...h, ...decision } : h)),
    })
    const html = text(show(allowed))
    expect(html).toContain('Allowed for team docs by robin')
    expect(html).toContain('Allowed for every docker loop by sam')
    expect(buttons(html)).toEqual([])
    expect(decidedOn(allowed)).toEqual({
      rejected: false,
      team: 'docs',
      hosts: ['files.example.dev', 'git.example.dev:8443'],
    })
  })

  it('marks a rejected host nobody asks for any more, which allowing after all leaves out', () => {
    const gone = [{ ...loops[0], withdrawn_at: 9 }]
    const no = { state: 'rejected', decided_by: 'robin', decided_at: 5 } as const
    const [a, b, c] = three().hosts
    const rejected = three({
      state: 'rejected',
      hosts: [
        { ...a, ...no, loops: [...gone, loops[1]] },
        { ...b, ...no, loops: [...gone, loops[1]] },
        { ...c, ...no, loops: gone },
      ],
    })
    const html = text(show(rejected))
    expect(html.match(/No longer asked for/g)).toHaveLength(1)
    expect(html.indexOf('No longer asked for')).toBeGreaterThan(html.indexOf('git.example.dev:8443'))
    expect(covers(rejected)).toBe('Your decision covers the 2 hosts that were rejected.')
  })

  it('marks a loop that left, though an ask of its was allowed by hand before', () => {
    const gone = [{ ...loops[0], withdrawn_at: 9 }]
    const [a, b] = oneByHand.hosts
    const left = three({ hosts: [a, { ...b, loops: [...gone, loops[1]] }] })
    expect(asks(left).map((ask) => [ask.loop, ask.withdrawn])).toEqual([
      ['gardener', true],
      ['scout', false],
    ])
    // a teammate whose one host was allowed by hand has not left
    const done = three({ hosts: [{ ...a, loops: [loops[1]] }, b] })
    expect(asks(done).every((ask) => !ask.withdrawn)).toBe(true)
  })

  it('keeps the version the admin read when a newer one is read, until it is decided', () => {
    const shown = three()
    const swapped = three({ version: 3, hosts: [host('other.example.dev'), ...shown.hosts.slice(1)] })
    expect(follows(shown, swapped)).toBe(false)
    expect(follows(shown, oneByHand)).toBe(true)
    expect(follows(shown, { ...swapped, state: 'rejected' })).toBe(true)
    expect(follows({ ...shown, state: 'rejected' }, swapped)).toBe(false)
  })

  it('decides nothing on a request that changed, and answers it as it is now', async () => {
    const now = three({ version: 3 })
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response(JSON.stringify({ code: 'egress_request_changed' }), { status: 409 })),
    )
    await expect(
      decideOrRead(
        () => api.allowEgressRequest('er_1', 'team', 2),
        async () => now,
      ),
    ).resolves.toEqual({ request: now, came: 'changed' })
  })
})
