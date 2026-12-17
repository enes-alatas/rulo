import { describe, expect, it } from 'vitest'
import { oauthRequestFrom } from './oauth'

describe('oauthRequestFrom', () => {
  it('takes each parameter the redirect named, decoded, and leaves out the rest', () => {
    const request = oauthRequestFrom(
      '?client_id=eyJuIjoiQ2hhdEdQVCJ9.c2ln&redirect_uri=https%3A%2F%2Fexample.com%2Fcb&response_type=code' +
        '&state=s1&code_challenge=ch&code_challenge_method=S256&scope=read+run&extra=x',
    )
    expect(request).toEqual({
      client_id: 'eyJuIjoiQ2hhdEdQVCJ9.c2ln',
      redirect_uri: 'https://example.com/cb',
      response_type: 'code',
      state: 's1',
      code_challenge: 'ch',
      code_challenge_method: 'S256',
      resource: '',
      scope: 'read run',
    })
  })
  it('sends a parameter the agent left out as empty, for the hub to judge', () => {
    expect(oauthRequestFrom('').client_id).toBe('')
  })
})
