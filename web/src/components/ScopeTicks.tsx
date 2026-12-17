import type { ReactNode } from 'react'
import type { ManagementTokenScope } from '../api'
import { MANAGEMENT_TOKEN_SCOPES } from '../managementTokens'

// A management token's scopes as ticks, each with what it allows, and on the
// two that reach every credential the hub holds a warning in the words of the
// place it is given: a mint in Settings, or an agent's sign-in (ADR-0067).
export function ScopeTicks({
  ticked,
  onChange,
  warning,
  disabled = false,
  children,
}: {
  ticked: ReadonlySet<ManagementTokenScope>
  onChange: (ticked: ReadonlySet<ManagementTokenScope>) => void
  warning: string
  disabled?: boolean
  children?: ReactNode
}) {
  return (
    <fieldset className="management-token-scopes" disabled={disabled}>
      <legend>Scopes</legend>
      {MANAGEMENT_TOKEN_SCOPES.map(({ scope, allows, trusted }) => (
        <label key={scope} className="management-token-scope">
          <input
            type="checkbox"
            checked={ticked.has(scope)}
            onChange={() => onChange(toggled(ticked, scope))}
          />
          <span className="management-token-scope-text">
            <code className="management-token-scope-name">{scope}</code>
            <span className="management-token-scope-allows">{allows}</span>
            {trusted && <span className="management-token-scope-warning">{warning}</span>}
          </span>
        </label>
      ))}
      {children}
    </fieldset>
  )
}

// The ticked scopes with one ticked or unticked, as a new set so React sees
// the change.
function toggled(
  ticked: ReadonlySet<ManagementTokenScope>,
  scope: ManagementTokenScope,
): ReadonlySet<ManagementTokenScope> {
  const next = new Set(ticked)
  if (!next.delete(scope)) next.add(scope)
  return next
}
