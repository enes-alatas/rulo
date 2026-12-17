import { useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, ApiError, type ManageSignIn } from '../api'
import { useMay } from './Session'

const QUERY_KEY = ['manage-signin']

// Settings' switch for agents that sign in rather than take a pasted token
// (ADR-0067, #1946). Switching it on records this page's own origin as the
// control room's address, which the hub then publishes, so the address is
// shown and confirmed before it goes on.
export function ManageSignInSwitch() {
  const qc = useQueryClient()
  const manage = useMay()('manage')
  const { data: view, error: loadError } = useQuery({ queryKey: QUERY_KEY, queryFn: api.manageSignIn })
  const [confirming, setConfirming] = useState(false)
  const [switchedOff, setSwitchedOff] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const set = async (on: boolean) => {
    setBusy(true)
    setError('')
    try {
      const next = await api.setManageSignIn(on ? { on, address: window.location.origin } : { on })
      qc.setQueryData(QUERY_KEY, next)
      setConfirming(false)
      setSwitchedOff(!on)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
      void qc.invalidateQueries({ queryKey: QUERY_KEY })
    }
  }

  // A hub that predates the switch shows nothing here: tokens are minted
  // below without it.
  if (loadError instanceof ApiError && loadError.status === 404) return null
  if (loadError)
    return (
      <div className="form-error" role="alert">
        Could not load sign-in for agents:{' '}
        {loadError instanceof Error ? loadError.message : String(loadError)}
      </div>
    )
  if (!view) return null
  return (
    <ManageSignInView
      view={view}
      address={window.location.origin}
      manage={manage}
      confirming={confirming}
      switchedOff={switchedOff}
      busy={busy}
      error={error}
      onSwitchOn={() => setConfirming(true)}
      onConfirm={() => void set(true)}
      onCancel={() => setConfirming(false)}
      onSwitchOff={() => void set(false)}
    />
  )
}

// The switch as a line in the Cloud section's style, what it is for, the
// address to confirm before it goes on, and what switching off leaves.
// A member sees where it stands and nothing to press.
export function ManageSignInView({
  view,
  address,
  manage,
  confirming,
  switchedOff,
  busy,
  error,
  onSwitchOn,
  onConfirm,
  onCancel,
  onSwitchOff,
}: {
  view: ManageSignIn
  address: string
  manage: boolean
  confirming: boolean
  switchedOff: boolean
  busy: boolean
  error: string
  onSwitchOn: () => void
  onConfirm: () => void
  onCancel: () => void
  onSwitchOff: () => void
}) {
  return (
    <div className="manage-signin">
      <div className={`cloud-step ${view.on ? 'ok' : 'todo'}`}>
        <span className="cloud-dot" aria-hidden />
        <span className="cloud-step-title">Agents can sign in</span>
        {view.on && <span className="cloud-step-value">{view.address}</span>}
        <span className="cloud-step-end">
          <span className="cloud-step-state">{view.on ? 'on' : 'off'}</span>
          {manage && !confirming && (
            <button className="btn sm" disabled={busy} onClick={view.on ? onSwitchOff : onSwitchOn}>
              {view.on ? 'Switch off' : 'Switch on'}
            </button>
          )}
        </span>
      </div>
      <p className="manage-signin-what">
        For an agent that connects only by signing in, with no place for a token. You approve each sign-in
        here, choosing its scopes as you would at mint.
      </p>
      {confirming && (
        <div className="manage-signin-confirm" role="group" aria-label="Switch on sign-in for agents">
          <p>
            This records <code>{address}</code> as the control room's address, the one an agent sends you to
            for approval. Anyone who can reach the cloud listener can then read that address.
          </p>
          <div className="manage-signin-actions">
            <button className="btn primary" disabled={busy} onClick={onConfirm}>
              {busy ? 'Switching on…' : 'Switch on'}
            </button>
            <button className="btn" disabled={busy} onClick={onCancel}>
              Cancel
            </button>
          </div>
        </div>
      )}
      {switchedOff && !view.on && (
        <p className="manage-signin-note" role="status">
          Switched off. Tokens agents already got by sign-in keep working until you revoke them below or they
          end.
        </p>
      )}
      {error && (
        <div className="form-error" role="alert">
          The hub didn't switch it: {error}
        </div>
      )}
    </div>
  )
}
