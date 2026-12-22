import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { api, type LoginModels, type ModelList } from './api'
import { ListedModels } from './pages/Settings'

// Settings' Models from Anthropic (#2006): a row a Claude login, with how
// many models it can run, how old the read is, why the last one failed,
// and Read now.

const now = Date.now()
const entry = (over: Partial<LoginModels> = {}): LoginModels => ({
  name: 'default',
  read_at: now - 3 * 3600_000,
  error: '',
  models: [
    { id: 'claude-opus-5-6', display_name: 'Claude Opus 5.6', context_window: 1000000, priced: false },
  ],
  ...over,
})

function render(list: ModelList) {
  const client = new QueryClient()
  client.setQueryData(['models'], list)
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <ListedModels />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}
const list = (...logins: LoginModels[]): ModelList => ({ aliases: [], custom: [], logins })

describe('Models from Anthropic', () => {
  it('names the default login and says how many models and how old the read is', () => {
    const html = render(list(entry()))
    expect(html).toContain('<code class="model-id">default</code>')
    expect(html).toContain('1 model · read 3h ago')
    expect(html).toContain('aria-label="Read now: default&#x27;s models from Anthropic"')
  })
  it('says a login was never read, and why a read failed, in its own words', () => {
    expect(render(list(entry({ name: 'ada', read_at: 0, models: [] })))).toContain('not read yet')
    const html = render(list(entry({ error: 'signed_out' })))
    expect(html).toContain(
      'The last read failed: the login is signed out. The list is from the last good read.',
    )
  })
  it('is absent on a hub that predates the list', () => {
    expect(render({ aliases: [], custom: [] })).toBe('')
  })
})

afterEach(() => vi.unstubAllGlobals())

describe('the read request', () => {
  it("posts a login's name, and no body for the default", async () => {
    const fetch = vi.fn(async () => new Response(JSON.stringify(list()), { status: 200 }))
    vi.stubGlobal('fetch', fetch)
    await api.readModels('ada')
    expect(fetch).toHaveBeenCalledWith(
      '/api/models/read',
      expect.objectContaining({ method: 'POST', body: JSON.stringify({ claude_login: 'ada' }) }),
    )
    await api.readModels()
    expect(fetch).toHaveBeenLastCalledWith('/api/models/read', expect.objectContaining({ body: undefined }))
  })
})
