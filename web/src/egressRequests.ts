import { ApiError, type EgressRequest } from './api'

// What allowing a request opens, in words: "ports 80 and 443", or the one
// port its host names.
export function opens(ports: string[]): string {
  return ports.length === 1 ? `port ${ports[0]} only` : `ports ${ports.join(' and ')}`
}

// Who an allowed host is for: the loops of the request's team, or every
// docker loop on the hub.
export function allowedFor(request: Pick<EgressRequest, 'team' | 'allowed_for'>): string {
  return request.allowed_for === 'team' ? `team ${request.team}` : 'every docker loop'
}

// The loops that still ask: one that was deleted or changed team doesn't.
export function stillAsking(request: Pick<EgressRequest, 'loops'>) {
  return request.loops.filter((ask) => !ask.withdrawn_at)
}

// What the admin has opened on a request's page.
export type Step = 'shown' | 'allowing' | 'rejecting'

// What the page offers: the choice of who gets the host, the note of a
// reject, a way back into a rejected request, or nothing. The request is read
// again while the page is open, so a step holds only in the state it was
// opened in: once another admin decides, or the last loop leaves, it is over.
export function offered(
  request: Pick<EgressRequest, 'state' | 'loops'>,
  step: Step,
): 'choice' | 'note' | 'allow-after-all' | 'nothing' {
  if (request.state === 'pending') return step === 'rejecting' ? 'note' : 'choice'
  if (request.state === 'rejected' && stillAsking(request).length > 0)
    return step === 'allowing' ? 'choice' : 'allow-after-all'
  return 'nothing'
}

// Sends a decision, and answers the request as it now stands: as decided
// here, or, when another admin was first, as they decided it (not `taken`).
export async function decideOrRead(
  send: () => Promise<EgressRequest>,
  read: () => Promise<EgressRequest>,
): Promise<{ request: EgressRequest; taken: boolean }> {
  try {
    return { request: await send(), taken: true }
  } catch (e) {
    if (e instanceof ApiError && e.code === 'egress_request_decided')
      return { request: await read(), taken: false }
    throw e
  }
}

// The address of the Egress dialog, open over Settings (#2070).
export const EGRESS_PARAM = 'egress'
export const EGRESS_DIALOG = `/settings?${EGRESS_PARAM}`

// Where the Egress dialog shows a request just decided: an allowed host on
// the list it went to, a rejected request under Rejected. It travels as the
// navigation's state, so the address opens the dialog plainly.
export type Decided = { rejected: true } | { rejected: false; team: string; host: string }

export function decidedOn(request: Pick<EgressRequest, 'state' | 'team' | 'allowed_for' | 'host'>): Decided {
  if (request.state === 'rejected') return { rejected: true }
  return { rejected: false, team: request.allowed_for === 'team' ? request.team : '', host: request.host }
}
