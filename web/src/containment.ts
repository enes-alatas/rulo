import type { Containment, LoopView } from './api'

// A docker loop's containment (ADR-0077): what its workstation runs under, a
// plain container or gVisor. A bare or cloud loop has none.

export const CONTAINMENT_LABELS: Record<Containment, string> = {
  standard: 'Standard',
  gvisor: 'gVisor',
}

export const CONTAINMENT_OPTIONS: { value: Containment; label: string }[] = [
  { value: 'standard', label: 'Standard, a Docker container' },
  { value: 'gvisor', label: "gVisor, a container kept off this machine's kernel" },
]

// Beside the choice in the new-loop form, and nowhere else: who faces the
// public is the operator's judgment, which the hub can't make (ADR-0077).
export const CONTAINMENT_ADVICE =
  'Choose gVisor for a loop that people outside your team can message, or that reads what they write, ' +
  'such as public issues. It has to be installed on this machine, and work on many files runs slower under it.'

type Contained = Pick<LoopView, 'containment' | 'workstation_containment'>

// What the workstation runs under now: the loop's page says this one, which
// a loop that hasn't moved yet doesn't share with its choice. With no
// workstation to read, the choice is what the next one is made under.
export function containmentNow(loop: Contained): Containment {
  return loop.workstation_containment || loop.containment || 'standard'
}

// That a loop hasn't moved yet, or '' once it has.
export function moveAhead(loop: Contained): string {
  const now = containmentNow(loop)
  if (!loop.containment || now === loop.containment) return ''
  return `Not moved yet: it is still ${now === 'gvisor' ? 'under gVisor' : 'in a standard container'} until its next wake.`
}
