import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { MemoryRouter } from 'react-router'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { api, type LoginModels, type ModelList, type Role, type Settings } from './api'
import { afterModelListSwitch, ListedModels, MODEL_LISTS_OFF } from './pages/Settings'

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

function render(list: ModelList, role: Role = 'admin') {
  const client = new QueryClient()
  client.setQueryData(['session'], { name: 'robin', role, must_change_password: false, via: 'password' })
  client.setQueryData(['models'], list)
  return renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <ListedModels />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}
const list = (...logins: LoginModels[]): ModelList => ({ aliases: [], custom: [], logins, read_daily: true })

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

// The switch (#2011, ADR-0076): off, the hub lists no login and refuses a
// read, so the section says so in the rows' place.
describe("Read each Claude login's model list", () => {
  const off: ModelList = { aliases: [], custom: [], logins: [], read_daily: false }
  const switchOf = (html: string) => html.match(/<input type="checkbox" role="switch"[^>]*>/)?.[0]
  it('is on above the rows while the lists are on', () => {
    const html = render(list(entry()))
    expect(switchOf(html)).toContain('checked=""')
    expect(html).toContain('once a day and offers them')
    expect(html).toContain('Read now')
  })
  it('is off with no Read now and the line saying why while they are off', () => {
    const html = render(off)
    expect(switchOf(html)).not.toContain('checked')
    expect(html).not.toContain('Read now</button>')
    expect(html).toContain(MODEL_LISTS_OFF.replace(/'/g, '&#x27;'))
    expect(html).not.toContain('once a day and offers them')
  })
  it('is not offered to a member', () => {
    expect(switchOf(render(list(entry()), 'member'))).toBeUndefined()
    expect(switchOf(render(off, 'member'))).toBeUndefined()
  })
  it('sends model_list_read_daily in a settings write', async () => {
    const fetch = vi.fn(async () => new Response(JSON.stringify({}), { status: 200 }))
    vi.stubGlobal('fetch', fetch)
    await api.setModelListReadDaily(false)
    expect(fetch).toHaveBeenCalledWith(
      '/api/settings',
      expect.objectContaining({ method: 'PUT', body: JSON.stringify({ model_list_read_daily: false }) }),
    )
  })
  it('reads the model list again after a switch, so the lists read before come back with their times', async () => {
    const client = new QueryClient()
    client.setQueryData(['models'], off)
    const settings = { model_list_read_daily: true } as Settings
    await afterModelListSwitch(client, settings)
    expect(client.getQueryState(['models'])?.isInvalidated).toBe(true)
    expect(client.getQueryData(['settings'])).toBe(settings)
  })
})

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
