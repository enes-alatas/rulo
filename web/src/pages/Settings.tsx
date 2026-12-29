import { useState, type CSSProperties } from 'react'
import { Link } from 'react-router'
import { QueryClient, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  api,
  ApiError,
  type CustomModel,
  type LoginModels,
  type ModelReadError,
  type Settings as SettingsView,
} from '../api'
import { customModelError, MODEL_LABEL_MAX, rotationGate } from '../forms'
import { customModelNote } from '../options'
import { formatAgo } from '../format'
import { buildFacts, useVersion } from '../version'
import { useMay, useSignOut } from '../components/Session'
import { SignOutIcon } from '../components/Icons'
import { useWaitingRequests } from '../components/EgressRequests'
import { EgressSection } from '../components/EgressSection'
import { CloudSection } from '../components/CloudSection'
import { ClaudeLoginSection } from '../components/ClaudeLogin'
import { UsersSection } from '../components/UsersSection'
import { ChatAccess } from '../components/ChatAccess'
import { LinksSection } from '../components/LinksSection'
import { CapBanners, useCloudOnly, useMinuteClock } from '../components/PlanUsage'
import { ManagementTokensSection } from '../components/ManagementTokens'
import { ManageAddressSection } from '../components/ManageAddress'
import { EGRESS_DIALOG, requestsWaiting } from '../egressRequests'
import { capFields, capGate, capReach, capValue, type CapDraft } from '../planCap'
import {
  ERROR_TURN_STOPS,
  TURN_MINUTE_STOPS,
  WAKE_MINUTE_STOPS,
  SEND_MINUTE_STOPS,
  SEND_ACK_MINUTE_STOPS,
  errorTurnsField,
  errorTurnsValue,
  minutesField,
  minutesNote,
  minutesValue,
  stepField,
  stopIndex,
  stopLabel,
} from '../health'

export default function Settings() {
  const { data: settings, error: loadError } = useQuery({ queryKey: ['settings'], queryFn: api.settings })
  const may = useMay()

  return (
    <div className="page measure">
      <h1>Settings</h1>
      <WaitingNotice />
      <AccountSection />
      {/* An owner's Users section carries the rest of Access under its
          list; an admin, who manages no users, gets that part alone. */}
      {may('manage-users') ? <UsersSection /> : may('manage') && <ChatAccess />}
      {/* Any user adds a Claude login of their own (ADR-0060); its owner or an
          admin acts on it, and only an admin runs the login check. */}
      <ClaudeLoginSection settings={settings} />
      {/* The rest is the hub's own configuration, which only an admin
          changes (#679): a member's Settings is who they are, their Claude
          logins, the management MCP's address and which Rulo this is. */}
      {may('manage') && (
        <>
          <ListedModels />
          <CustomModels />
          <PlanGuardrails settings={settings} loadError={loadError} />
          <HealthCheck settings={settings} loadError={loadError} />
          <RotationThresholds settings={settings} loadError={loadError} />
          <EgressSection />
          <CloudSection />
          <ManagementTokensSection />
        </>
      )}
      {!may('manage') && <ManageAddressSection />}
      <Build />
    </div>
  )
}

// What the mark on the Settings icon stands for (#2071), and the way to it.
function WaitingNotice() {
  const waiting = useWaitingRequests()
  if (waiting === 0) return null
  return (
    <div className="waiting-notice">
      <span>{requestsWaiting(waiting)}</span>
      <Link className="btn sm" to={EGRESS_DIALOG}>
        Review
      </Link>
    </div>
  )
}

// Who this session is (#674), and the way out. It lives here rather than in
// the top bar, which stays the destinations and New loop. A session the
// operator token opened belongs to no user and acts as the owner.
function AccountSection() {
  const { data: me } = useQuery({ queryKey: ['me'], queryFn: api.me })
  const { signOut, busy, error } = useSignOut()

  return (
    <>
      <h2 className="section-head first">Account</h2>
      <div className="account">
        {me && (
          <>
            {/* The name's first letter. A token session has no name, so it has
                no letter either. */}
            {me.via === 'password' && (
              <span className="account-initial" aria-hidden>
                {me.name.charAt(0)}
              </span>
            )}
            <span className="account-who">
              <span className="account-name">{me.via === 'token' ? 'operator token' : me.name}</span>
              <span className="account-role">{me.role}</span>
            </span>
          </>
        )}
        {/* Signing out ends this browser's session only; the user's other
            sessions stay signed in. */}
        <button className="btn account-sign-out" onClick={signOut} disabled={busy}>
          <SignOutIcon />
          {busy ? 'Signing out…' : 'Sign out'}
        </button>
      </div>

      {error && (
        <div className="form-error" role="alert">
          {error}
        </div>
      )}

      {/* A token session is no user, and has no chat account to link. */}
      {me?.via === 'password' && <LinksSection />}
    </>
  )
}

// Which Rulo this room is talking to, and which `claude` it runs (#224).
// Settings is the page a question about the installation is already asked on,
// and it is the only page that shows this: a version on every screen is
// reference detail competing with the work.
function Build() {
  const { data: build } = useVersion()
  // The Claude CLI rides the settings read, behind the credential (#258).
  const { data: settings } = useQuery({ queryKey: ['settings'], queryFn: api.settings })

  return (
    <>
      <h2 className="section-head">Build</h2>
      <p className="page-lede">
        What this server is, for a bug report or for checking that a deploy actually landed.
      </p>

      <dl className="facts">
        {buildFacts(build, settings?.claude_version).map((fact) => (
          <div key={fact.label} className="fact">
            <dt>{fact.label}</dt>
            <dd>{fact.value}</dd>
          </div>
        ))}
      </dl>
    </>
  )
}

// The sentence for a failed settings load. Both sections that read the
// settings say it in their own place, since each is what an operator came to
// that section to find out.
function loadFailure(loadError: Error): string {
  return `Could not load settings: ${loadError.message}`
}

// The plan cap's two thresholds (#650, #651): past either window's, the
// loops on that Claude login sleep at the end of their turn and wake when
// that window resets (#1075). The same two apply to every login. The lines
// over them say whether each login's cap has fired, and while one has,
// Resume now lifts it until the reset without touching the numbers.
function PlanGuardrails({ settings, loadError }: { settings?: SettingsView; loadError: Error | null }) {
  const qc = useQueryClient()
  const { data: usages } = useQuery({ queryKey: ['plan-usage'], queryFn: api.planUsage })
  // Which logins the cap acts on (#1303): a login whose loops all run in
  // the cloud is acted on once the hub has read its usage after a cloud
  // loop's turn (#1738).
  const cloudOnly = useCloudOnly()
  const reach = capReach(usages?.logins, cloudOnly)
  // As the rotation pair: the stored values are the truth, a draft overlays.
  const [draft, setDraft] = useState<CapDraft | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const stored = settings
    ? capFields(settings.plan_cap_five_hour_percent, settings.plan_cap_seven_day_percent)
    : null
  const { shown, changed, sendable } = capGate(stored, draft)
  const now = useMinuteClock()

  const edit = (patch: Partial<CapDraft>) => {
    if (!shown) return
    setDraft({ ...shown, ...patch })
  }

  const save = async () => {
    if (!draft) return
    setBusy(true)
    setError('')
    try {
      // Raising or clearing a threshold re-checks the cap and may wake the
      // fleet, so the plan read and the loops are read again with it.
      const saved = await api.setPlanCaps(capValue(draft.fiveHour) ?? 0, capValue(draft.sevenDay) ?? 0)
      setDraft(null)
      qc.setQueryData(['settings'], saved)
      void qc.invalidateQueries({ queryKey: ['plan-usage'] })
      void qc.invalidateQueries({ queryKey: ['loops'] })
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="plan-guardrails">
      <h2 className="section-head">Plan guardrails</h2>
      <p className="page-lede">
        When a Claude login's plan usage reaches a threshold, the loops on that login sleep at the end of
        their turn and wake when that window resets; the thresholds apply to every login. Nothing is lost:
        workstations stay up and messages wait in the inbox. Until a login's usage has been read, from a
        loop's stream or by the hub after a cloud turn, its cap does not fire.
      </p>

      <div className="form">
        <CapBanners usages={usages} now={now} idle />
        {reach && <div className="cap-reach">{reach}</div>}

        <div className="field-row">
          <div className="field">
            <label htmlFor="cap-five-hour">5-hour window (%)</label>
            <input
              id="cap-five-hour"
              inputMode="numeric"
              placeholder="off"
              value={shown?.fiveHour ?? ''}
              disabled={!shown || busy}
              onChange={(e) => edit({ fiveHour: e.target.value })}
            />
            <div className="hint">
              At this, a login's loops sleep until its 5-hour window resets. Empty turns it off.
            </div>
          </div>
          <div className="field">
            <label htmlFor="cap-seven-day">7-day window (%)</label>
            <input
              id="cap-seven-day"
              inputMode="numeric"
              placeholder="off"
              value={shown?.sevenDay ?? ''}
              disabled={!shown || busy}
              onChange={(e) => edit({ sevenDay: e.target.value })}
            />
            <div className="hint">
              At this, a login's loops sleep until its weekly window resets. Empty turns it off.
            </div>
          </div>
        </div>

        {!settings && loadError && (
          <div className="form-error" role="alert">
            {loadFailure(loadError)}
          </div>
        )}
        {error && (
          <div className="form-error" role="alert">
            {error}
          </div>
        )}

        <div style={{ display: 'flex', gap: 8 }}>
          <button className="btn primary" onClick={save} disabled={busy || !sendable}>
            {busy ? 'Saving…' : 'Save thresholds'}
          </button>
          {changed && (
            <button className="btn" onClick={() => setDraft(null)} disabled={busy}>
              Cancel
            </button>
          )}
        </div>
      </div>
    </section>
  )
}

// The health check's settings, by their names in the settings view, and how
// Settings shows and reads each one: the slider's steps and the ones it
// labels, and the number field's largest value.
type HealthKey =
  | 'health_error_turns'
  | 'health_turn_minutes'
  | 'health_wake_grace_minutes'
  | 'health_send_grace_minutes'
  | 'health_send_ack_minutes'

const HEALTH_FIELDS: {
  key: HealthKey
  id: string
  label: string
  unit: string
  hint: string
  minutes: boolean
  max: number
  stops: number[]
  ticks: number[]
  field: (stored: number) => string
  value: (field: string) => number | undefined
  // What 0 is called when it is a value and not off (#1596); absent, 0 is
  // off.
  zero?: string
}[] = [
  {
    key: 'health_error_turns',
    id: 'health-error-turns',
    label: 'Errored turns',
    unit: 'in a row',
    hint: 'Turns ending in an error, one after another.',
    minutes: false,
    max: 100,
    stops: ERROR_TURN_STOPS,
    ticks: [0, 5, 10, 100],
    field: errorTurnsField,
    value: errorTurnsValue,
  },
  {
    key: 'health_turn_minutes',
    id: 'health-turn-minutes',
    label: 'Long turn',
    unit: 'min',
    hint: 'A turn running this long. Kill process ends it.',
    minutes: true,
    max: 1440,
    stops: TURN_MINUTE_STOPS,
    ticks: [0, 60, 240, 1440],
    field: minutesField,
    value: minutesValue,
  },
  {
    key: 'health_wake_grace_minutes',
    id: 'health-wake-grace-minutes',
    label: 'Missed wake',
    unit: 'min',
    hint: 'A wake that starts no turn this long.',
    minutes: true,
    max: 1440,
    stops: WAKE_MINUTE_STOPS,
    ticks: [0, 10, 60, 1440],
    field: minutesField,
    value: minutesValue,
  },
  {
    key: 'health_send_grace_minutes',
    id: 'health-send-grace-minutes',
    label: 'Failed send',
    unit: 'min',
    hint: 'A message the loop sent, undelivered this long.',
    minutes: true,
    max: 1440,
    stops: SEND_MINUTE_STOPS,
    ticks: [0, 5, 60, 1440],
    field: minutesField,
    value: minutesValue,
  },
  {
    key: 'health_send_ack_minutes',
    id: 'health-send-ack-minutes',
    label: 'Quiet after acknowledging',
    unit: 'min',
    hint: 'Acknowledging a failed send quiets it this long.',
    minutes: true,
    max: 1440,
    stops: SEND_ACK_MINUTE_STOPS,
    ticks: [0, 60, 240, 1440],
    // 0 is a value here, so the number shows it as one rather than leaving
    // the field empty as an off does.
    field: String,
    value: minutesValue,
    zero: 'until resolved',
  },
]

// The health check's settings (ADR-0053): how many errored turns in a row
// open a problem with a loop, how many minutes one turn runs before it does
// (#1142), how many a wake the loop owes waits for a turn (#1143), and how
// many a message it sent stays undelivered (#1144), and how many
// acknowledging one keeps it quiet (#1596), whose 0 is until resolved, not
// off. A workstation down past
// its grace period opens one whatever these say.
//
// Each is a line saying its value and what it watches; Edit opens it in
// place (#1147) into a slider for the common values and a number for an
// exact one (#1146): dragging snaps to steps, ←/→ on the slider move one
// step, and ↑/↓ in the number move it by one. One line is open at a time,
// and a closed line shows its draft, so Save sends every edit made.
export function HealthCheck({ settings, loadError }: { settings?: SettingsView; loadError: Error | null }) {
  const qc = useQueryClient()
  // As the other sections: the stored values are the truth, a draft overlays.
  // Each field has its own, so editing one leaves the others on the stored value.
  const [drafts, setDrafts] = useState<Partial<Record<HealthKey, string>>>({})
  const [open, setOpen] = useState<HealthKey | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  // Only the fields drafted go in the write, so an untouched one is left out.
  // A draft that is not a value the hub takes holds Save back, whichever
  // field it is in.
  const body: Partial<Record<HealthKey, number>> = {}
  let valid = true
  let changed = false
  for (const f of HEALTH_FIELDS) {
    const draft = drafts[f.key]
    if (draft === undefined) continue
    const value = f.value(draft)
    if (value === undefined) {
      valid = false
      continue
    }
    body[f.key] = value
    if (value !== settings?.[f.key]) changed = true
  }
  const sendable = valid && changed
  const drafting = Object.keys(drafts).length > 0
  const draft = (key: HealthKey, text: string) => setDrafts((d) => ({ ...d, [key]: text }))

  const save = async () => {
    if (!sendable) return
    setBusy(true)
    setError('')
    try {
      const saved = await api.setHealthCheck(body)
      setDrafts({})
      setOpen(null)
      qc.setQueryData(['settings'], saved)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section>
      <h2 className="section-head">Health check</h2>
      <p className="page-lede">
        The hub tells a loop's owner once when a problem opens with it, and once when it clears. Fleet marks
        the loop, and its page says what is wrong. A workstation down opens one whatever these say.
      </p>
      <div className="health-limits">
        {HEALTH_FIELDS.map((f) => {
          const shown = drafts[f.key] ?? (settings ? f.field(settings[f.key]) : null)
          const value = shown === null ? undefined : f.value(shown)
          // 0 is off, but for a setting whose 0 is a value of its own.
          const zero = f.zero ?? 'off'
          const off = value === 0 && !f.zero
          // Such a 0 reads as a number, its name the small note beside it,
          // as an hour is beside 60.
          const note =
            value === 0 && f.zero ? f.zero : f.minutes && value !== undefined ? minutesNote(value) : ''
          const placeholder = f.zero ? '0' : 'off'
          const last = f.stops.length - 1
          if (open !== f.key)
            return (
              <div className="health-row" key={f.key}>
                <span className="health-row-label">
                  {f.label}
                  {drafts[f.key] !== undefined && <span className="health-row-edited">edited</span>}
                </span>
                <span className={`health-row-value${off ? ' off' : ''}`}>
                  {shown === null ? '…' : value === undefined ? shown : off ? 'off' : value}
                  {!off && value !== undefined && <span className="health-limit-unit">{f.unit}</span>}
                  {note && <span className="health-limit-note">{note}</span>}
                </span>
                <span className="health-row-hint">{f.hint}</span>
                <button
                  type="button"
                  className="text-button"
                  disabled={shown === null || busy}
                  aria-label={`Edit ${f.label}`}
                  onClick={() => setOpen(f.key)}
                >
                  Edit
                </button>
              </div>
            )
          return (
            <div className={`health-limit${off ? ' off' : ''}`} key={f.key}>
              <div className="health-limit-head">
                <label htmlFor={f.id}>{f.label}</label>
                <button type="button" className="text-button" onClick={() => setOpen(null)}>
                  Done
                </button>
              </div>
              <div className="health-limit-value">
                <input
                  id={f.id}
                  // opened by Edit, so the number takes the keys at once
                  autoFocus
                  inputMode="numeric"
                  placeholder={placeholder}
                  value={shown ?? ''}
                  disabled={shown === null || busy}
                  aria-invalid={value === undefined && shown !== null}
                  onChange={(e) => draft(f.key, e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Escape') setOpen(null)
                    if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return
                    e.preventDefault()
                    draft(f.key, stepField(shown ?? '', e.key === 'ArrowUp' ? 1 : -1, f.max))
                  }}
                  // as wide as what it holds and half a character either side,
                  // the number centred, so the box sits close around it
                  style={{ width: `${(shown || placeholder).length + 1}ch` }}
                />
                {!off && <span className="health-limit-unit">{f.unit}</span>}
                {note && <span className="health-limit-note">{note}</span>}
              </div>
              <input
                type="range"
                min={0}
                max={last}
                step={1}
                value={stopIndex(f.stops, value ?? 0)}
                disabled={shown === null || busy}
                aria-label={`${f.label}, in steps`}
                aria-valuetext={value ? `${value} ${f.unit}` : zero}
                style={{ '--lit': `${(stopIndex(f.stops, value ?? 0) / last) * 100}%` } as CSSProperties}
                onChange={(e) => draft(f.key, f.field(f.stops[Number(e.target.value)]))}
              />
              <div className="health-limit-ticks" aria-hidden="true">
                {f.ticks.map((tick) => (
                  <span
                    key={tick}
                    // a 0 with a long name starts at the track's start rather
                    // than centred on it, where half of it would be cut off
                    className={tick === 0 && f.zero ? 'from-start' : undefined}
                    style={{ left: `${(stopIndex(f.stops, tick) / last) * 100}%` }}
                  >
                    {stopLabel(tick, f.minutes, zero)}
                  </span>
                ))}
              </div>
              <div className="hint">{f.hint}</div>
            </div>
          )
        })}
      </div>

      {!settings && loadError && (
        <div className="form-error" role="alert">
          {loadFailure(loadError)}
        </div>
      )}
      {error && (
        <div className="form-error" role="alert">
          {error}
        </div>
      )}

      <div style={{ display: 'flex', gap: 8 }}>
        <button className="btn primary" onClick={save} disabled={busy || !sendable}>
          {busy ? 'Saving…' : 'Save'}
        </button>
        {drafting && (
          <button
            className="btn"
            onClick={() => {
              setDrafts({})
              setOpen(null)
            }}
            disabled={busy}
          >
            Cancel
          </button>
        )}
      </div>
    </section>
  )
}

// The percentages a loop rotates its context at (ADR-0022). The server holds
// one pair for the fleet and answers with the effective values, defaults
// included, so there is no separate "unset" to render: a field always shows
// the number rotation is actually being judged by.
function RotationThresholds({ settings, loadError }: { settings?: SettingsView; loadError: Error | null }) {
  const qc = useQueryClient()
  // Null until the operator types: the stored values are the source of truth
  // and a draft only overlays them, so a save that lands elsewhere is visible
  // here rather than sitting behind a stale copy of itself.
  const [draft, setDraft] = useState<{ arm: string; force: string } | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const stored = settings
    ? {
        arm: String(settings.context_arm_percent),
        force: String(settings.context_force_percent),
      }
    : null
  const { shown, changed, sendable } = rotationGate(stored, draft)

  const edit = (patch: { arm?: string; force?: string }) => {
    if (!shown) return
    setDraft({ ...shown, ...patch })
  }

  const save = async () => {
    if (!draft) return
    setBusy(true)
    setError('')
    try {
      // The PUT answers with the settings it stored, so the cache takes them
      // directly: dropping the draft first means anything short of that would
      // render the stale pair until a refetch landed.
      const saved = await api.setRotationThresholds(Number(draft.arm), Number(draft.force))
      setDraft(null)
      qc.setQueryData(['settings'], saved)
    } catch (e) {
      // The server validates the pair and says which numbers it rejected, so
      // its own sentence is more use inline than anything restated here.
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <h2 className="section-head">Context rotation</h2>
      <p className="page-lede">
        A loop rotates its own context before it runs out of window: it writes a handoff note, then carries
        that note into a fresh session. These are the two percentages of the model's window that decide when,
        fleet-wide, applied to each loop from its next measured turn. No restart.
      </p>

      <div className="form">
        <div className="field-row">
          <div className="field">
            <label htmlFor="rot-arm">Arm at (%)</label>
            <input
              id="rot-arm"
              inputMode="numeric"
              value={shown?.arm ?? ''}
              disabled={!shown || busy}
              onChange={(e) => edit({ arm: e.target.value })}
            />
            <div className="hint">
              Past this, the loop rotates at the end of its next wake with no work queued.
            </div>
          </div>
          <div className="field">
            <label htmlFor="rot-force">Force at (%)</label>
            <input
              id="rot-force"
              inputMode="numeric"
              value={shown?.force ?? ''}
              disabled={!shown || busy}
              onChange={(e) => edit({ force: e.target.value })}
            />
            <div className="hint">
              Past this, it stops waiting for a quiet moment and rotates before more work is delivered.
            </div>
          </div>
        </div>

        {/* The fields are empty and disabled without the stored pair; this
            says why, where an empty field would otherwise read as unset. */}
        {!settings && loadError && (
          <div className="form-error" role="alert">
            {loadFailure(loadError)}
          </div>
        )}
        {error && (
          <div className="form-error" role="alert">
            {error}
          </div>
        )}

        <div style={{ display: 'flex', gap: 8 }}>
          <button className="btn primary" onClick={save} disabled={busy || !sendable}>
            {busy ? 'Saving…' : 'Save thresholds'}
          </button>
          {changed && (
            <button className="btn" onClick={() => setDraft(null)} disabled={busy}>
              Cancel
            </button>
          )}
        </div>
      </div>
    </>
  )
}

// The models each Claude login can run, as the hub last read them from
// Anthropic (#2006): how many, how old the read is, why the last one
// failed, and Read now. The dropdowns offer them after the families. Absent
// on a hub that predates the list (#2005).
export function ListedModels() {
  const { data } = useQuery({ queryKey: ['models'], queryFn: api.models })
  const now = useMinuteClock()
  if (!data?.logins) return null
  const on = data.read_daily ?? true
  return (
    <>
      <h2 className="section-head">Models from Anthropic</h2>
      {/* What the section is, and while the lists are on, when they are
          read and where they are offered: off, the line below says that
          none are (#2011). */}
      <p className="page-lede">
        The models each Claude login can run, as Anthropic lists them.
        {on &&
          ' The hub reads them once a day and offers them after the families in the model dropdowns of the loops on that login.'}
      </p>
      <ModelListSwitch on={on} />
      {on ? (
        <div className="model-list">
          {data.logins.map((entry) => (
            <ListedModelsRow key={entry.name} entry={entry} now={now} />
          ))}
        </div>
      ) : (
        <p className="model-note model-lists-off">{MODEL_LISTS_OFF}</p>
      )}
    </>
  )
}

// What the section says while the lists are off, in the place of the
// logins and their Read now (#2011).
export const MODEL_LISTS_OFF =
  "Off: the hub reads no login's model list, so Read now is unavailable and the dropdowns offer the families and custom models only."

// What a switch of the model lists leaves (#2011): the settings as the hub
// answered, and the model list read again, which off has no logins and
// back on has each login's last read, its read time with it.
export function afterModelListSwitch(qc: QueryClient, settings: SettingsView) {
  qc.setQueryData(['settings'], settings)
  return qc.invalidateQueries({ queryKey: ['models'] })
}

// The model lists on or off (ADR-0076, #2011), for those who change the
// hub's settings. Back on, the lists read before show again with their read
// times, from the hub's answer to the model list read again.
function ModelListSwitch({ on }: { on: boolean }) {
  const qc = useQueryClient()
  const may = useMay()
  const write = useMutation({
    mutationFn: api.setModelListReadDaily,
    onSuccess: (settings) => afterModelListSwitch(qc, settings),
  })
  if (!may('manage')) return null
  return (
    <>
      <label className="switch-row">
        <input
          type="checkbox"
          role="switch"
          checked={on}
          disabled={write.isPending}
          onChange={(e) => write.mutate(e.target.checked)}
        />
        <span>
          Read each Claude login&apos;s model list
          <span className="hint">
            Once a day and on Read now, with the login&apos;s own token; a bare loop&apos;s login is never
            read.
          </span>
        </span>
      </label>
      {write.error && (
        <div className="form-error" role="alert">
          {write.error.message}
        </div>
      )}
    </>
  )
}

// What each read failure code says (#2005): the hub sends a code, never
// Anthropic's own text, and the words are the room's.
const READ_ERRORS: Record<Exclude<ModelReadError, ''>, string> = {
  signed_out: 'The last read failed: the login is signed out.',
  refused: 'The last read failed: Anthropic refused the login.',
  unreachable: 'The last read failed: Anthropic could not be reached.',
}

function ListedModelsRow({ entry, now }: { entry: LoginModels; now: number }) {
  const qc = useQueryClient()
  const read = useMutation({
    mutationFn: () => api.readModels(entry.name === 'default' ? undefined : entry.name),
    onSuccess: (list) => qc.setQueryData(['models'], list),
  })
  const count = `${entry.models.length} model${entry.models.length === 1 ? '' : 's'}`
  const age = entry.read_at ? `read ${formatAgo(entry.read_at, now)}` : 'not read yet'
  return (
    <div className="model-row">
      <div className="model-row-head">
        <code className="model-id">{entry.name}</code>
        <span className="model-label">{entry.read_at ? `${count} · ${age}` : age}</span>
        <span className="model-row-actions">
          <button
            className="btn sm"
            aria-label={`Read now: ${entry.name}'s models from Anthropic`}
            onClick={() => read.mutate()}
            disabled={read.isPending}
          >
            {read.isPending ? 'Reading…' : 'Read now'}
          </button>
        </span>
      </div>
      {entry.error && (
        <div className="model-note">
          {READ_ERRORS[entry.error]}
          {entry.read_at ? ' The list is from the last good read.' : ''}
        </div>
      )}
      {read.error && (
        <div className="form-error" role="alert">
          {read.error.message}
        </div>
      )}
    </div>
  )
}

// The operator's own model ids, offered in every model dropdown after the
// families (#332). Claude Code's picker keeps custom models beside the
// available ones, and this is that list: an older pinned model, or one the
// aliases don't reach, without typing it into Custom… each time. Removing an
// entry changes no loop; the list only feeds the dropdowns.
function CustomModels() {
  const qc = useQueryClient()
  const { data, isPending, error: loadError } = useQuery({ queryKey: ['models'], queryFn: api.models })
  const [model, setModel] = useState('')
  const [label, setLabel] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const refresh = () => qc.invalidateQueries({ queryKey: ['models'] })

  const add = async () => {
    const id = model.trim()
    const invalid = customModelError(id)
    if (invalid) {
      setError(invalid)
      return
    }
    setBusy(true)
    setError('')
    try {
      await api.addCustomModel({ model: id, label: label.trim() })
      setModel('')
      setLabel('')
      refresh()
    } catch (e) {
      // 409 is a duplicate or an alias, and the server's sentence names which.
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  // A hub that predates the list is not a failed load: say what to do.
  const missing = loadError instanceof ApiError && loadError.status === 404

  return (
    <>
      <h2 className="section-head">Custom models</h2>
      <p className="page-lede">
        Model ids offered in every model dropdown, after the families. Removing one changes no loop; a loop
        already on it keeps it.
      </p>

      {missing ? (
        <div className="form-error" role="alert">
          This orchestrator has no model-list API. Update Rulo to keep a list here.
        </div>
      ) : loadError ? (
        <div className="form-error" role="alert">
          Could not load the model list: {loadError instanceof Error ? loadError.message : String(loadError)}
        </div>
      ) : isPending ? null : (
        <>
          {data.custom.length > 0 && (
            <div className="model-list">
              {data.custom.map((entry) => (
                <CustomModelRow key={entry.id} entry={entry} onChange={refresh} />
              ))}
            </div>
          )}

          <div className="form">
            <div className="field-row">
              <div className="field">
                <label htmlFor="cm-model">Model id</label>
                <input
                  id="cm-model"
                  className="mono"
                  placeholder="claude-opus-4-1"
                  value={model}
                  disabled={busy}
                  onChange={(e) => setModel(e.target.value)}
                  onKeyDown={(e) => e.key === 'Enter' && add()}
                />
              </div>
              <div className="field">
                <label htmlFor="cm-label">Label (optional)</label>
                <input
                  id="cm-label"
                  placeholder="Opus 4.1 (pinned)"
                  maxLength={MODEL_LABEL_MAX}
                  value={label}
                  disabled={busy}
                  onChange={(e) => setLabel(e.target.value)}
                  onKeyDown={(e) => e.key === 'Enter' && add()}
                />
              </div>
            </div>

            {error && (
              <div className="form-error" role="alert">
                {error}
              </div>
            )}

            <div>
              <button className="btn primary" onClick={add} disabled={busy || !model.trim()}>
                {busy ? 'Adding…' : 'Add model'}
              </button>
            </div>
          </div>
        </>
      )}
    </>
  )
}

// One custom model: its id, its label, what it resolved to, and the two
// edits the API allows. The id itself is not editable: a different id is a
// different entry, so it is deleted and added.
function CustomModelRow({ entry, onChange }: { entry: CustomModel; onChange: () => void }) {
  const [draft, setDraft] = useState<string | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const note = customModelNote(entry)

  const run = async (request: () => Promise<unknown>, after?: () => void) => {
    setBusy(true)
    setError('')
    try {
      await request()
      after?.()
      onChange()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const saveLabel = () =>
    run(
      () => api.relabelCustomModel(entry.id, (draft ?? '').trim()),
      () => setDraft(null),
    )

  return (
    <div className="model-row">
      <div className="model-row-head">
        <code className="model-id">{entry.model}</code>
        {draft === null ? (
          entry.label && <span className="model-label">{entry.label}</span>
        ) : (
          <input
            className="model-label-input"
            aria-label={`Label for ${entry.model}`}
            maxLength={MODEL_LABEL_MAX}
            value={draft}
            autoFocus
            disabled={busy}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter') saveLabel()
              if (e.key === 'Escape') setDraft(null)
            }}
          />
        )}
        <span className="model-row-actions">
          {draft === null ? (
            <button className="btn sm" onClick={() => setDraft(entry.label)} disabled={busy}>
              {entry.label ? 'Relabel' : 'Add label'}
            </button>
          ) : (
            <>
              <button className="btn sm" onClick={saveLabel} disabled={busy}>
                Save
              </button>
              <button className="btn sm" onClick={() => setDraft(null)} disabled={busy}>
                Cancel
              </button>
            </>
          )}
          <button
            className="btn sm danger"
            disabled={busy}
            onClick={() => {
              if (confirm(`Remove ${entry.model} from the dropdowns? Loops already on it keep it.`)) {
                run(() => api.deleteCustomModel(entry.id))
              }
            }}
          >
            Remove
          </button>
        </span>
      </div>
      {note && <div className="model-note">{note}</div>}
      {error && (
        <div className="form-error" role="alert">
          {error}
        </div>
      )}
    </div>
  )
}
