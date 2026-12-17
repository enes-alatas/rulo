import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { ManageAddressView, manageAddresses } from './components/ManageAddress'

const origin = 'http://127.0.0.1:8080'

describe('manageAddresses', () => {
  it("gives the cloud listener's address while it is on with one, and the local one", () => {
    expect(
      manageAddresses(
        { listener: { on: true, from_flag: false }, address: 'https://hub.example.com' },
        origin,
      ),
    ).toEqual({
      cloud: 'https://hub.example.com/manage/mcp',
      local: 'http://127.0.0.1:8080/manage/mcp',
    })
  })
  it('gives no cloud address while the listener is off or has no address', () => {
    expect(
      manageAddresses(
        { listener: { on: false, from_flag: false }, address: 'https://hub.example.com' },
        origin,
      ).cloud,
    ).toBe('')
    expect(manageAddresses({ listener: { on: true, from_flag: false }, address: '' }, origin).cloud).toBe('')
    expect(manageAddresses(undefined, origin).cloud).toBe('')
  })
})

describe('ManageAddressView', () => {
  const both = { cloud: 'https://hub.example.com/manage/mcp', local: 'http://127.0.0.1:8080/manage/mcp' }
  const local = { cloud: '', local: 'http://127.0.0.1:8080/manage/mcp' }
  it('shows the cloud address to copy, and the local one', () => {
    const html = renderToStaticMarkup(<ManageAddressView addresses={both} signIn={false} manage />)
    expect(html).toContain('<code>https://hub.example.com/manage/mcp</code>')
    expect(html).toContain('<code>http://127.0.0.1:8080/manage/mcp</code>')
    expect(html).not.toContain('Set it up under Cloud above.')
  })
  it('points a hosted agent to the cloud listener while there is no cloud address', () => {
    const html = renderToStaticMarkup(<ManageAddressView addresses={local} signIn={false} manage />)
    expect(html).not.toContain('For an agent on the web')
    expect(html).toContain('reaches the hub through the cloud listener')
    expect(html).toContain('Set it up under Cloud above.')
  })
  it('says an agent that signs in needs only the address while sign-in is on, and a token otherwise', () => {
    expect(renderToStaticMarkup(<ManageAddressView addresses={both} signIn manage />)).toContain(
      'An agent that signs in needs only this address. You approve it here when it does.',
    )
    expect(renderToStaticMarkup(<ManageAddressView addresses={both} signIn={false} manage />)).toContain(
      'The agent also needs a token, minted below.',
    )
  })
  it('tells a member who mints the token and approves a sign-in, and where the cloud listener is set up', () => {
    const html = renderToStaticMarkup(<ManageAddressView addresses={local} signIn={false} manage={false} />)
    expect(html).toContain('<code>http://127.0.0.1:8080/manage/mcp</code>')
    expect(html).toContain('An admin sets it up in Settings.')
    expect(html).toContain('The agent also needs a token, which an admin mints.')
    expect(renderToStaticMarkup(<ManageAddressView addresses={both} signIn manage={false} />)).toContain(
      'An agent that signs in needs only this address, and an admin approves it.',
    )
  })
})
