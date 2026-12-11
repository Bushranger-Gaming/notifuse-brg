import { describe, it, expect } from 'vitest'
import type { FailedEmailRow } from './failedEmails'
import {
  carryOver,
  pointAfterBatch,
  pointFromSavedProgress,
  savedCounts,
  type ProcessedPoint
} from './importResume'

const row = (n: number, email = `p${n}@gmial.com`): FailedEmailRow => ({
  row: n,
  email,
  reason: 'The domain looks like a typo',
  suggestion: '',
  reason_code: 'typo_domain'
})

describe('carryOver', () => {
  it('a start at the first row begins empty, whatever is held', () => {
    const held: ProcessedPoint = pointAfterBatch(
      'players.csv',
      0,
      { imported: 9, failed: 1, rejected: 2 },
      [row(3)],
      [],
      null
    )

    const got = carryOver(0, 'players.csv', held)

    expect(got.counts).toEqual({ imported: 0, failed: 0, rejected: 0 })
    expect(got.rejectedRows).toEqual([])
    expect(got.gap).toBeNull()
  })

  it('a resume in the page session that processed the rows carries everything on, rejected rows included', () => {
    const held = pointAfterBatch(
      'players.csv',
      200,
      { imported: 190, failed: 2, rejected: 8 },
      [row(5), row(77)],
      [{ line: 12, email: 'x@example.com', error: 'boom' }],
      null
    )

    const got = carryOver(200, 'players.csv', held)

    expect(got.counts).toEqual({ imported: 190, failed: 2, rejected: 8 })
    expect(got.rejectedRows).toEqual([row(5), row(77)])
    expect(got.errors).toHaveLength(1)
    expect(got.gap).toBeNull()
  })

  it('what it hands back is a copy: a batch added later does not reach the held point', () => {
    const held = pointAfterBatch('players.csv', 100, { imported: 1, failed: 0, rejected: 1 }, [row(2)], [], null)

    const got = carryOver(100, 'players.csv', held)
    got.rejectedRows.push(row(150))
    got.counts.rejected += 1

    expect(held.rejectedRows).toHaveLength(1)
    expect(held.counts.rejected).toBe(1)
  })

  it('a resume of another file, or at another row, holds nothing and says the counts start there', () => {
    const held = pointAfterBatch('players.csv', 200, { imported: 190, failed: 0, rejected: 10 }, [row(5)], [], null)

    const cases = [
      { got: carryOver(200, 'other.csv', held), fromFileRow: 202 },
      { got: carryOver(100, 'players.csv', held), fromFileRow: 102 },
      { got: carryOver(100, 'players.csv', null), fromFileRow: 102 }
    ]
    for (const { got, fromFileRow } of cases) {
      expect(got.counts).toEqual({ imported: 0, failed: 0, rejected: 0 })
      expect(got.rejectedRows).toEqual([])
      expect(got.gap).toEqual({ fromFileRow, unlistedRejected: 0, countsMissing: true })
    }
  })
})

describe('pointFromSavedProgress', () => {
  it('carries the saved counts and holds no address, and the gap names what is not listed', () => {
    const point = pointFromSavedProgress(
      { successCount: 80, failureCount: 5, rejectedCount: 15, countsComplete: true },
      'players.csv',
      100
    )

    expect(point.counts).toEqual({ imported: 80, failed: 5, rejected: 15 })
    expect(point.rejectedRows).toEqual([])
    expect(point.gap).toEqual({ fromFileRow: 102, unlistedRejected: 15, countsMissing: false })
  })

  it('progress saved before the counts were kept has none, and says the counts start at the resume', () => {
    const point = pointFromSavedProgress({}, 'players.csv', 100)

    expect(point.counts).toEqual({ imported: 0, failed: 0, rejected: 0 })
    expect(point.gap).toEqual({ fromFileRow: 102, unlistedRejected: 0, countsMissing: true })
  })

  it('counts saved by a resume that could not carry the earlier ones stay marked incomplete', () => {
    const point = pointFromSavedProgress(
      { successCount: 40, failureCount: 0, rejectedCount: 3, countsComplete: false },
      'players.csv',
      300
    )

    expect(point.counts.imported).toBe(40)
    expect(point.gap?.countsMissing).toBe(true)
    expect(point.gap?.fromFileRow).toBe(302)
  })

  it('a resume from it carries the counts on and keeps the gap', () => {
    const point = pointFromSavedProgress(
      { successCount: 80, failureCount: 5, rejectedCount: 15, countsComplete: true },
      'players.csv',
      100
    )

    const got = carryOver(100, 'players.csv', point)

    expect(got.counts).toEqual({ imported: 80, failed: 5, rejected: 15 })
    expect(got.gap?.unlistedRejected).toBe(15)
  })
})

describe('savedCounts', () => {
  it('writes numbers and whether they cover every earlier row, and never an address', () => {
    const complete = savedCounts({ imported: 10, failed: 1, rejected: 2 }, null)
    const partial = savedCounts({ imported: 10, failed: 1, rejected: 2 }, {
      fromFileRow: 102,
      unlistedRejected: 0,
      countsMissing: true
    })

    expect(complete).toEqual({ successCount: 10, failureCount: 1, rejectedCount: 2, countsComplete: true })
    expect(partial.countsComplete).toBe(false)
    expect(JSON.stringify(complete)).not.toContain('@')
  })

  it('a gap that only leaves addresses out still has complete counts', () => {
    const got = savedCounts({ imported: 5, failed: 0, rejected: 1 }, {
      fromFileRow: 102,
      unlistedRejected: 15,
      countsMissing: false
    })

    expect(got.countsComplete).toBe(true)
  })
})
