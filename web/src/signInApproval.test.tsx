import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { ApiError, type OAuthAuthorization } from './api'
import { oauthRequestFrom } from './oauth'
import { Approval, MemberNotice, Refused } from './pages/SignInApproval'

const authorization: OAuthAuthorization = {
  redirect_host: 'agent.example.com',
  redirect_uri: 'https://agent.example.com/callback',
  agent_name: 'Helper',
  asked_scopes: ['read', 'credentials'],
  token_name: 'helper',
  expires_at: 1,
  scopes: ['read', 'run', 'configure', 'credentials'],
}
const render = () =>
  renderToStaticMarkup(<Approval request={oauthRequestFrom('')} authorization={authorization} />)

describe('Approval', () => {
  it('leads with where the token goes, then the name the agent gave itself', () => {
    const html = render()
    const host = html.indexOf('>agent.example.com<')
    const agent = html.indexOf('>Helper<')
    expect(host).toBeGreaterThan(-1)
    expect(agent).toBeGreaterThan(host)
    expect(html).toContain('Any agent can give itself any name.')
  })
  it('lists the scopes the agent asked for as asked, with none ticked', () => {
    const html = render()
    expect(html).toContain('The agent asked for')
    expect(html).toContain('<span><code>read</code></span><span>, <code>credentials</code></span>')
    expect(html).toContain('It gets only what you tick.')
    expect(html).not.toContain('checked=""')
    expect(html).toContain('Give this only to an agent you trust as you trust yourself.')
  })
  it('offers the free token name and the 90-day end', () => {
    const html = render()
    expect(html).toContain('value="helper"')
    expect(html).toMatch(/<option value="default" selected="">in 90 days<\/option>/)
  })
  it('says above the buttons to approve only an agent just connected, and holds approve until a tick', () => {
    const html = render()
    const caution = html.indexOf('Approve only an agent you have just connected yourself.')
    expect(caution).toBeGreaterThan(-1)
    expect(html.indexOf('>Approve<')).toBeGreaterThan(caution)
    expect(html).toMatch(/<button class="btn primary" disabled="">Approve<\/button>/)
  })
})

describe('Refused', () => {
  it('shows why the hub refused, with nowhere to go', () => {
    const html = renderToStaticMarkup(
      <Refused error={new Error("the redirect URI isn't one this agent registered")} />,
    )
    expect(html).toContain('the redirect URI isn&#x27;t one this agent registered')
    expect(html).not.toContain('<a ')
    expect(html).not.toContain('<button')
  })
  it('says where sign-in is switched on while it is off', () => {
    const html = renderToStaticMarkup(
      <Refused error={new ApiError(409, 'agent sign-in is off', 'oauth_off')} />,
    )
    expect(html).toContain('An admin switches it on in Settings → Management tokens.')
  })
})

describe('MemberNotice', () => {
  it('tells a member only an admin approves, and offers nothing', () => {
    const html = renderToStaticMarkup(<MemberNotice />)
    expect(html).toContain('Only an admin approves an agent')
    expect(html).not.toContain('<button')
  })
})
