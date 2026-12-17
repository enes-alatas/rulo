import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useLocation } from 'react-router'
import { api, ApiError, type ManagementTokenScope, type OAuthAuthorization, type OAuthRequest } from '../api'
import { oauthRequestFrom } from '../oauth'
import { type ManagementTokenLife } from '../managementTokens'
import { RuloGlyph } from '../components/Rulo'
import { ScopeTicks } from '../components/ScopeTicks'
import { useMay } from '../components/Session'

// The page an agent sends its operator's browser to when it signs in
// (ADR-0067, #1947). It learns who is signed in from its own /api calls,
// which carry the session where the agent's cross-site redirect does not,
// and leads with where the token would go. Nothing starts ticked, so an
// agent can't ask its way past what the admin picks, and nothing is
// remembered: the next sign-in shows the page again.
export default function SignInApproval() {
  const { search } = useLocation()
  const request = useMemo(() => oauthRequestFrom(search), [search])
  const manage = useMay()('manage')
  const { data: authorization, error } = useQuery({
    queryKey: ['oauth-authorization', search],
    queryFn: () => api.oauthAuthorization(request),
    enabled: manage,
    retry: false,
    // a check, not data to keep fresh: one per page
    refetchInterval: false,
    refetchOnWindowFocus: false,
    staleTime: Infinity,
  })

  return (
    <div className="login">
      <div className="login-card approval-card">
        <div className="wordmark">
          <RuloGlyph size={26} />
          <span className="wordmark-text">rulo</span>
        </div>
        {!manage ? (
          <MemberNotice />
        ) : error ? (
          <Refused error={error} />
        ) : authorization ? (
          <Approval key={search} request={request} authorization={authorization} />
        ) : null}
      </div>
    </div>
  )
}

// A member's: who approves, and nothing to press.
export function MemberNotice() {
  return (
    <p className="approval-lede">
      An agent asks to sign in to this hub. Only an admin approves an agent, so there is nothing here for you
      to approve.
    </p>
  )
}

// A request the hub won't take: said here, and the browser goes nowhere.
export function Refused({ error }: { error: Error }) {
  const off = error instanceof ApiError && error.code === 'oauth_off'
  return (
    <>
      <h1>This sign-in can't go on</h1>
      <div className="form-error" role="alert">
        {off
          ? 'Sign-in for agents is off on this hub. An admin switches it on in Settings → Management tokens.'
          : error.message}
      </div>
      <p className="approval-lede">Nothing was sent to the agent. Start the sign-in again from the agent.</p>
    </>
  )
}

// The request the hub checked, to approve or deny. It starts with nothing
// ticked and the hub's free name and default end, every time.
export function Approval({
  request,
  authorization,
}: {
  request: OAuthRequest
  authorization: OAuthAuthorization
}) {
  const [ticked, setTicked] = useState<ReadonlySet<ManagementTokenScope>>(new Set())
  const [name, setName] = useState(authorization.token_name)
  const [life, setLife] = useState<ManagementTokenLife>('default')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  // Approve or deny, then follow the hub's redirect to the agent. On a
  // refusal the browser stays here and says why.
  const answer = async (approve: boolean) => {
    setBusy(true)
    setError('')
    try {
      const { redirect } = await api.oauthApproval({
        ...request,
        approve,
        name: name.trim(),
        scopes: authorization.scopes.filter((scope) => ticked.has(scope)),
        expires_at: life === 'none' ? 0 : authorization.expires_at,
      })
      window.location.assign(redirect)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      setBusy(false)
    }
  }

  return (
    <>
      <h1>An agent asks for a management token</h1>
      <div className="approval-to">
        <span className="approval-label">The token goes to</span>
        <code className="approval-host">{authorization.redirect_host}</code>
      </div>
      <div className="approval-agent">
        <span className="approval-label">The agent calls itself</span>
        <span>{authorization.agent_name}</span>
        <span className="approval-hint">Any agent can give itself any name.</span>
      </div>

      <ScopeTicks
        ticked={ticked}
        onChange={setTicked}
        disabled={busy}
        warning="Give this only to an agent you trust as you trust yourself."
      >
        {authorization.asked_scopes.length > 0 && (
          <p className="approval-asked">
            The agent asked for{' '}
            {authorization.asked_scopes.map((scope, i) => (
              <span key={scope}>
                {i > 0 && ', '}
                <code>{scope}</code>
              </span>
            ))}
            . It gets only what you tick.
          </p>
        )}
      </ScopeTicks>

      <div className="field-row">
        <div className="field">
          <label htmlFor="approval-name">Token name</label>
          <input
            id="approval-name"
            className="mono"
            value={name}
            disabled={busy}
            onChange={(e) => setName(e.target.value)}
          />
        </div>
        <div className="field">
          <label htmlFor="approval-life">Ends</label>
          <select
            id="approval-life"
            value={life}
            disabled={busy}
            onChange={(e) => setLife(e.target.value as ManagementTokenLife)}
          >
            <option value="default">in 90 days</option>
            <option value="none">never</option>
          </select>
        </div>
      </div>

      {error && (
        <div className="form-error" role="alert">
          {error}
        </div>
      )}
      <p className="approval-caution">Approve only an agent you have just connected yourself.</p>
      <div className="approval-actions">
        <button
          className="btn primary"
          disabled={busy || ticked.size === 0 || !name.trim()}
          onClick={() => void answer(true)}
        >
          Approve
        </button>
        <button className="btn" disabled={busy} onClick={() => void answer(false)}>
          Deny
        </button>
        {ticked.size === 0 && (
          <span className="management-token-why">Tick a scope: a token holds at least one.</span>
        )}
      </div>
    </>
  )
}
