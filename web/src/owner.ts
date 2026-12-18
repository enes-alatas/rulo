import type { LoopView, OwnerCandidate } from './api'

// The loop page's owner picker (#732): an owner is a user, picked by the
// link they hold on the loop's surface (ADR-0051, #731). The surface's
// senders list says which user each sender is linked as; a sender allowed
// before links is linked as nobody and is not offered.

export interface OwnerPerson {
  // The user the sender is linked as, "" for one allowed before links.
  user: string
  status: 'pending' | 'allowed' | 'blocked'
  // How the person is known on the surface: "@rana_example".
  handle: string
}

export interface OwnerChoice {
  value: string
  label: string
  disabled?: boolean
}

// The value the picker holds for an owner no user is linked as. It can be
// shown but not picked: nothing in the request names a sender any more.
export const NOT_LINKED = ':not-linked'

// "rana · @rana_example": the user first, since that is who is picked, and
// the handle after it, since that is who the loop will write to.
function choiceLabel(person: OwnerPerson): string {
  return person.handle ? `${person.user} · ${person.handle}` : person.user
}

// What the picker offers and which of it is selected. Only an allowed sender
// linked as a user is offered. The current owner stays in the list even when
// they could not be picked today, blocked or linked as nobody: a picker that
// drops the value it shows reads as "no owner".
export function ownerChoices(
  people: OwnerPerson[],
  owner: { set: boolean; user: string; handle: string },
): { value: string; choices: OwnerChoice[]; offered: number } {
  const choices: OwnerChoice[] = []
  const seen = new Set<string>()
  for (const person of people) {
    if (!person.user || person.status !== 'allowed' || seen.has(person.user)) continue
    seen.add(person.user)
    choices.push({ value: person.user, label: choiceLabel(person) })
  }
  const offered = choices.length
  if (!owner.set) {
    return { value: '', choices: [{ value: '', label: 'No owner set' }, ...choices], offered }
  }
  if (!owner.user) {
    const label = `${owner.handle || 'a sender'} · not linked`
    return { value: NOT_LINKED, choices: [...choices, { value: NOT_LINKED, label, disabled: true }], offered }
  }
  if (!seen.has(owner.user)) {
    const person = people.find((p) => p.user === owner.user)
    choices.push({
      value: owner.user,
      label: choiceLabel(person ?? { user: owner.user, status: 'allowed', handle: owner.handle }),
    })
  }
  return { value: owner.user, choices, offered }
}

// Who the first-run Chat surface step makes a Slack loop's owner without
// asking (#792): the signed-in user, when their role is owner and they are
// among the choices, as an owner-role link owns a Telegram loop with none
// (ADR-0051). Anyone else picks; a token session is no user and picks too.
export function selfOwner(me: { name: string; role: string } | undefined, choices: OwnerChoice[]): string {
  if (!me?.name || me.role !== 'owner') return ''
  return choices.some((c) => c.value === me.name && !c.disabled) ? me.name : ''
}

const SURFACE_LABEL = { telegram: 'Telegram', slack: 'Slack' } as const

// A loop's owner as the room warns about it (ADR-0075, #1939): held by an
// account no user has claimed, a user the loop can't reach on its surface,
// or nobody. The chip is the Fleet row's note, the line the loop page's
// warning with its fixes. Undefined when none of these holds: a loop with
// no surface has nobody to reach, but nothing about its owner to fix.
export function ownerWarning(
  loop: Pick<
    LoopView,
    'owner_user' | 'owner_reachable' | 'owner_unreachable_why' | 'owner_unclaimed' | 'surface'
  >,
): { chip: string; line: string } | undefined {
  const unclaimed = loop.owner_unclaimed
  if (unclaimed) {
    const surface = SURFACE_LABEL[unclaimed.surface]
    return {
      chip: `owner ${unclaimed.name} unclaimed until Rulo 1.1`,
      line:
        `${unclaimed.name} owns this loop through a ${surface} account that belongs to no user. ` +
        'The claim ends when this hub is upgraded to Rulo 1.1, and the loop is then left with no owner. ' +
        'To keep it, its person links the account in Settings → Account, or an admin names an owner under Owner.',
    }
  }
  if (loop.owner_reachable) return undefined
  const why = loop.owner_unreachable_why
  if (why === 'no_owner')
    return { chip: 'needs an owner', line: 'This loop has no owner. An admin names one under Owner.' }
  if (!loop.surface || !why || why === 'no_surface') return undefined
  const surface = SURFACE_LABEL[loop.surface]
  const owner = loop.owner_user
  const chip = `owner not reachable on ${surface}`
  const head = `${owner} owns this loop but can't be reached on ${surface}`
  const tail = ', so its private messages to them are refused.'
  switch (why) {
    case 'blocked':
      return {
        chip,
        line: `${head}: their ${surface} account is blocked${tail} An admin names another owner under Owner.`,
      }
    case 'other_workspace':
      return {
        chip,
        line:
          `${head}: their Slack account is in another workspace${tail} ` +
          "They link an account in this loop's workspace in Settings → Account, or an admin names another owner under Owner.",
      }
    default:
      return {
        chip,
        line: `${head}${tail} They link their ${surface} account in Settings → Account.`,
      }
  }
}

// The value the loop page's picker holds for an unclaimed owner: shown, so
// the picker never reads "no owner" while one holds the loop, but not
// pickable, since only a user can be named (ADR-0075).
export const UNCLAIMED = ':unclaimed'

// What the picker says about a user owner_dm wouldn't reach, by why. Short,
// as the closed picker is narrow and sits in the surface's own section.
const REACH_LABEL = {
  no_link: 'not reachable',
  blocked: 'blocked',
  other_workspace: 'in another workspace',
} as const

// What the loop page's owner picker offers (ADR-0075, #1940): every user,
// as the candidates route lists them, each a user owner_dm would reach
// labelled with how the loop writes to them, and each it wouldn't with
// why. An unclaimed owner heads the list as a choice that can't be picked;
// picking any user ends its claim.
export function candidateChoices(
  candidates: OwnerCandidate[],
  // The handle the loop writes to each user by, on the loop's surface.
  handles: ReadonlyMap<string, string>,
  loop: Pick<LoopView, 'owner_user' | 'owner_unclaimed'>,
): { value: string; choices: OwnerChoice[] } {
  const choices: OwnerChoice[] = candidates.map(({ user, reach }) => {
    const handle = handles.get(user)
    const detail = reach ? REACH_LABEL[reach] : handle
    return { value: user, label: detail ? `${user} · ${detail}` : user }
  })
  if (loop.owner_unclaimed) {
    // Short, as the closed picker is narrow: the warning under the loop's
    // name says when the claim ends.
    const label = `${loop.owner_unclaimed.name} · unclaimed`
    return { value: UNCLAIMED, choices: [{ value: UNCLAIMED, label, disabled: true }, ...choices] }
  }
  if (!loop.owner_user)
    return { value: '', choices: [{ value: '', label: 'No owner set', disabled: true }, ...choices] }
  if (!candidates.some((c) => c.user === loop.owner_user)) {
    choices.push({ value: loop.owner_user, label: loop.owner_user })
  }
  return { value: loop.owner_user, choices }
}

// The handle the loop writes to each user by: the first allowed sender
// linked as them on the loop's surface. A user with none is absent.
export function ownerHandles(people: OwnerPerson[]): Map<string, string> {
  const handles = new Map<string, string>()
  for (const person of people) {
    if (person.user && person.status === 'allowed' && !handles.has(person.user))
      handles.set(person.user, person.handle)
  }
  return handles
}

// The Owner pane's readiness line for an owner user the loop can't reach on
// its surface (ADR-0075): the loop has an owner, so never "No owner set",
// and the warning under the loop's name carries the fix. Undefined for any
// other owner.
export function unreachableOwnerReadiness(
  loop: Partial<Pick<LoopView, 'owner_user' | 'owner_reachable'>>,
): string | undefined {
  if (!loop.owner_user || loop.owner_reachable !== false) return undefined
  return `Not reachable: the loop can't message ${loop.owner_user} privately yet.`
}
