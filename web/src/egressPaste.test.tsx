import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { ApiError, type EgressView } from './api'
import { addedHosts, addHosts, splitHosts } from './egress'
import { RefusedHosts } from './components/EgressSection'

// Many hosts in one paste on Settings → Egress (#2030).

const view = (extra: string[]): EgressView => ({ enforced: true, built_in: [], extra })
const five = ['a.example.com', 'b.example.com', '.c.example.com', 'd.example.com:5432', 'e.example.com']

function answer(status: number, body: unknown) {
  const fetch = vi.fn(
    async (_path: string, _init: RequestInit) => new Response(JSON.stringify(body), { status }),
  )
  vi.stubGlobal('fetch', fetch)
  return fetch
}

afterEach(() => vi.unstubAllGlobals())

describe('a paste of hosts', () => {
  it('is split on new lines, commas and spaces, with nothing empty left', () => {
    for (const text of [
      five.join('\n'),
      five.join('\r\n'),
      five.join(', '),
      five.join(' '),
      `\n${five.join(',\n')},\n`,
    ]) {
      expect(splitHosts(text)).toEqual(five)
    }
    expect(splitHosts(' \n, ')).toEqual([])
    expect(splitHosts(' pkg.example.dev ')).toEqual(['pkg.example.dev'])
  })

  it('goes in one add, for the hub or a team', async () => {
    for (const team of ['', 'docs']) {
      const fetch = answer(200, view(five))
      expect((await addHosts(five, team)).extra).toEqual(five)
      expect(fetch).toHaveBeenCalledTimes(1)
      const [path, init] = fetch.mock.calls[0]
      expect(path).toBe('/api/settings/egress/hosts')
      expect(JSON.parse(init.body as string)).toEqual({ hosts: five, ...(team && { team }) })
    }
  })

  it('leaves a bad port among many to the hub, which names every fault at once', async () => {
    const refused = [
      { host: 'a.example.com:70000', reason: 'port 70000 is outside 1-65535' },
      { host: '10.0.0.1', reason: 'host names only' },
    ]
    const fetch = answer(400, { error: 'two entries refused', code: 'egress_host_invalid', refused })
    const err = await addHosts(['a.example.com:70000', 'b.example.com', '10.0.0.1'], '').catch((e) => e)
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(err).toBeInstanceOf(ApiError)
    expect(err.refused).toEqual(refused)

    const html = renderToStaticMarkup(<RefusedHosts refused={err.refused} />)
    expect(html).toContain('Nothing was added.')
    for (const { host, reason } of refused) {
      expect(html).toContain(`<code>${host}</code>`)
      expect(html).toContain(reason)
    }
  })

  it('sends one host alone as it always was', async () => {
    const fetch = answer(200, view(['a.example.com']))
    await addHosts(['a.example.com'], '')
    expect(JSON.parse(fetch.mock.calls[0][1].body as string)).toEqual({ host: 'a.example.com' })
  })

  it('marks the hosts it put on the list, and those typed that were there', () => {
    expect(addedHosts(['a.dev', 'b.dev'], ['a.dev', 'b.dev', 'c.dev'], ['B.dev', 'C.dev'])).toEqual([
      'b.dev',
      'c.dev',
    ])
  })
})
