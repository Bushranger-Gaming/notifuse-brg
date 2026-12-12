import type { ImportFile } from '../importFile'

/** What an import without checks runs on: the people that are left of the file, with the choices of the page. */
export interface UncheckedFile {
  fileName: string
  headers: string[]
  /** The rows to import. The rows of the people left out are not among them. */
  rows: string[][]
  /** The line of the uploaded file each of these rows is on (the header is line 1). */
  lines: number[]
  /** Contact field -> CSV column header. */
  mappings: Record<string, string>
  listIds: string[]
  /** Addresses pasted on the page, not a file: an earlier paste is never offered for a new one. */
  isPaste: boolean
  figures: FileFigures
}

export interface FileFigures {
  /** All the rows of the file, the people left out included. */
  fileRows: number
  /** Rows of people who must not be mailed, left out before anything is sent. */
  leftOut: number
  /** Rows with nothing in the email column: never sent. */
  noAddress: number
  /** Rows whose address is on an earlier row too. */
  repeated: number
}

/** The file as the import takes it. `rows` are rows of `file` (the same arrays), some of them left out. */
export function uncheckedFile(file: ImportFile, rows: string[][], mappings: Record<string, string>, listIds: string[]): UncheckedFile {
  // A pasted list has no header line of its own; a file may have none either.
  const firstLine = file.source === 'upload' && file.headerRowFound ? 2 : 1
  const kept = new Set(rows)
  const lines: number[] = []
  file.rows.forEach((row, index) => {
    if (kept.has(row)) lines.push(index + firstLine)
  })
  const email = file.headers.indexOf(mappings.email)
  const seen = new Set<string>()
  let noAddress = 0
  let repeated = 0
  for (const row of rows) {
    const address = (row[email] ?? '').trim().toLowerCase()
    if (address === '') noAddress++
    else if (seen.has(address)) repeated++
    else seen.add(address)
  }
  return {
    fileName: file.name,
    headers: file.headers,
    rows,
    lines,
    mappings,
    listIds,
    isPaste: file.source === 'paste',
    figures: { fileRows: file.rows.length, leftOut: file.rows.length - rows.length, noAddress, repeated }
  }
}
