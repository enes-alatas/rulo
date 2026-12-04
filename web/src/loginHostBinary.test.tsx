import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import Login from './pages/Login'

// The sign-in hint's command is typed on the hub's host, so it names the
// binary as that hub runs it (#1799).
const render = (name?: string) => {
  const qc = new QueryClient()
  if (name !== undefined)
    qc.setQueryData(['version'], { version: 'v1.0.0', commit: '', built_at: '', go: '', name })
  return renderToStaticMarkup(
    <QueryClientProvider client={qc}>
      <Login onSignedIn={() => {}} />
    </QueryClientProvider>,
  )
}

describe('the sign-in hint', () => {
  it('prints the name the hub runs as', () => {
    expect(render('spool')).toContain('spool user reset admin')
    expect(render('rulo')).toContain('rulo user reset admin')
  })
  it('prints rulo before the hub answers', () => {
    const html = render()
    expect(html).toContain('rulo user reset admin')
    expect(html).not.toContain('spool user')
  })
})
