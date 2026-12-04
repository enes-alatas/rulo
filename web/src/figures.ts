// The Activity page's figures strip (#1301): a loop's figures from Langfuse,
// as the hub serves them (#1300), said in the page's words.

import type { Figures, FiguresTurn, FiguresWindow, LoopFigures } from './api'
import { formatAgo } from './format'
import { docsPage } from './docs'
import { hubToolName } from './hubServer'

export const FIGURES_WINDOWS: FiguresWindow[] = ['1h', '24h', '7d', '30d']
export const DEFAULT_WINDOW: FiguresWindow = '24h'

// Where an operator turns traces on: the control room holds no Langfuse
// settings (#1298), the hub's env file does (#1388).
export const LANGFUSE_DOCS = docsPage('guides/langfuse/')

// A window picked from the URL, or the default for anything else.
export function figuresWindow(raw: string | null): FiguresWindow {
  return FIGURES_WINDOWS.find((w) => w === raw) ?? DEFAULT_WINDOW
}

// A loop's figures for a window, cached apart from every other window's,
// so picking another window asks the hub for that one.
export function figuresKey(loop: string, window: FiguresWindow) {
  return ['figures', loop, window] as const
}

// How often to ask again: at the hub's own refresh period rather than the
// room's 15s default, so an open page sees pending resolve and figures turn
// stale without asking for every loop's far faster than the hub's cache
// can change; never under the default. Not at all while there is no
// answer, which is a hub without the route.
export function figuresRefetch(f: LoopFigures | undefined): number | false {
  return f ? Math.max(f.refresh_sec, 15) * 1000 : false
}

// A count and its noun, one turn or 2 turns.
export function count(n: number, noun: string): string {
  return `${n} ${noun}${n === 1 ? '' : 's'}`
}

// The turn the line under the bars reads: the one under the pointer, or
// the newest. A refetch can shorten the turns under a held pointer.
export function turnAt(length: number, at: number | null): number {
  return at === null || at >= length ? length - 1 : at
}

// A duration as it reads at a glance: 900ms, 41s, 3m 2s, 1h 4m.
export function formatDuration(ms: number): string {
  if (ms < 1000) return `${Math.round(ms)}ms`
  const s = Math.round(ms / 1000)
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  if (m < 60) return s % 60 ? `${m}m ${s % 60}s` : `${m}m`
  return m % 60 ? `${Math.floor(m / 60)}h ${m % 60}m` : `${Math.floor(m / 60)}h`
}

// The window's spend over the hub's turns it sums, and its tokens over
// Langfuse's traces they come from (#1516): the two counts drift apart
// while Langfuse is stale. Zero turns read as zero.
export function perTurn(f: Figures): {
  cost: number
  input: number
  output: number
  cacheRead: number
} {
  const n = f.turns || 1
  return {
    cost: f.cost_usd / (f.cost_turns || 1),
    input: Math.round(f.tokens.input / n),
    output: Math.round(f.tokens.output / n),
    cacheRead: Math.round(f.tokens.cache_read / n),
  }
}

// The tools by calls, the first few by name and the rest folded into one
// row, so a long tail doesn't push the strip down the page.
export const TOOLS_SHOWN = 6
export interface ToolRow {
  name: string
  calls: number
  failures: number
  // the calls against the most-called tool's, for the bar
  share: number
  other?: number
  // one of the hub's own tools, shown by its name and marked as Rulo's
  hub?: boolean
}
export function toolMix(tools: Figures['tools']): ToolRow[] {
  // The hub's own tools read by their names, and a week that spans the
  // rename holds the same tool under both server keys: one row each.
  const merged = new Map<string, { name: string; calls: number; failures: number; hub?: boolean }>()
  for (const t of tools) {
    const hub = hubToolName(t.name)
    const name = hub ?? t.name
    const key = hub === undefined ? `tool:${name}` : `hub:${name}`
    const row = merged.get(key)
    if (row) {
      row.calls += t.calls
      row.failures += t.failures
    } else
      merged.set(key, { name, calls: t.calls, failures: t.failures, ...(hub !== undefined && { hub: true }) })
  }
  const sorted = [...merged.values()].sort((a, b) => b.calls - a.calls)
  const top = sorted[0]?.calls || 1
  const rows: ToolRow[] = sorted.slice(0, TOOLS_SHOWN).map((t) => ({ ...t, share: t.calls / top }))
  const rest = sorted.slice(TOOLS_SHOWN)
  if (rest.length > 0) {
    const calls = rest.reduce((n, t) => n + t.calls, 0)
    rows.push({
      name: rest.length === 1 ? rest[0].name : `${rest.length} other tools`,
      ...(rest.length === 1 && rest[0].hub && { hub: true }),
      calls,
      failures: rest.reduce((n, t) => n + t.failures, 0),
      share: calls / top,
      other: rest.length,
    })
  }
  return rows
}

// Each turn's spend against the window's most expensive, for the bars.
export function turnShares(turns: FiguresTurn[]): number[] {
  const top = Math.max(0, ...turns.map((t) => t.cost_usd))
  return turns.map((t) => (top > 0 ? t.cost_usd / top : 0))
}

// A card's bars (#1637): at most max columns, so they fit the card whatever
// the turn count. Past max turns, each column is a run of consecutive turns,
// oldest first as the turns are, split evenly so runs differ by one turn at
// most. A column is drawn at its run's mean spend, so its height doesn't
// depend on how many turns it holds, against the highest column's. It is
// failed if any of its turns failed, so a failure is never averaged away.
export const CARD_BARS = 60

export function turnColumns(turns: FiguresTurn[], max = CARD_BARS): { share: number; failed: boolean }[] {
  const count = Math.min(turns.length, max)
  const columns: { mean: number; failed: boolean }[] = []
  for (let k = 0; k < count; k++) {
    const run = turns.slice(
      Math.floor((k * turns.length) / count),
      Math.floor(((k + 1) * turns.length) / count),
    )
    columns.push({
      mean: run.reduce((sum, t) => sum + t.cost_usd, 0) / run.length,
      failed: run.some((t) => t.failed),
    })
  }
  const top = Math.max(0, ...columns.map((c) => c.mean))
  return columns.map((c) => ({ share: top > 0 ? c.mean / top : 0, failed: c.failed }))
}

// What the strip says in place of figures, or null when it has them.
export function figuresLine(f: LoopFigures): string | null {
  switch (f.langfuse) {
    case 'ok':
    case 'stale':
      return f.figures ? null : 'No figures yet.'
    case 'pending':
      return 'Traces are on; the first figures arrive at the next fetch.'
    case 'off':
      return 'Traces are off, so there are no figures to show.'
    case 'unsupported':
      return 'A cloud loop sends no traces, so it has no figures.'
  }
}

// How old the figures are: always said, and as a warning once the hub
// couldn't refresh them, so last figures never pass for current ones.
export function figuresAge(f: LoopFigures, now: number): { text: string; stale: boolean } | null {
  if (!f.figures || f.fetched_at === 0) return null
  const ago = formatAgo(f.fetched_at, now)
  return f.langfuse === 'stale'
    ? { text: `Langfuse isn't answering: these are from ${ago}`, stale: true }
    : { text: `from Langfuse · ${ago}`, stale: false }
}

// The overview's cards (#1301): every loop's figures for the window, a
// card each. A hub with no Langfuse says so once, not on every card; a
// cloud loop, which never has figures, doesn't count against that.
export function allOff(answers: LoopFigures[]): boolean {
  return (
    answers.some((a) => a.langfuse === 'off') &&
    answers.every((a) => a.langfuse === 'off' || a.langfuse === 'unsupported')
  )
}

// What a card says in place of figures, short, or null when it has them.
export function cardLine(f: LoopFigures): string | null {
  switch (f.langfuse) {
    case 'ok':
    case 'stale':
      return f.figures ? null : 'no figures yet'
    case 'pending':
      return 'traces on, figures at the next fetch'
    case 'off':
      return 'traces off'
    case 'unsupported':
      return 'a cloud loop sends no traces'
  }
}

// A team's figures on Activity (#1563): its loops' spend, turns and failed
// turns summed, from the loops that have figures; null when none has. No
// median: a team's is not the sum of its loops', and the cards under the
// heading carry each loop's.
export function teamFigures(
  answers: LoopFigures[],
): Pick<Figures, 'cost_usd' | 'turns' | 'failed_turns'> | null {
  const served = answers.flatMap((a) => (a.figures ? [a.figures] : []))
  if (served.length === 0) return null
  return {
    cost_usd: served.reduce((sum, f) => sum + f.cost_usd, 0),
    turns: served.reduce((sum, f) => sum + f.turns, 0),
    failed_turns: served.reduce((sum, f) => sum + f.failed_turns, 0),
  }
}
