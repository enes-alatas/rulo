import type { FixedWake, Weekday } from './api'

// How many fixed wake times the hub keeps for a loop (#1898).
export const MAX_FIXED_WAKES = 10

export const WEEKDAYS: { value: Weekday; label: string }[] = [
  { value: 'mon', label: 'Mon' },
  { value: 'tue', label: 'Tue' },
  { value: 'wed', label: 'Wed' },
  { value: 'thu', label: 'Thu' },
  { value: 'fri', label: 'Fri' },
  { value: 'sat', label: 'Sat' },
  { value: 'sun', label: 'Sun' },
]

// The days a fixed wake is for, in words: "every day", a run of three or more
// as its ends ("Mon–Fri"), and any others by name. No days means every day.
export function daysLabel(days: Weekday[] | undefined): string {
  const on = WEEKDAYS.map(({ value }) => !days?.length || days.includes(value))
  if (on.every(Boolean)) return 'every day'
  const parts: string[] = []
  for (let first = 0; first < on.length; first++) {
    if (!on[first]) continue
    let last = first
    while (on[last + 1]) last++
    if (last - first >= 2) parts.push(`${WEEKDAYS[first].label}–${WEEKDAYS[last].label}`)
    else for (let day = first; day <= last; day++) parts.push(WEEKDAYS[day].label)
    first = last
  }
  return parts.join(', ')
}

// A new fixed wake as the form opens on it: every day, in the browser's zone,
// with the time left to type.
export function newFixedWake(): FixedWake {
  return { time: '', days: [], zone: Intl.DateTimeFormat().resolvedOptions().timeZone }
}

// The whole list, as the hub takes it, with one wake added (no `was`), changed,
// or removed (no `next`). The wake is found by what it says, not by its place:
// the list can change while the form is open, and its place may by then be
// another's. Null when it is no longer there.
export function changedList(
  wakes: FixedWake[],
  was: FixedWake | null,
  next: FixedWake | null,
): FixedWake[] | null {
  const put = next ? [next] : []
  if (!was) return [...wakes, ...put]
  const at = wakes.findIndex((wake) => sameWake(wake, was))
  return at < 0 ? null : [...wakes.slice(0, at), ...put, ...wakes.slice(at + 1)]
}

function sameWake(a: FixedWake, b: FixedWake): boolean {
  const key = ({ time, zone, days }: FixedWake) => JSON.stringify([time, zone, [...(days ?? [])].sort()])
  return key(a) === key(b)
}

// The days after one is pressed. All seven is every day, which the hub holds
// as no days at all; the last one left stays, since a wake on no day is none.
export function toggleDay(days: Weekday[] | undefined, day: Weekday): Weekday[] {
  const all = WEEKDAYS.map(({ value }) => value)
  const on = days?.length ? days : all
  const next = all.filter((value) => (value === day ? !on.includes(day) : on.includes(value)))
  if (next.length === 0) return on
  return next.length === all.length ? [] : next
}
