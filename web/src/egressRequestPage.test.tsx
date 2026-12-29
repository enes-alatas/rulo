import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes } from 'react-router'
import { api, type EgressRequest } from './api'
import { decidedOn, decideOrRead, offered, opens } from './egressRequests'
import EgressRequestPage from './pages/EgressRequestPage'

// The page an admin decides a loop's egress request on (#2045).

const pending: EgressRequest = {
  id: 'er_1',
  host: 'pkg.example.dev',
  name: 'pkg.example.dev',
  ports: ['80', '443'],
  team: 'docs',
  state: 'pending',
  created_at: 1,
  loops: [
    { loop: 'gardener', reason: 'the [build](https://evil.example) needs <b>it</b>', asked_at: 1 },
    { loop: 'scout', reason: 'so does mine', asked_at: 2 },
  ],
}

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
    const html = show({ ...pending, team: '', loops: pending.loops.slice(0, 1) })
    expect(html).not.toContain('type="radio"')
    expect(html).toContain('opens it to every docker loop on this hub')
    expect(buttons(html)).toEqual(['Allow for every docker loop', 'Reject…'])
  })
})

describe('a decided request', () => {
  it('shows who allowed it and for whom, with no buttons', () => {
    const html = show({
      ...pending,
      state: 'allowed',
      allowed_for: 'team',
      decided_by: 'robin',
      decided_at: 3,
    })
    expect(html).toContain('Allowed for team docs by robin')
    expect(buttons(html)).toEqual([])
  })

  it('shows the note of a reject, and can still be allowed', () => {
    const html = show({
      ...pending,
      state: 'rejected',
      decided_by: 'robin',
      decided_at: 3,
      note: 'use the mirror',
    })
    expect(html).toContain('Rejected by robin')
    expect(html).toContain('use the mirror')
    expect(buttons(html)).toEqual(['Allow after all…'])
  })

  it('says a withdrawn one has nothing to decide', () => {
    const html = show({ ...pending, state: 'withdrawn', decided_at: 3 })
    expect(html).toContain('there is nothing to decide')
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
    await api.allowEgressRequest('er_1', 'hub')
    await api.rejectEgressRequest('er_1', 'use the mirror')
    await api.rejectEgressRequest('er_1', '')
    expect(fetch.mock.calls.map(([path, init]) => [path, JSON.parse(init.body as string)])).toEqual([
      ['/api/egress-requests/er_1/allow', { for: 'hub' }],
      ['/api/egress-requests/er_1/reject', { note: 'use the mirror' }],
      ['/api/egress-requests/er_1/reject', { note: '' }],
    ])
  })

  it('answers what another admin decided first, and passes any other refusal on', async () => {
    const theirs: EgressRequest = { ...pending, state: 'rejected', decided_by: 'sam' }
    const read = vi.fn(async () => theirs)
    answers(409, { error: 'already decided', code: 'egress_request_decided' })
    await expect(decideOrRead(() => api.allowEgressRequest('er_1', 'team'), read)).resolves.toEqual({
      request: theirs,
      taken: false,
    })
    answers(200, pending)
    await expect(decideOrRead(() => api.allowEgressRequest('er_1', 'team'), read)).resolves.toEqual({
      request: pending,
      taken: true,
    })
    answers(500, { error: 'disk full' })
    await expect(decideOrRead(() => api.allowEgressRequest('er_1', 'team'), read)).rejects.toThrow(
      'disk full',
    )
    expect(read).toHaveBeenCalledTimes(1)
  })
})

// Back in Settings (#2070): egressRequestList.test.tsx draws the dialog there.
describe('the way back to the Egress dialog', () => {
  it('leads to the list the host went to, or to the rejected requests', () => {
    const allowed: EgressRequest = { ...pending, state: 'allowed', allowed_for: 'team' }
    expect(decidedOn(allowed)).toEqual({ rejected: false, team: 'docs', host: 'pkg.example.dev' })
    expect(decidedOn({ ...allowed, allowed_for: 'hub' })).toMatchObject({ team: '' })
    expect(decidedOn({ ...pending, state: 'rejected' })).toEqual({ rejected: true })
  })

  it('is a link on a request that is decided', () => {
    for (const state of ['allowed', 'rejected', 'withdrawn'] as const)
      expect(show({ ...pending, state })).toContain('href="/settings?egress"')
  })
})

// The page reads the request again while a step is open on it.
describe('a step left open', () => {
  const rejected: EgressRequest = { ...pending, state: 'rejected' }
  const left = pending.loops.map((ask) => ({ ...ask, withdrawn_at: 4 }))

  it('holds in the state it was opened in', () => {
    expect(offered(pending, 'shown')).toBe('choice')
    expect(offered(pending, 'rejecting')).toBe('note')
    expect(offered(rejected, 'shown')).toBe('allow-after-all')
    expect(offered(rejected, 'allowing')).toBe('choice')
  })

  it('is over once the request is allowed or withdrawn', () => {
    for (const step of ['shown', 'allowing', 'rejecting'] as const) {
      expect(offered({ ...pending, state: 'allowed' }, step)).toBe('nothing')
      expect(offered({ ...pending, state: 'withdrawn', loops: left }, step)).toBe('nothing')
    }
  })

  it('is over once another admin rejects, or no loop asks any more', () => {
    expect(offered(rejected, 'rejecting')).toBe('allow-after-all')
    expect(offered({ ...rejected, loops: left }, 'allowing')).toBe('nothing')
  })
})

describe('the host', () => {
  it('says what it opens, and when its name may imitate another', () => {
    expect(opens(['5432'])).toBe('port 5432 only')
    expect(opens(['80', '443'])).toBe('ports 80 and 443')
    expect(show({ ...pending, punycode: true })).toContain('may imitate another')
    expect(show(pending)).not.toContain('may imitate another')
  })
})

describe('a loop that left', () => {
  const left = pending.loops.map((ask) => ({ ...ask, withdrawn_at: 4 }))

  it('is marked while another still asks', () => {
    const html = show({ ...pending, loops: [left[0], pending.loops[1]] })
    expect(html.match(/no longer asks/g)).toHaveLength(1)
    expect(buttons(html)).toEqual(['Allow for team docs', 'Reject…'])
  })

  it('leaves a rejected request with nothing to allow once none asks', () => {
    expect(buttons(show({ ...pending, state: 'rejected', loops: left }))).toEqual([])
  })
})
