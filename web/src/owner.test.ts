import { describe, it, expect } from 'vitest'
import {
  NOT_LINKED,
  UNCLAIMED,
  candidateChoices,
  ownerChoices,
  ownerHandles,
  ownerWarning,
  selfOwner,
  unreachableOwnerReadiness,
  type OwnerPerson,
} from './owner'

const rana: OwnerPerson = { user: 'rana', status: 'allowed', handle: '@rana_example' }
const sam: OwnerPerson = { user: 'sam', status: 'allowed', handle: '@sam_example' }
const legacy: OwnerPerson = { user: '', status: 'allowed', handle: '@old_friend' }
const blocked: OwnerPerson = { user: 'kim', status: 'blocked', handle: '@kim_example' }
const pending: OwnerPerson = { user: 'lee', status: 'pending', handle: '@lee_example' }

describe('ownerChoices', () => {
  it('offers only allowed senders linked as a user', () => {
    const { choices, offered } = ownerChoices([rana, legacy, blocked, pending, sam], {
      set: true,
      user: 'rana',
      handle: '@rana_example',
    })
    expect(choices.map((c) => c.value)).toEqual(['rana', 'sam'])
    expect(offered).toBe(2)
  })

  it('labels a user with the handle the loop writes to', () => {
    const { value, choices } = ownerChoices([rana], { set: true, user: 'rana', handle: '@rana_example' })
    expect(value).toBe('rana')
    expect(choices).toEqual([{ value: 'rana', label: 'rana · @rana_example' }])
  })

  it('leads with "No owner set" when there is none', () => {
    const { value, choices } = ownerChoices([rana], { set: false, user: '', handle: '' })
    expect(value).toBe('')
    expect(choices[0]).toEqual({ value: '', label: 'No owner set' })
  })

  // A sender allowed before links keeps owning the loop (Enes, 2026-10-11
  // on #729), and the picker shows them rather than "no owner", but cannot
  // pick them again.
  it('shows an owner linked as nobody, greyed, as not linked', () => {
    const { value, choices, offered } = ownerChoices([legacy, rana], {
      set: true,
      user: '',
      handle: '@old_friend',
    })
    expect(value).toBe(NOT_LINKED)
    expect(choices).toContainEqual({ value: NOT_LINKED, label: '@old_friend · not linked', disabled: true })
    expect(offered).toBe(1)
  })

  it('names a not-linked owner with no handle as a sender', () => {
    const { choices } = ownerChoices([], { set: true, user: '', handle: '' })
    expect(choices).toEqual([{ value: NOT_LINKED, label: 'a sender · not linked', disabled: true }])
  })

  it('keeps a blocked owner in the list it is showing', () => {
    const { value, choices } = ownerChoices([blocked, rana], {
      set: true,
      user: 'kim',
      handle: '@kim_example',
    })
    expect(value).toBe('kim')
    expect(choices.map((c) => c.value)).toEqual(['rana', 'kim'])
  })

  it('keeps an owner whose sender row is gone', () => {
    const { choices } = ownerChoices([rana], { set: true, user: 'noa', handle: '@noa_example' })
    expect(choices).toContainEqual({ value: 'noa', label: 'noa · @noa_example' })
  })
})

describe('selfOwner', () => {
  const choices = ownerChoices([rana, sam], { set: false, user: '', handle: '' }).choices

  it('names an owner-role user who is among the choices', () => {
    expect(selfOwner({ name: 'rana', role: 'owner' }, choices)).toBe('rana')
  })

  it('names nobody for an admin or a member, who pick instead', () => {
    expect(selfOwner({ name: 'rana', role: 'admin' }, choices)).toBe('')
    expect(selfOwner({ name: 'sam', role: 'member' }, choices)).toBe('')
  })

  it('names nobody when the owner is not linked in the workspace', () => {
    expect(selfOwner({ name: 'kim', role: 'owner' }, choices)).toBe('')
  })

  it('names nobody for a token session, which is no user', () => {
    expect(selfOwner({ name: '', role: 'owner' }, choices)).toBe('')
    expect(selfOwner(undefined, choices)).toBe('')
  })
})

describe('ownerWarning', () => {
  const owned = { owner_user: 'rana', owner_reachable: true, surface: 'telegram' as const }

  it('warns about an unclaimed owner by its public name, its end at 1.1 and both fixes', () => {
    const warning = ownerWarning({
      owner_user: '',
      owner_reachable: true,
      owner_unclaimed: { surface: 'slack', name: 'Ada L' },
      surface: 'slack',
    })
    expect(warning?.chip).toBe('owner Ada L unclaimed until Rulo 1.1')
    expect(warning?.line).toMatch(/^Ada L owns this loop through a Slack account that belongs to no user\./)
    expect(warning?.line).toContain(
      'when this hub is upgraded to Rulo 1.1, and the loop is then left with no owner',
    )
    expect(warning?.line).toContain('links the account in Settings → Account')
    expect(warning?.line).toContain('an admin names an owner under Owner')
  })

  it('says a loop with no owner needs one', () => {
    const warning = ownerWarning({
      owner_user: '',
      owner_reachable: false,
      owner_unreachable_why: 'no_owner',
    })
    expect(warning?.chip).toBe('needs an owner')
  })

  it('says an owner with no link on the surface is not reachable there, and how to link', () => {
    const warning = ownerWarning({ ...owned, owner_reachable: false, owner_unreachable_why: 'no_link' })
    expect(warning?.chip).toBe('owner not reachable on Telegram')
    expect(warning?.line).toBe(
      "rana owns this loop but can't be reached on Telegram, so its private messages to them are refused. " +
        'They link their Telegram account in Settings → Account.',
    )
  })

  it('gives a blocked owner and one in another workspace their own fix', () => {
    const blocked = ownerWarning({ ...owned, owner_reachable: false, owner_unreachable_why: 'blocked' })
    expect(blocked?.chip).toBe('owner not reachable on Telegram')
    expect(blocked?.line).toContain('their Telegram account is blocked')
    expect(blocked?.line).not.toContain('Settings → Account')
    const elsewhere = ownerWarning({
      ...owned,
      surface: 'slack',
      owner_reachable: false,
      owner_unreachable_why: 'other_workspace',
    })
    expect(elsewhere?.chip).toBe('owner not reachable on Slack')
    expect(elsewhere?.line).toContain('their Slack account is in another workspace')
  })

  it('warns about nothing for a reachable owner or a loop with no surface', () => {
    expect(ownerWarning(owned)).toBeUndefined()
    expect(
      ownerWarning({ ...owned, surface: '', owner_reachable: false, owner_unreachable_why: 'no_surface' }),
    ).toBeUndefined()
  })
})

describe('candidateChoices', () => {
  const candidates = [
    { user: 'admin', reach: 'no_link' as const },
    { user: 'rana', reach: '' as const },
    { user: 'robin', reach: 'blocked' as const },
    { user: 'sam', reach: '' as const },
  ]
  const handles = new Map([['rana', '@rana_example']])

  it('offers every user, by handle when reachable and by why when not', () => {
    const { value, choices } = candidateChoices(candidates, handles, { owner_user: 'rana' })
    expect(value).toBe('rana')
    expect(choices).toEqual([
      { value: 'admin', label: 'admin · not reachable' },
      { value: 'rana', label: 'rana · @rana_example' },
      { value: 'robin', label: 'robin · blocked' },
      { value: 'sam', label: 'sam' },
    ])
  })

  it('names a user in another Slack workspace', () => {
    const { choices } = candidateChoices([{ user: 'ada', reach: 'other_workspace' }], new Map(), {
      owner_user: 'ada',
    })
    expect(choices).toEqual([{ value: 'ada', label: 'ada · in another workspace' }])
  })

  it('heads the list with an unclaimed owner that cannot be picked', () => {
    const { value, choices } = candidateChoices(candidates, handles, {
      owner_user: '',
      owner_unclaimed: { surface: 'telegram', name: '@legacy' },
    })
    expect(value).toBe(UNCLAIMED)
    expect(choices[0]).toEqual({
      value: UNCLAIMED,
      label: '@legacy · unclaimed',
      disabled: true,
    })
    expect(choices.slice(1).map((c) => c.value)).toEqual(['admin', 'rana', 'robin', 'sam'])
  })

  it('shows no owner as a choice that cannot be picked', () => {
    const { value, choices } = candidateChoices(candidates, handles, { owner_user: '' })
    expect(value).toBe('')
    expect(choices[0]).toEqual({ value: '', label: 'No owner set', disabled: true })
  })

  it('keeps an owner the list has not caught up with', () => {
    const { value, choices } = candidateChoices([], handles, { owner_user: 'rana' })
    expect(value).toBe('rana')
    expect(choices).toEqual([{ value: 'rana', label: 'rana' }])
  })
})

describe('ownerHandles', () => {
  it('maps each user to their first allowed linked handle', () => {
    const people: OwnerPerson[] = [
      { user: '', status: 'allowed', handle: '@unlinked' },
      { user: 'rana', status: 'blocked', handle: '@rana_old' },
      { user: 'rana', status: 'allowed', handle: '@rana_example' },
      { user: 'rana', status: 'allowed', handle: '@rana_second' },
    ]
    expect([...ownerHandles(people)]).toEqual([['rana', '@rana_example']])
  })
})

describe('unreachableOwnerReadiness', () => {
  it('says an owner user the loop cannot reach is not reachable, never that there is no owner', () => {
    expect(unreachableOwnerReadiness({ owner_user: 'robin', owner_reachable: false })).toBe(
      "Not reachable: the loop can't message robin privately yet.",
    )
  })

  it('leaves a reachable owner and a loop with no owner user to the surface', () => {
    expect(unreachableOwnerReadiness({ owner_user: 'robin', owner_reachable: true })).toBeUndefined()
    expect(unreachableOwnerReadiness({ owner_user: '', owner_reachable: false })).toBeUndefined()
  })
})
