import { useId, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { api, type FixedWake, type LoopView } from '../api'
import { changedList, daysLabel, MAX_FIXED_WAKES, newFixedWake, toggleDay, WEEKDAYS } from '../fixedWakes'
import { PlusIcon } from './Icons'
import { useMay } from './Session'
import { StepDialog } from './StepDialog'

// The times the operator set for the hub to wake the loop at, whatever the
// loop asked for (#2064), under its pace. An admin adds one with the +, and
// changes or removes one by pressing it; every change sends the whole list.
export function FixedWakes({ loop }: { loop: LoopView }) {
  const manage = useMay()('manage')
  const wakes = loop.fixed_wakes ?? []
  // The wake the form was opened on, as it was then; a new one has none.
  const [editing, setEditing] = useState<{ was: FixedWake | null } | null>(null)
  const [busy, setBusy] = useState(false)
  if (!manage && wakes.length === 0) return null
  return (
    <div className="fixed-wakes">
      <div className="row fixed-wakes-head">
        <span className="k">fixed wake times</span>
        {manage && wakes.length < MAX_FIXED_WAKES && (
          <button
            className="panel-action"
            onClick={() => setEditing({ was: null })}
            aria-label="Add a fixed wake time"
            title="Add a fixed wake time"
          >
            <PlusIcon />
          </button>
        )}
      </div>
      {wakes.map((wake, i) => {
        const text = (
          <>
            <b>{wake.time}</b>
            <span className="fixed-wake-days">{daysLabel(wake.days)}</span>
            <span className="fixed-wake-zone">{wake.zone}</span>
          </>
        )
        return manage ? (
          <button
            key={i}
            className="fixed-wake"
            onClick={() => setEditing({ was: wake })}
            title="Edit this wake time"
          >
            {text}
          </button>
        ) : (
          <div key={i} className="fixed-wake">
            {text}
          </div>
        )
      })}
      {editing && (
        <StepDialog
          title={editing.was ? 'Fixed wake time' : 'Add a fixed wake time'}
          className="fixed-wake-dialog"
          busy={busy}
          onClose={() => setEditing(null)}
        >
          <FixedWakeForm
            name={loop.name}
            was={editing.was}
            busy={busy}
            setBusy={setBusy}
            onDone={() => setEditing(null)}
          />
        </StepDialog>
      )}
    </div>
  )
}

// One fixed wake, new or already on the list, in the dialog. What was typed
// stays when the hub refuses it, under the hub's reason.
export function FixedWakeForm({
  name,
  was,
  busy,
  setBusy,
  onDone,
}: {
  name: string
  was: FixedWake | null
  busy: boolean
  setBusy: (busy: boolean) => void
  onDone: () => void
}) {
  const qc = useQueryClient()
  const id = useId()
  const [wake, setWake] = useState<FixedWake>(() => was ?? newFixedWake())
  const [error, setError] = useState('')

  // The list is read again just before it is sent whole, so a time somebody
  // else set while the form was open is kept.
  const send = async (next: FixedWake | null) => {
    setBusy(true)
    setError('')
    try {
      const list = changedList((await api.loop(name)).fixed_wakes ?? [], was, next)
      if (!list) throw new Error('This time was changed or removed while the form was open.')
      const updated = await api.patchLoop(name, { fixed_wakes: list })
      // A refetch already on its way would put the old list back.
      await qc.cancelQueries({ queryKey: ['loop', name] })
      qc.setQueryData(['loop', name], updated)
      // The fleet's rows say when each loop next wakes.
      void qc.invalidateQueries({ queryKey: ['loops'] })
      onDone()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <form
      className="fixed-wake-form"
      onSubmit={(e) => {
        e.preventDefault()
        void send(wake)
      }}
    >
      <div className="fixed-wake-when">
        <div className="field">
          <label htmlFor={`${id}-time`}>Time</label>
          <input
            id={`${id}-time`}
            className="mono"
            placeholder="07:00"
            value={wake.time}
            disabled={busy}
            data-autofocus
            onChange={(e) => setWake({ ...wake, time: e.target.value })}
          />
        </div>
        <div className="field">
          <label htmlFor={`${id}-zone`}>Time zone</label>
          <input
            id={`${id}-zone`}
            list={`${id}-zones`}
            value={wake.zone}
            disabled={busy}
            onChange={(e) => setWake({ ...wake, zone: e.target.value })}
          />
          <datalist id={`${id}-zones`}>
            {Intl.supportedValuesOf('timeZone').map((zone) => (
              <option key={zone} value={zone} />
            ))}
          </datalist>
        </div>
      </div>
      <div className="field">
        <label id={`${id}-days`}>Days</label>
        <div className="fixed-wake-week" role="group" aria-labelledby={`${id}-days`}>
          {WEEKDAYS.map(({ value, label }) => {
            const on = !wake.days?.length || wake.days.includes(value)
            return (
              <button
                key={value}
                type="button"
                className={`figures-window${on ? ' on' : ''}`}
                aria-pressed={on}
                disabled={busy}
                onClick={() => setWake({ ...wake, days: toggleDay(wake.days, value) })}
              >
                {label}
              </button>
            )
          })}
        </div>
      </div>
      {error && (
        <div className="form-error" role="alert">
          {error}
        </div>
      )}
      <div className="fixed-wake-actions">
        <button className="btn sm primary" disabled={busy || !wake.time.trim() || !wake.zone.trim()}>
          {was ? 'Save' : 'Add'}
        </button>
        {was && (
          <button type="button" className="btn sm danger" disabled={busy} onClick={() => void send(null)}>
            Remove
          </button>
        )}
        <button type="button" className="btn sm" disabled={busy} onClick={onDone}>
          Cancel
        </button>
      </div>
    </form>
  )
}
