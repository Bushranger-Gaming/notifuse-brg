import { describe, it, expect } from 'vitest'
import { fallbackPerMinute, groupsToSave, newlyOff, readChoice, readChoices, storedPaceMinutes, type Choices } from './providerChoices'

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

describe('the pace between two Microsoft checks', () => {
  const check: Choices = { microsoft: 'check', yahoo: 'off' }

  it('reads a stored pace in minutes, and none for 0 or absent', () => {
    expect(storedPaceMinutes({ seconds_between_checks: 180 })).toBe(3)
    expect(storedPaceMinutes({ seconds_between_checks: 90 })).toBe(1.5)
    expect(storedPaceMinutes({ seconds_between_checks: 0 })).toBeNull()
    expect(storedPaceMinutes({})).toBeNull()
    expect(storedPaceMinutes(undefined)).toBeNull()
  })

  it('reads what applies with no pace of its own: the group pace per minute, else the server default of 2', () => {
    expect(fallbackPerMinute({ pace_per_minute: 5 })).toBe(5)
    expect(fallbackPerMinute({ pace_per_minute: 0 })).toBe(2)
    expect(fallbackPerMinute(undefined)).toBe(2)
  })

  it('is sent only when it was changed, and alone, while Check stays Check', () => {
    const stored = { microsoft: { method: 'browser' as const, seconds_between_checks: 180, pace_per_minute: 3 } }
    expect(groupsToSave(stored, check, 3)).toBeUndefined()
    expect(groupsToSave(stored, check, 2)).toEqual({ microsoft: { seconds_between_checks: 120 } })
    expect(groupsToSave(stored, check, 1.5)).toEqual({ microsoft: { seconds_between_checks: 90 } })
    // Never an unchanged value: a stored 100 seconds shows as 1.6666 minutes and is not rewritten as 100.0000001.
    expect(groupsToSave({ microsoft: { method: 'browser', seconds_between_checks: 100 } }, check, 100 / 60)).toBeUndefined()
  })

  it('is never taken away by an empty field, and is kept inside 60 to 3600 seconds', () => {
    const stored = { microsoft: { method: 'browser' as const, seconds_between_checks: 180 } }
    expect(groupsToSave(stored, check, null)).toBeUndefined()
    expect(groupsToSave(stored, check, 0)).toBeUndefined()
    expect(groupsToSave(stored, check, 0.2)).toEqual({ microsoft: { seconds_between_checks: 60 } })
    expect(groupsToSave(stored, check, 500)).toEqual({ microsoft: { seconds_between_checks: 3600 } })
  })

  it('is not sent with Pause or Off, whatever was typed: it is kept', () => {
    const stored = { microsoft: { method: 'browser' as const, seconds_between_checks: 180 } }
    expect(groupsToSave(stored, { microsoft: 'pause', yahoo: 'off' }, 2)).toEqual({ microsoft: { paused: true } })
    expect(groupsToSave(stored, { microsoft: 'off', yahoo: 'off' }, 2)).toEqual({ microsoft: { method: 'off', paused: false } })
  })

  it('goes with the choice when both change: Off to Check with a pace', () => {
    expect(groupsToSave({ microsoft: { method: 'off' } }, check, 4)).toEqual({
      microsoft: { method: 'browser', paused: false, seconds_between_checks: 240 }
    })
  })

  it('is not sent when it is not asked about at all (a caller that does not know it)', () => {
    expect(groupsToSave({ microsoft: { method: 'browser', seconds_between_checks: 180 } }, check)).toBeUndefined()
  })
})
