import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import type { ManageSignIn } from './api'
import { ManageSignInView, pillAction } from './components/ManageSignIn'

const off: ManageSignIn = { on: false, address: '', on_at: 0 }
const on: ManageSignIn = { on: true, address: 'http://127.0.0.1:8080', on_at: 1, on_by: 'robin' }
const none = () => {}
const render = (props: Partial<Parameters<typeof ManageSignInView>[0]>) =>
  renderToStaticMarkup(
    <ManageSignInView
      view={off}
      address="http://127.0.0.1:8080"
      manage
      confirming={false}
      switchedOff={false}
      busy={false}
      error=""
      onSwitchOn={none}
      onConfirm={none}
      onCancel={none}
      onSwitchOff={none}
      {...props}
    />,
  )

describe('ManageSignInView', () => {
  it('shows an admin that it is off, as the pressed one of an Off | On pair', () => {
    const html = render({})
    expect(html).toContain('<button type="button" class="figures-window on" aria-pressed="true">Off</button>')
    expect(html).toContain('<button type="button" class="figures-window" aria-pressed="false">On</button>')
  })
  it('shows the address and what publishing it means before it goes on', () => {
    const html = render({ confirming: true })
    expect(html).toContain('This records <code>http://127.0.0.1:8080</code>')
    expect(html).toContain('Anyone who can reach the cloud listener can then read that address.')
    expect(html).toContain('>Cancel<')
    // On holds while the address waits to be confirmed
    expect(html).toContain('aria-pressed="true">On</button>')
  })
  it('shows where agents are sent while on, with Off to switch it off', () => {
    const html = render({ view: on })
    expect(html).toContain('Agents are sent to <code>http://127.0.0.1:8080</code> for approval.')
    expect(html).toContain('<button type="button" class="figures-window on" aria-pressed="true">On</button>')
    expect(html).toContain('aria-pressed="false">Off</button>')
  })
  it('says tokens already given keep working once it is switched off', () => {
    expect(render({ switchedOff: true })).toContain(
      'Tokens agents already got by sign-in keep working until you revoke them below or they end.',
    )
  })
  it('says why the hub refused', () => {
    expect(render({ error: "this hub doesn't answer to that address" })).toContain(
      'The hub didn&#x27;t switch it: this hub doesn&#x27;t answer to that address',
    )
  })
  it('gives a member where it stands and nothing to press', () => {
    const html = render({ view: on, manage: false })
    expect(html).toContain('>on<')
    expect(html).toContain('An admin approves each sign-in and chooses its scopes.')
    expect(html).not.toContain('You approve')
    expect(html).not.toContain('<button')
  })
})

describe('pillAction', () => {
  it('switches with the pill not pressed, and does nothing with the pressed one', () => {
    expect(pillAction('on', false, false)).toBe('switch-on')
    expect(pillAction('off', false, false)).toBeNull()
    expect(pillAction('off', true, false)).toBe('switch-off')
    expect(pillAction('on', true, false)).toBeNull()
  })
  it('goes back to off with Off while the address waits to be confirmed', () => {
    expect(pillAction('off', false, true)).toBe('cancel')
    expect(pillAction('on', false, true)).toBeNull()
  })
})
