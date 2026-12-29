import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useLocation, useSearchParams } from 'react-router'
import { api, ApiError, type EgressView, type RefusedHost } from '../api'
import { messageTime } from './MessageKnot'
import {
  addedHosts,
  addHosts,
  applying,
  countHosts,
  filterHosts,
  scopeHosts,
  scopeRequests,
  splitHosts,
  tickAll,
  tickedHosts,
} from '../egress'
import { EGRESS_PARAM, type Decided } from '../egressRequests'
import { Copyable } from './Copyable'
import { EgressRequests, useEgressRequests } from './EgressRequests'
import { Marked } from './Marked'
import { DisclosureIcon, PlusIcon } from './Icons'
import { StepDialog } from './StepDialog'

// The fleet's workstation egress allowlist (#542, ADR-0028): what a docker
// loop's workstation may reach. Settings shows it as a summary, and the list
// opens in a dialog (#971), so a long one neither stretches the page nor
// crowds the form that adds to it. The built-in hosts are read-only, each
// group with why it is there; the operator's own are added and removed in
// the dialog, and the hub's one egress proxy, shared by every docker loop,
// takes the list while the hub runs, so both say when it did. Cloud loops
// don't go through it: they reach what each one's environment on
// claude.ai allows (ADR-0061), which the dialog says. The address says that the
// dialog is open, so a request's page can lead back to it (#2070).
export function EgressSection() {
  const { data, error: loadError } = useEgress()
  const [params, setParams] = useSearchParams()
  const decided = useLocation().state as Decided | null
  const setOpen = (open: boolean) =>
    setParams(
      (p) => {
        if (open) p.set(EGRESS_PARAM, '')
        else p.delete(EGRESS_PARAM)
        return p
      },
      { replace: true },
    )

  // A hub from before #542 has no such route.
  const missing = loadError instanceof ApiError && loadError.status === 404

  return (
    <section className="egress">
      <h2 className="section-head">Egress</h2>
      <p className="page-lede">
        The hosts a docker loop's workstation can reach, on ports 80 and 443 unless an entry names its own. A
        change applies to every docker loop within a few seconds, with nothing restarted.
      </p>
      {missing ? (
        <div className="form-error" role="alert">
          This hub reads its extra hosts from <Copyable text="--egress-allow" /> at start. Update Rulo to edit
          them here.
        </div>
      ) : loadError ? (
        <div className="form-error" role="alert">
          Could not load the egress list: {loadError instanceof Error ? loadError.message : String(loadError)}
        </div>
      ) : !data ? null : (
        <>
          <EgressSummary view={data} onOpen={() => setOpen(true)} />
          {params.has(EGRESS_PARAM) && (
            <EgressDialog onClose={() => setOpen(false)} decided={decided ?? undefined} />
          )}
        </>
      )}
    </section>
  )
}

// What busy holds while the ticked hosts go; no entry has a space.
const REMOVING_TICKED = 'the ticked hosts'

function useEgress() {
  return useQuery({
    queryKey: ['egress'],
    queryFn: api.egress,
    // Polled only while a change is on its way to the proxy.
    refetchInterval: (query) => (applying(query.state.data) ? 1000 : false),
  })
}

// The list in a line: how many hosts, how many requests wait for a decision
// (#2047), and whether the proxy has them.
function EgressSummary({ view, onOpen }: { view: EgressView; onOpen: () => void }) {
  const builtIn = countHosts(view.built_in)
  const status = statusLine(view)
  const waiting = useEgressRequests('pending').data?.length ?? 0
  return (
    <div className="egress-summary">
      <div className={`cloud-step ${status.tone}`}>
        <span className="cloud-dot" aria-hidden />
        <span className="cloud-step-title">
          {view.extra.length === 0 ? 'No hosts of yours' : `${plural(view.extra.length, 'host')} of yours`}
        </span>
        <span className="cloud-step-value">+ {builtIn} built in</span>
        {waiting > 0 && <span className="egress-waiting">{plural(waiting, 'request')} waiting</span>}
        <span className="cloud-step-end">
          <span className="cloud-step-state">{status.text}</span>
          <button className="btn sm" onClick={onOpen}>
            Manage
          </button>
        </span>
      </div>
    </div>
  )
}

function plural(n: number, word: string): string {
  return `${n} ${word}${n === 1 ? '' : 's'}`
}

function statusLine(view: EgressView): { text: string; tone: 'ok' | 'bad' | 'todo' } {
  if (!view.enforced) return { text: 'not enforced', tone: 'bad' }
  if (applying(view)) return { text: 'applying…', tone: 'todo' }
  if (view.applied_at === undefined) return { text: 'not applied yet', tone: 'todo' }
  return { text: `applied ${messageTime(view.applied_at)}`, tone: 'ok' }
}

// The list itself: the status, the operator's hosts with their filter and
// Remove, a line on cloud loops where the hub has any, and the built-in
// hosts, folded away since none of them can change. Each list scrolls in a
// box of its own a few rows high, so the dialog keeps its filter and its + in
// view however long the list grows (#971). The + beside Your hosts opens a
// dialog of its own on top, and the hosts it adds show here, scrolled to and
// marked, as does the host of a request just allowed.
export function EgressDialog({
  onClose,
  opensOn = '',
  decided,
}: {
  onClose: () => void
  opensOn?: string
  decided?: Decided
}) {
  const allowed = decided && !decided.rejected ? decided : undefined
  const qc = useQueryClient()
  const { data } = useEgress()
  // The list the dialog shows and edits: the hub's (''), or a team's own
  // (#1765), picked as the fleet rules page picks its scope (ADR-0066).
  const [scope, setScope] = useState(allowed?.team ?? opensOn)
  // The line on cloud loops shows only on a hub that has one.
  const { data: loops } = useQuery({ queryKey: ['loops'], queryFn: api.loops })
  const hasCloudLoops = loops?.some((l) => l.runtime === 'cloud') ?? false
  const [filter, setFilter] = useState('')
  const [adding, setAdding] = useState(false)
  const [builtInOpen, setBuiltInOpen] = useState(false)
  const [added, setAdded] = useState<string[]>(allowed ? [allowed.host] : [])
  const [ticked, setTicked] = useState<string[]>([])
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')

  if (!data) return null
  const scopes = ['', ...(data.teams ?? []).map((t) => t.team)]
  // A team deleted since it was picked falls back to the hub's list.
  const shown = scopes.includes(scope) ? scope : ''
  const hosts = scopeHosts(data, shown)
  const requests = scopeRequests(data, shown)
  const extra = filterHosts(hosts, filter)
  const filtered = extra.length !== hosts.length
  const going = tickedHosts(ticked, extra)
  const pick = (next: string) => {
    setScope(next)
    setFilter('')
    setAdded([])
    setTicked([])
    setError('')
  }

  const remove = async (h: string) => {
    const who = shown ? `Team ${shown}'s loops lose` : 'Loops lose'
    if (!confirm(`Remove ${h}? ${who} it within a few seconds, mid-turn included.`)) return
    setBusy(h)
    setError('')
    try {
      qc.setQueryData(['egress'], await api.removeEgressHost(h, shown))
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy('')
    }
  }

  const removeTicked = async () => {
    const who = shown ? `Team ${shown}'s loops lose` : 'Loops lose'
    const names = going.join('\n')
    if (
      !confirm(
        `Remove ${plural(going.length, 'host')}?\n\n${names}\n\n${who} them within a few seconds, mid-turn included.`,
      )
    )
      return
    setBusy(REMOVING_TICKED)
    setError('')
    try {
      qc.setQueryData(['egress'], await api.removeEgressHosts(going, shown))
      setTicked([])
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy('')
    }
  }

  return (
    <StepDialog title="Egress" className="egress-dialog" busy={busy !== ''} onClose={onClose}>
      <EgressRequests showRejected={decided?.rejected} />
      {scopes.length > 1 && (
        <div className="figures-windows egress-scopes" role="group" aria-label="Hosts for">
          {scopes.map((option) => (
            <button
              key={option}
              type="button"
              className={`figures-window${option === shown ? ' on' : ''}`}
              aria-pressed={option === shown}
              disabled={busy !== ''}
              onClick={() => pick(option)}
            >
              {option || 'All'}
            </button>
          ))}
        </div>
      )}
      {shown ? <TeamEgressStatus view={data} team={shown} /> : <EgressStatus view={data} />}
      {error && (
        <div className="form-error" role="alert">
          <Marked text={error} />
        </div>
      )}

      <div className="egress-list-head">
        <h3 className="egress-head">
          {shown ? `Team ${shown}'s hosts` : 'Your hosts'}{' '}
          <span className="egress-count">
            {filtered ? `${extra.length} of ${hosts.length}` : hosts.length}
          </span>
        </h3>
        <button
          className="panel-action"
          onClick={() => setAdding(true)}
          disabled={busy !== ''}
          aria-label="Add hosts"
          title="Add hosts"
        >
          <PlusIcon />
        </button>
      </div>
      {shown && (
        <div className="egress-note">
          Only team {shown}'s docker loops reach these, on top of the hosts under All.
        </div>
      )}
      {hosts.length > 0 && (
        <input
          className="mono egress-filter"
          type="search"
          aria-label={shown ? `Filter team ${shown}'s hosts` : 'Filter your hosts'}
          placeholder={`Filter ${plural(hosts.length, 'host')}`}
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        />
      )}
      {hosts.length === 0 ? (
        <div className="egress-none">
          {shown
            ? 'None yet: its loops reach the hosts under All and nothing else.'
            : 'None yet: a loop reaches the built-in hosts below and nothing else.'}
        </div>
      ) : extra.length === 0 ? (
        <div className="egress-none">None of yours match.</div>
      ) : (
        <>
          {extra.length > 1 && (
            <div className="egress-ticks">
              <label>
                <input
                  type="checkbox"
                  checked={going.length === extra.length}
                  disabled={busy !== ''}
                  onChange={() => setTicked(tickAll(ticked, extra))}
                />
                Select all{filtered && ' shown'}
              </label>
              {going.length > 0 && (
                <button className="btn sm danger" disabled={busy !== ''} onClick={removeTicked}>
                  {busy === REMOVING_TICKED ? 'Removing…' : `Remove ${going.length} selected`}
                </button>
              )}
            </div>
          )}
          <div className="egress-extra egress-list">
            {extra.map((h) => (
              <Row key={h} host={h} added={added.includes(h)} scrollTo={h === added[0]}>
                {hosts.length > 1 && (
                  <input
                    type="checkbox"
                    aria-label={`Select ${h}`}
                    checked={ticked.includes(h)}
                    disabled={busy !== ''}
                    onChange={() =>
                      setTicked(ticked.includes(h) ? ticked.filter((host) => host !== h) : [...ticked, h])
                    }
                  />
                )}
                {requests[h] && (
                  <Link className="egress-from" to={`/egress-requests/${requests[h]}`}>
                    from a request
                  </Link>
                )}
                <button className="btn sm danger" disabled={busy !== ''} onClick={() => remove(h)}>
                  {busy === h ? 'Removing…' : 'Remove'}
                </button>
              </Row>
            ))}
          </div>
        </>
      )}
      {!shown && data.flag && (
        <div className="egress-note">
          From the command line (<Copyable text="--egress-allow" />
          ): {data.flag.length > 0 ? data.flag.join(', ') : 'empty'}. It seeded this list on first start; the
          list above is what applies.
        </div>
      )}

      {hasCloudLoops && (
        <div className="egress-note">
          Cloud loops don't go through this list: they reach what their environment's network access on
          claude.ai allows.
        </div>
      )}

      <h3 className="egress-head">
        <button
          className="egress-toggle"
          aria-expanded={builtInOpen}
          onClick={() => setBuiltInOpen(!builtInOpen)}
        >
          <DisclosureIcon open={builtInOpen} /> Built in
        </button>{' '}
        <span className="egress-count">{countHosts(data.built_in)}</span>
      </h3>
      {builtInOpen && (
        <div className="egress-groups egress-list">
          {data.built_in.map((g) => (
            <div className="egress-group" key={g.reason}>
              <div className="egress-reason">{g.reason}</div>
              <div className="egress-hosts">
                {g.hosts.map((h) => (
                  <code key={h}>{h}</code>
                ))}
              </div>
            </div>
          ))}
        </div>
      )}
      {adding && (
        <AddHostsDialog
          team={shown}
          onClose={() => setAdding(false)}
          onAdded={(listed) => {
            setAdding(false)
            setFilter('')
            setAdded(listed)
          }}
        />
      )}
    </StepDialog>
  )
}

// A host of the operator's, marked when just added; the first of those added
// is scrolled into view.
function Row({
  host,
  added,
  scrollTo,
  children,
}: {
  host: string
  added: boolean
  scrollTo: boolean
  children: ReactNode
}) {
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (scrollTo) ref.current?.scrollIntoView({ block: 'nearest' })
  }, [scrollTo])
  return (
    <div ref={ref} className={`egress-row${added ? ' added' : ''}`}>
      <code>{host}</code>
      {children}
    </div>
  )
}

// Adding hosts, over the list: one typed, or many pasted (#2030), sent in one
// add. What an entry may be, and the hub's reason for each it refuses, kept
// beside what was typed. The box is a row high until it holds more, and Enter
// adds, as in a one-line field; Shift+Enter starts a new line.
export function AddHostsDialog({
  team,
  onClose,
  onAdded,
}: {
  team: string
  onClose: () => void
  onAdded: (listed: string[]) => void
}) {
  const qc = useQueryClient()
  const [text, setText] = useState('')
  const [error, setError] = useState('')
  const [refused, setRefused] = useState<RefusedHost[]>([])
  const [busy, setBusy] = useState(false)
  const box = useRef<HTMLTextAreaElement>(null)
  const entries = splitHosts(text)

  // The box grows with what it holds, up to its max-height, then scrolls. On
  // mount the dialog is still closed and nothing has a height to read.
  useLayoutEffect(() => {
    const el = box.current
    if (!el || el.scrollHeight === 0) return
    el.style.height = 'auto'
    el.style.height = `${el.scrollHeight + el.offsetHeight - el.clientHeight}px`
  }, [text])

  const add = async () => {
    if (busy || entries.length === 0) return
    setBusy(true)
    setError('')
    setRefused([])
    try {
      const before = qc.getQueryData<EgressView>(['egress'])
      const after = await addHosts(entries, team)
      qc.setQueryData(['egress'], after)
      // The hub closes the pending requests a new host answers.
      void qc.invalidateQueries({ queryKey: ['egress-requests'] })
      onAdded(addedHosts(before ? scopeHosts(before, team) : [], scopeHosts(after, team), entries))
    } catch (e) {
      if (entries.length > 1 && e instanceof ApiError) setRefused(e.refused)
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <StepDialog
      title={team ? `Add hosts for team ${team}` : 'Add hosts'}
      className="egress-add-dialog"
      busy={busy}
      onClose={onClose}
    >
      <form
        className="egress-add"
        onSubmit={(e) => {
          e.preventDefault()
          add()
        }}
      >
        <textarea
          ref={box}
          className="mono"
          aria-label="Hosts"
          placeholder="pkg.example.dev or .example.com"
          rows={1}
          spellCheck={false}
          value={text}
          disabled={busy}
          data-autofocus
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== 'Enter' || e.shiftKey || e.nativeEvent.isComposing) return
            e.preventDefault()
            add()
          }}
        />
        <button className="btn primary" disabled={busy || entries.length === 0}>
          {busy ? 'Adding…' : entries.length > 1 ? `Add ${entries.length}` : 'Add'}
        </button>
      </form>
      {refused.length > 0 ? (
        <RefusedHosts refused={refused} />
      ) : (
        error && (
          <div className="form-error egress-refused" role="alert">
            <Marked text={error} />
          </div>
        )
      )}
      <div className="egress-note">One host, or many separated by new lines, commas or spaces.</div>
      <div className="egress-note">
        A name, not an address or a URL. A leading dot allows a domain and everything under it. An entry opens
        ports 80 and 443, or only the port it names, as in <code>db.example.com:5432</code>.
      </div>
      <div className="egress-note">
        A port opens a tunnel through the proxy. A program that can't use an HTTP proxy, as most database
        clients can't, also needs a tunnelling tool in the workstation.
      </div>
    </StepDialog>
  )
}

// The entries an add of many was refused for, each with the hub's reason.
// The hub adds all or none, so this says none were.
export function RefusedHosts({ refused }: { refused: RefusedHost[] }) {
  return (
    <div className="form-error egress-refused" role="alert">
      Nothing was added. Fix or remove{' '}
      {refused.length === 1 ? 'this entry' : `these ${refused.length} entries`}:
      <ul>
        {refused.map(({ host, reason }, i) => (
          <li key={i}>
            <code>{host}</code>
            <span>
              <Marked text={reason} />
            </span>
          </li>
        ))}
      </ul>
    </div>
  )
}

// Whether the list binds anything, and whether the proxy has the current
// one: the "within a few seconds" made visible.
function EgressStatus({ view }: { view: EgressView }) {
  if (!view.enforced)
    return (
      <div className="egress-status open">
        Not enforced: this hub was started with the egress filter off, so its loops can reach any site on the
        internet. The hosts below are saved, and take effect once the hub is started with the filter on.
      </div>
    )
  if (applying(view)) return <div className="egress-status pending">Applying to the running loops…</div>
  if (view.applied_at === undefined)
    return (
      <div className="egress-status pending">
        Not applied yet: the filter doesn't have this list. It takes it the next time a docker loop wakes.
      </div>
    )
  return (
    <div className="egress-status ok">
      Applied to every running docker loop at {messageTime(view.applied_at)}.
    </div>
  )
}

// The same for a team's own list. The hub sends teams_applied_at only while
// the proxy holds every team's hosts as stored (#1737), so its presence is
// the whole answer: there is no "on its way" to read from it, and an older
// stamp is a list the proxy had nothing new to copy for, as a team with no
// loops has.
function TeamEgressStatus({ view, team }: { view: EgressView; team: string }) {
  if (!view.enforced) return <EgressStatus view={view} />
  if (view.teams_applied_at === undefined)
    return (
      <div className="egress-status pending">
        Not applied yet: the filter doesn't have the teams' hosts. It takes them the next time a docker loop
        wakes.
      </div>
    )
  return (
    <div className="egress-status ok">
      Applied to team {team}'s running docker loops at {messageTime(view.teams_applied_at)}.
    </div>
  )
}
