import { api, type EgressGroup, type EgressView } from './api'

// Whether a change to the list is still on its way: egress is walled, and
// the proxy last loaded a list older than the current one. No
// applied_at means the proxy doesn't hold the current list and waits for
// the next docker wake, so there is nothing to poll for.
export function applying(view?: EgressView): boolean {
  return (
    !!view?.enforced &&
    view.changed_at !== undefined &&
    view.applied_at !== undefined &&
    view.applied_at < view.changed_at
  )
}

// The hosts a scope of the Egress dialog lists: the hub's under All (''),
// or a team's own, which its loops reach on top of the hub's.
export function scopeHosts(view: EgressView, scope: string): string[] {
  if (!scope) return view.extra
  return view.teams?.find((t) => t.team === scope)?.extra ?? []
}

// The egress request each of a scope's hosts came from, by host.
export function scopeRequests(view: EgressView, scope: string): Record<string, string> {
  return (scope ? view.teams?.find((t) => t.team === scope) : view)?.requests ?? {}
}

// The operator's hosts under the Egress dialog's filter (#971): those whose
// name contains it, in any case. An empty filter, or one of spaces, keeps
// them all.
export function filterHosts(hosts: string[], filter: string): string[] {
  const query = filter.trim().toLowerCase()
  return hosts.filter((host) => host.toLowerCase().includes(query))
}

export function countHosts(groups: EgressGroup[]): number {
  return groups.reduce((n, g) => n + g.hosts.length, 0)
}

// Whether the fleet's allowlist already lets a workstation reach host on
// 443, as the hub's egress.Allowlist reads it: an entry naming the host with
// no port or with :443, or a domain entry (".example.com") covering it.
export function egressAllows(view: EgressView, host: string): boolean {
  const name = host.trim().toLowerCase().replace(/\.$/, '')
  return [...view.built_in.flatMap((g) => g.hosts), ...view.extra].some((raw) => {
    const entry = raw.trim().toLowerCase()
    const colon = entry.lastIndexOf(':')
    const port = colon > 0 ? entry.slice(colon + 1) : ''
    if (port && port !== '443') return false
    const at = (port ? entry.slice(0, colon) : entry).replace(/\.$/, '')
    if (at.startsWith('.')) return name.endsWith(at) || name === at.slice(1)
    return name === at
  })
}

// What is wrong with an entry's port, before it is sent (#2023): the port of
// `host:port` is a number from 1 to 65535. Undefined for an entry with no
// port, and for one that isn't a host and a port, such as a URL or an IPv6
// address, whose fault is another and the hub names it.
export function portError(entry: string): string | undefined {
  const port = /^[^:/]+:([^:/]*)$/.exec(entry.trim())?.[1].trim()
  if (port === undefined) return undefined
  if (/^\d+$/.test(port) && Number(port) >= 1 && Number(port) <= 65535) return undefined
  return port
    ? `"${port}" is not a port: use a number from 1 to 65535.`
    : 'Give a port after the colon, a number from 1 to 65535, or leave the colon out.'
}

// The hosts a removal of the ticked ones takes (#2060): those the list shows.
// One ticked and then hidden by the filter stays, since the admin can't see it
// go.
export function tickedHosts(ticked: string[], shown: string[]): string[] {
  return shown.filter((host) => ticked.includes(host))
}

// The ticks after Select all: every host the list shows, or, when they all
// were, none of them. A tick the filter hides is left as it is.
export function tickAll(ticked: string[], shown: string[]): string[] {
  const hidden = ticked.filter((host) => !shown.includes(host))
  return tickedHosts(ticked, shown).length === shown.length ? hidden : [...hidden, ...shown]
}

// The entries in what was typed or pasted: separated by new lines, commas or
// spaces.
export function splitHosts(text: string): string[] {
  return text.split(/[\s,]+/).filter(Boolean)
}

// Adds what was typed to the hub's list, or a team's. One entry is refused
// here for its port, with nothing sent, or by the hub for its own reason.
// Many go in one add, and the hub judges them all, ports too, so its answer
// names every refused entry at once.
export async function addHosts(entries: string[], team: string): Promise<EgressView> {
  if (entries.length !== 1) return api.addEgressHosts(entries, team)
  const wrong = portError(entries[0])
  if (wrong) throw new Error(wrong)
  return api.addEgressHost(entries[0], team)
}

// The listed hosts an add put there, for the list to mark: those new to it,
// and those typed that it already had.
export function addedHosts(before: string[], after: string[], typed: string[]): string[] {
  const names = typed.map((entry) => entry.toLowerCase())
  return after.filter((host) => !before.includes(host) || names.includes(host))
}
