import { useQuery } from '@tanstack/react-query'
import { api, type CloudSettings } from '../api'
import { Copyable } from './Copyable'
import { ManageSignInSwitch } from './ManageSignIn'
import { useMay } from './Session'

// Where the management MCP is served (ADR-0067).
export const MANAGE_MCP_PATH = '/manage/mcp'

// The management MCP's address an agent is given (#1963): the cloud
// listener's, for an agent on the web, while that listener is on with an
// address, and the control room's own, for one on this machine.
export function manageAddresses(
  cloud: Pick<CloudSettings, 'listener' | 'address'> | undefined,
  origin: string,
): { cloud: string; local: string } {
  return {
    cloud: cloud?.listener.on && cloud.address ? cloud.address + MANAGE_MCP_PATH : '',
    local: origin + MANAGE_MCP_PATH,
  }
}

// For an admin, in Settings → Management tokens, beside the mint and the
// sign-in switch; for a member, who sees neither, in a section of its own
// with the same addresses and who does the rest.
export function ManageAddress() {
  const manage = useMay()('manage')
  const { data: cloud } = useQuery({ queryKey: ['cloud'], queryFn: api.cloudSettings })
  const { data: signIn } = useQuery({ queryKey: ['manage-signin'], queryFn: api.manageSignIn })
  return (
    <ManageAddressView
      addresses={manageAddresses(cloud, window.location.origin)}
      signIn={!!signIn?.on}
      manage={manage}
    />
  )
}

// A member's Settings has no management tokens: the addresses, to give an
// agent an admin then lets in, and whether agents can sign in, to read.
export function ManageAddressSection() {
  return (
    <section className="management-tokens">
      <h2 className="section-head">Management MCP</h2>
      <ManageAddress />
      <ManageSignInSwitch />
    </section>
  )
}

export function ManageAddressView({
  addresses,
  signIn,
  manage,
}: {
  addresses: { cloud: string; local: string }
  signIn: boolean
  manage: boolean
}) {
  return (
    <div className="manage-address">
      <span className="manage-address-label">The management MCP's address</span>
      <dl className="manage-address-list">
        {addresses.cloud && (
          <div className="manage-address-row">
            <dt>For an agent on the web</dt>
            <dd>
              <Copyable text={addresses.cloud} />
            </dd>
          </div>
        )}
        <div className="manage-address-row">
          <dt>For an agent on this machine</dt>
          <dd>
            <Copyable text={addresses.local} />
          </dd>
        </div>
      </dl>
      {!addresses.cloud && (
        <p className="manage-address-note">
          An agent on the web, such as ChatGPT, reaches the hub through the cloud listener, which is off or
          has no address. {manage ? 'Set it up under Cloud above.' : 'An admin sets it up in Settings.'}
        </p>
      )}
      <p className="manage-address-note">
        {/* who approves a sign-in, the switch below says */}
        {signIn
          ? 'An agent that signs in needs only this address.'
          : manage
            ? 'The agent also needs a token, minted below.'
            : 'The agent also needs a token, which an admin mints.'}
      </p>
    </div>
  )
}
