import { useState, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams } from 'react-router'
import { api, ApiError, type EgressList, type EgressRequest } from '../api'
import {
  allowedFor,
  decidedOn,
  decideOrRead,
  EGRESS_DIALOG,
  offered,
  opens,
  stillAsking,
  type Step,
} from '../egressRequests'
import { RuloGlyph } from '../components/Rulo'
import { messageTime } from '../components/MessageKnot'
import { useMay } from '../components/Session'

// Where the link a loop sends opens (#2045): one request for an egress host,
// for an admin to allow or reject. The host leads, as the list would store
// it, with what allowing it opens; the loop's reason is its own words, drawn
// as plain text, since a loop that read a hostile page can be talked into
// asking. The link carries no authority: a member sees that an admin
// decides, and nothing of the request.
export default function EgressRequestPage() {
  const { id = '' } = useParams()
  const manage = useMay()('manage')
  const { data: request, error } = useQuery({
    queryKey: ['egress-request', id],
    queryFn: () => api.egressRequest(id),
    enabled: manage,
  })

  return (
    <div className="login">
      <div className="login-card approval-card">
        <div className="wordmark">
          <RuloGlyph size={26} />
          <span className="wordmark-text">rulo</span>
        </div>
        {!manage ? (
          <p className="approval-lede">
            A loop asks to reach a host. Only an admin decides that, so there is nothing here for you to do.
          </p>
        ) : request ? (
          <Decision key={request.id} request={request} />
        ) : error ? (
          <NoRequest error={error} />
        ) : null}
      </div>
    </div>
  )
}

export function NoRequest({ error }: { error: Error }) {
  const gone = error instanceof ApiError && error.status === 404
  return (
    <>
      <h1>No request to show</h1>
      <div className="form-error" role="alert">
        {gone ? 'This hub has no egress request at this address.' : error.message}
      </div>
      <SettingsLink />
    </>
  )
}

// The request, with the decision it waits for or the one it got. A rejected
// one can still be allowed; an allowed or withdrawn one has nothing to press.
// A decision taken here goes back to the Egress dialog, which lists what came
// of it (#2070); one the hub refused, or another admin took first, stays.
export function Decision({ request }: { request: EgressRequest }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [list, setList] = useState<EgressList>(request.team ? 'team' : 'hub')
  const [step, setStep] = useState<Step>('shown')
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const decide = async (send: () => Promise<EgressRequest>) => {
    setBusy(true)
    setError('')
    try {
      const { request: decided, taken } = await decideOrRead(send, () => api.egressRequest(request.id))
      qc.setQueryData(['egress-request', request.id], decided)
      void qc.invalidateQueries({ queryKey: ['egress'] })
      void qc.invalidateQueries({ queryKey: ['egress-requests'] })
      if (taken) navigate(EGRESS_DIALOG, { replace: true, state: decidedOn(decided) })
      else setStep('shown')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const offer = offered(request, step)
  return (
    <>
      <h1>{request.loops.length > 1 ? 'Loops ask to reach a host' : 'A loop asks to reach a host'}</h1>
      <div className="approval-to">
        <code className="approval-host">{request.host}</code>
        <span className="approval-hint">
          {offer === 'choice' || offer === 'note' ? 'Allowing it opens' : 'Asked for'} {opens(request.ports)}.
        </span>
        {request.punycode && (
          <span className="approval-caution">
            This name is an encoded one (xn--) and may imitate another. Check it before you allow it.
          </span>
        )}
      </div>
      {request.loops.map((ask) => (
        <div className="egress-ask" key={`${ask.loop} ${ask.asked_at}`}>
          <span className="egress-ask-loop">
            <b>{ask.loop}</b>
            {request.team && ` of team ${request.team}`} says, {messageTime(ask.asked_at)}
            {ask.withdrawn_at && request.state !== 'withdrawn' ? ' (no longer asks)' : ''}
          </span>
          <blockquote>{ask.reason}</blockquote>
        </div>
      ))}

      <Outcome request={request} />

      {offer === 'choice' && (
        <>
          {request.team ? (
            <div className="egress-lists" role="radiogroup" aria-label="Who gets the host">
              <ListChoice
                on={list === 'team'}
                disabled={busy}
                onPick={() => setList('team')}
                name={`Team ${request.team}`}
              >
                Only its docker loops
              </ListChoice>
              <ListChoice
                on={list === 'hub'}
                disabled={busy}
                onPick={() => setList('hub')}
                name="Every docker loop"
              >
                In any team or none
              </ListChoice>
            </div>
          ) : (
            <p className="approval-lede">
              {stillAsking(request).length > 1 ? 'These loops are' : 'This loop is'} in no team, so allowing
              the host opens it to every docker loop on this hub.
            </p>
          )}
          <p className="approval-lede">A loop can also send data to a host it can reach.</p>
        </>
      )}
      {offer === 'note' && (
        <div className="field">
          <label htmlFor="egress-reject-note">Note for the loop, optional</label>
          <textarea
            id="egress-reject-note"
            rows={2}
            maxLength={300}
            placeholder="Use the mirror instead"
            value={note}
            disabled={busy}
            autoFocus
            onChange={(e) => setNote(e.target.value)}
          />
        </div>
      )}
      {error && (
        <div className="form-error" role="alert">
          {error}
        </div>
      )}

      {offer === 'note' ? (
        <div className="approval-actions">
          <button
            className="btn danger"
            disabled={busy}
            onClick={() => decide(() => api.rejectEgressRequest(request.id, note.trim()))}
          >
            Reject
          </button>
          <button className="btn" disabled={busy} onClick={() => setStep('shown')}>
            Back
          </button>
        </div>
      ) : offer === 'choice' ? (
        <div className="approval-actions">
          <button
            className="btn primary"
            disabled={busy}
            onClick={() => decide(() => api.allowEgressRequest(request.id, list))}
          >
            Allow for {allowedFor({ team: request.team, allowed_for: list })}
          </button>
          {request.state === 'pending' ? (
            <button className="btn" disabled={busy} onClick={() => setStep('rejecting')}>
              Reject…
            </button>
          ) : (
            <button className="btn" disabled={busy} onClick={() => setStep('shown')}>
              Back
            </button>
          )}
        </div>
      ) : (
        <div className="approval-actions">
          {offer === 'allow-after-all' && (
            <button className="btn" onClick={() => setStep('allowing')}>
              Allow after all…
            </button>
          )}
          <SettingsLink />
        </div>
      )}
    </>
  )
}

function ListChoice({
  on,
  disabled,
  onPick,
  name,
  children,
}: {
  on: boolean
  disabled: boolean
  onPick: () => void
  name: string
  children: ReactNode
}) {
  return (
    <label className={`egress-list-choice${on ? ' on' : ''}`}>
      <input type="radio" name="egress-list" checked={on} disabled={disabled} onChange={onPick} />
      <span className="egress-list-name">{name}</span>
      <span className="approval-hint">{children}</span>
    </label>
  )
}

// What was decided, by whom and when, with the note a reject carried.
function Outcome({ request }: { request: EgressRequest }) {
  if (request.state === 'pending') return null
  const by = request.decided_by ? ` by ${request.decided_by}` : ''
  const at = request.decided_at ? `, ${messageTime(request.decided_at)}` : ''
  if (request.state === 'withdrawn')
    return (
      <div className="egress-outcome">
        <b>Withdrawn{at}.</b> The loop was deleted or changed team, so there is nothing to decide.
      </div>
    )
  return (
    <div className={`egress-outcome ${request.state}`}>
      <b>
        {request.state === 'allowed' ? `Allowed for ${allowedFor(request)}` : 'Rejected'}
        {by}
        {at}.
      </b>
      {request.note && <div className="egress-outcome-note">Note: {request.note}</div>}
    </div>
  )
}

function SettingsLink() {
  return (
    <Link className="egress-settings-link" to={EGRESS_DIALOG}>
      Egress in Settings
    </Link>
  )
}
