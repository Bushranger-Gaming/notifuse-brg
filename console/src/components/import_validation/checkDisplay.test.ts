import { describe, it, expect } from 'vitest'
import { FILTER_RESULTS, FILTER_STATES, blocklistVerdict, capacityPercent, isWords } from './checkDisplay'

// What a row is, how the bar is drawn, the rejects by reason and the figures are the import page's own
// (`job/jobPage.ts`, with its tests): a check reads them from the same place. What is left here is what only
// the two tabs of a check have.

describe('blocklistVerdict', () => {
  it('says listed and not listed only when the list could be trusted', () => {
    expect(blocklistVerdict({ listed: true, cant_tell: false })).toBe('listed')
    expect(blocklistVerdict({ listed: false, cant_tell: false })).toBe('not_listed')
  })

  it("never turns can't tell into not listed", () => {
    expect(blocklistVerdict({ cant_tell: true })).toBe('cant_tell')
    expect(blocklistVerdict({ listed: false, cant_tell: true })).toBe('cant_tell')
    expect(blocklistVerdict({ listed: true, cant_tell: true })).toBe('cant_tell')
    // A list that sent no answer at all is not "not listed" either.
    expect(blocklistVerdict({ cant_tell: false })).toBe('cant_tell')
  })
})

describe('capacityPercent', () => {
  it('is the share of today that is used, capped at 100', () => {
    expect(capacityPercent(384, 1920)).toBe(20)
    expect(capacityPercent(3000, 2000)).toBe(100)
    expect(capacityPercent(0, 2000)).toBe(0)
  })

  it('has nothing to measure against without a capacity', () => {
    expect(capacityPercent(12, 0)).toBeNull()
    expect(capacityPercent(12, undefined)).toBeNull()
    expect(capacityPercent(undefined, 100)).toBe(0)
  })
})

describe('isWords', () => {
  it('tells words from a code the server forgot to put into words', () => {
    expect(isWords('The domain cannot receive email')).toBe(true)
    expect(isWords('catch_all')).toBe(false)
    expect(isWords('')).toBe(false)
    expect(isWords(undefined)).toBe(false)
  })
})

describe('the groups of the results', () => {
  it('map to the row states the server filters by', () => {
    expect(FILTER_STATES.all).toEqual([])
    expect(FILTER_STATES.passed).toEqual(['passed'])
    expect(FILTER_STATES.notChecked).toEqual([])
    expect(FILTER_STATES.rejected).toEqual(['rejected'])
    expect(FILTER_STATES.leftAlone).toEqual(['skipped'])
    expect(FILTER_STATES.waiting).toEqual(['staged', 'waiting', 'retry'])
    expect(FILTER_STATES.cancelled).toEqual(['cancelled'])
  })

  it('tell the passed rows from the not-checked ones by their result, since the server keeps both as passed', () => {
    expect(FILTER_RESULTS.passed).toEqual(['safe', 'risky', 'delivered'])
    expect(FILTER_RESULTS.notChecked).toEqual(['not_checked'])
    expect(FILTER_RESULTS.all).toBeUndefined()
    expect(FILTER_RESULTS.rejected).toBeUndefined()
  })
})
