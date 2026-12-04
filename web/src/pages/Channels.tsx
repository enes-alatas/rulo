import { useEffect, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router'
import { useMay } from '../components/Session'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, ApiError, Channel, type ChannelChat, LoopView } from '../api'
import { CharCount } from '../components/CharCount'
import { RowOrb } from '../components/LoopOrb'
import { RemoveIcon } from '../components/Icons'
import { JoinAsk } from '../components/JoinAsk'
import { PageDialog, PageTitle, usePageDialog } from '../components/PageDialog'
import { channelDetailKey } from '../components/SurfaceChat'
import { joinNote, notOnSurfaceText, type JoinNote } from '../chatJoin'
import { sumCostToday } from '../format'
import {
  CHANNEL_DESCRIPTION_MAX,
  CHANNEL_NAME_MAX,
  channelAnchor,
  channelChatPath,
  channelHash,
  channelOwner,
  channelRefusal,
  descriptionLength,
  loopsNotInTeam,
  loopsOutside,
  validChannelName,
} from '../channels'

function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

// Edits a channel's description and whose it is, in place of the line that
// shows them.
function ChannelEditor({
  channel,
  teams,
  loops,
  onDone,
  onCancel,
}: {
  channel: Channel
  teams: string[]
  loops: LoopView[]
  onDone: () => void
  onCancel: () => void
}) {
  const [description, setDescription] = useState(channel.description)
  const [team, setTeam] = useState(channel.team)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const tooLong = descriptionLength(description) > CHANNEL_DESCRIPTION_MAX

  const save = async () => {
    setBusy(true)
    setError('')
    try {
      // The team only when it changes: it is the half the hub can refuse.
      await api.patchChannel(channel.name, {
        description: description.trim(),
        ...(team !== channel.team && { team }),
      })
      onDone()
    } catch (err) {
      setError(
        channelRefusal(err, {
          channel: channel.name,
          team,
          home: channel.team,
          outsiders: loopsNotInTeam(channel.loops, team, loops),
        }),
      )
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="rule-editor">
      <div className="rule-field">
        <label htmlFor={`desc-${channel.name}`}>description</label>
        <CharCount used={descriptionLength(description)} max={CHANNEL_DESCRIPTION_MAX} />
      </div>
      <input
        id={`desc-${channel.name}`}
        value={description}
        onChange={(e) => setDescription(e.target.value)}
        placeholder="What it is for"
      />
      {/* A hub with no teams has nothing to give the channel to. */}
      {(teams.length > 0 || channel.team) && (
        <>
          <div className="rule-field" style={{ marginTop: 10 }}>
            <label htmlFor={`team-${channel.name}`}>team</label>
          </div>
          <select id={`team-${channel.name}`} value={team} onChange={(e) => setTeam(e.target.value)}>
            <option value="">no team (hub channel)</option>
            {teams.map((name) => (
              <option key={name} value={name}>
                {name}
              </option>
            ))}
          </select>
        </>
      )}
      {error && (
        <div className="form-error" role="alert">
          {error}
        </div>
      )}
      <div className="controls" style={{ marginTop: 8 }}>
        <button className="btn primary" onClick={save} disabled={busy || tooLong}>
          {busy ? 'Saving…' : 'Save'}
        </button>
        <button className="btn" onClick={onCancel}>
          Cancel
        </button>
      </div>
    </div>
  )
}

function ChannelCard({
  channel,
  loops,
  teams,
  homeOf,
  refresh,
  landed,
}: {
  channel: Channel
  loops: LoopView[]
  // The hub's teams by name, for the editor's team list.
  teams: string[]
  // The team this channel is home to, '' when none.
  homeOf: string
  refresh: () => void
  // The card a team create just landed on (#1266), marked so it is found.
  landed: boolean
}) {
  const [editing, setEditing] = useState(false)
  // Editing a channel and who is in it are an admin's (#679).
  const manage = useMay()('manage')
  // A refusal is anchored to the card it came from, not the page top, where
  // with several channels on screen it would scroll out of sight.
  const [error, setError] = useState('')
  const addable = loopsOutside(channel, loops)
  const views = new Map(loops.map((loop) => [loop.name, loop]))
  const spentToday = sumCostToday(loops)

  const qc = useQueryClient()
  // A loop about to be put in a channel that has a chat, and what the card
  // says before it is (#1511): the write waits for a yes.
  const [asking, setAsking] = useState<{ loop: string; note: JoinNote }>()

  const act = async (run: () => Promise<unknown>, loop?: string, chat?: ChannelChat) => {
    setError('')
    setAsking(undefined)
    try {
      await run()
    } catch (err) {
      setError(
        (loop && notOnSurfaceText(err, channel.name, loop, chat)) ||
          channelRefusal(err, { channel: channel.name, team: channel.team, home: homeOf, loop }),
      )
    }
    refresh()
  }

  // Reads the channel's chat as the hub has it now, then adds the loop at
  // once if there is none, or says what joining does there first.
  const pick = async (loop: string) => {
    setError('')
    let note: JoinNote | null = null
    try {
      const detail = await qc.fetchQuery({
        queryKey: channelDetailKey(channel.name),
        queryFn: () => api.channel(channel.name),
        staleTime: 0,
      })
      note = joinNote(channel.name, detail.chat, views.get(loop))
    } catch {
      // Unread, the hub still refuses a loop the chat can't take.
    }
    if (note) setAsking({ loop, note })
    else void act(() => api.addChannelLoop(channel.name, loop), loop)
  }

  return (
    <div className={`rule-item${landed ? ' channel-landed' : ''}`} id={channelAnchor(channel.name)}>
      <div className="rule-head">
        <span className="channel-name">#{channel.name}</span>
        <span className={`rule-badge${channel.team ? ' channel-team' : ''}`}>
          {channelOwner(channel.team)}
        </span>
        {homeOf && (
          <span
            className="rule-badge channel-home"
            title={`Every loop put in team ${homeOf} joins this channel`}
          >
            home channel
          </span>
        )}
        <span className="channel-count">
          {channel.loops.length} loop{channel.loops.length === 1 ? '' : 's'}
        </span>
        <Link className="channel-open" to={channelChatPath(channel.name)}>
          Open chat →
        </Link>
        {manage && (
          <span className="rule-actions">
            <button className="btn sm" onClick={() => setEditing(!editing)}>
              {editing ? 'Close' : 'Edit'}
            </button>
            <button
              className="btn sm danger"
              onClick={() => {
                if (
                  confirm(`Delete #${channel.name}? Its loops leave it, and it drops out of their prompts.`)
                ) {
                  act(() => api.deleteChannel(channel.name))
                }
              }}
            >
              Delete
            </button>
          </span>
        )}
      </div>
      {editing ? (
        <ChannelEditor
          channel={channel}
          teams={teams}
          loops={loops}
          onDone={() => {
            setEditing(false)
            refresh()
          }}
          onCancel={() => setEditing(false)}
        />
      ) : channel.description ? (
        <div className="rule-body">{channel.description}</div>
      ) : (
        <div className="rule-body channel-undescribed">No description</div>
      )}
      <div className="channel-loops">
        {channel.loops.map((loop) => {
          const view = views.get(loop)
          return (
            <span key={loop} className="channel-loop">
              {/* the loop as its ring, as on the Fleet page (#1522), once the
                  loops list has it */}
              {view && <RowOrb loop={view} spentToday={spentToday} />}@{loop}
              {manage && (
                <button
                  aria-label={`Take @${loop} out of #${channel.name}`}
                  title={`Take @${loop} out of #${channel.name}`}
                  onClick={() => act(() => api.removeChannelLoop(channel.name, loop))}
                >
                  <RemoveIcon />
                </button>
              )}
            </span>
          )
        })}
        {/* A pick-list whose first option is its label: choosing a loop puts
            it in at once, and the list snaps back to the label. */}
        {manage && addable.length > 0 && (
          <select
            className="channel-add"
            value=""
            aria-label={`Add a loop to #${channel.name}`}
            onChange={(e) => void pick(e.target.value)}
          >
            <option value="" disabled>
              + Add loop
            </option>
            {addable.map((loop) => (
              <option key={loop} value={loop}>
                @{loop}
              </option>
            ))}
          </select>
        )}
      </div>
      {asking && (
        <JoinAsk
          note={asking.note}
          yes={`Add @${asking.loop}`}
          onYes={() =>
            void act(() => api.addChannelLoop(channel.name, asking.loop), asking.loop, asking.note.chat)
          }
          onNo={() => setAsking(undefined)}
        />
      )}
      {error && (
        <div className="form-error" role="alert">
          {error}
        </div>
      )}
    </div>
  )
}

// New channel's form, in its dialog (#1618).
function NewChannel({
  teams,
  onCreated,
}: {
  teams: string[]
  onCreated: (name: string) => Promise<unknown>
}) {
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [team, setTeam] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  // Said once a name is typed, not before: an empty field isn't a mistake.
  const badName = name !== '' && !validChannelName(name)
  const tooLong = descriptionLength(description) > CHANNEL_DESCRIPTION_MAX

  const create = async () => {
    setBusy(true)
    setError('')
    try {
      const created = await api.createChannel({ name, description: description.trim(), team })
      await onCreated(created.name)
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  // Stacked as the edit form and New rule are (#1618): each field under its
  // label, Create below them.
  return (
    <div className="rule-editor">
      <div className="rule-field">
        <label htmlFor="new-channel-name">name</label>
      </div>
      <input
        id="new-channel-name"
        className="channel-name-input"
        value={name}
        onChange={(e) => {
          setName(e.target.value)
          // A refusal was about the name it came back for, not this one.
          setError('')
        }}
        maxLength={CHANNEL_NAME_MAX}
        aria-invalid={badName}
        aria-describedby="channel-name-rule"
        autoComplete="off"
        spellCheck={false}
      />
      <div id="channel-name-rule" className={`channel-note${badName ? ' bad' : ''}`}>
        Lowercase letters, digits and dashes, not starting with a dash. The name can't be changed later.
      </div>
      <div className="rule-field" style={{ marginTop: 10 }}>
        <label htmlFor="new-channel-description">description</label>
        <CharCount used={descriptionLength(description)} max={CHANNEL_DESCRIPTION_MAX} />
      </div>
      <input
        id="new-channel-description"
        value={description}
        onChange={(e) => setDescription(e.target.value)}
        placeholder="What it is for (optional)"
      />
      {/* A team's channel takes only that team's loops. */}
      {teams.length > 0 && (
        <>
          <div className="rule-field" style={{ marginTop: 10 }}>
            <label htmlFor="new-channel-team">team</label>
          </div>
          <select id="new-channel-team" value={team} onChange={(e) => setTeam(e.target.value)}>
            <option value="">no team (hub channel)</option>
            {teams.map((name) => (
              <option key={name} value={name}>
                {name}
              </option>
            ))}
          </select>
        </>
      )}
      {error && (
        <div className="form-error" role="alert">
          {error}
        </div>
      )}
      <div className="controls" style={{ marginTop: 8 }}>
        <button className="btn primary" onClick={create} disabled={busy || !name || badName || tooLong}>
          {busy ? 'Creating…' : 'Create'}
        </button>
      </div>
    </div>
  )
}

export default function Channels() {
  const qc = useQueryClient()
  const may = useMay()
  const channels = useQuery({ queryKey: ['channels'], queryFn: api.channels })
  const loops = useQuery({ queryKey: ['loops'], queryFn: api.loops })
  // A hub too old for teams answers 404: its channels are all the hub's.
  const teams = useQuery({ queryKey: ['teams'], queryFn: api.teams, retry: false })
  // A team create lands here on its channel's card (#1266), which exists
  // only once the list has loaded, after the browser looked for it.
  const { hash } = useLocation()
  const loaded = channels.data !== undefined
  useEffect(() => {
    if (loaded && hash) document.getElementById(hash.slice(1))?.scrollIntoView({ block: 'center' })
  }, [loaded, hash])

  // A loop's page and a team's card show channels too, so they refetch
  // along with the list.
  const refresh = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: ['channels'] }),
      qc.invalidateQueries({ queryKey: ['loops'] }),
      qc.invalidateQueries({ queryKey: ['loop'] }),
      qc.invalidateQueries({ queryKey: ['teams'] }),
    ])
  const adding = usePageDialog()
  const navigate = useNavigate()
  // Created, the dialog closes onto the new card, marked as a team create's
  // is, once the refetched list has drawn it.
  const created = async (name: string) => {
    await refresh()
    adding.finish()
    navigate({ hash: channelHash(name) })
  }

  if (channels.isPending) return <div className="page measure placeholder">Loading…</div>
  if (!channels.data) {
    // A hub from before channels has no such route: that is a hub to update,
    // not a failure to report by status code.
    const missing = channels.error instanceof ApiError && channels.error.status === 404
    return (
      <div className="page measure">
        <h1>Channels</h1>
        <div className="form-error" role="alert">
          {missing
            ? 'This orchestrator has no channels API. Update Rulo to manage channels from here.'
            : `Could not load channels: ${errorText(channels.error)}`}
        </div>
      </div>
    )
  }

  const teamNames = (teams.data ?? []).map((team) => team.name)
  const homes = new Map(
    (teams.data ?? []).filter((team) => team.home_channel).map((team) => [team.home_channel, team.name]),
  )
  return (
    <div className="page measure">
      <PageTitle title="Channels" add={may('manage') ? 'New channel' : undefined} onAdd={adding.show} />
      <p className="page-lede">
        {may('manage') &&
          'Set up channels here: create one, say what it is for, and choose which loops are in it. '}
        The loops in a channel read and post to it, and each is told the channels it is in. A channel's
        messages show on its page here and on its loops' pages, and a Telegram group or Slack channel can
        carry it too: under Surfaces on a loop's page, bind a room the loop's bot is in to one of its
        channels, and that room carries the channel for that loop. A channel no room carries stays in Rulo.
      </p>
      {channels.data.map((channel) => (
        <ChannelCard
          key={channel.name}
          channel={channel}
          loops={loops.data ?? []}
          teams={teamNames}
          homeOf={homes.get(channel.name) ?? ''}
          refresh={refresh}
          landed={hash === channelHash(channel.name)}
        />
      ))}
      {adding.shown && (
        <PageDialog id="new-channel-title" title="New channel" open={adding.open} onClose={adding.closed}>
          <NewChannel teams={teamNames} onCreated={created} />
        </PageDialog>
      )}
    </div>
  )
}
