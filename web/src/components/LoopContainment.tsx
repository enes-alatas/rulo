import { useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { api, type Containment, type LoopView } from '../api'
import { CONTAINMENT_LABELS, CONTAINMENT_OPTIONS, containmentNow, moveAhead } from '../containment'
import { Marked } from './Marked'
import { useMay } from './Session'

// A docker loop's containment in its Workstation panel (#2097): for an admin
// the choice, saved only once they have read what a move costs, and for anyone
// else what the workstation runs under now. A loop that hasn't moved yet says
// so, and what it is still under. A bare or cloud loop has no containment.
export function LoopContainment({ loop }: { loop: LoopView }) {
  const qc = useQueryClient()
  const manage = useMay()('manage')
  const [picked, setPicked] = useState<Containment | null>(null)
  const move = useMutation({
    mutationFn: (containment: Containment) => api.patchLoop(loop.name, { containment }),
    onSuccess: () => {
      setPicked(null)
      void qc.invalidateQueries({ queryKey: ['loop', loop.name] })
      void qc.invalidateQueries({ queryKey: ['loops'] })
    },
  })
  if (loop.runtime !== 'docker') return null
  const chosen = loop.containment || 'standard'
  const ahead = moveAhead(loop)
  const pick = (to: Containment) => {
    move.reset()
    setPicked(to === chosen ? null : to)
  }

  return (
    <>
      {manage ? (
        <>
          <div className="row" style={{ marginTop: 8 }}>
            <label className="k" htmlFor="containment-select">
              containment
            </label>
          </div>
          <select
            id="containment-select"
            className="panel-select"
            value={picked ?? chosen}
            disabled={move.isPending}
            onChange={(e) => pick(e.target.value as Containment)}
          >
            {CONTAINMENT_OPTIONS.map(({ value }) => (
              <option key={value} value={value}>
                {CONTAINMENT_LABELS[value]}
              </option>
            ))}
          </select>
        </>
      ) : (
        <div className="row">
          <span className="k">containment</span>
          <span className="v">{CONTAINMENT_LABELS[containmentNow(loop)]}</span>
        </div>
      )}
      {ahead && !picked && <div className="panel-note">{ahead}</div>}
      {picked && (
        <MoveConfirm
          to={picked}
          now={loop.workstation_containment}
          busy={move.isPending}
          refusal={move.error?.message}
          onMove={() => move.mutate(picked)}
          onCancel={() => pick(chosen)}
        />
      )}
    </>
  )
}

// What a move costs, read before it is saved, and the hub's reason when it
// refuses it: on a machine without gVisor, that says what to run. Taking back
// a move the loop hasn't made costs nothing. With no workstation known, now is
// '' and the cost is said, as the hub may not have looked yet.
export function MoveConfirm({
  to,
  now,
  busy,
  refusal,
  onMove,
  onCancel,
}: {
  to: Containment
  now: LoopView['workstation_containment']
  busy: boolean
  refusal?: string
  onMove: () => void
  onCancel: () => void
}) {
  const stays = now === to
  return (
    <>
      <div className="ws-confirm">
        <div>
          {stays ? (
            `The loop hasn't moved yet. It keeps the workstation it has, ${to === 'gvisor' ? 'under gVisor' : 'in a standard container'}, and nothing is lost.`
          ) : (
            <>
              {to === 'gvisor'
                ? 'The workstation it has now stops at once, or after the turn in flight. The next wake makes a new one under gVisor.'
                : 'The next wake makes a new workstation in a standard container. Until then it stays under gVisor.'}
              <strong> Gone:</strong> tools installed outside its home. <strong>Kept:</strong> its home.
            </>
          )}
        </div>
        <div className="controls" style={{ marginTop: 8 }}>
          <button className={`btn sm${stays ? '' : ' danger'}`} onClick={onMove} disabled={busy}>
            {busy ? 'Saving…' : `${stays ? 'Keep' : 'Move to'} ${CONTAINMENT_LABELS[to]}`}
          </button>
          <button className="btn sm" onClick={onCancel} disabled={busy}>
            Cancel
          </button>
        </div>
      </div>
      {refusal && (
        <div className="form-error" role="alert" style={{ marginTop: 10 }}>
          <Marked text={refusal} />
        </div>
      )}
    </>
  )
}
