import { describe, it, expect, afterEach, vi } from 'vitest'
import { browserIsIn } from '../__tests__/browserTimezone'
import dayjs from './dayjs'
import {
  calendarDaysUntil,
  clearSessionTimezones,
  formatDateInTimezone,
  formatInTimezone,
  getSessionTimezone,
  isValidTimezone,
  localWallTimeExists,
  nowInTimezone,
  resolveWorkspaceTimezone,
  setSessionTimezone,
  subscribeSessionTimezones
} from './workspaceTimezone'

// The browser is in Malta; the workspaces below are not.
browserIsIn('Europe/Malta')

describe('resolveWorkspaceTimezone', () => {
  it('uses the workspace timezone, not the browser zone', () => {
    expect(resolveWorkspaceTimezone('Australia/Brisbane')).toBe('Australia/Brisbane')
  })

  it("falls back to the browser's zone when the workspace has none", () => {
    expect(resolveWorkspaceTimezone(undefined)).toBe('Europe/Malta')
    expect(resolveWorkspaceTimezone(null)).toBe('Europe/Malta')
    expect(resolveWorkspaceTimezone('')).toBe('Europe/Malta')
  })

  it('falls back to the browser zone when the workspace timezone is not a zone', () => {
    expect(resolveWorkspaceTimezone('Not/AZone')).toBe('Europe/Malta')
  })

  it('names a legacy browser zone by its canonical name', () => {
    // The browser may report "Asia/Calcutta"; the backend and the zone list say "Asia/Kolkata"
    const original = Intl.DateTimeFormat.prototype.resolvedOptions
    Intl.DateTimeFormat.prototype.resolvedOptions = function (this: Intl.DateTimeFormat) {
      return { ...original.call(this), timeZone: 'Asia/Calcutta' }
    }
    try {
      expect(resolveWorkspaceTimezone(undefined)).toBe('Asia/Kolkata')
    } finally {
      Intl.DateTimeFormat.prototype.resolvedOptions = original
    }
  })

  it('is UTC when the browser reports no usable zone either', () => {
    const original = Intl.DateTimeFormat.prototype.resolvedOptions
    Intl.DateTimeFormat.prototype.resolvedOptions = function (this: Intl.DateTimeFormat) {
      return { ...original.call(this), timeZone: undefined as unknown as string }
    }
    try {
      expect(resolveWorkspaceTimezone(undefined)).toBe('UTC')
    } finally {
      Intl.DateTimeFormat.prototype.resolvedOptions = original
    }
  })
})

describe('isValidTimezone', () => {
  it('accepts a zone the runtime knows and refuses the rest', () => {
    expect(isValidTimezone('Australia/Brisbane')).toBe(true)
    expect(isValidTimezone('UTC')).toBe(true)
    expect(isValidTimezone('Not/AZone')).toBe(false)
    expect(isValidTimezone('')).toBe(false)
    expect(isValidTimezone(undefined)).toBe(false)
  })
})

describe('formatting on the workspace clock', () => {
  // 20:00 UTC on 11 December: 21:00 in Malta (the browser), 06:00 on the 12th in Brisbane
  const instant = '2026-12-11T20:00:00Z'

  it('formats in the given zone, not in the browser zone', () => {
    expect(formatInTimezone(instant, 'Australia/Brisbane', 'YYYY-MM-DD HH:mm')).toBe(
      '2026-12-12 06:00'
    )
    expect(formatInTimezone(instant, 'Europe/Malta', 'YYYY-MM-DD HH:mm')).toBe('2026-12-11 21:00')
  })

  it('formats in the browser zone for a workspace with no timezone', () => {
    expect(formatInTimezone(instant, undefined, 'YYYY-MM-DD HH:mm')).toBe('2026-12-11 21:00')
  })

  it('names the calendar day of the zone, in the reader locale', () => {
    // A Malta browser reading Brisbane's 12th must not see the 11th
    const brisbane = formatDateInTimezone(instant, 'Australia/Brisbane')
    expect(brisbane).toBe(new Date('2026-12-12T12:00:00Z').toLocaleDateString())
    expect(formatDateInTimezone('nonsense', 'Australia/Brisbane')).toBe('')
  })

  it("reads today on the zone's wall clock", () => {
    const now = new Date(instant)
    expect(nowInTimezone('Australia/Brisbane', now).format('YYYY-MM-DD')).toBe('2026-12-12')
    expect(nowInTimezone('Europe/Malta', now).format('YYYY-MM-DD')).toBe('2026-12-11')
  })
})

describe('calendarDaysUntil', () => {
  // 13:00 UTC on 11 December 2026: 14:00 in Malta, 23:00 on the 11th in Brisbane
  const now = new Date('2026-12-11T13:00:00Z')

  it('counts calendar days on the zone clock, not truncated 24-hour durations', () => {
    // One hour into tomorrow in Brisbane: a truncated duration says 0 days ("today"),
    // but the 12th is the next calendar day there
    const justAfterMidnight = '2026-12-12T01:00:00+10:00'
    expect(calendarDaysUntil(justAfterMidnight, 'Australia/Brisbane', now)).toBe(1)
    // The same instant is still today in Malta
    expect(calendarDaysUntil(justAfterMidnight, 'Europe/Malta', now)).toBe(0)
  })

  it('counts a same-day later moment as 0 and the past as negative', () => {
    expect(calendarDaysUntil('2026-12-11T14:00:00+10:00', 'Australia/Brisbane', now)).toBe(0)
    expect(calendarDaysUntil('2026-12-08T09:00:00+10:00', 'Australia/Brisbane', now)).toBe(-3)
  })

  it('counts whole days across a DST change in the zone', () => {
    // Sydney falls back to UTC+10 on 4 October 2026; 25-hour local days must not
    // truncate a count away
    const sydneyNow = new Date('2026-10-02T02:00:00Z') // 12:00 AEST on the 2nd
    expect(calendarDaysUntil('2026-10-05T02:00:00+11:00', 'Australia/Sydney', sydneyNow)).toBe(3)
  })
})

describe('localWallTimeExists', () => {
  it('rejects a wall time a spring-forward change skips', () => {
    // New York springs forward on 8 March 2026, 02:00 -> 03:00: 02:30 never happens
    expect(localWallTimeExists('2026-03-08', '02:30', 'America/New_York')).toBe(false)
    // The wall times either side of the gap exist
    expect(localWallTimeExists('2026-03-08', '01:30', 'America/New_York')).toBe(true)
    expect(localWallTimeExists('2026-03-08', '03:30', 'America/New_York')).toBe(true)
  })

  it('accepts the wall time a fall-back change repeats, read as its earlier occurrence', () => {
    // New York falls back on 1 November 2026, 02:00 -> 01:00: 01:30 happens twice
    expect(localWallTimeExists('2026-11-01', '01:30', 'America/New_York')).toBe(true)
    // and serialises to the second of the two, the one in standard time
    expect(dayjs.tz('2026-11-01 01:30', 'America/New_York').toISOString()).toBe(
      '2026-11-01T06:30:00.000Z'
    )
  })

  it('accepts every wall time in a zone without changes, and refuses an unknown zone', () => {
    expect(localWallTimeExists('2026-03-08', '02:30', 'Australia/Brisbane')).toBe(true)
    expect(localWallTimeExists('2026-03-08', '02:30', 'Not/AZone')).toBe(false)
  })
})

describe('session timezone choices', () => {
  afterEach(() => {
    clearSessionTimezones()
    vi.mocked(window.localStorage.setItem).mockClear()
  })

  it('holds a pick per workspace, in memory only', () => {
    expect(getSessionTimezone('ws1')).toBeUndefined()
    setSessionTimezone('ws1', 'Europe/Paris')
    expect(getSessionTimezone('ws1')).toBe('Europe/Paris')
    expect(getSessionTimezone('ws2')).toBeUndefined()
    // Nothing is written anywhere a reload could read it back from
    expect(window.localStorage.setItem).not.toHaveBeenCalled()
    expect(window.sessionStorage.length).toBe(0)
  })

  it('ignores a pick that is not a zone', () => {
    setSessionTimezone('ws1', 'Not/AZone')
    expect(getSessionTimezone('ws1')).toBeUndefined()
  })

  it('tells subscribers when a pick is made or cleared', () => {
    let calls = 0
    const unsubscribe = subscribeSessionTimezones(() => {
      calls += 1
    })
    setSessionTimezone('ws1', 'Europe/Paris')
    setSessionTimezone('ws1', 'Europe/Paris')
    expect(calls).toBe(1)
    clearSessionTimezones()
    expect(calls).toBe(2)
    unsubscribe()
    setSessionTimezone('ws1', 'Asia/Tokyo')
    expect(calls).toBe(2)
  })
})
