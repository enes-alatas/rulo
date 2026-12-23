import type { LoopView } from '../api'

// The model the loop's latest turn ran on, where it differs from the one it
// is set to: an alias or the default says nothing about the version until
// the CLI reports one (#289). It speaks of the last turn, since after an
// upgrade the next one may run a newer model (#2016). Not while the model is
// refused: the last turn that ran is not what the loop runs.
export function LastTurnModel({
  loop,
}: {
  loop: Pick<LoopView, 'model' | 'resolved_model' | 'model_refusal'>
}) {
  if (!loop.resolved_model || loop.resolved_model === loop.model || loop.model_refusal) return null
  return (
    <div className="panel-note">
      last turn ran as <code>{loop.resolved_model}</code>
    </div>
  )
}
