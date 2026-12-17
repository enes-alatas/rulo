import type { OAuthRequest } from './api'

const KEYS = [
  'client_id',
  'redirect_uri',
  'response_type',
  'state',
  'code_challenge',
  'code_challenge_method',
  'resource',
  'scope',
] as const satisfies readonly (keyof OAuthRequest)[]

// The sign-in an agent's redirect carried, as the approval API takes it
// (ADR-0067): each parameter it names, '' for one it left out, and nothing
// else. The page checks none of it; the hub does.
export function oauthRequestFrom(search: string): OAuthRequest {
  const params = new URLSearchParams(search)
  return Object.fromEntries(KEYS.map((key) => [key, params.get(key) ?? ''])) as unknown as OAuthRequest
}
