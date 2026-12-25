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
// here, or, when another admin was first, as they decided it.
export async function decideOrRead(
  send: () => Promise<EgressRequest>,
  read: () => Promise<EgressRequest>,
): Promise<EgressRequest> {
  try {
    return await send()
  } catch (e) {
    if (e instanceof ApiError && e.code === 'egress_request_decided') return read()
    throw e
  }
}
