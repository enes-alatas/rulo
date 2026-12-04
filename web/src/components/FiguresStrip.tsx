import { useState, type ReactNode } from 'react'
import { keepPreviousData, useQueries, useQuery } from '@tanstack/react-query'
import { api, type FiguresTurn, type FiguresWindow, type LoopFigures, type LoopView, type Team } from '../api'
import {
  FIGURES_WINDOWS,
  LANGFUSE_DOCS,
  allOff,
  cardLine,
  count,
  figuresRefetch,
  turnAt,
  figuresAge,
  figuresKey,
  figuresLine,
  formatDuration,
  perTurn,
  teamFigures,
  toolMix,
  turnColumns,
  turnShares,
} from '../figures'
import { formatAgo, formatTokens, formatUsd, sumCostToday } from '../format'
import { teamGroups } from '../teams'
import { RowOrb } from './LoopOrb'
import { messageTime } from './MessageKnot'
import { useMinuteClock } from './PlanUsage'
import { HUB_SERVER_LABEL } from '../hubServer'

// How the loops are doing (#1301), from the figures the hub reads back from
// Langfuse (#1300). A window to pick, then a card a loop by default, each
// with its spend, turns and turn duration over its turns' bars, under its
// team's heading once the hub has teams (#1563); a card opens that loop's
// detail: its tokens, each turn's spend, and the tools
// and failures. Numbers and names only: no trace content exists to show.
// Data is drawn in the text colour, and red marks only what failed
// (ADR-0027). A hub without the route answers 404, and the strip then
// shows nothing rather than an error, as it isn't the page's point.
export function FiguresStrip({
  loops,
  teams,
  loop,
  window,
  onLoop,
  onWindow,
}: {
  // by name, as the loop picker lists them
  loops: LoopView[]
  // the hub's teams, which group the cards (#1563); none or absent, one row
  teams?: Team[]
  // '' for the overview
  loop: string
  window: FiguresWindow
  onLoop: (name: string) => void
  onWindow: (w: FiguresWindow) => void
}) {
  const windows = (
    <div className="figures-windows" role="group" aria-label="Window">
      {FIGURES_WINDOWS.map((w) => (
        <button
          key={w}
          type="button"
          className={`figures-window${w === window ? ' on' : ''}`}
          aria-pressed={w === window}
          onClick={() => onWindow(w)}
        >
          {w}
        </button>
      ))}
    </div>
  )
  return loop === '' ? (
    <Overview loops={loops} teams={teams ?? []} window={window} windows={windows} onLoop={onLoop} />
  ) : (
    <Detail loops={loops.map((l) => l.name)} loop={loop} window={window} windows={windows} onLoop={onLoop} />
  )
}

function figuresQuery(loop: string, window: FiguresWindow) {
  return {
    queryKey: figuresKey(loop, window),
    queryFn: () => api.figures(loop, window),
    retry: false,
    refetchInterval: (q: { state: { data?: LoopFigures } }) => figuresRefetch(q.state.data),
    // another window keeps the last answer up until its own arrives
    placeholderData: keepPreviousData,
  }
}

// The cards, under a heading a team once the hub has teams (#1563): the
// team's name and its loops' figures summed, in the Fleet page's team order
// with the loops in none last, as Fleet's cards are. A hub with no team
// keeps the one row it had.
function Overview({
  loops,
  teams,
  window,
  windows,
  onLoop,
}: {
  loops: LoopView[]
  teams: Team[]
  window: FiguresWindow
  windows: ReactNode
  onLoop: (name: string) => void
}) {
  const answers = useQueries({ queries: loops.map((l) => figuresQuery(l.name, window)) })
  const views = new Map(loops.map((l) => [l.name, l]))
  const spentToday = sumCostToday(loops)
  const served = answers.flatMap((a) => (a.data ? [a.data] : []))
  if (served.length === 0) return null
  const off = allOff(served)
  const byLoop = new Map(served.map((f) => [f.loop, f]))
  const cards = (names: string[]) => (
    <div className="figures-cards">
      {names.flatMap((name) => {
        const f = byLoop.get(name)
        return f
          ? [
              <Card
                key={name}
                figures={f}
                view={views.get(name)}
                spentToday={spentToday}
                onOpen={() => onLoop(name)}
              />,
            ]
          : []
      })}
    </div>
  )
  const groups = teams.length > 0 ? teamGroups(teams, loops).filter((g) => g.loops.length > 0) : []
  return (
    <section className="figures" aria-label="Figures">
      <div className="figures-head">
        <span className="figures-title">Figures</span>
        {windows}
      </div>
      {off ? (
        <Body figures={served[0]} />
      ) : groups.length === 0 ? (
        cards(loops.map((l) => l.name))
      ) : (
        groups.map((g) => {
          const names = g.loops.map((l) => l.name)
          return (
            <div key={g.key} className="figures-team">
              <TeamHead
                name={g.team?.name ?? 'No team'}
                answers={names.flatMap((n) => byLoop.get(n) ?? [])}
              />
              {cards(names)}
            </div>
          )
        })
      )}
    </section>
  )
}

// A team's heading: its name, then its loops' spend, turns and failed turns
// summed, failures in red as on a card.
function TeamHead({ name, answers }: { name: string; answers: LoopFigures[] }) {
  const f = teamFigures(answers)
  return (
    <h2 className="figures-team-head">
      <span className="figures-team-name">{name}</span>
      {f && (
        <span className="figures-team-sum">
          {formatUsd(f.cost_usd)} · {count(f.turns, 'turn')}
          {f.failed_turns > 0 && <span className="figures-failed"> · {f.failed_turns} failed</span>}
        </span>
      )}
    </h2>
  )
}

// A loop's card: the loop as its ring and name, as on the Fleet page
// (#1525), then its spend, turns and median turn over its turns' bars, or a
// short line why there are none. It opens the loop's detail.
function Card({
  figures,
  view,
  spentToday,
  onOpen,
}: {
  figures: LoopFigures
  // the loop as the loops list has it, for its ring; absent until it does
  view?: LoopView
  spentToday: number
  onOpen: () => void
}) {
  const now = useMinuteClock()
  const line = cardLine(figures)
  const f = figures.figures
  const age = figuresAge(figures, now)
  return (
    <button type="button" className="figures-card" onClick={onOpen} title={`Open @${figures.loop}'s figures`}>
      <span className="figures-card-head">
        <span className="figures-card-name">
          {view && <RowOrb loop={view} spentToday={spentToday} />}@{figures.loop}
        </span>
        {age?.stale && <span className="figures-age stale">{formatAgo(figures.fetched_at, now)}</span>}
      </span>
      {line || !f ? (
        <span className="figures-card-line">{line}</span>
      ) : (
        <>
          <span className="figures-value">{formatUsd(f.cost_usd)}</span>
          <span className="figures-sub">
            {count(f.turns, 'turn')}
            {f.failed_turns > 0 && <span className="figures-failed"> · {f.failed_turns} failed</span>} ·{' '}
            {formatDuration(f.turn_duration_ms.p50)} median
          </span>
          {f.per_turn.length > 0 && <CardBars turns={f.per_turn} />}
        </>
      )}
    </button>
  )
}

function Detail({
  loops,
  loop,
  window,
  windows,
  onLoop,
}: {
  loops: string[]
  loop: string
  window: FiguresWindow
  windows: ReactNode
  onLoop: (name: string) => void
}) {
  const { data } = useQuery(figuresQuery(loop, window))
  if (!data) return null
  return (
    <section className="figures" aria-label="Figures">
      <div className="figures-head">
        <button type="button" className="text-button" onClick={() => onLoop('')}>
          ← All loops
        </button>
        <select
          className="panel-select"
          aria-label="Loop"
          value={loop}
          onChange={(e) => onLoop(e.target.value)}
        >
          {loops.map((name) => (
            <option key={name} value={name}>
              @{name}
            </option>
          ))}
        </select>
        {windows}
        <Age figures={data} />
      </div>
      <Body figures={data} />
    </section>
  )
}

function Age({ figures }: { figures: LoopFigures }) {
  const now = useMinuteClock()
  const age = figuresAge(figures, now)
  if (!age) return null
  return <span className={`figures-age${age.stale ? ' stale' : ''}`}>{age.text}</span>
}

function Body({ figures }: { figures: LoopFigures }) {
  const line = figuresLine(figures)
  const f = figures.figures
  if (line || !f) {
    return (
      <p className="figures-empty">
        {line}
        {figures.langfuse === 'off' && (
          <>
            {' '}
            <a href={LANGFUSE_DOCS} target="_blank" rel="noreferrer">
              Langfuse beside the hub
            </a>{' '}
            says how to turn them on.
          </>
        )}
      </p>
    )
  }
  const each = perTurn(f)
  return (
    <>
      <div className="figures-tiles">
        <Tile label="Turns" value={String(f.turns)}>
          {f.failed_turns > 0 ? (
            <span className="figures-failed">{f.failed_turns} failed</span>
          ) : (
            'none failed'
          )}
        </Tile>
        <Tile label="Spend" value={formatUsd(f.cost_usd)}>
          {formatUsd(each.cost)} a turn
        </Tile>
        <Tile label="Tokens a turn" value={`${formatTokens(each.input)} in`}>
          {formatTokens(each.output)} out · {formatTokens(each.cacheRead)} cache read
        </Tile>
        <Tile label="Turn duration" value={formatDuration(f.turn_duration_ms.p50)}>
          median · {formatDuration(f.turn_duration_ms.p95)} p95 · {formatDuration(f.turn_duration_ms.max)} max
        </Tile>
      </div>
      {f.per_turn.length > 0 && <Turns turns={f.per_turn} />}
      <div className="figures-lists">
        <div className="figures-list">
          <span className="figures-label">Tools</span>
          {f.tools.length === 0 && <span className="figures-none">no tool calls</span>}
          {toolMix(f.tools).map((t) => (
            <div key={t.name} className={`figures-tool${t.other ? ' other' : ''}`}>
              <span className="figures-tool-name" title={t.hub ? `${t.name}, ${HUB_SERVER_LABEL}'s` : t.name}>
                {t.name}
                {t.hub && <span className="figures-tool-server"> · {HUB_SERVER_LABEL}</span>}
              </span>
              <span className="figures-bar" aria-hidden="true">
                <span style={{ width: `${t.share * 100}%` }} />
              </span>
              <span className="figures-num">{t.calls}</span>
              <span className="figures-num figures-failed">{t.failures > 0 && `${t.failures} failed`}</span>
            </div>
          ))}
        </div>
        <div className="figures-list">
          <span className="figures-label">Failures</span>
          {f.failures.length === 0 && <span className="figures-none">none</span>}
          {f.failures.map((x) => (
            <div key={x.class} className="figures-failure">
              <span className="figures-failed">{x.class}</span>
              <span className="figures-num">{x.count}</span>
            </div>
          ))}
        </div>
      </div>
    </>
  )
}

function Tile({ label, value, children }: { label: string; value: string; children: ReactNode }) {
  return (
    <div className="figures-tile">
      <span className="figures-label">{label}</span>
      <span className="figures-value">{value}</span>
      <span className="figures-sub">{children}</span>
    </div>
  )
}

// Each turn's spend as a bar, oldest first, a failed turn's in red. In the
// detail, the line under the bars reads the one under the pointer, or the
// newest.
function Bars({
  turns,
  at,
  onAt,
}: {
  turns: FiguresTurn[]
  at?: number | null
  onAt?: (i: number | null) => void
}) {
  const shares = turnShares(turns)
  return (
    <span className="figures-turn-bars" aria-hidden="true" onMouseLeave={onAt && (() => onAt(null))}>
      {turns.map((turn, i) => (
        <span
          key={`${turn.started_at}-${i}`}
          className={`figures-turn${turn.failed ? ' failed' : ''}${i === at ? ' at' : ''}`}
          onMouseEnter={onAt && (() => onAt(i))}
        >
          <span style={{ height: `${Math.max(shares[i] * 100, 3)}%` }} />
        </span>
      ))}
    </span>
  )
}

// A card's bars: few enough columns to fit the card, each a run of turns
// once there are more turns than columns (#1637). The detail keeps a bar a
// turn, where each is a hover target.
function CardBars({ turns }: { turns: FiguresTurn[] }) {
  return (
    <span className="figures-turn-bars" aria-hidden="true">
      {turnColumns(turns).map((column, i) => (
        <span key={i} className={`figures-turn${column.failed ? ' failed' : ''}`}>
          <span style={{ height: `${Math.max(column.share * 100, 3)}%` }} />
        </span>
      ))}
    </span>
  )
}

function Turns({ turns }: { turns: FiguresTurn[] }) {
  const [at, setAt] = useState<number | null>(null)
  const t = turns[turnAt(turns.length, at)]
  return (
    <div className="figures-turns">
      <span className="figures-label">Spend a turn · {count(turns.length, 'turn')}</span>
      <Bars turns={turns} at={at} onAt={setAt} />
      <span className="figures-turn-line">
        {messageTime(t.started_at)} · {formatUsd(t.cost_usd)} · {formatDuration(t.duration_ms)} ·{' '}
        {formatTokens(t.input_tokens)} in · {formatTokens(t.output_tokens)} out ·{' '}
        {count(t.tool_calls, 'tool call')}
        {t.failed && <span className="figures-failed"> · failed</span>}
      </span>
    </div>
  )
}
