import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { EgressView } from './api'
import { addHosts, portError } from './egress'
import { AddHostsDialog, EgressDialog } from './components/EgressSection'

// A host with a port of its own on Settings → Egress (#2023).

const view = (extra: string[]): EgressView => ({ enforced: true, built_in: [], extra })

function answer(status: number, body: unknown) {
  const fetch = vi.fn(async () => new Response(JSON.stringify(body), { status }))
  vi.stubGlobal('fetch', fetch)
  return fetch
}

function render(node: React.ReactNode, data = view([])) {
  const client = new QueryClient()
  client.setQueryData(['egress'], data)
  client.setQueryData(['loops'], [])
  return renderToStaticMarkup(<QueryClientProvider client={client}>{node}</QueryClientProvider>)
}

afterEach(() => vi.unstubAllGlobals())

describe('an entry with a port', () => {
  it('is sent as typed, for the hub or a team, and listed with its port', async () => {
    for (const team of ['', 'docs']) {
      const fetch = answer(200, view(['db.example.com:5432']))
      const after = await addHosts(['db.example.com:5432'], team)
      expect(fetch).toHaveBeenCalledWith(
        '/api/settings/egress/hosts',
        expect.objectContaining({
          body: JSON.stringify({ host: 'db.example.com:5432', ...(team && { team }) }),
        }),
      )
      expect(render(<EgressDialog onClose={() => {}} />, after)).toContain('<code>db.example.com:5432</code>')
    }
  })

  it('is refused on the page, with nothing sent, when the port is no port', async () => {
    const fetch = answer(200, view([]))
    for (const port of ['0', '65536', '70000', 'https', '54x2', '-1', '5432.5', '']) {
      await expect(addHosts([`db.example.com:${port}`], '')).rejects.toThrow('a number from 1 to 65535')
    }
    expect(fetch).not.toHaveBeenCalled()
  })

  it("shows the hub's own reason when the hub refuses it", async () => {
    answer(400, { error: "this would open the hub's own machine", code: 'egress_host_invalid' })
    await expect(addHosts(['host.docker.internal:8080'], '')).rejects.toThrow(
      "this would open the hub's own machine",
    )
  })

  it('leaves every other fault to the hub, which names it', () => {
    for (const entry of [
      'db.example.com',
      '.example.com:1',
      'a.dev:65535',
      'https://a.dev',
      '::1',
      'a.dev/x:y',
    ]) {
      expect(portError(entry)).toBeUndefined()
    }
  })
})

describe('the note under the add box', () => {
  it('says what a port opens, and no longer points at the flag', () => {
    const html = render(<AddHostsDialog team="" onClose={() => {}} onAdded={() => {}} />)
    expect(html).toContain('<code>db.example.com:5432</code>')
    expect(html).toContain('A port opens a tunnel through the proxy.')
    expect(html).not.toContain('--egress-allow')
  })
})
