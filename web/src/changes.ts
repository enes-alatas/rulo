// The loops' change record (#695, #696): what each change says on the
// loop's own page, which names the loop already.

// What each action did, as the loop's page lists its changes.
const SAID: Record<string, string> = {
  create: 'created',
  edit: 'edited',
  delete: 'deleted',
  pause: 'paused',
  resume: 'resumed',
  wake: 'woken',
  kill: 'process killed',
  rotate: 'session rotated',
  rehome: 'rehomed',
  cloud_token: 'hub token minted',
  cloud_allowlist: 'allowed domains confirmed',
  cloud_check: 'cloud setup checked',
  workstation_restart: 'workstation restarted',
  workstation_poweroff: 'workstation powered off',
  workstation_poweron: 'workstation powered on',
  workstation_recreate: 'workstation recreated',
  owner: 'owner changed',
  room: 'room bound',
  unroom: 'room unbound',
  attach: 'connection attached',
  detach: 'connection detached',
  join: 'added to a channel',
  leave: 'taken out of a channel',
  acknowledge: 'problem acknowledged',
}

// "paused", on the loop's own page, where the row goes on to say by whom.
// An action this build does not know is still a real change, and is said by
// its name.
export function changeOnPage(action: string): string {
  return SAID[action] ?? action
}

// Each setting an edit through the management MCP names (#1925), as the
// room's own settings call it.
const SETTING: Record<string, string> = {
  mission: 'mission',
  model: 'model',
  effort: 'effort',
  pacing: 'pacing',
  tick_interval_sec: 'tick interval',
  min_wake_sec: 'min wake',
  max_wake_sec: 'max wake',
  fixed_wakes: 'fixed wake times',
  idle_timeout_sec: 'idle timeout',
  daily_cap_usd: 'daily cap',
  claude_login: 'Claude login',
}

// "edited model, daily cap": what a change did, naming the settings an edit
// changed when the record has them, never their values. A setting this build
// does not know is said by its name.
export function changeWithFields(action: string, fields: readonly string[]): string {
  const said = changeOnPage(action)
  if (fields.length === 0) return said
  return `${said} ${fields.map((field) => SETTING[field] ?? field.replaceAll('_', ' ')).join(', ')}`
}
