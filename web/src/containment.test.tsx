import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { api, type LoopView } from './api'
import { CONTAINMENT_ADVICE } from './containment'
import { LoopContainment, MoveConfirm } from './components/LoopContainment'
import { NewLoopForm } from './pages/NewLoop'

// A docker loop's containment in the control room (#2097): chosen in the
// new-loop form and on the loop's page, which says what it runs under now.

function render(node: React.ReactNode, role: 'admin' | 'member' = 'admin', runtime = 'docker') {
  const client = new QueryClient()
  client.setQueryData(['session'], { name: 'robin', role })
  client.setQueryData(['settings'], { default_runtime: runtime, bare_allowed: true })
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MemoryRouter>{node}</MemoryRouter>
    </QueryClientProvider>,
  ).replaceAll('<!-- -->', '')
}

const page = (loop: Partial<LoopView>, role?: 'admin' | 'member') =>
  render(<LoopContainment loop={{ name: 'gardener', runtime: 'docker', ...loop } as LoopView} />, role)

const picked = (html: string) => html.match(/<option value="(\w+)" selected="">/)?.[1]

afterEach(() => vi.unstubAllGlobals())

describe('the new-loop form', () => {
  const form = (runtime: string) => render(<NewLoopForm onCreated={() => {}} />, 'admin', runtime)

  it('offers it for a docker loop, standard chosen and the advice beside it', () => {
    const html = form('docker')
    const field = html.slice(html.indexOf('id="nl-containment"'))
    expect(picked(field)).toBe('standard')
    expect(field).toContain('<option value="gvisor">')
    expect(field).toContain(CONTAINMENT_ADVICE)
  })

  it('offers none for a bare loop', () => {
    expect(form('bare')).not.toContain('nl-containment')
  })
})

describe("the loop's page", () => {
  it('has an admin choose, from the one the loop has', () => {
    const html = page({ containment: 'gvisor', workstation_containment: 'gvisor' })
    expect(picked(html)).toBe('gvisor')
    expect(html).not.toContain('Not moved yet')
  })

  it('says a loop has not moved, and what it is still under, either way', () => {
    expect(page({ containment: 'gvisor', workstation_containment: 'standard' })).toContain(
      'Not moved yet: it is still in a standard container until its next wake.',
    )
    expect(page({ containment: 'standard', workstation_containment: 'gvisor' })).toContain(
      'Not moved yet: it is still under gVisor until its next wake.',
    )
  })

  it('says nothing of a move while there is no workstation to move', () => {
    expect(page({ containment: 'gvisor', workstation_containment: '' })).not.toContain('Not moved yet')
  })

  it('shows a member what it runs under now, with nothing to choose', () => {
    const html = page({ containment: 'gvisor', workstation_containment: 'standard' }, 'member')
    expect(html).toContain('<span class="v">Standard</span>')
    expect(html).toContain('Not moved yet')
    expect(html).not.toContain('<select')
  })

  it('shows none for a bare or cloud loop', () => {
    for (const runtime of ['bare', 'cloud'] as const)
      expect(page({ runtime, containment: '', workstation_containment: '' })).toBe('')
  })
})

describe('a move', () => {
  const other = { standard: 'gvisor', gvisor: 'standard' } as const
  const confirm = (
    to: 'standard' | 'gvisor',
    refusal?: string,
    now: LoopView['workstation_containment'] = other[to],
  ) =>
    render(
      <MoveConfirm to={to} now={now} busy={false} refusal={refusal} onMove={() => {}} onCancel={() => {}} />,
    )

  it('says what is lost and kept before it is saved', () => {
    for (const to of ['standard', 'gvisor'] as const) {
      expect(confirm(to)).toContain('tools installed outside its home')
      expect(confirm(to)).toContain('<strong>Kept:</strong> its home.')
    }
  })

  it('says nothing is lost when a move the loop has not made is taken back, either way', () => {
    for (const to of ['standard', 'gvisor'] as const) {
      const html = confirm(to, undefined, to)
      expect(html).toContain(
        to === 'gvisor' ? 'under gVisor, and nothing' : 'in a standard container, and nothing',
      )
      expect(html).not.toContain('Gone:')
      expect(html).not.toContain('stops at once')
      expect(html).not.toContain('Move to')
    }
  })

  it('says the cost while the hub knows of no workstation, as it may not have looked', () => {
    for (const to of ['standard', 'gvisor'] as const) expect(confirm(to, undefined, '')).toContain('Gone:')
  })

  it('says that a move to gVisor stops the old workstation at once, and one back does not', () => {
    expect(confirm('gvisor')).toContain('stops at once, or after the turn in flight')
    expect(confirm('standard')).not.toContain('stops')
  })

  it("shows the hub's reason when it refuses, and the command to run as a chip", () => {
    const html = confirm('gvisor', 'docker has no runtime named runsc-rulo: run `sudo runsc install`')
    expect(html).toContain('docker has no runtime named runsc-rulo')
    expect(html).toContain('<code>sudo runsc install</code>')
  })

  it('sends the containment alone', async () => {
    const fetch = vi.fn(async (_path: string, _init: RequestInit) => new Response('{}'))
    vi.stubGlobal('fetch', fetch)
    await api.patchLoop('gardener', { containment: 'gvisor' })
    expect(JSON.parse(fetch.mock.calls[0][1].body as string)).toEqual({ containment: 'gvisor' })
  })
})
