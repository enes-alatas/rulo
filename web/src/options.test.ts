import { describe, expect, it } from 'vitest'
import type { ModelList } from './api'
import { keptModel } from './models'
import {
  customModelNote,
  EFFORT_OPTIONS,
  modelOptions,
  RUNTIME_OPTIONS,
  runtimeFieldNote,
  runtimeNote,
  workspaceFieldNote,
  noSubagentsHint,
} from './options'

describe('runtimeNote', () => {
  it('warns about uncontained, in the words the README uses', () => {
    const note = runtimeNote('bare')
    expect(note.warn).toBe(true)
    expect(note.text).toMatch(/your own account/)
    expect(note.text).toMatch(/permission prompts bypassed/)
  })

  it('explains the container without warning about it', () => {
    const note = runtimeNote('docker')
    expect(note.warn).toBe(false)
    expect(note.text).toMatch(/own container/)
  })

  it('treats a kind it has not heard of as contained rather than warning at random', () => {
    // The hub names its own default; a kind this build does not know is not
    // evidence that the loop is uncontained, and a warning that fires on
    // anything unfamiliar is one an operator learns to ignore.
    expect(runtimeNote('').warn).toBe(false)
    expect(runtimeNote('podman').warn).toBe(false)
  })

  it('offers every kind the API accepts', () => {
    expect(RUNTIME_OPTIONS.map((o) => o.value)).toEqual(['docker', 'bare', 'cloud'])
  })

  it('says where a cloud loop runs, and where its allowlist goes', () => {
    const note = runtimeNote('cloud')
    expect(note.warn).toBe(false)
    expect(note.text).toMatch(/Anthropic's machines/)
    expect(note.text).toMatch(/an environment of its own on claude.ai/)
  })
})

describe('runtimeFieldNote', () => {
  const dockerOnly = { default_runtime: 'docker', bare_allowed: false } as const
  const either = { default_runtime: 'docker', bare_allowed: true } as const

  it('says it is still asking before the hub answers', () => {
    expect(runtimeFieldNote(undefined, false, '')).toEqual({
      text: 'Asking this hub what it runs loops as…',
      warn: false,
    })
  })

  it('says the hub did not answer when the request failed, rather than that it is still asking', () => {
    const note = runtimeFieldNote(undefined, true, '')
    expect(note.text).toMatch(/did not answer/)
    expect(note.text).not.toMatch(/Asking/)
    expect(note.warn).toBe(true)
  })

  it('says why docker is the only choice, and how to offer bare', () => {
    const note = runtimeFieldNote(dockerOnly, false, '')
    expect(note.text).toBe(
      'This hub runs loops in Docker. To offer uncontained bare loops, start rulo with --allow-bare.',
    )
    expect(note.warn).toBe(false)
    // a hub upgraded from v0.9 runs as spool, and its command says so
    expect(runtimeFieldNote(dockerOnly, false, '', 'spool').text).toContain('start spool with --allow-bare.')
  })

  it('describes cloud on a hub that allows no bare loop, since cloud is offered on every hub', () => {
    expect(runtimeFieldNote(dockerOnly, false, 'cloud')).toEqual(runtimeNote('cloud'))
  })

  it('describes the chosen kind where there is a choice, defaulting to the hub’s own', () => {
    expect(runtimeFieldNote(either, false, '')).toEqual(runtimeNote('docker'))
    expect(runtimeFieldNote(either, false, 'bare')).toEqual(runtimeNote('bare'))
    expect(runtimeFieldNote({ default_runtime: 'bare', bare_allowed: true }, false, '')).toEqual(
      runtimeNote('bare'),
    )
  })
})

const resolution = { source: 'probe' as const, cli_version: '2.1.281', resolved_at: 1 }

describe('modelOptions', () => {
  // A version in the fallback goes stale with the next Claude Code release;
  // versions come from the hub, never from this build (#289, #332).
  it('offers the default and the four families, and no version, before the hub answers', () => {
    const options = modelOptions()
    expect(options.map((o) => o.value)).toEqual(['', 'fable', 'opus', 'sonnet', 'haiku'])
    for (const o of options) expect(o.label).not.toMatch(/\d/)
  })

  it('says what each family runs as, in the order the hub gives', () => {
    const list: ModelList = {
      aliases: [
        { model: 'opus', resolved: 'claude-opus-5-5', ...resolution },
        { model: 'haiku', resolved: '', ...resolution, source: '' },
      ],
      custom: [],
    }
    expect(modelOptions(list)).toEqual([
      { value: '', label: 'Default (claude config)' },
      { value: 'opus', label: 'opus · claude-opus-5-5' },
      { value: 'haiku', label: 'haiku · fast & cheap' },
    ])
  })

  it('shows a family this build has no words for by its name', () => {
    const list: ModelList = {
      aliases: [
        { model: 'lyric', resolved: '', ...resolution, source: '' },
        { model: 'verse', resolved: 'claude-verse-1', ...resolution },
      ],
      custom: [],
    }
    expect(modelOptions(list).slice(1)).toEqual([
      { value: 'lyric', label: 'lyric' },
      { value: 'verse', label: 'verse · claude-verse-1' },
    ])
  })

  it('offers the custom models after the families, by label then id', () => {
    const list: ModelList = {
      aliases: [{ model: 'opus', resolved: 'claude-opus-5-5', ...resolution }],
      custom: [
        {
          id: 'cm_1',
          model: 'claude-opus-4-1',
          label: 'Opus 4.1 (pinned)',
          resolved: 'claude-opus-4-1',
          ...resolution,
        },
        { id: 'cm_2', model: 'claude-sonnet-4-5', label: '', resolved: '', ...resolution, source: '' },
      ],
    }
    expect(modelOptions(list).slice(2)).toEqual([
      { value: 'claude-opus-4-1', label: 'Opus 4.1 (pinned) · claude-opus-4-1', group: 'Custom models' },
      { value: 'claude-sonnet-4-5', label: 'claude-sonnet-4-5', group: 'Custom models' },
    ])
  })
})

describe("modelOptions with a login's models (#2006)", () => {
  const listed = (id: string, display_name: string, priced = true) => ({
    id,
    display_name,
    context_window: 1000000,
    priced,
  })
  const list: ModelList = {
    aliases: [{ model: 'opus', resolved: 'claude-opus-5-5', ...resolution }],
    custom: [{ id: 'cm_1', model: 'claude-opus-4-1', label: '', resolved: '', ...resolution, source: '' }],
    logins: [
      {
        name: 'default',
        read_at: 1,
        error: '',
        models: [
          listed('claude-sonnet-5-5', 'Claude Sonnet 5.5'),
          listed('claude-opus-5-6', 'Claude Opus 5.6', false),
          listed('claude-opus-4-1', 'Claude Opus 4.1'),
          listed('claude-lyric-1', ''),
        ],
      },
      { name: 'ada', read_at: 1, error: '', models: [listed('claude-haiku-5-5', 'Claude Haiku 5.5')] },
    ],
  }
  it('groups them by line after the families, in the families order, and says an unpriced one', () => {
    expect(modelOptions(list).slice(2)).toEqual([
      { value: 'claude-opus-5-6', label: 'Claude Opus 5.6 · claude-opus-5-6 · cost unknown', group: 'Opus' },
      { value: 'claude-sonnet-5-5', label: 'Claude Sonnet 5.5 · claude-sonnet-5-5', group: 'Sonnet' },
      { value: 'claude-lyric-1', label: 'claude-lyric-1', group: 'Other' },
      { value: 'claude-opus-4-1', label: 'claude-opus-4-1', group: 'Custom models' },
    ])
  })
  it('offers no listed model while the lists are off, which the hub sends as no logins (#2011)', () => {
    const off: ModelList = { ...list, logins: [], read_daily: false }
    expect(modelOptions(off).map((o) => o.group)).toEqual([undefined, undefined, 'Custom models'])
  })
  it('takes a loop\'s "" for the default login, which the list names "default"', () => {
    expect(modelOptions(list, '')).toEqual(modelOptions(list, 'default'))
    expect(modelOptions(list, '').some((o) => o.value === 'claude-sonnet-5-5')).toBe(true)
  })
  it("offers the loop's own login's models, and none for a login the hub has not read", () => {
    expect(modelOptions(list, 'ada').filter((o) => o.group && o.group !== 'Custom models')).toEqual([
      { value: 'claude-haiku-5-5', label: 'Claude Haiku 5.5 · claude-haiku-5-5', group: 'Haiku' },
    ])
    expect(modelOptions(list, 'robin').map((o) => o.group)).toEqual([undefined, undefined, 'Custom models'])
    expect(modelOptions(list, null).map((o) => o.group)).toEqual([undefined, undefined, 'Custom models'])
  })
})

describe('keptModel', () => {
  const options = [
    { value: '', label: 'Default (claude config)' },
    { value: 'claude-opus-5-6', label: 'Claude Opus 5.6 · claude-opus-5-6', group: 'Opus' },
  ]
  it('keeps a choice the options still offer, and Custom…', () => {
    expect(keptModel('claude-opus-5-6', options)).toBe('claude-opus-5-6')
    expect(keptModel('__custom__', options)).toBe('__custom__')
  })
  it("drops a listed model the login picked since doesn't list, as the select shows it", () => {
    expect(keptModel('claude-sonnet-5-5', options)).toBe('')
  })
})

describe('customModelNote', () => {
  it('says nothing when an id runs as itself', () => {
    expect(customModelNote({ model: 'claude-opus-4-1', resolved: 'claude-opus-4-1' })).toBe('')
  })

  it('says when an id is not resolved yet, or runs as another', () => {
    expect(customModelNote({ model: 'claude-opus-4-1', resolved: '' })).toBe('not resolved yet')
    expect(customModelNote({ model: 'claude-opus-4', resolved: 'claude-opus-4-20250514' })).toBe(
      'runs as claude-opus-4-20250514',
    )
  })
})

describe('option labels', () => {
  // The operator's call (#331): no em dash in UI text. A label separates its
  // value from the description with a middle dot or a comma instead.
  it('carry no em dash', () => {
    for (const o of [...modelOptions(), ...EFFORT_OPTIONS, ...RUNTIME_OPTIONS])
      expect(o.label).not.toContain('\u2014')
  })
})

describe('workspaceFieldNote', () => {
  it('says a docker loop’s workspace is its workstation', () => {
    expect(workspaceFieldNote('docker')).toBe(
      'A Docker loop works inside its workstation; the workspace lives there.',
    )
  })

  it('says a cloud loop reaches GitHub only through its repos, by REST', () => {
    expect(workspaceFieldNote('cloud')).toBe(
      "A cloud loop works in its session on claude.ai, which starts from its own repo through Claude's GitHub App; the loop's page walks its setup once it is created. Its GitHub work is REST through gh api only, as Anthropic's GitHub proxy refuses GraphQL, and a GH_TOKEN connection reaches no repo beyond the ones the loop names.",
    )
  })

  it('leaves the field open for a bare loop, and says nothing before the hub answers', () => {
    expect(workspaceFieldNote('bare')).toBe('')
    expect(workspaceFieldNote('')).toBe('')
  })
})

describe('noSubagentsHint', () => {
  it('says off is a guard on spend, not a sandbox', () => {
    expect(noSubagentsHint('off', false)).toMatch(
      /^It can't spawn subagents: Claude Code's Agent tool is denied on every turn/,
    )
    expect(noSubagentsHint('off', false)).toMatch(/not a sandbox/)
  })
  it('says what allowed spends', () => {
    expect(noSubagentsHint('allowed', false)).toBe(
      'A turn may hand work to subagents, which spend the plan too.',
    )
  })
  it('gives a cloud loop the reason it cannot be switched', () => {
    expect(noSubagentsHint('allowed', true)).toMatch(/no say over/)
  })
})
