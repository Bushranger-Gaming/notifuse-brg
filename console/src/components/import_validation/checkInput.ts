/**
 * The list a person wants checked: pasted addresses or a CSV file, read in the browser and sent
 * as text. The server reads the first column of each line, and takes a first line with no @ as a
 * header, so the page needs no column step.
 */
export interface CheckInput {
  /** Tells one input from another, so an answer about an earlier list is never used for this one. */
  id: number
  /** The file name; a label for a pasted list. */
  name: string
  source: 'paste' | 'upload'
  sizeBytes: number
  /** The text that goes to the server. */
  csv: string
}

/** Why a file cannot be checked, for the page to say what to do. */
export type CheckInputProblem =
  | { kind: 'empty'; name: string }
  | { kind: 'excel'; name: string }
  | { kind: 'not_csv'; name: string }
  /** A file over the limit, or (`paste`) a pasted list over it: refused before anything is sent. */
  | { kind: 'too_big'; name: string; paste?: boolean }
  /** `message` is the browser's own words; empty when the failure said none, and the page then says it itself. */
  | { kind: 'unreadable'; name: string; message: string }

/** The server takes a body of up to 32 MB; a file or a pasted list that cannot fit is refused before it is sent. */
export const MAX_FILE_BYTES = 30 * 1024 * 1024

let nextInputId = 1

const EXCEL_EXTENSIONS = ['.xlsx', '.xls', '.xlsm', '.ods']
const TEXT_EXTENSIONS = ['.csv', '.txt', '.tsv']

/** How the file name reads: a text file the page can use, an Excel or office sheet, or something else. */
export function fileKind(name: string, mime = ''): 'csv' | 'excel' | 'other' {
  const lower = name.toLowerCase()
  if (EXCEL_EXTENSIONS.some((extension) => lower.endsWith(extension))) return 'excel'
  if (TEXT_EXTENSIONS.some((extension) => lower.endsWith(extension))) return 'csv'
  if (mime === 'text/csv' || mime === 'text/plain') return 'csv'
  return 'other'
}

/** True when the text has a line with something on it. */
export function hasContent(text: string): boolean {
  return /\S/.test(text)
}

/** The text without a byte order mark, which would stay glued to the first address. */
export function stripBom(text: string): string {
  return text.charCodeAt(0) === 0xfeff ? text.slice(1) : text
}

/**
 * The input of a pasted list; null when nothing is on it, and the same too_big problem a file has when the list is
 * over the limit (a dry run of it would only come back as a server error).
 */
export function pastedInput(text: string, label: string): CheckInput | CheckInputProblem | null {
  if (!hasContent(text)) return null
  const sizeBytes = new Blob([text]).size
  if (sizeBytes > MAX_FILE_BYTES) return { kind: 'too_big', name: label, paste: true }
  return {
    id: nextInputId++,
    name: label,
    source: 'paste',
    sizeBytes,
    csv: stripBom(text)
  }
}

function readAsText(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(typeof reader.result === 'string' ? reader.result : '')
    reader.onerror = () => reject(reader.error ?? new Error(''))
    reader.readAsText(file)
  })
}

/** Reads a chosen file as text, or says why it cannot be used. */
export async function readCheckFile(file: File): Promise<CheckInput | CheckInputProblem> {
  const kind = fileKind(file.name, file.type)
  if (kind === 'excel') return { kind: 'excel', name: file.name }
  if (kind === 'other') return { kind: 'not_csv', name: file.name }
  if (file.size > MAX_FILE_BYTES) return { kind: 'too_big', name: file.name }
  try {
    const text = await readAsText(file)
    if (!hasContent(text)) return { kind: 'empty', name: file.name }
    return { id: nextInputId++, name: file.name, source: 'upload', sizeBytes: file.size, csv: stripBom(text) }
  } catch (failure) {
    return {
      kind: 'unreadable',
      name: file.name,
      // Only the browser's own words, if it gave any: the page says "This file could not be read" in the person's language.
      message: failure instanceof Error ? failure.message : ''
    }
  }
}

/** True for what readCheckFile returns when the file cannot be used. */
export function isProblem(result: CheckInput | CheckInputProblem): result is CheckInputProblem {
  return 'kind' in result
}

/** The file size the way a file chooser shows it. */
export function fileSizeText(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}
