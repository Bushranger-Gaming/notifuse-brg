import { describe, it, expect, afterEach, vi } from 'vitest'
import { browserIsIn } from '../__tests__/browserTimezone'
import {
  clearSessionTimezones,
  formatDateInTimezone,
  formatInTimezone,
  getSessionTimezone,
  isValidTimezone,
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
