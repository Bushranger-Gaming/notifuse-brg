import { describe, it, expect } from 'vitest'
import {
  FILTER_STATES,
  barSegments,
  blocklistVerdict,
  capacityPercent,
  checkFigures,
  humanizeCode,
  isWords,
  rejectLines,
  rowTone,
  skipReason
} from './checkDisplay'
import { counts } from './fixtures'
import { row, skippedRows } from './checkFixtures'

describe('rowTone', () => {
  it('splits a pass into probed and already delivered', () => {
    expect(rowTone(row({ result: 'safe' }))).toBe('passed')
    expect(rowTone(row({ result: 'risky' }))).toBe('passed')
    expect(rowTone(row({ result: 'delivered' }))).toBe('delivered')
  })

  it('keeps an address nobody could check apart from passes and rejects, whichever field says so', () => {
    expect(rowTone(row({ outcome: 'not_checked', result: 'not_checked', reason_code: 'not_checked' }))).toBe('not_checked')
    expect(rowTone(row({ outcome: 'passed', result: 'not_checked' }))).toBe('not_checked')
    expect(rowTone(row({ outcome: 'passed', result: undefined, reason_code: 'not_checked' }))).toBe('not_checked')
  })

  it('keeps a skipped row that is already a contact or not to be mailed apart from a delivery', () => {
    const [crm, muted, plain] = skippedRows()
    expect(rowTone(crm)).toBe('skipped')
    expect(rowTone(muted)).toBe('skipped')
    // Only a skipped row with neither reason is an address that was delivered to before.
    expect(rowTone(plain)).toBe('delivered')
  })

  it('reads the reason of a skipped row from its code or its words', () => {
    expect(skipReason({ reason_code: 'already_contact' })).toBe('already_contact')
    expect(skipReason({ reason_code: 'suppressed' })).toBe('suppressed')
    expect(skipReason({ reason: ' Already_Contact ' })).toBe('already_contact')
    expect(skipReason({ reason_code: 'syntax', reason: 'suppressed' })).toBe('suppressed')
    expect(skipReason({ reason_code: 'syntax', reason: 'Some words' })).toBeNull()
    expect(skipReason({})).toBeNull()
  })

  it('reads a rejected, a cancelled, a retrying and a waiting row', () => {
    expect(rowTone(row({ outcome: 'rejected', state: 'rejected' }))).toBe('rejected')
    expect(rowTone(row({ outcome: 'cancelled', state: 'cancelled' }))).toBe('cancelled')
    expect(rowTone(row({ outcome: 'pending', state: 'retry' }))).toBe('retry')
    expect(rowTone(row({ outcome: 'pending', state: 'waiting' }))).toBe('waiting')
    expect(rowTone(row({ outcome: 'pending', state: 'staged' }))).toBe('waiting')
  })
})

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

describe('barSegments', () => {
  it('gives each part its share and leaves out what is empty', () => {
    const segments = barSegments(counts({ total: 100, passed_safe: 40, passed_risky: 10, skipped_delivered: 20, rejected: 10 }))
    expect(segments.map((s) => [s.key, s.percent])).toEqual([
      ['passed', 50],
      ['delivered', 20],
      ['rejected', 10]
    ])
  })

  it('never adds up to more than 100%, even when the parts outgrow the total', () => {
    const over = barSegments(counts({ total: 10, passed_safe: 8, passed_risky: 2, skipped_delivered: 3, rejected: 7 }))
    const sum = over.reduce((total, segment) => total + segment.percent, 0)
    expect(sum).toBeLessThanOrEqual(100 + 1e-9)
    expect(sum).toBeCloseTo(100, 6)
    // Each part keeps its share of the parts: 10 of 20 for the passes.
    expect(over.find((segment) => segment.key === 'passed')?.percent).toBeCloseTo(50, 6)
    // Within the total, nothing is stretched.
    const within = barSegments(counts({ total: 10, passed_safe: 4, rejected: 1 }))
    expect(within.map((segment) => segment.percent)).toEqual([40, 10])
  })

  it('adds the not-checked part only when there is one, and reads a missing field as 0', () => {
    expect(barSegments(counts({ total: 10, not_checked: 4 })).map((s) => s.key)).toEqual(['not_checked'])
    expect(barSegments(counts({ total: 10 }))).toEqual([])
    expect(barSegments(counts({ total: 0, rejected: 3 }))).toEqual([])
    const partial = { total: 10, rejected: 5 } as unknown as Parameters<typeof barSegments>[0]
    expect(barSegments(partial).map((s) => s.key)).toEqual(['rejected'])
  })
})

describe('rejectLines', () => {
  it('lists the reasons most first with their share of all the rejects', () => {
    const lines = rejectLines({ syntax: 25, invalid: 75, role: 0 })
    expect(lines.map((l) => [l.code, l.count, l.percent])).toEqual([
      ['invalid', 75, 75],
      ['syntax', 25, 25]
    ])
  })

  it('has no lines for none', () => {
    expect(rejectLines(undefined)).toEqual([])
    expect(rejectLines({})).toEqual([])
  })
})

describe('words from a code', () => {
  it('makes a code the page has no words for readable', () => {
    expect(humanizeCode('no_such_thing')).toBe('No such thing')
    expect(humanizeCode('')).toBe('')
  })

  it('tells words from a code the server forgot to put into words', () => {
    expect(isWords('The domain cannot receive email')).toBe(true)
    expect(isWords('catch_all')).toBe(false)
    expect(isWords('')).toBe(false)
    expect(isWords(undefined)).toBe(false)
  })
})

describe('checkFigures', () => {
  it('reads the counters, with waiting as staged plus retrying', () => {
    const figures = checkFigures(
      counts({ total: 5000, checked: 1846, staged: 3123, unknown_retrying: 31, passed_safe: 1302, passed_risky: 100, skipped_delivered: 52, rejected: 392 })
    )
    expect(figures).toMatchObject({ total: 5000, passed: 1402, safe: 1302, risky: 100, delivered: 52, rejected: 392, waiting: 3154, notChecked: 0 })
  })

  it('reads a field the server does not send as 0, not-checked included', () => {
    const bare = { total: 8 } as unknown as Parameters<typeof checkFigures>[0]
    expect(checkFigures(bare)).toMatchObject({ total: 8, passed: 0, delivered: 0, notChecked: 0, rejected: 0, waiting: 0, checked: 0, cancelled: 0 })
  })
})

describe('the groups of the results', () => {
  it('map to the row states the server filters by', () => {
    expect(FILTER_STATES.all).toEqual([])
    expect(FILTER_STATES.passed).toEqual(['passed', 'approved'])
    expect(FILTER_STATES.rejected).toEqual(['rejected'])
    expect(FILTER_STATES.waiting).toEqual(['staged', 'waiting', 'retry'])
    expect(FILTER_STATES.cancelled).toEqual(['cancelled'])
  })
})
