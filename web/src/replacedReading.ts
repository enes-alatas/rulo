import { mutationOptions, type QueryClient } from '@tanstack/react-query'
import { api, type LoginPlanUsage, type PlanUsage, type PlanUsages } from './api'
import { loginUsage } from './planCap'

// The reading an operator called out of date (#2017). The hub forgets it
// at once and knows nothing until the login's next one, so the control room
// keeps it to show, marked, while it waits. It is only for show: a cap is
// judged on what the hub says.
export interface ReplacedReading {
  reading: LoginPlanUsage
  // When it was called out of date (unix ms).
  at: number
}

// How long the old reading stands in for the next one. A reading comes with
// a loop's turn, so a quiet fleet may not have one soon; past this the strip
// says unknown, as the hub does.
export const READING_WAIT_MS = 10 * 60_000

// A login has a reading: windows the hub stored, not an unknown one.
export function hasReading(usage: PlanUsage | undefined): boolean {
  return !!usage && usage.unknown === undefined && (!!usage.five_hour || !!usage.seven_day)
}

// What is kept of a reading called out of date: the figures alone, since the
// hub lifts its cap and ends its Resume now hold on the same press.
export function replacedBy(reading: LoginPlanUsage, at: number): ReplacedReading {
  return { reading: { ...reading, cap: null, resumed_cap: null, resumed_until: undefined }, at }
}

// The old reading to show in place of usage, or undefined once the next one
// is in or the wait is over.
export function standInReading(
  replaced: ReplacedReading | undefined,
  usage: PlanUsage | undefined,
  now: number,
): LoginPlanUsage | undefined {
  if (!replaced || !usage || hasReading(usage)) return undefined
  return now - replaced.at < READING_WAIT_MS ? replaced.reading : undefined
}

// Where the browser keeps the reading a login's operator called out of date.
export const replacedKey = (login: string) => ['replaced-reading', login]

// The press. The hub forgets the reading, and its answer replaces the cached
// one, cap and all; the old one is kept apart for the strip to show while it
// waits. A poll already on its way would bring the old reading back as if it
// were the next, so it is dropped.
export const clearReadingMutation = (qc: QueryClient) =>
  mutationOptions({
    mutationFn: (login?: string) => api.clearPlanUsage(login),
    onMutate: () => qc.cancelQueries({ queryKey: ['plan-usage'] }),
    onSuccess: (usages, login = 'default') => {
      const reading = loginUsage(qc.getQueryData<PlanUsages>(['plan-usage']), login)
      if (reading && hasReading(reading)) {
        qc.setQueryData<ReplacedReading>(replacedKey(login), replacedBy(reading, Date.now()))
      }
      qc.setQueryData(['plan-usage'], usages)
      void qc.invalidateQueries({ queryKey: ['loops'] })
    },
  })
