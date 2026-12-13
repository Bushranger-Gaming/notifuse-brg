import { describe, expect, it } from 'vitest'
import { cleanSetting, hourInUtc, isValidPause, pauseOf, samePause } from './nightPause'
import type { NightPauseRule } from '../../services/api/nightPause'

const rule: NightPauseRule = { mode: 'hours', from: '01:00', to: '08:00', time_zone: 'Australia/Brisbane' }

describe('a night pause setting', () => {
  it('cannot end when it starts, and only hours have to make sense', () => {
    expect(isValidPause({ mode: 'hours', from: '22:00', to: '06:00' })).toBe(true)
    expect(isValidPause({ mode: 'hours', from: '08:00', to: '08:00' })).toBe(false)
    expect(isValidPause({ mode: 'hours' })).toBe(false)
    expect(isValidPause({ mode: 'never', from: '08:00', to: '08:00' })).toBe(true)
    expect(isValidPause({ mode: 'follow' })).toBe(true)
  })

  it('is sent with hours only where they count', () => {
    expect(cleanSetting({ mode: 'never', from: '01:00', to: '08:00' })).toEqual({ mode: 'never' })
    expect(cleanSetting({ mode: 'follow', from: '01:00', to: '08:00' })).toEqual({ mode: 'follow' })
    expect(cleanSetting({ mode: 'hours', from: '00:00', to: '07:00' })).toEqual({ mode: 'hours', from: '00:00', to: '07:00' })
  })

  it('is the same as another that does the same', () => {
    expect(samePause({ mode: 'never' }, { mode: 'never', from: '01:00', to: '08:00' })).toBe(true)
    expect(samePause({ mode: 'hours', from: '01:00', to: '08:00' }, { mode: 'hours', from: '01:00', to: '07:00' })).toBe(false)
    expect(samePause({ mode: 'follow' }, { mode: 'never' })).toBe(false)
  })

  it('comes to the workspace rule where it follows', () => {
    expect(pauseOf({ mode: 'follow' }, rule)).toEqual({ mode: 'hours', from: '01:00', to: '08:00' })
    expect(pauseOf({ mode: 'follow' }, { ...rule, mode: 'never' })).toEqual({ mode: 'never' })
    expect(pauseOf({ mode: 'hours', from: '22:00', to: '09:00' }, rule)).toEqual({ mode: 'hours', from: '22:00', to: '09:00' })
    expect(pauseOf({ mode: 'never' }, rule)).toEqual({ mode: 'never' })
  })

  it('is read on the clock of its own zone, summer time included', () => {
    const december = new Date('2026-12-12T12:00:00Z')
    expect(hourInUtc('01:00', 'Australia/Brisbane', december)).toBe('15:00')
    expect(hourInUtc('08:00', 'Australia/Brisbane', december)).toBe('22:00')
    expect(hourInUtc('01:00', 'America/New_York', december)).toBe('06:00')
    expect(hourInUtc('01:00', 'America/New_York', new Date('2026-07-12T12:00:00Z'))).toBe('05:00')
  })
})
