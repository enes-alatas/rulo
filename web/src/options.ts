import type { ModelList, Settings, Subagents } from './api'

// Shared options for model / effort / pacing, and the subagents switch.

// Values are what the `claude` CLI's --model accepts. The hub names the
// families it offers and what each resolves to on this machine (#332), so a
// Claude Code release that moves an alias to a new model shows here without
// a web change, and nothing in this file enumerates versions (#289). A full
// id the operator keeps offering goes on the custom list in Settings; a
// one-off goes in the form's Custom… field.
export interface ModelOption {
  value: string
  label: string
  // The dropdown's <optgroup> it sits under; none for the default and the
  // families, which lead the list ungrouped.
  group?: string
}

export const DEFAULT_MODEL_OPTION: ModelOption = { value: '', label: 'Default (claude config)' }

// What each family is for, shown while the hub has no id for it. Keyed by
// alias: a family the hub offers that this build has no words for still
// shows, as its bare name.
const FAMILY_NOTES: Record<string, string> = {
  fable: 'the most capable family',
  opus: 'deep agentic work',
  sonnet: 'balanced',
  haiku: 'fast & cheap',
}

// The families to offer before the hub has answered, or on a hub that
// predates GET /api/models: the four the CLI has always accepted.
const FALLBACK_FAMILIES = ['fable', 'opus', 'sonnet', 'haiku']

// The model dropdown's options: the default, then each family the hub
// offers, then the models the loop's Claude login can run (#2006), then the
// operator's custom models. A resolved family reads as
// `opus · claude-opus-5-5`, which is the question the operator asked the
// dropdown (#332); an unresolved one keeps its description. A listed model
// reads as `Claude Opus 5.6 · claude-opus-5-6`, grouped by its line, and
// says when the hub has no price for it. A custom model reads as
// `label · id`, or its id alone, and is not listed again from the login.
// login null lists no login's models, as for a bare loop.
export function modelOptions(list?: ModelList, login: string | null = ''): ModelOption[] {
  // The list names the default "default", as /api/plan-usage does (#2005);
  // a loop's claude_login names it "" (ADR-0060).
  const name = login === null ? null : login || 'default'
  const families = list?.aliases ?? FALLBACK_FAMILIES.map((model) => ({ model, resolved: '' }))
  const custom = list?.custom ?? []
  const listed = (list?.logins?.find((entry) => entry.name === name)?.models ?? []).filter(
    ({ id }) => !custom.some((entry) => entry.model === id),
  )
  return [
    DEFAULT_MODEL_OPTION,
    ...families.map(({ model, resolved }) => {
      const detail = resolved || FAMILY_NOTES[model]
      return { value: model, label: detail ? `${model} · ${detail}` : model }
    }),
    ...LINE_ORDER.flatMap((line) =>
      listed
        .filter((model) => modelLine(model.id) === line)
        .map(({ id, display_name, priced }) => ({
          value: id,
          label: `${display_name || id}${display_name ? ` · ${id}` : ''}${priced ? '' : ' · cost unknown'}`,
          group: line,
        })),
    ),
    ...custom.map(({ model, label }) => ({
      value: model,
      label: label ? `${label} · ${model}` : model,
      group: CUSTOM_GROUP,
    })),
  ]
}

export const CUSTOM_GROUP = 'Custom models'

// The groups a login's models fall in, in the families' order; an id of no
// known line goes last, as Other.
const LINE_ORDER = ['Fable', 'Opus', 'Sonnet', 'Haiku', 'Other']

function modelLine(id: string): string {
  const family = /^claude-([a-z]+)-/.exec(id)?.[1]
  const line = family && FALLBACK_FAMILIES.includes(family) ? family : 'other'
  return line.charAt(0).toUpperCase() + line.slice(1)
}

export const EFFORT_OPTIONS = [
  { value: '', label: 'Default effort' },
  { value: 'low', label: 'low · quick, scoped' },
  { value: 'medium', label: 'medium · cost-conscious' },
  { value: 'high', label: 'high · thorough' },
  { value: 'xhigh', label: 'xhigh · hard agentic work' },
  { value: 'max', label: 'max · correctness over cost' },
]

// Whether a loop's turns may spawn subagents (#855), as words where it can't
// be switched. Off is a guard on spend, not containment: it denies Claude
// Code's Agent tool, and a loop with a shell and a claude login could still
// run claude itself.
export const SUBAGENT_LABELS: Record<Subagents, string> = {
  allowed: 'allowed',
  off: "off · can't spawn subagents",
}

// The hint under the No subagents switch, on and off, and for a cloud loop,
// which can't be switched: its session starts with tools the hub has no say
// over.
export function noSubagentsHint(subagents: Subagents, cloud: boolean): string {
  if (cloud)
    return "A cloud loop's session starts with tools the hub has no say over, so it can't be stopped from spawning subagents."
  return subagents === 'off'
    ? "It can't spawn subagents: Claude Code's Agent tool is denied on every turn. A guard on spend, not a sandbox."
    : 'A turn may hand work to subagents, which spend the plan too.'
}

export const PACING_OPTIONS = [
  { value: 'fixed', label: 'Fixed interval' },
  { value: 'self', label: 'Loop decides (self-paced)' },
]

// What a loop runs as, and what the form says about the choice.
//
// The kinds are store.RuntimeDocker / store.RuntimeBare; the labels say what
// the choice means for the operator's machine rather than naming the
// mechanism, since "docker" and "bare" are the API's words and containment is
// what is being chosen (ADR-0017).
export const RUNTIME_OPTIONS = [
  { value: 'docker', label: 'Container, isolated from this machine' },
  { value: 'bare', label: 'Uncontained, runs on this machine' },
  { value: 'cloud', label: "Cloud, on Anthropic's machines" },
]

// The cloud badge's tooltip (ADR-0056): where a cloud loop runs, and whose
// wall its network allowlist is held by. The environment holds this hub's
// list only once the operator pastes it there, so it isn't promised.
export const CLOUD_BADGE_TITLE =
  "Runs in a Claude Code cloud session on Anthropic's machines. Its network access is set in its environment " +
  "on claude.ai, which holds this hub's allowlist once you paste it there; Anthropic's proxy enforces it, " +
  "not this hub's egress wall."

// The warning New loop shows beside the cloud runtime's note. Cloud loops are
// one trust domain (ADR-0056, operator decision of 2026-10-18 on #919), and
// the control room says so when one is created. It is a line of its own, so
// the warning isn't lost in the note's explanation; the sentence echoes
// THREAT-MODEL's *Cloud session* boundary.
export const CLOUD_TRUST_WARNING =
  'Cloud loops are not isolated from each other: a cloud loop can act as any other cloud loop on the ' +
  'account, though never as a contained loop. Give a cloud loop only work you would trust every cloud loop with.'

export interface RuntimeNote {
  text: string
  // A warning is coloured and is the sentence an operator has to have read
  // before submitting; anything else is ordinary explanation.
  warn: boolean
}

// What the form says beneath the runtime choice.
//
// Uncontained is the only kind whose note is a warning, and it needs it before
// the loop exists: afterwards the *uncontained* badge is the record of a
// decision the operator was never told they were taking (#255). The sentence
// is the README's, because the README is where they met the word. (Cloud's
// warning is CLOUD_TRUST_WARNING, a line of its own.)
//
// Only kinds the form offers reach here, and it offers `bare` only on a hub
// that allows one (#254) — so there is no "this hub would refuse that" case
// to describe: an option that cannot be chosen is not shown.
export function runtimeNote(kind: string): RuntimeNote {
  if (kind === 'bare') {
    return {
      text:
        'Uncontained: the loop runs as a subprocess under your own account, with your network and ' +
        'your files, and with permission prompts bypassed.',
      warn: true,
    }
  }
  if (kind === 'cloud') {
    return {
      text:
        "The loop runs in a Claude Code cloud session on Anthropic's machines, so it keeps running while " +
        'this machine sleeps. Its network access is set in an environment of its own on claude.ai, ' +
        "which holds this hub's allowlist once you paste it there.",
      warn: false,
    }
  }
  return { text: 'The loop runs in its own container: its own filesystem, its own network.', warn: false }
}

// The note under the runtime choice, for the whole field: what the chosen
// kind means, or why there is no choice to make. A disabled select that says
// nothing reads as a frozen one (#426), so each way it can be disabled says
// why. Before the settings answer, the form is still asking, or, if the
// request failed, the hub did not answer. On a hub that does not allow a bare
// loop (ADR-0017: bare is opt-in on a docker-default hub, decided where the
// hub is started), docker is the only choice, and the note says how to offer
// the other.
export function runtimeFieldNote(
  hub: Pick<Settings, 'default_runtime' | 'bare_allowed'> | undefined,
  failed: boolean,
  chosen: string,
  // the name the hub runs as, for the command that offers bare loops
  bin = 'rulo',
): RuntimeNote {
  if (!hub) {
    return failed
      ? {
          text: 'This hub did not answer, so the form cannot tell what it runs loops as. Reload to ask again.',
          warn: true,
        }
      : { text: 'Asking this hub what it runs loops as…', warn: false }
  }
  // Cloud is offered on every hub (ADR-0056), so it is described whatever
  // the hub allows besides.
  if (chosen === 'cloud') return runtimeNote('cloud')
  if (!hub.bare_allowed) {
    return {
      text: `This hub runs loops in Docker. To offer uncontained bare loops, start ${bin} with --allow-bare.`,
      warn: false,
    }
  }
  return runtimeNote(chosen || hub.default_runtime)
}

// The note under the workspace field, or '' when the field is open. A
// docker loop's workstation is its workspace (ADR-0017): a host path means
// nothing to it, and the API refuses one (#427), so the field is locked and
// says where the workspace is instead. A cloud loop has no workspace on the
// hub either: its session starts from the repo and further repos it is
// created with, through Claude's GitHub App, and Anthropic's GitHub proxy
// serves those alone, REST only, whatever a GH_TOKEN reaches (ADR-0061).
// Anthropic's own account of that proxy, linked after a cloud loop's note.
export const GITHUB_PROXY_DOCS = 'https://code.claude.com/docs/en/cloud-environments#github-proxy'

export function workspaceFieldNote(chosenRuntime: string): string {
  if (chosenRuntime === 'docker')
    return 'A Docker loop works inside its workstation; the workspace lives there.'
  if (chosenRuntime === 'cloud')
    return "A cloud loop works in its session on claude.ai, which starts from its own repo through Claude's GitHub App; the loop's page walks its setup once it is created. Its GitHub work is REST through gh api only, as Anthropic's GitHub proxy refuses GraphQL, and a GH_TOKEN connection reaches no repo beyond the ones the loop names."
  return ''
}

// What the Settings list says about a custom model's resolution, or '' when
// there is nothing to say. A full id usually resolves to itself, and saying
// so would be noise; one that resolves elsewhere, or not yet, is news. The
// probe can't tell whether the API knows an id, so a resolved id can still be
// refused at the loop's first turn (#330); this says what the CLI reported,
// never that the model works.
export function customModelNote(entry: { model: string; resolved: string }): string {
  if (entry.resolved === '') return 'not resolved yet'
  if (entry.resolved !== entry.model) return `runs as ${entry.resolved}`
  return ''
}
