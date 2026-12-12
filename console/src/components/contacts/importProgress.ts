// The progress of an import without checks, as it is kept in the browser: one entry per workspace and
// file name, for 7 days, written after every batch. It holds numbers, names of columns, ids of lists
// and a fingerprint (a hash) of the file. Never an address.

/** Rows sent in one request. */
export const BATCH_SIZE = 100
/** How long after a batch that did not reach the server it is sent once more. */
export const RETRY_AFTER_MS = 3000
const KEEP_MS = 7 * 24 * 60 * 60 * 1000

export interface SavedProgress {
  fileName: string
  currentRow: number
  totalRows: number
  currentBatch: number
  totalBatches: number
  mappings: Record<string, string>
  selectedListIds: string[]
  timestamp: number
  // What the batches so far came to. A progress saved before these existed has none, and a resume says so.
  successCount?: number
  failureCount?: number
  rejectedCount?: number
  countsComplete?: boolean
  // Tells a later session that a file of the same name is the same file. A progress saved before it existed has none.
  fingerprint?: string
}

export function progressKey(workspaceId: string, fileName: string): string {
  return `csv_upload_progress_${workspaceId}_${fileName}`
}

/** The progress kept for a file of this name that something can be resumed from, or null. */
export function readProgress(workspaceId: string, fileName: string): SavedProgress | null {
  try {
    const text = localStorage.getItem(progressKey(workspaceId, fileName))
    if (!text) return null
    const saved: SavedProgress | null = JSON.parse(text)
    const valid =
      saved !== null &&
      saved.fileName === fileName &&
      typeof saved.currentRow === 'number' &&
      typeof saved.totalRows === 'number' &&
      typeof saved.currentBatch === 'number' &&
      typeof saved.totalBatches === 'number' &&
      typeof saved.mappings === 'object' &&
      saved.mappings !== null &&
      Array.isArray(saved.selectedListIds)
    if (!valid || !(Date.now() - saved.timestamp < KEEP_MS)) return null
    // Nothing processed, or everything: there is no row to go on from.
    return saved.currentRow > 0 && saved.currentRow < saved.totalRows ? saved : null
  } catch (error) {
    console.error('Error checking for saved progress:', error)
    return null
  }
}

export function writeProgress(workspaceId: string, progress: SavedProgress) {
  try {
    localStorage.setItem(progressKey(workspaceId, progress.fileName), JSON.stringify(progress))
  } catch (error) {
    // A full storage: the import goes on, only a later resume has an older row to start from.
    console.error('Error saving progress:', error)
  }
}

export function clearProgress(workspaceId: string, fileName: string) {
  try {
    localStorage.removeItem(progressKey(workspaceId, fileName))
  } catch (error) {
    console.error('Error clearing saved progress:', error)
  }
}
