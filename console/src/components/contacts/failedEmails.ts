import Papa from 'papaparse'
import type { RejectedContact } from '../../services/api/contacts'

// One row of the failed-emails file. The columns are the documented ones: the row number in
// the uploaded file, the address, the reason in plain words, a suggested fix (often empty) and
// the reason code for scripts.
export interface FailedEmailRow {
  row: number
  email: string
  reason: string
  suggestion: string
  reason_code: string
}

export const FAILED_EMAILS_COLUMNS: (keyof FailedEmailRow)[] = [
  'row',
  'email',
  'reason',
  'suggestion',
  'reason_code'
]

// Turns the rows the server rejected into rows of the failed-emails file.
//
// rejected[].row is the 1-based position of the row in the batch that was sent, and the batch
// holds only the rows that had an address, so fileRows says which row of the uploaded file each
// position came from: fileRows[0] is the file row of position 1.
export function toFailedEmailRows(rejected: RejectedContact[], fileRows: number[]): FailedEmailRow[] {
  return rejected.map((entry) => ({
    // A position the batch does not know is reported as it came, never dropped: a row missing
    // from the file is worse than a row with the wrong number.
    row: fileRows[entry.row - 1] ?? entry.row,
    email: entry.email,
    reason: entry.reason,
    suggestion: entry.suggestion || '',
    reason_code: entry.reason_code
  }))
}

// Builds the file in the browser from the rows the API answered with. The server never stores
// it: it holds player addresses. A cell that starts like a formula is neutralised, because the
// address column comes straight from the uploaded file and the file is meant to be opened in a
// spreadsheet.
export function buildFailedEmailsCsv(rows: FailedEmailRow[]): string {
  return Papa.unparse(
    {
      fields: FAILED_EMAILS_COLUMNS,
      data: rows.map((row) => FAILED_EMAILS_COLUMNS.map((column) => row[column]))
    },
    { escapeFormulae: true, newline: '\r\n' }
  )
}

// The counts the result screen shows.
export interface ImportCounts {
  imported: number
  rejected: number
  failed: number
}

// Counts one batch answer: rows imported (created or updated), rows the address check rejected
// and rows that failed for another reason. A rejected row is neither imported nor failed, so
// "N imported, M rejected" adds up with the file.
export function countBatch(
  operations: { action: string }[],
  rejected: RejectedContact[] | undefined
): ImportCounts {
  let imported = 0
  let failed = 0
  for (const operation of operations) {
    if (operation.action === 'error') failed++
    else if (operation.action !== 'rejected') imported++
  }
  return { imported, rejected: rejected?.length ?? 0, failed }
}

export function addCounts(a: ImportCounts, b: ImportCounts): ImportCounts {
  return {
    imported: a.imported + b.imported,
    rejected: a.rejected + b.rejected,
    failed: a.failed + b.failed
  }
}

export const FAILED_EMAILS_FILE_NAME = 'failed-emails.csv'

// Hands the file to the browser as a download. Kept apart from the builder so the builder can be
// tested without a DOM.
export function downloadFailedEmails(rows: FailedEmailRow[], fileName = FAILED_EMAILS_FILE_NAME) {
  const blob = new Blob([buildFailedEmailsCsv(rows)], { type: 'text/csv;charset=utf-8;' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = fileName
  document.body.appendChild(link)
  link.click()
  document.body.removeChild(link)
  URL.revokeObjectURL(url)
}
