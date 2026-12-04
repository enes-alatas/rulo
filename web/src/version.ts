// How the room names the build it is talking to, and the name it runs as.
//
// The build's facts are shown in one place, the Build section of Settings.
// The run name goes into the commands the room prints for the hub's host.
// The facts are read off when something is wrong — filing a bug, checking
// whether a server is the one that was just deployed — so they are listed
// rather than summarised, and none of them is hidden behind a hover.

import { useQuery } from '@tanstack/react-query'
import { api, type VersionInfo } from './api'

// The Rulo build this room is talking to. A constant under a running server,
// so a refetch would spend a request re-reading it.
export function useVersion() {
  return useQuery({
    queryKey: ['version'],
    queryFn: api.version,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
  })
}

// The word the room prints in a command an operator types on the hub's
// host: the name that hub runs as, so a hub upgraded from v0.9 shows spool
// there until it moves, and nowhere else (the operator, 2026-12-04, #1799).
// Rulo while the answer is in flight, and from a hub that names none.
// until 1.1 (ADR-0074)
export function hostBinaryName(info?: VersionInfo): 'rulo' | 'spool' {
  return info?.name === 'spool' ? 'spool' : 'rulo'
}

export function useHostBinaryName(): 'rulo' | 'spool' {
  return hostBinaryName(useVersion().data)
}

export interface BuildFact {
  label: string
  value: string
}

// The build, as the rows the Settings section lists.
//
// A build that knew nothing about itself reports "dev" (version.Dev on the Go
// side) and that is shown as-is: it is a true answer, and a room that showed
// nothing would leave the operator guessing. A version that has not arrived —
// the request in flight, a server too old to serve the endpoint, an endpoint
// not answering — says `unknown` rather than leaving a blank that reads as
// "no version".
//
// Every other fact is dropped when the build did not carry it: a row reading
// "Commit —" says the room is broken, when the truth is that the build never
// recorded one.
export function buildFacts(info?: VersionInfo, claudeVersion?: string): BuildFact[] {
  const facts: BuildFact[] = [{ label: 'Rulo', value: info?.version?.trim() || 'unknown' }]
  if (info?.commit?.trim()) facts.push({ label: 'Commit', value: info.commit.trim() })
  if (info?.built_at?.trim()) facts.push({ label: 'Built', value: info.built_at.trim() })
  if (info?.go?.trim()) facts.push({ label: 'Toolchain', value: info.go.trim() })
  const claude = claudeCLIVersion(claudeVersion)
  if (claude) facts.push({ label: 'Claude Code', value: claude })
  return facts
}

// What the `claude` CLI calls itself, minus its own name.
//
// `claude --version` prints `2.1.0 (Claude Code)`, which named itself because
// it used to sit unlabelled in the topbar. Under a label it stutters, so the
// trailing parenthetical goes and the version — the part a bug report quotes —
// stays exactly as reported. Anything else in those brackets is left alone: a
// build that says something other than its own name is saying something.
function claudeCLIVersion(reported?: string): string {
  const said = reported?.trim() ?? ''
  return said.replace(/\s*\(claude code\)$/i, '').trim()
}
