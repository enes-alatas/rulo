import { ApiError, type EgressRequest, type EgressRequestHost } from './api'

// What allowing a host opens, in words: "ports 80 and 443", or the one
// port its host names.
export function opens(ports: string[]): string {
  return ports.length === 1 ? `port ${ports[0]} only` : `ports ${ports.join(' and ')}`
}

// Who an allowed host is for: the loops of the request's team, or every
// docker loop on the hub.
export function allowedFor(team: string, list?: EgressRequestHost['allowed_for']): string {
  return list === 'team' ? `team ${team}` : 'every docker loop'
}

// One loop's ask, with the hosts of the request it is for: all of them for
// the loop that made it, and those a teammate asked for since.
export interface Ask {
  loop: string
  reason: string
  asked_at: number
  withdrawn: boolean
  hosts: string[]
}

// Who asks in the request. A loop that took it back, was deleted or changed
// team no longer asks, though its ask for a host allowed before it left
// says nothing of that: so one that took back an ask, and has none on a host to
// decide, has left.
export function asks(request: Pick<EgressRequest, 'state' | 'hosts'>): Ask[] {
  const found = new Map<string, Ask & { live: boolean }>()
  const open = toDecide(request)
  for (const host of request.hosts)
    for (const { loop, reason, asked_at, withdrawn_at } of host.loops) {
      const key = JSON.stringify([loop, asked_at, reason])
      const ask = found.get(key) ?? { loop, reason, asked_at, withdrawn: false, hosts: [], live: false }
      ask.hosts.push(host.host)
      if (withdrawn_at) ask.withdrawn = true
      else if (open.includes(host)) ask.live = true
      found.set(key, ask)
    }
  return [...found.values()].map(({ live, ...ask }) => ({ ...ask, withdrawn: ask.withdrawn && !live }))
}

// The hosts a decision on the request covers, as the hub's ToDecide has it:
// those in the request's own state that a loop still asks for. One allowed by
// hand meanwhile is not among them.
export function toDecide(request: Pick<EgressRequest, 'state' | 'hosts'>): EgressRequestHost[] {
  return request.hosts.filter(
    (host) => host.state === request.state && host.loops.some((ask) => !ask.withdrawn_at),
  )
}

// Whether the page may draw the request as just read again in place of the one
// the admin has in front of them. A new version may not: its hosts would come
// in under a live button, and the press meant for the old ones would decide
// them. The admin sees it once the hub refuses the old one. A request that is
// decided by now has no such button.
export function follows(shown: EgressRequest, read: EgressRequest): boolean {
  return read.version === shown.version || (shown.state === 'pending' && read.state !== 'pending')
}

// The hosts the last decision on the request was about, all with the same
// decision; none while it is pending.
export function lastDecided(request: Pick<EgressRequest, 'state' | 'hosts'>): EgressRequestHost[] {
  if (request.state === 'pending') return []
  const inState = request.hosts.filter((host) => host.state === request.state)
  const at = Math.max(...inState.map((host) => host.decided_at ?? 0))
  const last = inState.find((host) => (host.decided_at ?? 0) === at)
  return inState.filter((host) => (host.decided_at ?? 0) === at && host.allowed_for === last?.allowed_for)
}

// Which hosts one decision covers, said before it is taken; '' for a request
// of one host, where there is nothing to tell apart.
export function covers(request: Pick<EgressRequest, 'state' | 'hosts'>): string {
  const hosts = toDecide(request)
  if (request.hosts.length === 1) return ''
  if (hosts.length === 1) return `Your decision covers ${hosts[0].host} alone.`
  if (hosts.length === request.hosts.length) return `Your decision covers all ${hosts.length} hosts at once.`
  return `Your decision covers the ${hosts.length} hosts ${request.state === 'pending' ? 'still waiting' : 'that were rejected'}.`
}

// What the admin has opened on a request's page.
export type Step = 'shown' | 'allowing' | 'rejecting'

// What the page offers: the choice of who gets the host, the note of a
// reject, a way back into a rejected request, or nothing. The request is read
// again while the page is open, so a step holds only in the state it was
// opened in: once another admin decides, or the last loop leaves, it is over.
export function offered(
  request: Pick<EgressRequest, 'state' | 'hosts'>,
  step: Step,
): 'choice' | 'note' | 'allow-after-all' | 'nothing' {
  if (request.state === 'pending') return step === 'rejecting' ? 'note' : 'choice'
  if (request.state === 'rejected' && toDecide(request).length > 0)
    return step === 'allowing' ? 'choice' : 'allow-after-all'
  return 'nothing'
}

// Sends a decision, and answers the request as it now stands: 'taken' here;
// already 'decided', when another admin was first; or 'changed', when it is no
// longer the one the admin read, and nothing was decided.
export async function decideOrRead(
  send: () => Promise<EgressRequest>,
  read: () => Promise<EgressRequest>,
): Promise<{ request: EgressRequest; came: 'taken' | 'decided' | 'changed' }> {
  try {
    return { request: await send(), came: 'taken' }
  } catch (e) {
    if (e instanceof ApiError && e.code === 'egress_request_decided')
      return { request: await read(), came: 'decided' }
    if (e instanceof ApiError && e.code === 'egress_request_changed')
      return { request: await read(), came: 'changed' }
    throw e
  }
}

// How many requests wait, said away from the Egress section.
export function requestsWaiting(count: number): string {
  return `${count} egress request${count === 1 ? '' : 's'} waiting`
}

// The address of the Egress dialog, open over Settings (#2070).
export const EGRESS_PARAM = 'egress'
export const EGRESS_DIALOG = `/settings?${EGRESS_PARAM}`

// Where the Egress dialog shows a request just decided: allowed hosts on the
// list they went to, a rejected request under Rejected. It travels as the
// navigation's state, so the address opens the dialog plainly.
export type Decided = { rejected: true } | { rejected: false; team: string; hosts: string[] }

export function decidedOn(request: EgressRequest): Decided {
  if (request.state === 'rejected') return { rejected: true }
  const allowed = lastDecided(request)
  return {
    rejected: false,
    team: allowed[0]?.allowed_for === 'team' ? request.team : '',
    hosts: allowed.map(({ host }) => host),
  }
}
