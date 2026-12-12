import Papa from 'papaparse'
import type { ContactFieldOption } from '../contacts/useContactFields'
import { normalizeHeader } from './headerNames'
import { isSafeguardColumn } from './leaveOut'

/** A file (or pasted list) read on the page, ready to be matched to contact fields. */
export interface ImportFile {
  /** Tells one read from another, so an answer about an earlier file is never used for this one. */
  id: number
  /** The file name; a label for a pasted list. */
  name: string
  source: 'upload' | 'paste'
  sizeBytes: number
  /** One name per column. A file with no header row gets "Column 1", "Column 2"... */
  headers: string[]
  /** Every data row, the header row not included. */
  rows: string[][]
  headerRowFound: boolean
}

/** Why a file cannot be imported, for the page to say what to do. */
export type FileProblem =
  | { kind: 'empty'; name: string }
  | { kind: 'excel'; name: string }
  | { kind: 'not_csv'; name: string }
  | { kind: 'unreadable'; name: string; message: string }

let nextFileId = 1

const EXCEL_EXTENSIONS = ['.xlsx', '.xls', '.xlsm', '.ods']

/** How the file name reads: a CSV, an Excel or office sheet, or something else. */
export function fileKind(name: string, mime = ''): 'csv' | 'excel' | 'other' {
  const lower = name.toLowerCase()
  if (EXCEL_EXTENSIONS.some((ext) => lower.endsWith(ext))) return 'excel'
  if (lower.endsWith('.csv') || lower.endsWith('.txt') || lower.endsWith('.tsv')) return 'csv'
  if (mime === 'text/csv' || mime === 'text/plain') return 'csv'
  return 'other'
}

/** The first row is a header unless one of its cells is an address. */
export function hasHeaderRow(firstRow: string[]): boolean {
  return !firstRow.some((cell) => cell.includes('@'))
}

/** Builds the file from parsed rows (the first of which may be the header). Null when there is nothing in it. */
export function buildImportFile(
  rawRows: string[][],
  info: { name: string; source: 'upload' | 'paste'; sizeBytes: number }
): ImportFile | null {
  const rows = rawRows.filter((row) => row.some((cell) => cell.trim() !== ''))
  if (rows.length === 0) return null
  const header = hasHeaderRow(rows[0])
  const width = rows.reduce((max, row) => Math.max(max, row.length), 0)
  const headers = header
    ? rows[0].map((cell, index) => cell.trim() || `Column ${index + 1}`)
    : Array.from({ length: width }, (_, index) => `Column ${index + 1}`)
  // A header named twice cannot be told apart in a match, so the repeats are numbered.
  const seen = new Map<string, number>()
  const unique = headers.map((name) => {
    const count = (seen.get(name) ?? 0) + 1
    seen.set(name, count)
    return count === 1 ? name : `${name} (${count})`
  })
  return {
    id: nextFileId++,
    name: info.name,
    source: info.source,
    sizeBytes: info.sizeBytes,
    headers: unique,
    rows: header ? rows.slice(1) : rows,
    headerRowFound: header
  }
}

/** Reads a CSV file in the browser, as the import drawer does. */
export function parseCsvFile(file: File): Promise<ImportFile | FileProblem> {
  const kind = fileKind(file.name, file.type)
  if (kind === 'excel') return Promise.resolve({ kind: 'excel', name: file.name })
  if (kind === 'other') return Promise.resolve({ kind: 'not_csv', name: file.name })
  return new Promise((resolve) => {
    Papa.parse<string[]>(file, {
      header: false,
      skipEmptyLines: true,
      complete: (results) => {
        const built = buildImportFile(results.data, {
          name: file.name,
          source: 'upload',
          sizeBytes: file.size
        })
        resolve(built ?? { kind: 'empty', name: file.name })
      },
      error: (error: Error) => resolve({ kind: 'unreadable', name: file.name, message: error.message })
    })
  })
}

/**
 * The words that name an email column, in a pasted list or a file: what autoMapColumns takes for
 * the email field (its key or label) and the common ways of writing it.
 */
const EMAIL_COLUMN_WORDS: ReadonlySet<string> = new Set([
  'email',
  'emails',
  'e-mail',
  'e-mails',
  'email address',
  'email addresses',
  'e-mail address',
  'e-mail addresses',
  'email_address',
  'emailaddress',
  'mail'
])

/** True when the text is a word that names an email column rather than something a person typed as an address. */
export function isEmailColumnWord(text: string): boolean {
  return EMAIL_COLUMN_WORDS.has(text.trim().toLowerCase())
}

/**
 * Reads pasted addresses: one per line, or the first cell of each line. The first line is a header
 * only when it is a word that names an email column ("email", "E-mail address"); anything else is an
 * address, a mistyped one included, so it stays in the list and the server rejects it with a reason
 * instead of the line vanishing without a word.
 */
export function parsePastedAddresses(text: string, name: string): ImportFile | null {
  const rows = text
    .split(/\r?\n/)
    .map((line) => line.split(/[,;\t]/)[0].trim())
    .filter((cell) => cell !== '')
    .map((cell) => [cell])
  if (rows.length === 0) return null
  const addresses = isEmailColumnWord(rows[0][0]) ? rows.slice(1) : rows
  if (addresses.length === 0) return null
  return buildImportFile([['email'], ...addresses], { name, source: 'paste', sizeBytes: new Blob([text]).size })
}

/** The file size the way a file chooser shows it. */
export function formatFileSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

/**
 * Other names for a contact field, as a file writes them, in the order they win: an export that holds
 * both "EmailNormalized" and "Email" fills the email field from the first, and a "CountryCode" beats a
 * column "Country" that holds full names. The field's own key and label come after these.
 */
const ALIASES: Record<string, string[]> = {
  email: ['emailnormalized', 'email'],
  last_name: ['lastname', 'surname'],
  phone: ['phone', 'phonenumber', 'mobile'],
  country: ['countrycode', 'country'],
  postcode: ['postcode', 'zip']
}

/** The archive's fields have no fixed key: a workspace labels them ("Archive brand"), and the label is what finds them. */
const ALIASES_BY_LABEL: Record<string, string[]> = {
  archivebrand: ['brands', 'primarybrand'],
  archivedeposits: ['deposits'],
  archivedepositcount: ['depositcount']
}

/** Never matched by themselves, whatever a field is labelled: personal data, balances, ids, and what only leaves people out. */
const NEVER_MATCHED: ReadonlySet<string> = new Set([
  'dateofbirth',
  'dob',
  'age',
  'ageatdataend',
  'gender',
  'balance',
  'balanceatdataend',
  'paymentmethods',
  'rrpaymentmethods',
  'tppaymentmethods',
  'userid',
  'rruserid',
  'tpuserid',
  'accountid',
  'accounts',
  'rraccounts',
  'tpaccounts'
])

/** The columns the page never matches by itself. */
function neverMatched(normal: string, header: string): boolean {
  return NEVER_MATCHED.has(normal) || isSafeguardColumn(header)
}

/**
 * Matches the columns of a file to contact fields: a column named like a field, like its label or
 * like one of the other names a file gives it goes to that field; failing an email match, the column
 * whose first values are addresses does. Names are compared without capitals, spaces, underscores,
 * hyphens, dots and a unit in brackets at the end. Each field takes one column, and each column one
 * field.
 */
export function autoMapColumns(
  file: Pick<ImportFile, 'headers' | 'rows'>,
  fields: ReadonlyArray<ContactFieldOption>
): Record<string, string> {
  const mappings: Record<string, string> = {}
  const taken = new Set<string>()
  const normals = file.headers.map(normalizeHeader)
  for (const field of fields) {
    const labelName = normalizeHeader(field.label)
    const names = [...(ALIASES[field.key] ?? ALIASES_BY_LABEL[labelName] ?? []), normalizeHeader(field.key), labelName]
    for (const name of names) {
      if (name === '') continue
      const index = normals.findIndex(
        (normal, at) => normal === name && !taken.has(file.headers[at]) && !neverMatched(normal, file.headers[at])
      )
      if (index >= 0) {
        mappings[field.key] = file.headers[index]
        taken.add(file.headers[index])
        break
      }
    }
  }
  if (!mappings.email) {
    const column = findEmailColumn(file, taken)
    if (column) mappings.email = column
  }
  return mappings
}

/** The first column that is not taken whose first values are mostly addresses, or null. */
export function findEmailColumn(
  file: Pick<ImportFile, 'headers' | 'rows'>,
  taken: ReadonlySet<string> = new Set()
): string | null {
  const sample = file.rows.slice(0, 25)
  for (let index = 0; index < file.headers.length; index++) {
    if (taken.has(file.headers[index])) continue
    const values = sample.map((row) => (row[index] ?? '').trim()).filter((value) => value !== '')
    if (values.length === 0) continue
    const addresses = values.filter((value) => /^[^\s@]+@[^\s@]+$/.test(value)).length
    if (addresses / values.length >= 0.5) return file.headers[index]
  }
  return null
}

/** The first non-empty values of a column, for the match preview. */
export function firstValues(file: Pick<ImportFile, 'headers' | 'rows'>, header: string, count = 2): string[] {
  const index = file.headers.indexOf(header)
  if (index < 0) return []
  const values: string[] = []
  for (const row of file.rows) {
    const value = (row[index] ?? '').trim()
    if (value !== '') values.push(value)
    if (values.length >= count) break
  }
  return values
}

/** The addresses of a file through its email column, as the dry run needs them. */
export function addressesOf(file: Pick<ImportFile, 'headers' | 'rows'>, emailColumn: string): string[] {
  const index = file.headers.indexOf(emailColumn)
  if (index < 0) return []
  const addresses: string[] = []
  for (const row of file.rows) {
    const value = (row[index] ?? '').trim()
    if (value !== '') addresses.push(value)
  }
  return addresses
}
