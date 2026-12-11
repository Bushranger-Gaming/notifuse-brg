import { describe, it, expect, vi, afterEach } from 'vitest'
import Papa from 'papaparse'
import type { RejectedContact } from '../../services/api/contacts'
import {
  FAILED_EMAILS_COLUMNS,
  addCounts,
  buildFailedEmailsCsv,
  countBatch,
  downloadFailedEmails,
  toFailedEmailRows
} from './failedEmails'

const typo: RejectedContact = {
  row: 2,
  email: 'sam@gmial.com',
  reason_code: 'typo_domain',
  reason: 'The domain gmial.com looks like a typo of gmail.com',
  suggestion: 'sam@gmail.com'
}
const disposable: RejectedContact = {
  row: 3,
  email: 'x@mailinator.com',
  reason_code: 'disposable',
  reason: 'The domain mailinator.com is a disposable email service',
  suggestion: ''
}

describe('failed emails file', () => {
  it('has the documented columns, in order', () => {
    expect(FAILED_EMAILS_COLUMNS).toEqual(['row', 'email', 'reason', 'suggestion', 'reason_code'])
  })

  it('builds a header and one line per rejected row', () => {
    const rows = toFailedEmailRows([typo, disposable], [10, 11, 12])
    const parsed = Papa.parse<string[]>(buildFailedEmailsCsv(rows), { skipEmptyLines: true })

    expect(parsed.errors).toEqual([])
    expect(parsed.data[0]).toEqual(['row', 'email', 'reason', 'suggestion', 'reason_code'])
    expect(parsed.data).toHaveLength(3)
    expect(parsed.data[1]).toEqual([
      '11',
      'sam@gmial.com',
      'The domain gmial.com looks like a typo of gmail.com',
      'sam@gmail.com',
      'typo_domain'
    ])
    // No suggestion is an empty cell, not the word "undefined".
    expect(parsed.data[2]).toEqual([
      '12',
      'x@mailinator.com',
      'The domain mailinator.com is a disposable email service',
      '',
      'disposable'
    ])
  })

  it('writes just the header when nothing was rejected', () => {
    expect(buildFailedEmailsCsv([]).trim()).toBe('row,email,reason,suggestion,reason_code')
  })

  it('maps a position in the batch to the row of the uploaded file', () => {
    // The batch skipped file row 3 (no address), so position 3 is file row 4.
    const rows = toFailedEmailRows([{ ...typo, row: 3 }], [2, 4, 5])
    expect(rows[0].row).toBe(5)
    // A position the batch does not know is reported as it came, never dropped.
    expect(toFailedEmailRows([{ ...typo, row: 9 }], [2])[0].row).toBe(9)
  })

  it('quotes cells that hold commas, quotes and line breaks', () => {
    const rows = toFailedEmailRows(
      [{ ...typo, reason: 'Said "no", twice\nreally', suggestion: '' }],
      [2, 3]
    )
    const parsed = Papa.parse<string[]>(buildFailedEmailsCsv(rows), { skipEmptyLines: true })
    expect(parsed.data[1][2]).toBe('Said "no", twice\nreally')
    expect(parsed.data).toHaveLength(2)
  })

  it('neutralises an address that would run as a spreadsheet formula', () => {
    const rows = toFailedEmailRows([{ ...typo, email: '=HYPERLINK("http://evil","x")@a.com' }], [2, 3])
    const csv = buildFailedEmailsCsv(rows)
    const parsed = Papa.parse<string[]>(csv, { skipEmptyLines: true })
    expect(parsed.data[1][1].startsWith("'=")).toBe(true)
  })
})

describe('import counts', () => {
  it('counts created and updated rows as imported, and rejected rows apart from failures', () => {
    const counts = countBatch(
      [{ action: 'create' }, { action: 'update' }, { action: 'error' }, { action: 'create' }],
      [typo, disposable]
    )
    expect(counts).toEqual({ imported: 3, rejected: 2, failed: 1 })
  })

  it('reads a server that predates the check: no rejected array', () => {
    expect(countBatch([{ action: 'create' }], undefined)).toEqual({
      imported: 1,
      rejected: 0,
      failed: 0
    })
  })

  it('an import in which every row is rejected has nothing imported', () => {
    expect(countBatch([], [typo, disposable])).toEqual({ imported: 0, rejected: 2, failed: 0 })
  })

  it('adds batches up', () => {
    const total = addCounts(
      { imported: 100, rejected: 3, failed: 1 },
      { imported: 40, rejected: 0, failed: 2 }
    )
    expect(total).toEqual({ imported: 140, rejected: 3, failed: 3 })
  })
})

describe('downloadFailedEmails', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('hands the built file to the browser as failed-emails.csv without any request', () => {
    const createObjectURL = vi.fn(() => 'blob:failed')
    const revokeObjectURL = vi.fn()
    Object.assign(URL, { createObjectURL, revokeObjectURL })
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)

    downloadFailedEmails(toFailedEmailRows([typo], [2, 3]))

    expect(createObjectURL).toHaveBeenCalledTimes(1)
    const blob = (createObjectURL.mock.calls[0] as unknown as [Blob])[0]
    expect(blob.type).toContain('text/csv')
    expect(click).toHaveBeenCalledTimes(1)
    expect(revokeObjectURL).toHaveBeenCalledWith('blob:failed')
    expect(fetchSpy).not.toHaveBeenCalled()
    vi.unstubAllGlobals()
  })
})
