import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { api, type EgressRequest } from '../api'
import { asks, lastDecided, toDecide } from '../egressRequests'
import { DisclosureIcon } from './Icons'
import { messageTime } from './MessageKnot'
import { useMay } from './Session'

// The egress requests in a state, for an admin; nobody else may read them
// (#2043).
export function useEgressRequests(state: 'pending' | 'rejected') {
  const manage = useMay()('manage')
  return useQuery({
    queryKey: ['egress-requests', state],
    queryFn: () => api.egressRequests(state),
    enabled: manage,
  })
}

// How many requests wait for a decision: none for anyone but an admin, even
// where a list read for one is still cached.
export function useWaitingRequests(): number {
  const manage = useMay()('manage')
  const { data } = useEgressRequests('pending')
  return manage ? (data?.length ?? 0) : 0
}

// What loops asked for, over the hosts in the Egress dialog (#2047), on
// whichever list they would go: the requests waiting for a decision, then
// the rejected ones, folded away, since one can still be allowed. A row opens
// the request's page, where it is decided. `showRejected` unfolds them, for an
// admin who just rejected one.
export function EgressRequests({ showRejected = false }: { showRejected?: boolean }) {
  const { data: pending, error } = useEgressRequests('pending')
  const { data: rejected = [], error: rejectedError } = useEgressRequests('rejected')
  const [rejectedOpen, setRejectedOpen] = useState(showRejected)
  const failed = error ?? rejectedError
  if (!failed && !pending?.length && rejected.length === 0) return null
  return (
    <div className="egress-requests">
      <h3 className="egress-head">
        Requests {pending && <span className="egress-count">{pending.length}</span>}
      </h3>
      {failed && (
        <div className="form-error" role="alert">
          Could not load the requests: {failed.message}
        </div>
      )}
      {pending &&
        (pending.length > 0 ? (
          <Rows requests={pending} />
        ) : (
          <div className="egress-none">None waiting for a decision.</div>
        ))}
      {rejected.length > 0 && (
        <>
          <button
            className="egress-toggle egress-rejected"
            aria-expanded={rejectedOpen}
            onClick={() => setRejectedOpen(!rejectedOpen)}
          >
            <DisclosureIcon open={rejectedOpen} /> Rejected{' '}
            <span className="egress-count">{rejected.length}</span>
          </button>
          {rejectedOpen && <Rows requests={rejected} />}
        </>
      )}
    </div>
  )
}

function Rows({ requests }: { requests: EgressRequest[] }) {
  return (
    <div className="egress-extra egress-list">
      {requests.map((request) => (
        <Link key={request.id} className="egress-row egress-request" to={`/egress-requests/${request.id}`}>
          <span className="egress-request-hosts">
            {named(request).map(({ host }) => (
              <code key={host}>{host}</code>
            ))}
          </span>
          <span className="egress-request-by">
            {askers(request)}, {messageTime(lastDecided(request)[0]?.decided_at ?? request.created_at)}
          </span>
          <span className="btn sm">{request.state === 'pending' ? 'Review' : 'Open'}</span>
        </Link>
      ))}
    </div>
  )
}

// The hosts a row names: those a decision would cover, or every one once
// there is none to take.
function named(request: EgressRequest) {
  const hosts = toDecide(request)
  return hosts.length > 0 ? hosts : request.hosts
}

// Which loops ask for the hosts the row names, and their team; every loop that asked, once none does.
export function askers(request: EgressRequest): string {
  const waiting = asks({ ...request, hosts: named(request) })
  const asking = waiting.filter((ask) => !ask.withdrawn)
  const names = [...new Set((asking.length > 0 ? asking : waiting).map((ask) => ask.loop))].join(', ')
  return request.team ? `${names} (team ${request.team})` : names
}
