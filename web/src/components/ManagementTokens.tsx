import { useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, ApiError, type ManagementToken, type ManagementTokenScope } from '../api'
import {
  MANAGEMENT_TOKEN_SCOPES,
  managementTokenEnd,
  managementTokenEnded,
  managementTokenMade,
  managementTokenMint,
  managementTokenOwner,
  managementTokenUsed,
  withoutManagementToken,
  type ManagementTokenLife,
} from '../managementTokens'
import { Copyable } from './Copyable'
import { useMinuteClock } from './PlanUsage'
import { ManageSignInSwitch } from './ManageSignIn'

const QUERY_KEY = ['management-tokens']

// Settings' management tokens (ADR-0067, #1403): an admin mints a token for an
// agent of their own, sees it once, and revokes it. The token is held in
// this section's state alone, never in the query cache, so leaving the page
// drops it for good: the hub keeps only its hash.
export function ManagementTokensSection() {
  const qc = useQueryClient()
  const { data: tokens, error: loadError } = useQuery({ queryKey: QUERY_KEY, queryFn: api.managementTokens })
  const [name, setName] = useState('')
  const [life, setLife] = useState<ManagementTokenLife>('default')
  const [ticked, setTicked] = useState<ReadonlySet<ManagementTokenScope>>(new Set())
  const [minted, setMinted] = useState<{ name: string; token: string } | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const now = useMinuteClock()

  const run = async (request: () => Promise<void>) => {
    setBusy(true)
    setError('')
    try {
      await request()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
      void qc.invalidateQueries({ queryKey: QUERY_KEY })
    }
  }

  const mint = () =>
    run(async () => {
      const tokenName = name.trim()
      const token = await api.mintManagementToken(managementTokenMint(tokenName, life, ticked))
      setMinted({ name: tokenName, token })
      setName('')
      setLife('default')
      setTicked(new Set())
    })

  const revoke = (token: ManagementToken) => {
    if (
      !confirm(
        `Revoke the management token ${token.name}? An agent holding it is refused at its next call, and the token can't be brought back.`,
      )
    )
      return
    void run(async () => {
      await api.revokeManagementToken(token.id)
      qc.setQueryData<ManagementToken[]>(QUERY_KEY, (list) => list && withoutManagementToken(list, token.id))
    })
  }

  const ready = name.trim() !== '' && ticked.size > 0

  // A hub that predates the routes is not a failed load: say what to do.
  const missing = loadError instanceof ApiError && loadError.status === 404

  return (
    <section className="management-tokens">
      <h2 className="section-head">Management tokens</h2>
      <p className="page-lede">
        A token for an agent of your own, to look after this hub through Rulo's management MCP in place of the
        operator token. What it can do is the scopes it is minted with, fixed for its life. Whatever its
        scopes, it can't manage users, read a message, or mint a token.
      </p>

      <ManageSignInSwitch />

      {minted && (
        <MintedManagementToken name={minted.name} token={minted.token} onDone={() => setMinted(null)} />
      )}

      {missing ? (
        <div className="form-error" role="alert">
          This hub has no management tokens. Update Rulo to mint one here.
        </div>
      ) : loadError ? (
        <div className="form-error" role="alert">
          Could not load the management tokens:{' '}
          {loadError instanceof Error ? loadError.message : String(loadError)}
        </div>
      ) : (
        tokens && (
          <>
            <ManagementTokenList tokens={tokens} now={now} busy={busy} onRevoke={revoke} />
            <div className="form">
              <div className="field-row">
                <div className="field">
                  <label htmlFor="management-token-name">Name</label>
                  <input
                    id="management-token-name"
                    className="mono"
                    placeholder="my-agent"
                    value={name}
                    disabled={busy}
                    onChange={(e) => setName(e.target.value)}
                    onKeyDown={(e) => e.key === 'Enter' && ready && void mint()}
                  />
                </div>
                <div className="field">
                  <label htmlFor="management-token-life">Ends</label>
                  <select
                    id="management-token-life"
                    value={life}
                    disabled={busy}
                    onChange={(e) => setLife(e.target.value as ManagementTokenLife)}
                  >
                    <option value="default">in 90 days</option>
                    <option value="none">never</option>
                  </select>
                </div>
              </div>
              <fieldset className="management-token-scopes" disabled={busy}>
                <legend>Scopes</legend>
                {MANAGEMENT_TOKEN_SCOPES.map(({ scope, allows, trusted }) => (
                  <label key={scope} className="management-token-scope">
                    <input
                      type="checkbox"
                      checked={ticked.has(scope)}
                      onChange={() => setTicked((was) => toggled(was, scope))}
                    />
                    <span className="management-token-scope-text">
                      <code className="management-token-scope-name">{scope}</code>
                      <span className="management-token-scope-allows">{allows}</span>
                      {trusted && (
                        <span className="management-token-scope-warning">
                          Mint this only for an agent you trust as you trust yourself.
                        </span>
                      )}
                    </span>
                  </label>
                ))}
              </fieldset>
              {error && (
                <div className="form-error" role="alert">
                  {error}
                </div>
              )}
              <div className="management-token-mint">
                <button className="btn primary" onClick={() => void mint()} disabled={busy || !ready}>
                  {busy ? 'Minting…' : 'Mint token'}
                </button>
                {ticked.size === 0 && (
                  <span className="management-token-why">Tick a scope: a token holds at least one.</span>
                )}
              </div>
            </div>
          </>
        )
      )}
    </section>
  )
}

// The token a mint answered, shown this once with its copy button.
export function MintedManagementToken({
  name,
  token,
  onDone,
}: {
  name: string
  token: string
  onDone: () => void
}) {
  return (
    <div className="management-token-minted" role="status">
      <p>
        <strong>{name}</strong> is minted. Copy it now and give it to your agent: it is shown once, and
        leaving this page hides it for good.
      </p>
      <Copyable text={token} label="the management token" />
      <div>
        <button className="btn sm" onClick={onDone}>
          Done
        </button>
      </div>
    </div>
  )
}

// The tokens by name, owner and times, never by value; with none, what a
// token is for.
export function ManagementTokenList({
  tokens,
  now,
  busy,
  onRevoke,
}: {
  tokens: ManagementToken[]
  now: number
  busy: boolean
  onRevoke: (token: ManagementToken) => void
}) {
  if (tokens.length === 0)
    return (
      <p className="management-token-empty">
        No management tokens yet. Mint one to give an agent instead of the operator token, which is the hub's
        master key.
      </p>
    )
  return (
    <div className="management-token-list">
      {tokens.map((token) => (
        <div className="management-token-row" key={token.id}>
          <code className="management-token-name">{token.name}</code>
          {token.minted_before_scopes ? (
            <span className="management-token-unscoped">minted before scopes</span>
          ) : (
            <span className="management-token-held" aria-label="Scopes">
              {token.scopes.map((scope) => (
                <code key={scope} className="management-token-held-scope">
                  {scope}
                </code>
              ))}
            </span>
          )}
          <span className="management-token-meta">
            by {managementTokenOwner(token)} · {managementTokenMade(token)} ·{' '}
            {managementTokenUsed(token, now)} ·{' '}
            <span className={managementTokenEnded(token, now) ? 'management-token-ended' : undefined}>
              {managementTokenEnd(token, now)}
            </span>
          </span>
          <button className="btn sm danger" disabled={busy} onClick={() => onRevoke(token)}>
            Revoke
          </button>
        </div>
      ))}
    </div>
  )
}

// The ticked scopes with one ticked or unticked, as a new set so React sees
// the change.
function toggled(
  ticked: ReadonlySet<ManagementTokenScope>,
  scope: ManagementTokenScope,
): ReadonlySet<ManagementTokenScope> {
  const next = new Set(ticked)
  if (!next.delete(scope)) next.add(scope)
  return next
}
