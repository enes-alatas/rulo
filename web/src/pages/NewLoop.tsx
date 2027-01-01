import { useState } from 'react'
import { useNavigate } from 'react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  api,
  type Containment,
  type LoopView,
  type PromptsChatDraft,
  type PromptsChatTeam,
  type Subagents,
} from '../api'
import {
  CLOUD_TRUST_WARNING,
  EFFORT_OPTIONS,
  noSubagentsHint,
  PACING_OPTIONS,
  RUNTIME_OPTIONS,
  runtimeFieldNote,
  workspaceFieldNote,
  GITHUB_PROXY_DOCS,
} from '../options'
import { CONTAINMENT_ADVICE, CONTAINMENT_OPTIONS } from '../containment'
import { keptModel, ModelChoices, useModelOptions } from '../models'
import { customModelError } from '../forms'
import { joinsOnCreate } from '../channels'
import { PACE_HINT, type Pace } from '../pace'
import { PaceRange } from '../components/PaceRange'
import { CloudSetup } from '../components/CloudSection'
import { CloudRepoFields, EnvironmentPick } from '../components/CloudLoopSetup'
import { SETUP_PARAM } from '../components/CloudWorkstation'
import { repoEdit } from '../cloudLoop'
import { firstOpenStep, type SetupStep } from '../cloud'
import { Marked } from '../components/Marked'
import { dailyCapHint, dailyCapValue } from '../dailyCap'
import { CapChips } from '../components/CapChips'
import { EgressHints, ImportedFrom, PromptsChatFill, SkillHints } from '../components/PromptsChatImport'
import { skillsRefused, skillsToInstall } from '../skills'
import { TeamDraft } from '../components/TeamDraft'
import { saveFleetLayout } from '../teams'
import { useHostBinaryName } from '../version'
import {
  LOGIN_SAY_SO,
  loginAccount,
  loopLoginOptions,
  newLoopModelListLogin,
  noLoginChoice,
} from '../claudeLogins'

export default function NewLoop() {
  const nav = useNavigate()
  // A team read from prompts.chat (#1266) takes the form's place, and the
  // page's title says what Create now makes. The team made, the Fleet
  // page's Teams view shows its card (#1559).
  const [team, setTeam] = useState<PromptsChatTeam | null>(null)
  if (team)
    return (
      <div className="page measure">
        <h1>New team</h1>
        <TeamDraft
          team={team}
          onCancel={() => setTeam(null)}
          onCreated={() => {
            saveFleetLayout('teams')
            nav('/')
          }}
        />
      </div>
    )
  return (
    <div className="page measure">
      <h1>New loop</h1>
      <NewLoopForm
        onTeam={setTeam}
        onCreated={(loop) =>
          // a cloud loop's page opens on its setup walk: its environment is
          // still to make on claude.ai (ADR-0061)
          nav(`/loops/${loop.name}${loop.runtime === 'cloud' ? `?${SETUP_PARAM}` : ''}`)
        }
      />
    </div>
  )
}

// The form itself, without the page: the first-run Loops card opens it in a
// dialog (#589), and what happens once the loop exists is the caller's.
// Given onTeam, the import takes a team's page too and hands its draft
// over; the first-run dialog makes one loop, so it gives none.
export function NewLoopForm({
  onCreated,
  onTeam,
}: {
  onCreated: (loop: LoopView) => void
  onTeam?: (team: PromptsChatTeam) => void
}) {
  const qc = useQueryClient()
  const [name, setName] = useState('')
  const [mission, setMission] = useState('')
  const [model, setModel] = useState('')
  const [customModel, setCustomModel] = useState('')
  const [effort, setEffort] = useState('')
  const [pacing, setPacing] = useState<'fixed' | 'self'>('fixed')
  const [subagents, setSubagents] = useState<Subagents>('allowed')
  // A chip's amount, or custom with the field's text.
  const [capChoice, setCapChoice] = useState<number | 'custom'>(0)
  const [customCap, setCustomCap] = useState('')
  const [runtime, setRuntime] = useState('')
  const [containment, setContainment] = useState<Containment>('standard')
  const [login, setLogin] = useState('default')
  const [wsPath, setWsPath] = useState('')
  const [wsInfo, setWsInfo] = useState<{ exists: boolean; is_git: boolean } | null>(null)
  const [setup, setSetup] = useState<SetupStep | null>(null)
  // A cloud loop's repo and environment (ADR-0061): asked here, and set or
  // changed on its page's setup walk while it is stopped.
  const [cloudRepo, setCloudRepo] = useState('')
  const [cloudBranch, setCloudBranch] = useState('main')
  const [cloudRepos, setCloudRepos] = useState('')
  const [environment, setEnvironment] = useState('')
  // The hub's own min and max wake defaults, 5 min and 4 h, shown so the
  // range is chosen with the tick rather than discovered after it.
  const [pace, setPace] = useState<Pace>({ min: 300, tick: 1800, max: 14400 })
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  // The prompts.chat draft the fields were last filled from (#1264), for the
  // note on where the mission came from and the egress it suggests.
  const [imported, setImported] = useState<PromptsChatDraft | null>(null)
  // The imported skills the operator unticked, by dir (#1395).
  const [leftOut, setLeftOut] = useState<ReadonlySet<string>>(new Set())

  // What the hub was started as, and whether it will accept an uncontained
  // loop at all. Both are constants under a running server; the form reads
  // them rather than assuming docker, because on a single-machine install the
  // default is bare and the warning belongs on every creation (#255).
  const { data: settings, isError: settingsFailed } = useQuery({
    queryKey: ['settings'],
    queryFn: api.settings,
  })
  // The team the loop is made in, '' for none (ADR-0066). It decides the
  // channel the loop starts in: its team's home channel, or none, as no
  // channel spans the fleet (ADR-0068). A hub too old for teams answers
  // 404, and the form offers none.
  const { data: teams } = useQuery({ queryKey: ['teams'], queryFn: api.teams, retry: false })
  const [teamName, setTeamName] = useState('')
  const inTeam = teams?.find((t) => t.name === teamName)
  // Until the settings have answered the form knows nothing about this hub, and a
  // guess is worse than the silence it replaces: a create that names `docker`
  // on a bare-only hub is refused, where one that names nothing was always
  // right. So an unanswered hub sends no runtime and says it is still asking,
  // or that it did not answer — and it stays that way if the request failed,
  // rather than settling into a wrong answer that submits.
  const hubKnown = settings !== undefined
  const bareAllowed = settings?.bare_allowed === true
  const chosenRuntime = runtime || (settings?.default_runtime ?? '')
  // The models the loop's login can run (#2006). A listed model the login
  // picked since doesn't list is not kept: the select would show the
  // default while the create sent the old id.
  const modelOptions = useModelOptions(newLoopModelListLogin(chosenRuntime, inTeam, login))
  const shownModel = keptModel(model, modelOptions)
  const hostBin = useHostBinaryName()
  const note = runtimeFieldNote(settings, settingsFailed, chosenRuntime, hostBin)
  const runtimeChoices = RUNTIME_OPTIONS.filter((o) => o.value !== 'bare' || bareAllowed)
  // The workspace is a bare loop's alone (#427). The field waits with the
  // runtime select until the hub answers, and stays shut on docker.
  const wsNote = workspaceFieldNote(chosenRuntime)
  const wsLocked = !hubKnown || wsNote !== ''

  // Cloud is offered on every hub (ADR-0056); a hub whose Settings → Cloud
  // isn't green refuses one, so picking it opens the guided setup at the
  // step it needs, and the form waits for the setup to finish.
  const cloud = chosenRuntime === 'cloud'
  const { data: cloudSettings, error: cloudError } = useQuery({
    queryKey: ['cloud'],
    queryFn: api.cloudSettings,
    enabled: cloud,
  })
  // The hub's logins, for a contained loop's pick (ADR-0060). A bare or
  // cloud loop names none, so the field only says which it runs on.
  const { data: logins } = useQuery({ queryKey: ['claude-logins'], queryFn: api.claudeLogins })
  const loginNote = noLoginChoice(chosenRuntime)
  const pickLogin = hubKnown && !loginNote && logins !== undefined
  const chosenLogin = logins?.logins.find((l) => l.name === login)
  const cloudStep = cloudSettings ? firstOpenStep(cloudSettings) : undefined
  const cloudReady = cloudStep === 'done'
  // The repo fields as the create sends them, by the walk's own rule (#1712).
  const repo = repoEdit(cloudRepo, cloudBranch, cloudRepos)
  // Why this loop can't take the imported skills, or '' (#1364): a cloud
  // loop, or a bare one working in a plain directory.
  const plainDirectory = !wsLocked && wsPath.trim() !== '' && !!wsInfo?.exists && !wsInfo.is_git
  const skillsNote = skillsRefused(chosenRuntime, plainDirectory)
  const toggleSkill = (dir: string) =>
    setLeftOut((prev) => {
      const next = new Set(prev)
      if (next.has(dir)) next.delete(dir)
      else next.add(dir)
      return next
    })

  // A draft fills the fields it has and leaves the rest as they are. Its
  // runtime is set without chooseRuntime's step into cloud setup: the field
  // already says when the hub isn't set up, and the operator didn't pick it.
  const fill = (draft: PromptsChatDraft) => {
    setImported(draft)
    setLeftOut(new Set())
    setName(draft.name)
    setMission(draft.mission)
    if (runtimeChoices.some((o) => o.value === draft.runtime)) {
      setRuntime(draft.runtime)
      if (workspaceFieldNote(draft.runtime)) {
        setWsPath('')
        setWsInfo(null)
      }
    }
  }

  const chooseRuntime = async (kind: string) => {
    setRuntime(kind)
    if (workspaceFieldNote(kind)) {
      setWsPath('')
      setWsInfo(null)
    }
    if (kind !== 'cloud') return
    try {
      const step = firstOpenStep(await qc.fetchQuery({ queryKey: ['cloud'], queryFn: api.cloudSettings }))
      if (step !== 'done') setSetup(step)
    } catch {
      /* the field says the hub didn't answer */
    }
  }

  const inspect = async (p: string) => {
    setWsPath(p)
    setWsInfo(null)
    if (!p.trim()) return
    try {
      setWsInfo(await api.inspectWorkspace(p))
    } catch {
      /* leave unset */
    }
  }

  const create = async () => {
    const chosenModel = shownModel === '__custom__' ? customModel.trim() : shownModel
    // Loop create refuses the same ids (#341); checked here too so the
    // sentence lands beside the field rather than after the request.
    const invalid = shownModel === '__custom__' ? customModelError(chosenModel) : ''
    if (invalid) {
      setError(invalid)
      return
    }
    const capUSD = capChoice === 'custom' ? dailyCapValue(customCap) : capChoice
    if (capUSD === undefined) {
      setError('The custom daily cap is an amount in dollars, like 15 or 2.50.')
      return
    }
    setBusy(true)
    setError('')
    try {
      const loop = await api.createLoop({
        name: name.trim(),
        mission: mission.trim(),
        model: chosenModel || undefined,
        effort: effort || undefined,
        pacing,
        // Never off for a cloud loop, which the hub refuses: the switch is
        // disabled there, and a choice made before switching to cloud is dropped.
        subagents: cloud ? undefined : subagents,
        // Omitted for no cap, which is the hub's default, so a hub too old
        // to know the field creates the same loop.
        daily_cap_usd: capUSD || undefined,
        // Sent explicitly, so the same click means the same thing on a
        // docker hub and a bare one — but only once the hub has said what it
        // is. Omitted otherwise, which is what the form did before this
        // choice existed: the hub resolves its own default, and that cannot
        // be wrong.
        runtime: (chosenRuntime as 'bare' | 'docker' | 'cloud') || undefined,
        // Omitted for standard, the hub's default, and for a loop that has no
        // container: a choice made before switching runtime is dropped.
        containment: chosenRuntime === 'docker' && containment === 'gvisor' ? containment : undefined,
        workspace_path: (!wsLocked && wsPath.trim()) || undefined,
        tick_interval_sec: pace.tick,
        min_wake_sec: pace.min,
        max_wake_sec: pace.max,
        // Omitted for none, which a hub too old for teams reads the same way.
        team: inTeam?.name || undefined,
        // Omitted for the default, which a loop that names none runs on, so
        // a hub too old to know the field creates the same loop.
        claude_login: pickLogin && login !== 'default' ? login : undefined,
        // The ticked skills, as the draft gave them; none where this loop
        // can't take them, or the hub would refuse the whole create.
        skills: imported && !skillsNote ? skillsToInstall(imported.skills, leftOut) : undefined,
        ...(cloud && {
          cloud_repo: repo.fields.cloud_repo || undefined,
          cloud_branch: repo.fields.cloud_branch || undefined,
          cloud_repos: repo.fields.cloud_repos.length ? repo.fields.cloud_repos : undefined,
          cloud_environment_id: environment || undefined,
        }),
      })
      qc.invalidateQueries({ queryKey: ['loops'] })
      onCreated(loop)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const slugOk = /^[a-z0-9][a-z0-9_-]{1,31}$/.test(name.trim().toLowerCase())

  return (
    <div className="form">
      {error && (
        <div className="form-error" role="alert">
          <Marked text={error} />
        </div>
      )}

      <PromptsChatFill onDraft={fill} onTeam={onTeam} />

      <div className="field">
        <label htmlFor="nl-name">Name</label>
        <input
          id="nl-name"
          placeholder="e.g. watcher, fixer, researcher"
          value={name}
          onChange={(e) => setName(e.target.value.toLowerCase())}
          autoFocus
        />
        <div className="hint">Lowercase, 2–32 chars. Others reach this loop as @{name || 'name'}.</div>
      </div>

      <div className="field">
        <label htmlFor="nl-mission">Mission</label>
        <textarea
          id="nl-mission"
          // a filled mission is the bot's, read in full before Create
          rows={imported ? 14 : 4}
          placeholder="What should this loop keep doing? It wakes on a schedule and whenever someone messages it."
          value={mission}
          onChange={(e) => setMission(e.target.value)}
        />
        {imported && <ImportedFrom source={imported.source} />}
      </div>

      {imported && imported.skills.length > 0 && (
        <div className="field">
          <label>Skills the bot was built to use</label>
          <SkillHints
            skills={imported.skills}
            leftOut={leftOut}
            onToggle={toggleSkill}
            refused={skillsNote}
          />
        </div>
      )}

      <div className="field-row">
        <div className="field">
          <label htmlFor="nl-model">Model</label>
          <select id="nl-model" value={shownModel} onChange={(e) => setModel(e.target.value)}>
            <ModelChoices options={modelOptions} />
            <option value="__custom__">Custom…</option>
          </select>
          {shownModel === '__custom__' && (
            <input
              style={{ marginTop: 6 }}
              placeholder="full model id, e.g. claude-opus-5-5"
              value={customModel}
              onChange={(e) => setCustomModel(e.target.value)}
            />
          )}
        </div>
        <div className="field">
          <label htmlFor="nl-effort">Effort</label>
          <select id="nl-effort" value={effort} onChange={(e) => setEffort(e.target.value)}>
            {EFFORT_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
        </div>
      </div>

      <div className="field-row">
        <div className="field">
          <label htmlFor="nl-pacing">Pacing</label>
          <select
            id="nl-pacing"
            value={pacing}
            onChange={(e) => setPacing(e.target.value as 'fixed' | 'self')}
          >
            {PACING_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
          <div className="hint">
            {pacing === 'self'
              ? 'The loop picks its own next-wake time each turn; the tick is only a fallback.'
              : 'Rulo wakes the loop on the tick; the loop may still adjust with a trailer.'}
          </div>
        </div>
        <div className="field">
          <label id="nl-pace-label">Pace</label>
          <PaceRange pace={pace} onChange={setPace} labelledBy="nl-pace-label" />
          <div className="hint">{PACE_HINT}</div>
        </div>
      </div>

      <div className="field">
        <label htmlFor="nl-runtime">Runtime</label>
        <select
          id="nl-runtime"
          value={chosenRuntime}
          onChange={(e) => chooseRuntime(e.target.value)}
          disabled={!hubKnown || runtimeChoices.length < 2}
        >
          {!chosenRuntime && <option value="">…</option>}
          {runtimeChoices.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
        <div className={`hint ${note.warn ? 'warn' : ''}`}>{note.text}</div>
        {cloud && <div className="hint warn">{CLOUD_TRUST_WARNING}</div>}
        {cloud && !cloudReady && (
          <div className="hint warn">
            {cloudError
              ? `This hub didn't say whether it is set up for cloud loops: ${cloudError instanceof Error ? cloudError.message : String(cloudError)}`
              : cloudSettings
                ? 'This hub is not set up for cloud loops yet. '
                : 'Asking this hub whether it is set up for cloud loops…'}
            {cloudStep && (
              <button type="button" className="btn sm" onClick={() => setSetup(cloudStep)}>
                Set up cloud loops
              </button>
            )}
          </div>
        )}
        <div className="hint">
          A loop reaches only Rulo's own MCP server, which carries its tool for sending messages and, for a
          docker loop, one for asking for an egress host. MCP servers and connectors on your Claude account
          are never passed to a loop (<code>--strict-mcp-config</code>).
        </div>
      </div>

      {chosenRuntime === 'docker' && (
        <div className="field">
          <label htmlFor="nl-containment">Containment</label>
          <select
            id="nl-containment"
            value={containment}
            onChange={(e) => setContainment(e.target.value as Containment)}
          >
            {CONTAINMENT_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
          <div className="hint">{CONTAINMENT_ADVICE}</div>
        </div>
      )}

      {imported && <EgressHints hints={imported.egress} />}

      {cloud && cloudReady && (
        <div className="field">
          <CloudRepoFields
            idPrefix="nl-cloud"
            repo={cloudRepo}
            branch={cloudBranch}
            more={cloudRepos}
            onRepo={setCloudRepo}
            onBranch={setCloudBranch}
            onMore={setCloudRepos}
          />
          {repo.problem && <div className="cloud-small bad">{repo.problem}</div>}
          <div className="hint">
            Each session starts from this GitHub repo and branch, and attaches the further ones. Install
            Claude's GitHub App on these repos only: the session reaches every repo the installation covers.
            Once its check passes, the loop can work in its repo, push branches and open pull requests. Leave
            the repo empty for a loop that only talks: it has no checkout, and nothing it writes outlasts its
            machine.
          </div>
          <label id="nl-env-label" style={{ marginTop: 10 }}>
            Environment
          </label>
          <EnvironmentPick login={login} chosen={environment} onPick={setEnvironment} />
          <div className="hint">
            The loop's own environment on claude.ai, on {loginAccount(login)}: the Claude login below, which
            its sessions run under. Make it once the loop exists: its page walks you through it, so you can
            leave this until then.
          </div>
        </div>
      )}

      {teams && teams.length > 0 && (
        <div className="field">
          <label htmlFor="nl-team">Team</label>
          <select id="nl-team" value={teamName} onChange={(e) => setTeamName(e.target.value)}>
            <option value="">no team</option>
            {teams.map((t) => (
              <option key={t.name} value={t.name}>
                {t.name}
              </option>
            ))}
          </select>
          <div className="hint">{joinsOnCreate(inTeam)}</div>
        </div>
      )}

      <div className="field">
        <label htmlFor="nl-login">Claude login</label>
        <select
          id="nl-login"
          value={pickLogin ? login : loginNote ? 'fixed' : ''}
          onChange={(e) => {
            setLogin(e.target.value)
            // Another login's account lists other environments.
            setEnvironment('')
          }}
          disabled={!pickLogin}
        >
          {pickLogin ? (
            loopLoginOptions({ runtime: chosenRuntime }, inTeam, logins.logins).map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))
          ) : (
            <option value={loginNote ? 'fixed' : ''}>
              {chosenRuntime === 'bare' ? "this machine's own" : loginNote ? 'default' : '…'}
            </option>
          )}
        </select>
        <div className="hint">
          {loginNote ||
            `${cloud ? "The loop's sessions run under this login's account." : 'The loop reaches the model on this login.'} ${LOGIN_SAY_SO}`}
        </div>
        {pickLogin && chosenLogin && !chosenLogin.signed_in && (
          <div className="hint warn">
            {chosenLogin.name} is signed out: the loop waits until it is signed in under Settings → Claude
            logins.
          </div>
        )}
      </div>

      <label className="switch-row" style={{ marginTop: 0, marginBottom: 14 }}>
        <input
          type="checkbox"
          role="switch"
          checked={!cloud && subagents === 'off'}
          disabled={cloud}
          onChange={(e) => setSubagents(e.target.checked ? 'off' : 'allowed')}
        />
        <span>
          No subagents
          <span className="hint">{noSubagentsHint(subagents, cloud)}</span>
        </span>
      </label>

      <div className="field">
        <label id="nl-cap-label">Daily cap</label>
        <CapChips
          cap={capChoice === 'custom' ? 0 : capChoice}
          custom={capChoice === 'custom'}
          customText={customCap}
          invalid={capChoice === 'custom' && dailyCapValue(customCap) === undefined}
          inputId="nl-cap"
          labelledBy="nl-cap-label"
          onPreset={(usd) => {
            setCapChoice(usd)
            setCustomCap('')
          }}
          onCustomFocus={() => setCapChoice('custom')}
          onCustomText={setCustomCap}
        />
        <div className="hint">{dailyCapHint(cloud)}</div>
      </div>

      <div className="field">
        <label htmlFor="nl-ws">Workspace (optional)</label>
        <input
          id="nl-ws"
          placeholder={wsNote ? '' : '/path/to/repo, or leave empty for a conversational loop'}
          value={wsLocked ? '' : wsPath}
          onChange={(e) => inspect(e.target.value)}
          disabled={wsLocked}
        />
        {wsNote && (
          <div className="hint">
            {wsNote}
            {cloud && (
              <>
                {' '}
                <a className="text-link" href={GITHUB_PROXY_DOCS} target="_blank" rel="noopener noreferrer">
                  Anthropic's docs on the proxy ↗
                </a>
              </>
            )}
          </div>
        )}
        {!wsLocked && wsInfo && wsPath.trim() && (
          <div className={`hint ${wsInfo.exists ? (wsInfo.is_git ? 'ok' : '') : 'warn'}`}>
            {!wsInfo.exists
              ? 'Directory not found.'
              : wsInfo.is_git
                ? `Git repo: an isolated worktree will be created on branch loop/${name || '<name>'}.`
                : 'Plain directory: the loop works here directly.'}
          </div>
        )}
      </div>

      <div className="hint" style={{ marginBottom: 14 }}>
        {!teams?.length && 'It starts in no channel: add it to one on Channels once it exists. '}A Telegram
        bot or Slack app, if it wants one, is attached on its page once it exists.
      </div>

      <div>
        <button
          className="btn primary"
          onClick={create}
          disabled={busy || !slugOk || !mission.trim() || (cloud && (!cloudReady || !!repo.problem))}
        >
          {busy ? 'Creating…' : 'Create loop'}
        </button>
      </div>
      {setup && <CloudSetup start={setup} doneLabel="Back to the new loop" onClose={() => setSetup(null)} />}
    </div>
  )
}
