import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, LoginPlanUsage, PlanUsage, PlanUsages, PlanWindow } from '../api'
import { formatAgo, formatResets, formatUsd, gradedColor } from '../format'
import {
  capAgainOffered,
  capIdleStatus,
  cappedLogins,
  capReason,
  CLOUD_ONLY_USAGE,
  CLOUD_ONLY_WHY,
  cloudOnlyLogins,
  cloudReading,
  readingFrom,
  defaultUsage,
  loopLogin,
  resumedHold,
  capitalize,
  usageLogins,
  usedText,
  fullTitle,
} from '../planCap'
import {
  clearReadingMutation,
  hasReading,
  READING_WAIT_MS,
  replacedKey,
  standInReading,
  type ReplacedReading,
} from '../replacedReading'
import { RefreshIcon } from './Icons'
import { LoginRings } from './LoginRings'
import { useMay } from './Session'

// The relative times on the strip are minutes, so a render a minute keeps
// them honest without a timer per second.
export function useMinuteClock(): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 60000)
    return () => clearInterval(timer)
  }, [])
  return now
}

// One limit window: its name, a bar that stretches with the strip, the
// percent and when it starts over. The bar and the percent take the graded
// colour the share column does, so the two read on one scale. A window with
// a cap threshold marks it on the bar (#651), so how close the fleet is to
// sleeping reads off the same line. A replaced one is an old reading the
// next is awaited for, and is dimmed (#2017).
function PlanWindowStat({
  name,
  window,
  now,
  replaced,
}: {
  name: string
  window: PlanWindow | null
  now: number
  replaced?: boolean
}) {
  const className = replaced ? 'plan-window replaced' : 'plan-window'
  if (!window) {
    return (
      <span className={className}>
        <span>{name}</span> <span className="dim">unknown</span>
      </span>
    )
  }
  const pct = Math.round(window.used_percent)
  const color = gradedColor(pct)
  return (
    <span className={className}>
      <span>{name}</span>
      <span className="plan-bar" aria-hidden style={{ color }}>
        <span style={{ width: `${Math.min(pct, 100)}%` }} />
        {!!window.cap_percent && (
          <i className="plan-cap-mark" style={{ left: `${Math.min(window.cap_percent, 100)}%` }} />
        )}
      </span>
      <span className="plan-pct" style={{ color }} title={fullTitle(window.used_percent)}>
        {usedText(window.used_percent)}
      </span>{' '}
      <span>{window.reset || !window.resets_at ? 'reset' : formatResets(window.resets_at, now)}</span>
    </span>
  )
}

// What the fleet is costing, in one line between the header and the fleet:
// the plan's 5-hour and 7-day usage (#648) and the fleet's spend today, which
// moved here from the header so it stands over the TODAY column it totals.
// The spend is the rows' own sum and shows whatever the plan read says; a
// hub that cannot read the plan says "unknown", with its reason on hover.
// A hub with more than one Claude login (ADR-0060) shows a ring a login in
// the bars' place (LoginRings); a hub with one keeps the bars.
export function PlanUsageStrip({ spentToday, costDayTitle }: { spentToday: number; costDayTitle?: string }) {
  const { data: usages, error } = useQuery({ queryKey: ['plan-usage'], queryFn: api.planUsage })
  const now = useMinuteClock()
  const observed = defaultUsage(usages)
  const standIn = useStandInReading(observed, now)
  const usage = standIn ?? observed
  const unknown = error ? (error instanceof Error ? error.message : String(error)) : usage?.unknown
  const logins = error ? undefined : usageLogins(usages)
  const sleeps = useSleeps(usages)
  const cloudOnly = useCloudOnly()
  const cloud = cloudReading(usage, cloudOnly.has('default'))
  return (
    <>
      <div className="plan-strip-frame">
        <div className="plan-strip">
          {/* How old the reading is, on hover: it matters only when a
              number looks wrong, so it no longer takes the strip's middle
              (#1445). Several logins say it in each ring's details. */}
          <span
            className="plan-title"
            title={
              !logins && usage?.as_of !== undefined
                ? `as of ${formatAgo(usage.as_of, now)}, ${new Date(usage.as_of).toLocaleString()}${
                    readingFrom(usage) ? `, ${readingFrom(usage)}` : ''
                  }`
                : undefined
            }
          >
            plan usage
          </span>
          {logins ? (
            <LoginRings
              logins={logins}
              cloudOnly={cloudOnly}
              now={now}
              sleeps={sleeps}
              resume={(login) => <ResumeButton login={login} />}
              capAgain={(login) => <CapAgainButton login={login} />}
              clearReading={(login) => <ClearReadingButton login={login} />}
            />
          ) : cloud === 'pending' ? (
            // a hub with one login whose loops all run in the cloud, and no
            // reading that counts yet: the hub's read after a cloud loop's
            // turn brings one (#1303, #1738)
            <span className="plan-window dim" title={CLOUD_ONLY_WHY}>
              {CLOUD_ONLY_USAGE}
            </span>
          ) : unknown !== undefined ? (
            <span className="plan-window dim" title={unknown}>
              unknown
            </span>
          ) : (
            usage && (
              <>
                <PlanWindowStat name="5-hour" window={usage.five_hour} now={now} replaced={!!standIn} />
                <PlanWindowStat name="7-day" window={usage.seven_day} now={now} replaced={!!standIn} />
                {/* While the fleet runs too (#1998): an early reset leaves
                    the old reading whether or not it capped anything. A
                    capped fleet has the control in its banner below. */}
                {!usage.cap && hasReading(usage) && (
                  <span className="plan-clear">
                    <ClearReadingButton icon waiting={!!standIn} />
                  </span>
                )}
              </>
            )
          )}
          <span className="plan-spend" title={costDayTitle}>
            {formatUsd(spentToday)} <span className="lbl-inline">today</span>
          </span>
        </div>
      </div>
      {/* With several logins a capped one shows on its ring, which says
          what the banner would (Enes's call on #1076). */}
      {!logins && <CapBanners usages={usages} now={now} />}
    </>
  )
}

// A banner for each Claude login whose plan cap holds (#1075): on a hub
// with one login the fleet's, as it always was. With idle, the logins not
// capped say where their usage stands instead, as the Settings section
// does over its thresholds.
export function CapBanners({
  usages,
  now,
  idle,
}: {
  usages: PlanUsages | undefined
  now: number
  idle?: boolean
}) {
  const logins = usageLogins(usages)
  const several = !!logins
  const capped = cappedLogins(usages)
  const sleeps = useSleeps(usages)
  const cloudOnly = useCloudOnly()
  // a cloud-only login with nothing live has no reading to say yet, nor a
  // cap that can fire; the line beside the thresholds says so (#1303)
  const noReading = (login: LoginPlanUsage | undefined) =>
    cloudReading(login, cloudOnly.has(login?.name ?? 'default')) === 'pending'
  // Each line with the login it is about, so a resumed one carries Cap
  // again (#1688): undefined for the default on a hub with one login.
  const idleLines: { line: string; login?: string; resumed: boolean; reading: boolean }[] = !idle
    ? []
    : several
      ? logins
          .filter((login) => !login.cap && !noReading(login))
          .map((login) => ({
            line: `${login.name} · ${capIdleStatus(login, now)}`,
            login: login.name,
            resumed: capAgainOffered(login, now),
            reading: hasReading(login),
          }))
      : capped.length === 0 && !noReading(defaultUsage(usages))
        ? [defaultUsage(usages)].flatMap((usage) => {
            const line = capIdleStatus(usage, now)
            return line === undefined
              ? []
              : [{ line, resumed: capAgainOffered(usage, now), reading: hasReading(usage) }]
          })
        : []
  // On Fleet, a hub with one login says that a Resume now holds a cap off,
  // in the cap banner's place, with Cap again (#1688, Enes's pick of the
  // mockups). Several logins say it in the ring's details instead, and
  // Settings on its status line.
  const hold = idle || several ? undefined : resumedBannerHold(defaultUsage(usages), now)
  return (
    <>
      {capped.map((login) => (
        <CapBanner
          key={login.name}
          login={several ? login.name : undefined}
          reason={capReason(login, now, sleeps(login.name))!}
        />
      ))}
      {hold !== undefined && <ResumedBanner hold={hold} />}
      {idleLines.length > 0 && (
        <div className="cap-idle">
          {idleLines.map(({ line, login, resumed, reading }) => (
            <div key={line}>
              {line}
              {resumed && (
                <>
                  {' '}
                  <CapAgainButton login={login} />
                </>
              )}
              {reading && (
                <>
                  {' '}
                  <ClearReadingButton login={login} />
                </>
              )}
            </div>
          ))}
        </div>
      )}
    </>
  )
}

// The logins whose loops all run in the cloud (#1303), from the loops list
// the page already reads; none until it has loaded.
export function useCloudOnly(): Set<string> {
  const { data: loops } = useQuery({ queryKey: ['loops'], queryFn: api.loops })
  return cloudOnlyLogins(loops)
}

// The active loops on a login, which its cap sleeps, by the login's name;
// undefined on a hub with one login, where the cap sleeps every loop, and
// until the loops have loaded, so the copy says "Loops sleep" rather than
// that none runs on it.
function useSleeps(usages: PlanUsages | undefined): (login: string) => string[] | undefined {
  const { data: loops } = useQuery({ queryKey: ['loops'], queryFn: api.loops })
  const several = !!usageLogins(usages)
  return (login) =>
    several && loops
      ? loops.filter((loop) => loop.status === 'active' && loopLogin(loop) === login).map((loop) => loop.name)
      : undefined
}

// A login is capped (#651, #1075): why, which loops sleep and when they
// wake, and the way to lift it here, where the operator notices, rather
// than a detour to Settings. Without a login it is the fleet's, on a hub
// with one login.
function CapBanner({ login, reason }: { login?: string; reason: string }) {
  const resume = useResume()
  // Lifting the cap is an admin's (#679); a member is told why it holds.
  const manage = useMay()('manage')
  return (
    <div className="cap-banner" role="status">
      <span>
        <b>{login === undefined ? 'Fleet capped.' : `${login} capped.`}</b>{' '}
        <span className="cap-reason">{reason}</span>
        {resume.error && (
          <span className="form-error" role="alert">
            {' '}
            {resume.error.message}
          </span>
        )}
      </span>
      {manage && (
        <span className="cap-actions">
          <ClearReadingButton login={login} />
          <button
            className="btn"
            aria-label={login === undefined ? undefined : `Resume now: lift ${login}'s plan cap`}
            onClick={() => resume.mutate(login)}
            disabled={resume.isPending}
          >
            {resume.isPending ? 'Resuming…' : 'Resume now'}
          </button>
        </span>
      )}
    </div>
  )
}

// Resume now inside a capped ring's details, for those who may lift the
// cap, with its error under the details' figures.
function ResumeButton({ login }: { login: string }) {
  const resume = useResume()
  if (!useMay()('manage')) return null
  return (
    <span>
      <button
        className="btn"
        aria-label={`Resume now: lift ${login}'s plan cap`}
        onClick={() => resume.mutate(login)}
        disabled={resume.isPending}
      >
        {resume.isPending ? 'Resuming…' : 'Resume now'}
      </button>
      {resume.error && (
        <span className="form-error" role="alert">
          {' '}
          {resume.error.message}
        </span>
      )}
    </span>
  )
}

// Cap again (#1688), for those who may lift a cap and so put it back: the
// cap a Resume now holds off on a login, or the default's without one,
// holds again until its own reset.
function CapAgainButton({ login }: { login?: string }) {
  const capAgain = useCapAgain()
  if (!useMay()('manage')) return null
  return (
    <span>
      <button
        className="btn"
        aria-label={login === undefined ? undefined : `Cap again: put back ${login}'s plan cap`}
        onClick={() => capAgain.mutate(login)}
        disabled={capAgain.isPending}
      >
        {capAgain.isPending ? 'Capping…' : 'Cap again'}
      </button>
      {capAgain.error && (
        <span className="form-error" role="alert">
          {' '}
          {capAgain.error.message}
        </span>
      )}
    </span>
  )
}

// Reading is out of date (#1871), for those who may lift a cap: when a
// plan's limit was reset before its window ended, the stored reading still
// says the old usage and its cap holds. The hub forgets it on the
// operator's word (#1870), the login reads unknown until its next reading,
// and a cap it held lifts with it. On a one-login Fleet's strip it is a
// refresh icon (#1998, Enes's pick), its words on hover, which spins from
// the press until the next reading is in (#2017): waiting.
export function ClearReadingButton({
  login,
  icon,
  waiting,
}: {
  login?: string
  icon?: boolean
  waiting?: boolean
}) {
  const clear = useClearReading()
  if (!useMay()('manage')) return null
  const button = icon ? (
    <button
      className="panel-action"
      aria-busy={clear.isPending || waiting}
      aria-label={
        waiting
          ? 'Waiting for the next plan usage reading'
          : 'Reading is out of date: forget the plan usage reading'
      }
      title={
        waiting
          ? "Waiting for the next reading, which comes with a loop's turn. Until then these are the old figures"
          : "Reading is out of date? When the plan's limit was reset early, forget this reading: the next one replaces it"
      }
      onClick={() => clear.mutate(login)}
      disabled={clear.isPending || waiting}
    >
      <RefreshIcon />
    </button>
  ) : (
    <button
      className="btn"
      aria-label={
        login === undefined ? undefined : `Reading is out of date: forget ${login}'s plan usage reading`
      }
      title="When the plan's limit was reset early: the next reading replaces this one"
      onClick={() => clear.mutate(login)}
      disabled={clear.isPending}
    >
      {clear.isPending ? 'Clearing…' : 'Reading is out of date'}
    </button>
  )
  return (
    <span>
      {button}
      {clear.error && (
        <span className="form-error" role="alert">
          {' '}
          {clear.error.message}
        </span>
      )}
    </span>
  )
}

function useClearReading() {
  return useMutation(clearReadingMutation(useQueryClient()))
}

// The old reading of the default login, while the next is awaited.
function useStandInReading(usage: LoginPlanUsage | undefined, now: number): LoginPlanUsage | undefined {
  // nothing to fetch: useClearReading writes it
  const { data } = useQuery<ReplacedReading>({
    queryKey: replacedKey('default'),
    enabled: false,
    gcTime: READING_WAIT_MS,
  })
  return standInReading(data, usage, now)
}

// Cap again's answer is the plan read, as Resume now's is, and the loops
// on that login change state with it.
function useCapAgain() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.capAgainPlanCap,
    onSuccess: (usages) => {
      qc.setQueryData(['plan-usage'], usages)
      void qc.invalidateQueries({ queryKey: ['loops'] })
    },
  })
}

// The hold a one-login Fleet's resumed banner says, while Resume now holds
// off a cap the login is still over: undefined otherwise, as when the login
// is back under its thresholds and there is no cap left to put back.
function resumedBannerHold(usage: PlanUsage | undefined, now: number): string | undefined {
  if (!capAgainOffered(usage, now)) return undefined
  return capitalize(resumedHold(usage, now)!)
}

// A Resume now holding the fleet's cap off (#1688): the cap banner's place
// and shape without its alarm, since nothing sleeps, and Cap again for
// those who may lift a cap and so put it back.
function ResumedBanner({ hold }: { hold: string }) {
  return (
    <div className="cap-banner cap-banner-resumed" role="status">
      <span>
        <b>Fleet resumed.</b> <span className="cap-reason">{hold}</span>
      </span>
      <CapAgainButton />
    </div>
  )
}

// Resume now, for a login or the default: the plan read it answers with
// replaces the cached one, and the loops are read again, since the rows on
// that login change state with it.
function useResume() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: api.resumePlanCap,
    onSuccess: (usages) => {
      qc.setQueryData(['plan-usage'], usages)
      void qc.invalidateQueries({ queryKey: ['loops'] })
    },
  })
}
