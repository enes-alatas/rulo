import { useState, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams } from 'react-router'
import { api, ApiError, type EgressList, type EgressRequest, type EgressRequestHost } from '../api'
import {
  allowedFor,
  asks,
  covers,
  decidedOn,
  decideOrRead,
  follows,
  EGRESS_DIALOG,
  lastDecided,
  offered,
  opens,
  toDecide,
  type Step,
} from '../egressRequests'
import { RuloGlyph } from '../components/Rulo'
import { messageTime } from '../components/MessageKnot'
import { useMay } from '../components/Session'

// Where the link a loop sends opens (#2045): one request for egress hosts, for
// an admin to allow or reject together (#2075). The hosts lead, as the list
// would store them, each with what allowing it opens; the loop's reason is its
// own words, drawn as plain text, since a loop that read a hostile page can be
// talked into asking. The link carries no authority: a member sees that an
// admin decides, and nothing of the request.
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
//
// A decision names the version drawn here, which stays the one the admin read
// when the page reads the request again and finds a newer one. The hub then
// refuses the decision, and the page shows the request as it is now.
export function Decision({ request: latest }: { request: EgressRequest }) {
  const [request, setRequest] = useState(latest)
  if (latest !== request && follows(request, latest)) setRequest(latest)
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [list, setList] = useState<EgressList>(request.team ? 'team' : 'hub')
  const [step, setStep] = useState<Step>('shown')
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [changed, setChanged] = useState(false)

  const decide = async (send: () => Promise<EgressRequest>) => {
    setBusy(true)
    setError('')
    try {
      const { request: decided, came } = await decideOrRead(send, () => api.egressRequest(request.id))
      qc.setQueryData(['egress-request', request.id], decided)
      setRequest(decided)
      void qc.invalidateQueries({ queryKey: ['egress'] })
      void qc.invalidateQueries({ queryKey: ['egress-requests'] })
      if (came === 'taken') navigate(EGRESS_DIALOG, { replace: true, state: decidedOn(decided) })
      else if (came === 'changed') setChanged(true)
      else setStep('shown')
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const offer = offered(request, step)
  const deciding = offer === 'choice' || offer === 'note'
  const asked = asks(request)
  const asking = new Set(asked.filter((ask) => !ask.withdrawn).map((ask) => ask.loop)).size
  const several = request.hosts.length > 1
  const covered = toDecide(request).length
  // Said on the buttons too, so nobody takes one Allow for one host.
  const them = several ? ` ${covered} ${covered === 1 ? 'host' : 'hosts'}` : ''
  return (
    <>
      <h1>
        {asked.length > 1 ? 'Loops ask' : 'A loop asks'} to reach{' '}
        {several ? `${request.hosts.length} hosts` : 'a host'}
      </h1>
      {changed && deciding && (
        <div className="egress-changed" role="status">
          This request changed while you had it open, and nothing was decided. Read it again before you
          decide.
        </div>
      )}
      {several ? (
        <ul className="egress-hosts-asked">
          {request.hosts.map((host) => (
            <HostRow key={host.host} host={host} request={request} />
          ))}
        </ul>
      ) : (
        request.hosts.map((host) => (
          <div className="approval-to" key={host.host}>
            <code className="approval-host">{host.host}</code>
            <span className="approval-hint">
              {deciding ? 'Allowing it opens' : 'Asked for'} {opens(host.ports)}.
            </span>
            {host.punycode && <Caution />}
          </div>
        ))
      )}
      {asked.map((ask) => (
        <div className="egress-ask" key={`${ask.loop} ${ask.asked_at}`}>
          <span className="egress-ask-loop">
            <b>{ask.loop}</b>
            {request.team && ` of team ${request.team}`} says
            {ask.hosts.length < request.hosts.length && ` of ${ask.hosts.join(', ')}`},{' '}
            {messageTime(ask.asked_at)}
            {ask.withdrawn && request.state !== 'withdrawn' ? ' (no longer asks)' : ''}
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
              {asking > 1 ? 'These loops are' : 'This loop is'} in no team, so allowing{' '}
              {covered > 1 ? 'the hosts opens them' : 'the host opens it'} to every docker loop on this hub.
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
      {deciding && several && <p className="egress-covers">{covers(request)}</p>}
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
            onClick={() => decide(() => api.rejectEgressRequest(request.id, note.trim(), request.version))}
          >
            Reject{them}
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
            onClick={() => decide(() => api.allowEgressRequest(request.id, list, request.version))}
          >
            Allow{them} for {allowedFor(request.team, list)}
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

// One host of several, with the ports allowing it opens, and what became of it
// where that is not the outcome the request shows for all.
function HostRow({ host, request }: { host: EgressRequestHost; request: EgressRequest }) {
  // A rejected host stays rejected when its loops leave, but no decision on the
  // request takes it up again.
  const left = host.state === 'rejected' && !host.loops.some((ask) => !ask.withdrawn_at)
  const apart = left || (host.state !== 'pending' && !lastDecided(request).includes(host))
  return (
    <li className={apart ? 'apart' : undefined}>
      <span className="egress-host-line">
        <code>{host.host}</code>
        <span className="approval-hint">{opens(host.ports)}</span>
      </span>
      {apart && (
        <span className={`egress-host-apart ${host.state}`}>
          {left ? 'No longer asked for' : decision(request.team, host)}
        </span>
      )}
      {host.punycode && <Caution />}
    </li>
  )
}

function Caution() {
  return (
    <span className="approval-caution">
      This name is an encoded one (xn--) and may imitate another. Check it before you allow it.
    </span>
  )
}

// A host's decision in a line: for whom it was allowed, or that it was
// rejected, by whom and when.
function decision(team: string, host: EgressRequestHost): string {
  const by = host.decided_by ? ` by ${host.decided_by}` : ''
  const at = host.decided_at ? `, ${messageTime(host.decided_at)}` : ''
  if (host.state === 'withdrawn') return `No longer asked for${at}`
  return `${host.state === 'allowed' ? `Allowed for ${allowedFor(team, host.allowed_for)}` : 'Rejected'}${by}${at}`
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
  const host = lastDecided(request).at(0)
  if (!host) return null
  // The hub doesn't say which: the loop took it back, was deleted or changed
  // team (#2083).
  if (request.state === 'withdrawn')
    return (
      <div className="egress-outcome">
        <b>Withdrawn{host.decided_at ? `, ${messageTime(host.decided_at)}` : ''}.</b> No loop asks for it any
        more, so there is nothing to decide.
      </div>
    )
  return (
    <div className={`egress-outcome ${request.state}`}>
      <b>{decision(request.team, host)}.</b>
      {host.note && <div className="egress-outcome-note">Note: {host.note}</div>}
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
