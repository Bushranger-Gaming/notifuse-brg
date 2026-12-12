import type { FailedEmailRow, ImportCounts } from './failedEmails'

// A CSV import runs in batches and can be stopped and resumed. This is what a resume has to
// know about the rows already processed so that the result screen still adds up with the file.
//
// The counts are numbers and are saved with the progress. The rejected rows are player
// addresses, so they are never saved: they live in memory for the page session only. A resume
// within the same page session therefore has every earlier rejected row; a resume from progress
// saved by an earlier page session has the counts but not the addresses, and says so.

// A failure shown in the error list of the result screen.
export interface ImportErrorDetail {
  line: number
  email: string
  error: string
  // What kind of failure it was (see FAILED_REASON in the import page); absent for one kept without it.
  code?: string
}

// Where the failed-emails file and the error list start, when they cannot cover the whole file.
export interface ResumeGap {
  // The row of the uploaded file (the header is row 1) from which the file and the list begin.
  fromFileRow: number
  // Rows not added before that row, rejected or failed: counted, but their addresses were not kept.
  unlisted: number
  // True when the counts themselves leave out the earlier rows (progress saved without them).
  countsMissing: boolean
}

// The state of an import after some batches: where the next batch starts, what the batches so
// far came to, and what is held of them. gap is null when everything from the first row is held.
export interface ProcessedPoint {
  fileName: string
  // Index of the first data row the next batch will process.
  upToRow: number
  counts: ImportCounts
  rejectedRows: FailedEmailRow[]
  errors: ImportErrorDetail[]
  gap: ResumeGap | null
}

// What a start at startRow begins with.
export interface CarriedOver {
  counts: ImportCounts
  rejectedRows: FailedEmailRow[]
  errors: ImportErrorDetail[]
  gap: ResumeGap | null
}

export const NO_COUNTS: ImportCounts = { imported: 0, rejected: 0, failed: 0 }

// The counts and rows a start at startRow of fileName begins with.
//
// A start at the first row begins empty. A resume at the row the held point reached carries the
// point on, gap included. A resume anywhere else (nothing held about the earlier rows) begins
// empty and says that the counts and the file start at the resume. fileRow is the row of the
// uploaded file that startRow is, for a file some rows were left out of.
export function carryOver(
  startRow: number,
  fileName: string,
  held: ProcessedPoint | null,
  fileRow: number = startRow + 2
): CarriedOver {
  if (startRow <= 0) {
    return { counts: { ...NO_COUNTS }, rejectedRows: [], errors: [], gap: null }
  }
  if (held && held.fileName === fileName && held.upToRow === startRow) {
    return {
      counts: { ...held.counts },
      rejectedRows: [...held.rejectedRows],
      errors: [...held.errors],
      gap: held.gap ? { ...held.gap } : null
    }
  }
  return {
    counts: { ...NO_COUNTS },
    rejectedRows: [],
    errors: [],
    gap: { fromFileRow: fileRow, unlisted: 0, countsMissing: true }
  }
}

// The progress as it is written to localStorage: numbers only, never an address.
export interface SavedCounts {
  successCount?: number
  failureCount?: number
  rejectedCount?: number
  // False when the counts leave out earlier rows (a resume that could not carry them).
  countsComplete?: boolean
}

// The point a resume from saved progress (an earlier page session) has to work with: the saved
// counts, and no rejected rows, so the file and the error list start at the resume. Progress saved
// before the counts were kept has no counts, and the result says that too.
export function pointFromSavedProgress(
  saved: SavedCounts,
  fileName: string,
  startRow: number,
  fileRow: number = startRow + 2
): ProcessedPoint {
  const hasCounts =
    typeof saved.successCount === 'number' &&
    typeof saved.failureCount === 'number' &&
    typeof saved.rejectedCount === 'number'
  const counts: ImportCounts = hasCounts
    ? {
        imported: saved.successCount as number,
        failed: saved.failureCount as number,
        rejected: saved.rejectedCount as number
      }
    : { ...NO_COUNTS }
  return {
    fileName,
    upToRow: startRow,
    counts,
    rejectedRows: [],
    errors: [],
    gap: {
      fromFileRow: fileRow,
      unlisted: counts.rejected + counts.failed,
      countsMissing: !hasCounts || saved.countsComplete !== true
    }
  }
}

// The point after a batch: the carried gap stays, and the rows held grow by the batch.
export function pointAfterBatch(
  fileName: string,
  upToRow: number,
  counts: ImportCounts,
  rejectedRows: FailedEmailRow[],
  errors: ImportErrorDetail[],
  gap: ResumeGap | null
): ProcessedPoint {
  return {
    fileName,
    upToRow,
    counts: { ...counts },
    rejectedRows: [...rejectedRows],
    errors: [...errors],
    gap: gap ? { ...gap } : null
  }
}

// What to write next to the progress: the counts, and whether they cover every earlier row.
export function savedCounts(counts: ImportCounts, gap: ResumeGap | null): SavedCounts {
  return {
    successCount: counts.imported,
    failureCount: counts.failed,
    rejectedCount: counts.rejected,
    countsComplete: !gap?.countsMissing
  }
}
