import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { LastTurnModel } from './components/LastTurnModel'

// The Model panel's line under a loop's model (#2016): after an upgrade the
// model it names is the latest turn's, not the one the next turn runs.

const line = (model: string, resolved_model: string, model_refusal = '') =>
  renderToStaticMarkup(<LastTurnModel loop={{ model, resolved_model, model_refusal }} />)

describe('the model of the latest turn', () => {
  it("says it is the last turn's when it differs from the loop's", () => {
    expect(line('opus', 'claude-opus-5-5')).toContain('last turn ran as <code>claude-opus-5-5</code>')
  })
  it('says nothing when the turn ran the model as set, or none has run', () => {
    expect(line('claude-opus-5-6', 'claude-opus-5-6')).toBe('')
    expect(line('opus', '')).toBe('')
  })
  it('says nothing while the model is refused', () => {
    expect(line('opus', 'claude-opus-5-5', 'no access')).toBe('')
  })
})
