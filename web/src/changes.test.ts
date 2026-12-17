import { describe, expect, it } from 'vitest'
import { changeOnPage, changeWithFields } from './changes'

describe('changeOnPage', () => {
  it('leaves the loop out', () => {
    expect(changeOnPage('workstation_restart')).toBe('workstation restarted')
    expect(changeOnPage('teleport')).toBe('teleport')
  })
})

describe('changeWithFields', () => {
  it('names the settings an edit changed, as the room calls them', () => {
    expect(changeWithFields('edit', ['model', 'daily_cap_usd'])).toBe('edited model, daily cap')
    expect(changeWithFields('edit', ['min_wake_sec', 'claude_login'])).toBe('edited min wake, Claude login')
  })
  it('says a change with no fields as it always has', () => {
    expect(changeWithFields('edit', [])).toBe('edited')
    expect(changeWithFields('pause', [])).toBe('paused')
  })
  it('says a setting this build does not know by its name', () => {
    expect(changeWithFields('edit', ['wake_zone'])).toBe('edited wake zone')
  })
})
