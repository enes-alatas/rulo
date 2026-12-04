import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import type { LoopView } from './api'
import { hubToolName, isHubServer, serverLabel } from './hubServer'
import { MCPReach } from './components/MCPReach'
import { Timeline } from './components/Timeline'

describe("the hub's own server", () => {
  it('is the server keyed rulo or spool, and reads Rulo', () => {
    expect(isHubServer('rulo')).toBe(true)
    expect(isHubServer('spool')).toBe(true)
    expect(isHubServer('github')).toBe(false)
    expect(serverLabel('rulo')).toBe('Rulo')
    expect(serverLabel('spool')).toBe('Rulo')
    expect(serverLabel('github')).toBe('github')
  })
  it("names its tools without the key, and no other server's", () => {
    expect(hubToolName('mcp__rulo__send_message')).toBe('send_message')
    expect(hubToolName('mcp__spool__send_message')).toBe('send_message')
    expect(hubToolName('mcp__github__create_issue')).toBeUndefined()
    expect(hubToolName('mcp__spool__')).toBeUndefined()
    expect(hubToolName('Bash')).toBeUndefined()
  })
})

describe("a session's servers", () => {
  const loop = (name: string) =>
    ({ mcp_servers: [{ name, status: 'connected', tool_count: 1 }] }) as unknown as LoopView
  it('lists the hub server as Rulo under either key', () => {
    for (const key of ['rulo', 'spool']) {
      const html = renderToStaticMarkup(<MCPReach loop={loop(key)} />)
      expect(html).toContain('Rulo <span class="ok">(connected)</span> · 1 tool')
      expect(html).not.toContain(key)
    }
  })
})

describe("a transcript's tool calls", () => {
  const call = (name: string) =>
    renderToStaticMarkup(
      <Timeline
        entries={[{ kind: 'assistant', id: 1, ts: 0, blocks: [{ type: 'tool_use', name, input: {} }] }]}
        liveText=""
      />,
    )
  it("shows the hub's tool by its name, marked as Rulo's", () => {
    for (const key of ['rulo', 'spool']) {
      const html = call(`mcp__${key}__send_message`)
      expect(html).toContain('<span class="tool-name">send_message</span> · Rulo')
      expect(html).not.toContain(`mcp__${key}`)
    }
  })
  it('shows any other tool as the session named it', () => {
    expect(call('mcp__github__create_issue')).toContain(
      '<span class="tool-name">mcp__github__create_issue</span> ',
    )
  })
})
