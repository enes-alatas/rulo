import { ApiError, type Channel, type LoopView, type Team } from './api'
import { loopList, validChannelName } from './channels'

// The rules the Fleet page's team cards check before it asks the hub, mirrored from the
// hub (a team's name follows the loop-name rule, ADR-0066), so a form can
// say what is wrong while it is being typed. The hub still decides; a
// refusal from it is shown as it came.

export const TEAM_NAME_MAX = 32
export const TEAM_DESCRIPTION_MAX = 280

// 2–32 of a-z, 0-9, '_' and '-', starting with a letter or digit: the
// loop-name rule.
export function validTeamName(name: string): boolean {
  return /^[a-z0-9][a-z0-9_-]{1,31}$/.test(name)
}

// Why a delete can't go ahead, said before asking the hub, which refuses it
// the same way (409 team_has_loops): '' when the team is empty.
export function teamDeleteRefusal(team: Pick<Team, 'name' | 'loops'>): string {
  if (team.loops.length === 0) return ''
  const names = team.loops.map((loop) => `@${loop}`).join(', ')
  return `${team.name} still has ${names}. Move ${team.loops.length === 1 ? 'it' : 'them'} out first.`
}

// The loops a team could take, in the order its pick-list offers them, each
// with the team it would leave: a loop is in one team at most, so adding one
// moves it.
export function loopsToAdd(
  team: Pick<Team, 'name'>,
  loops: Pick<LoopView, 'name' | 'team'>[],
): { name: string; from: string }[] {
  return loops
    .filter((loop) => loop.team !== team.name)
    .map((loop) => ({ name: loop.name, from: loop.team }))
    .sort((a, b) => a.name.localeCompare(b.name))
}

// Where a loop on the card `from` can be moved (#1485), in the cards'
// order: each team, then no team, with the card it is on marked as such
// rather than left out, so the list says where the loop is now. A card's key
// is its team's name, '' for the loops in none.
export function moveTargets(
  teams: Pick<Team, 'name'>[],
  from: string,
): { key: string; label: string; current: boolean }[] {
  return [...teams.map((team) => team.name), ''].map((key) => ({
    key,
    label: key || 'No team',
    current: key === from,
  }))
}

// A loop's team as the room names it.
export function teamLabel(team: string): string {
  return team || 'no team'
}

// Whether something is wrong with a loop, whatever it is: a problem the hub
// reports, a message that never arrived, or a workstation that is down. The
// Fleet page draws every one of them the same red (#1411).
export function needsYou(loop: Pick<LoopView, 'problems' | 'undelivered' | 'state'>): boolean {
  return loop.problems.length > 0 || loop.undelivered > 0 || loop.state === 'workstation_down'
}

// A team's card on the Fleet page, or the card of the loops in none (key '').
export interface TeamGroup {
  key: string
  team?: Team
  loops: LoopView[]
}

// The cards, in the hub's team order with each team's loops by name. The
// loops in no team take the place `order` gives No team ('' in it, #1450),
// last while there is no order to read. The order holds still as faults come
// and go, so a loop is where it was a minute ago.
export function teamGroups(teams: Team[], loops: LoopView[], order?: readonly string[]): TeamGroup[] {
  const byName = (a: LoopView, b: LoopView) => a.name.localeCompare(b.name)
  const groups: TeamGroup[] = teams.map((team) => ({
    key: team.name,
    team,
    loops: loops.filter((loop) => loop.team === team.name).sort(byName),
  }))
  const loose = loops.filter((loop) => !loop.team || !teams.some((team) => team.name === loop.team))
  if (loose.length > 0) groups.push({ key: '', loops: loose.sort(byName) })
  if (!order) return groups
  const rank = orderRank(order)
  // A stable sort: teams the order ranks alike keep the hub's own order.
  return groups.sort((a, b) => rank(a.key) - rank(b.key))
}

// Each card's place in `order`. A team the order doesn't name yet, one made
// since it was read, goes last, but before No team while No team is last,
// as the hub places a new team.
function orderRank(order: readonly string[]): (key: string) => number {
  const at = new Map(order.map((key, i) => [key, i]))
  const loose = at.get('') ?? order.length
  const fresh = loose === order.length - 1 ? loose - 0.5 : order.length
  return (key) => at.get(key) ?? (key === '' ? order.length : fresh)
}

// The hub's order (#1450) with the cards shown rearranged: each key in
// `shown` takes the next of the places the shown cards held, so a card not
// drawn, No team's while no loop is in none, keeps its place.
export function withShown(order: readonly string[], shown: readonly string[]): string[] {
  const drawn = new Set(shown)
  const next = shown[Symbol.iterator]()
  return order.map((key) => (drawn.has(key) ? (next.next().value as string) : key))
}

// The shown cards with `key` one place earlier (-1) or later (1), as the
// arrow keys on its grip move it; null at either end, where it can't go.
export function stepped(shown: readonly string[], key: string, by: -1 | 1): string[] | null {
  const from = shown.indexOf(key)
  const to = from + by
  if (from < 0 || to < 0 || to >= shown.length) return null
  return moved(shown, from, to)
}

// What a moved card's place is, as a screen reader hears it.
export function placeText(key: string, keys: readonly string[]): string {
  return `${key ? `Team ${key}` : 'No team'} is now ${keys.indexOf(key) + 1} of ${keys.length}.`
}

// `keys` with the one at `from` moved to `to`.
export function moved<T>(keys: readonly T[], from: number, to: number): T[] {
  const out = [...keys]
  const [key] = out.splice(from, 1)
  out.splice(to, 0, key)
  return out
}

// How the Fleet page lays the fleet out: as its teams' cards, or as the rows
// it showed before teams (#1411). One browser's choice, kept in its storage.
// Until a browser makes one, the hub's teams decide (#1484): the cards once
// there is a team, the rows while there is none.
export type FleetLayout = 'teams' | 'list'
const FLEET_LAYOUT_KEY = 'rulo.fleet.layout'
// Where a browser kept its choice before the rename: read once, moved under
// the new key and dropped, so nobody loses their layout to the upgrade.
const OLD_FLEET_LAYOUT_KEY = 'spool.fleet.layout' // until 1.1 (ADR-0074)

export function readFleetLayout(): FleetLayout | undefined {
  try {
    const store = globalThis.localStorage
    let saved = store?.getItem(FLEET_LAYOUT_KEY)
    const old = store?.getItem(OLD_FLEET_LAYOUT_KEY)
    if (old != null) {
      if (saved == null) {
        store?.setItem(FLEET_LAYOUT_KEY, old)
        saved = old
      }
      store?.removeItem(OLD_FLEET_LAYOUT_KEY)
    }
    return saved === 'list' || saved === 'teams' ? saved : undefined
  } catch {
    return undefined
  }
}

export function defaultFleetLayout(teams: readonly unknown[]): FleetLayout {
  return teams.length > 0 ? 'teams' : 'list'
}

export function saveFleetLayout(layout: FleetLayout) {
  try {
    globalThis.localStorage?.setItem(FLEET_LAYOUT_KEY, layout)
  } catch {
    // the choice holds for this visit only
  }
}

// A new team's home channel (#1494): the hub makes one with the team, named
// after it unless the form names another. A channel name has no underscore,
// so the team's are read as dashes.
export function suggestedHomeChannel(team: string): string {
  return team.replace(/_/g, '-')
}

// The fleet channel's old name, which the hub never lets a channel take
// again (ADR-0068, store.RetiredChannel).
export const RETIRED_CHANNEL = 'group'

// Why the hub would refuse a new team's home channel as a name to make, in
// the form's words, or '' when it wouldn't. A name another channel has is
// the offer's to say (homeChannelOffer).
export function homeChannelProblem(home: string): string {
  if (home === '') return ''
  if (home === RETIRED_CHANNEL)
    return `No channel can be named ${RETIRED_CHANNEL}. Give this team's home channel another name.`
  if (!validChannelName(home))
    return 'A channel name is 1 to 32 lowercase letters, digits and dashes, not starting with a dash.'
  return ''
}

// What a channel that already has the new team's home channel name offers
// (#1496): a hub channel the team can take as its home, its loops joining
// the team; one it can't take while some of its loops are in other teams;
// or another team's channel, which it never can. Read from the channels
// and loops the room has, so it is said before the create; the hub checks
// it again (ADR-0068).
export type HomeOffer =
  | { kind: 'take'; channel: string; loops: string[] }
  | { kind: 'blocked'; channel: string; outsiders: { loop: string; team: string }[] }
  | { kind: 'teams'; channel: string; team: string }
export function homeChannelOffer(
  home: string,
  channels: Pick<Channel, 'name' | 'loops' | 'team'>[] | undefined,
  loops: Pick<LoopView, 'name' | 'team'>[] | undefined,
): HomeOffer | undefined {
  const channel = channels?.find((c) => c.name === home)
  if (!channel) return undefined
  if (channel.team) return { kind: 'teams', channel: home, team: channel.team }
  // Until the loops are read, any of them could be another team's.
  if (!loops) return undefined
  const teamOf = new Map(loops.map((loop) => [loop.name, loop.team]))
  const outsiders = channel.loops
    .filter((loop) => teamOf.get(loop))
    .map((loop) => ({ loop, team: teamOf.get(loop) ?? '' }))
  if (outsiders.length > 0) return { kind: 'blocked', channel: home, outsiders }
  return { kind: 'take', channel: home, loops: channel.loops }
}

// Why an offer can't be taken, in the form's words, or '' when it can.
export function homeOfferProblem(offer: HomeOffer): string {
  switch (offer.kind) {
    case 'teams':
      return `#${offer.channel} is team ${offer.team}'s channel. Give this team's home channel another name.`
    case 'blocked': {
      const each = offer.outsiders.map((o) => `@${o.loop} (team ${o.team})`)
      const named =
        each.length < 2 ? each.join('') : `${each.slice(0, -1).join(', ')} and ${each[each.length - 1]}`
      return `#${offer.channel} holds loops in other teams: ${named}. Move them out of the channel or their team first, or give this team's home channel another name.`
    }
    case 'take':
      return ''
  }
}

// What taking the channel does, said beside the choice before Create.
export function homeOfferJoins(offer: Extract<HomeOffer, { kind: 'take' }>): string {
  if (offer.loops.length === 0) return 'It has no loops yet.'
  return `${loopList(offer.loops)} ${offer.loops.length === 1 ? 'joins' : 'join'} the team.`
}

// What the New team form says at its home channel: the hub's refusal while
// the field still holds the name it refused, since the team's name it
// follows can move it on; that it is needed, once a name is typed and the
// field emptied by hand; else what the hub would refuse, a channel of that
// name it can't take included. One it can take is a choice, not a problem.
export function newHomeProblem(form: {
  name: string
  home: string
  refused: { home: string; text: string } | undefined
  offer: HomeOffer | undefined
}): string {
  if (form.refused?.home === form.home) return form.refused.text
  if (form.name !== '' && form.home === '') return "Give this team's home channel a name."
  return homeChannelProblem(form.home) || (form.offer ? homeOfferProblem(form.offer) : '')
}

// The hub's refusal of a new team's home channel as a name to make, in the
// form's words, or '' when the refusal is about something else. A channel
// that exists, or changed, since the room read the list is not said here:
// the form reads the channels and loops again and the offer says it.
export function homeChannelRefusal(err: unknown, home: string): string {
  if (!(err instanceof ApiError)) return ''
  switch (err.code) {
    case 'channel_reserved':
    case 'channel_name_invalid':
      return homeChannelProblem(home) || err.message
    default:
      return ''
  }
}
