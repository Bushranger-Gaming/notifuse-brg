import { describe, it, expect } from 'vitest'
import dayjs from './dayjs'
import { NO_DATA, formatCount, formatDate, formatPercent, formatRate } from './format'

describe('formatCount', () => {
  it('groups thousands in the reader locale', () => {
    expect(formatCount(1204)).toBe((1204).toLocaleString())
    expect(formatCount(1204)).toMatch(/^1\D?204$/)
    expect(formatCount(0)).toBe('0')
    expect(formatCount(12)).toBe('12')
  })
})

// A counter that did not arrive (a partial payload, a rolling deploy) reads as no data; it
// must never throw and take the whole page down
describe('missing numbers', () => {
  it('formatCount shows the no-data dash for null, undefined, NaN and infinity', () => {
    for (const missing of [null, undefined, NaN, Infinity, -Infinity]) {
      expect(formatCount(missing as unknown as number)).toBe(NO_DATA)
    }
    expect(formatCount(0)).toBe('0')
  })

  it('formatRate shows the no-data dash when either number is missing', () => {
    expect(formatRate(undefined, 100)).toBe(NO_DATA)
    expect(formatRate(5, undefined)).toBe(NO_DATA)
    expect(formatRate(null, null)).toBe(NO_DATA)
    expect(formatRate(NaN, 100)).toBe(NO_DATA)
  })
})

describe('formatRate', () => {
  it('rounds to whole numbers from 10% up and for zero', () => {
    expect(formatRate(13, 100)).toBe('13%')
    expect(formatRate(125, 1000)).toBe('13%')
    expect(formatRate(10, 100)).toBe('10%')
    expect(formatRate(0, 100)).toBe('0%')
  })

  it('keeps one decimal below 10% so a small rate is not rounded away', () => {
    expect(formatRate(4, 1000)).toBe('0.4%')
    expect(formatRate(1, 8)).toBe('13%')
    expect(formatRate(5, 100)).toBe('5.0%')
    expect(formatRate(99, 1000)).toBe('9.9%')
  })

  it('is the no-data glyph when there is nothing to take a share of', () => {
    expect(formatRate(5, 0)).toBe(NO_DATA)
    expect(formatRate(0, 0)).toBe(NO_DATA)
    expect(formatRate(5, -1)).toBe(NO_DATA)
  })

  it('uses an en dash for no data, on every page', () => {
    expect(NO_DATA).toBe('–')
  })
})

describe('formatDate', () => {
  it('prints year-month-day and hours and minutes, without seconds', () => {
    const value = '2026-12-09T15:42:10Z'
    expect(formatDate(value)).toBe(dayjs(value).format('YYYY-MM-DD HH:mm'))
    expect(formatDate(value, { utc: true })).toBe('2026-12-09 15:42')
    expect(formatDate(value)).not.toMatch(/:\d\d:\d\d/)
  })

  it('accepts a Date', () => {
    expect(formatDate(new Date('2026-12-09T15:42:10Z'), { utc: true })).toBe('2026-12-09 15:42')
  })

  it('is the no-data glyph for a missing or unreadable value', () => {
    expect(formatDate(undefined)).toBe(NO_DATA)
    expect(formatDate(null)).toBe(NO_DATA)
    expect(formatDate('')).toBe(NO_DATA)
    expect(formatDate('not a date')).toBe(NO_DATA)
  })
})

describe('formatPercent', () => {
  it('is the rounding formatRate uses, for a share that is already a percentage', () => {
    expect(formatPercent(12.5)).toBe('13%')
    expect(formatPercent(0)).toBe('0%')
    expect(formatPercent(0.4)).toBe('0.4%')
  })
})
