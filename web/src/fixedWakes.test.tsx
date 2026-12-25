import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { api, type FixedWake, type LoopView } from './api'
import { changedList, daysLabel, toggleDay } from './fixedWakes'
import { FixedWakeForm, FixedWakes } from './components/FixedWakes'

// A loop's fixed wake times on its page (#2064).

const workdays: FixedWake = {
  time: '07:00',
  days: ['mon', 'tue', 'wed', 'thu', 'fri'],
  zone: 'Europe/Berlin',
}
const evening: FixedWake = { time: '18:30', zone: 'Asia/Tokyo' }

const loopWith = (fixed_wakes?: FixedWake[]) => ({ name: 'gardener', fixed_wakes }) as LoopView

function render(node: React.ReactNode, role: 'admin' | 'member' = 'admin') {
  const client = new QueryClient()
  client.setQueryData(['session'], { name: 'robin', role })
  return renderToStaticMarkup(<QueryClientProvider client={client}>{node}</QueryClientProvider>)
}

const show = (wakes?: FixedWake[], role?: 'admin' | 'member') =>
  render(<FixedWakes loop={loopWith(wakes)} />, role)

afterEach(() => vi.unstubAllGlobals())

describe('the list', () => {
  it('shows each time with its days and its zone', () => {
    const html = show([workdays, evening])
    for (const text of ['07:00', 'Mon–Fri', 'Europe/Berlin', '18:30', 'every day', 'Asia/Tokyo'])
      expect(html).toContain(text)
  })

  it('offers an admin another up to the tenth, and no eleventh', () => {
    expect(show()).toContain('Add a fixed wake time')
    expect(show(Array(9).fill(workdays))).toContain('Add a fixed wake time')
    const full = show(Array(10).fill(workdays))
    expect(full).not.toContain('Add a fixed wake time')
    // those there can still be changed
    expect(full.match(/title="Edit this wake time"/g)).toHaveLength(10)
  })

  it('shows a member the times with nothing to press, and nothing when there are none', () => {
    const html = show([workdays, evening], 'member')
    expect(html).toContain('07:00')
    expect(html).toContain('18:30')
    expect(html).not.toContain('<button')
    expect(show([], 'member')).toBe('')
    expect(show(undefined, 'member')).toBe('')
  })
})

describe('a change', () => {
  it('sends the whole list: with one added, changed or removed', async () => {
    const fetch = vi.fn(async (_path: string, _init: RequestInit) => new Response('{}'))
    vi.stubGlobal('fetch', fetch)
    const later = { ...workdays, time: '08:00' }
    await api.patchLoop('gardener', { fixed_wakes: changedList([evening], null, workdays)! })
    await api.patchLoop('gardener', { fixed_wakes: changedList([workdays, evening], workdays, later)! })
    await api.patchLoop('gardener', { fixed_wakes: changedList([workdays, evening], workdays, null)! })
    await api.patchLoop('gardener', { fixed_wakes: changedList([evening], evening, null)! })
    expect(
      fetch.mock.calls.map(([path, init]) => [path, init.method, JSON.parse(init.body as string)]),
    ).toEqual(
      [[evening, workdays], [later, evening], [evening], []].map((fixed_wakes) => [
        '/api/loops/gardener',
        'PATCH',
        { fixed_wakes },
      ]),
    )
  })
})

describe('a list that changed while the form was open', () => {
  const later = { ...workdays, time: '08:00' }

  it('keeps a time added meanwhile, wherever it landed', () => {
    expect(changedList([evening, workdays], workdays, later)).toEqual([evening, later])
    expect(changedList([evening, workdays], workdays, null)).toEqual([evening])
    expect(changedList([evening], null, workdays)).toEqual([evening, workdays])
  })

  it('has nothing to change once the time is gone or is another', () => {
    expect(changedList([evening], workdays, later)).toBeNull()
    expect(changedList([later], workdays, null)).toBeNull()
    expect(changedList([{ ...workdays, days: ['mon'] }], workdays, later)).toBeNull()
  })

  it('knows every day as no days or an empty list', () => {
    expect(changedList([{ ...evening, days: [] }], evening, null)).toEqual([])
  })
})

describe('the form', () => {
  const form = (was: FixedWake | null) =>
    render(<FixedWakeForm name="gardener" was={was} busy={false} setBusy={() => {}} onDone={() => {}} />)

  it('opens on the wake pressed, with its days on, and can remove it', () => {
    const html = form(workdays)
    expect(html).toContain('value="07:00"')
    expect(html).toContain('value="Europe/Berlin"')
    expect(html.match(/aria-pressed="true"/g)).toHaveLength(5)
    expect(html).toContain('>Save</button>')
    expect(html).toContain('>Remove</button>')
  })

  it('opens a new one on every day, with nothing to remove', () => {
    const html = form(null)
    expect(html.match(/aria-pressed="true"/g)).toHaveLength(7)
    expect(html).toContain('>Add</button>')
    expect(html).not.toContain('>Remove</button>')
  })
})

describe('the days', () => {
  it('read as a run, by name, or every day', () => {
    expect(daysLabel(undefined)).toBe('every day')
    expect(daysLabel([])).toBe('every day')
    expect(daysLabel(['fri', 'mon', 'tue', 'wed', 'thu'])).toBe('Mon–Fri')
    expect(daysLabel(['sat', 'sun'])).toBe('Sat, Sun')
    expect(daysLabel(['mon', 'tue', 'wed', 'sat'])).toBe('Mon–Wed, Sat')
  })

  it('turn off and on one by one, never to none, and all seven are every day', () => {
    expect(toggleDay(undefined, 'sun')).toEqual(['mon', 'tue', 'wed', 'thu', 'fri', 'sat'])
    expect(toggleDay(['mon', 'tue', 'wed', 'thu', 'fri', 'sat'], 'sun')).toEqual([])
    expect(toggleDay(['fri'], 'mon')).toEqual(['mon', 'fri'])
    expect(toggleDay(['mon'], 'mon')).toEqual(['mon'])
  })
})
