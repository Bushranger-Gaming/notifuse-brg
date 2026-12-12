import { describe, it, expect } from 'vitest'
import { groupsToSave, newlyOff, readChoice, readChoices, type Choices } from './providerChoices'

const allOff: Choices = { microsoft: 'off', yahoo: 'off' }

describe('what a stored group stands for', () => {
  it('reads paused as Pause, whatever the method is', () => {
    expect(readChoice('microsoft', { method: 'browser', paused: true })).toBe('pause')
    expect(readChoice('microsoft', { method: 'off', paused: true })).toBe('pause')
    expect(readChoice('yahoo', { paused: true })).toBe('pause')
    expect(readChoice('yahoo', { method: 'smtp', paused: true })).toBe('pause')
  })

  it('reads off, and no method at all (both providers ship off), as Off', () => {
    expect(readChoice('microsoft', { method: 'off' })).toBe('off')
    expect(readChoice('microsoft', {})).toBe('off')
    expect(readChoice('microsoft', undefined)).toBe('off')
    expect(readChoice('yahoo', { method: 'off' })).toBe('off')
    expect(readChoice('yahoo', undefined)).toBe('off')
  })

  it('reads a checking method of Microsoft as Check, a stored smtp one too', () => {
    expect(readChoice('microsoft', { method: 'browser' })).toBe('check')
    expect(readChoice('microsoft', { method: 'smtp' })).toBe('check')
    expect(readChoice('microsoft', { method: 'browser', paused: false })).toBe('check')
  })

  it('reads a checking method stored for Yahoo long ago as Off: Yahoo has no Check', () => {
    expect(readChoice('yahoo', { method: 'smtp' })).toBe('off')
    expect(readChoice('yahoo', { method: 'browser' })).toBe('off')
  })

  it('reads both providers from the groups of an integration', () => {
    expect(readChoices(undefined)).toEqual(allOff)
    expect(readChoices({ microsoft: { method: 'browser' }, yahoo: { paused: true } })).toEqual({
      microsoft: 'check',
      yahoo: 'pause'
    })
    // The other groups are not part of the choice.
    expect(readChoices({ gmail: { method: 'smtp' }, other: { paused: true } })).toEqual(allOff)
  })
})

describe('which providers are switched off just now', () => {
  it('names those that were Check or Pause and are Off now, and nobody else', () => {
    expect(newlyOff({ microsoft: 'check', yahoo: 'pause' }, allOff)).toEqual(['microsoft', 'yahoo'])
    expect(newlyOff({ microsoft: 'pause', yahoo: 'off' }, allOff)).toEqual(['microsoft'])
    expect(newlyOff(allOff, allOff)).toEqual([])
    expect(newlyOff({ microsoft: 'check', yahoo: 'off' }, { microsoft: 'pause', yahoo: 'off' })).toEqual([])
  })
})

describe('what a save sends in groups', () => {
  it('sends no groups at all when no choice changed', () => {
    expect(groupsToSave(undefined, allOff)).toBeUndefined()
    expect(groupsToSave({ microsoft: { method: 'browser', pace_per_minute: 2 } }, { microsoft: 'check', yahoo: 'off' })).toBeUndefined()
  })

  it('sends Off as method off and not paused', () => {
    expect(groupsToSave({ microsoft: { method: 'browser' } }, { microsoft: 'off', yahoo: 'off' })).toEqual({
      microsoft: { method: 'off', paused: false }
    })
    expect(groupsToSave({ yahoo: { paused: true } }, allOff)).toEqual({ yahoo: { method: 'off', paused: false } })
  })

  it('sends Pause as paused and leaves the method alone', () => {
    const sent = groupsToSave({ microsoft: { method: 'browser' } }, { microsoft: 'pause', yahoo: 'off' })
    expect(sent).toEqual({ microsoft: { paused: true } })
    expect(sent?.microsoft).not.toHaveProperty('method')
  })

  it('sends Check as not paused with the browser method when there is no checking method yet', () => {
    expect(groupsToSave(undefined, { microsoft: 'check', yahoo: 'off' })).toEqual({
      microsoft: { method: 'browser', paused: false }
    })
    expect(groupsToSave({ microsoft: { method: 'off' } }, { microsoft: 'check', yahoo: 'off' })).toEqual({
      microsoft: { method: 'browser', paused: false }
    })
  })

  it('sends Check without a method when Microsoft already has a checking one: a stored smtp is left alone', () => {
    const sent = groupsToSave({ microsoft: { method: 'smtp', paused: true } }, { microsoft: 'check', yahoo: 'off' })
    expect(sent).toEqual({ microsoft: { paused: false } })
    expect(sent?.microsoft).not.toHaveProperty('method')
  })

  it('sends only the provider whose choice changed, and only method and paused', () => {
    const stored = {
      microsoft: { method: 'browser' as const, pace_per_minute: 3, seconds_between_checks: 180 },
      yahoo: { method: 'off' as const, pace_per_minute: 2 }
    }
    const sent = groupsToSave(stored, { microsoft: 'check', yahoo: 'pause' })
    expect(sent).toEqual({ yahoo: { paused: true } })
    expect(sent).not.toHaveProperty('microsoft')
  })

  it('sends nothing for a Yahoo that holds an old checking method and was left alone: it already counts as Off', () => {
    expect(groupsToSave({ yahoo: { method: 'smtp' } }, { microsoft: 'off', yahoo: 'off' })).toBeUndefined()
    // Paused, then back to Off: the old method is read as Off again, so that is a change from Pause only.
    expect(groupsToSave({ yahoo: { method: 'smtp', paused: true } }, allOff)).toEqual({
      yahoo: { method: 'off', paused: false }
    })
  })
})
