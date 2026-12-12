import { normalizeHeader } from './headerNames'

/** Why a person is left out of an import, in the order they are counted: the first that applies is the one counted. */
export const LEFT_OUT_REASONS = [
  'self_excluded',
  'under_18',
  'disabled',
  'fraud',
  'test_or_demo',
  'not_marketable'
] as const
export type LeftOutReason = (typeof LEFT_OUT_REASONS)[number]

/** True, false or neither, as a spreadsheet or a database export writes it: true / 1 / yes, false / 0 / no, any case, spaces ignored. */
function truth(cell: string): boolean | null {
  const word = cell.replace(/\s+/g, '').toLowerCase()
  if (word === 'true' || word === '1' || word === 'yes') return true
  if (word === 'false' || word === '0' || word === 'no') return false
  return null
}

const notFalse = (cell: string) => truth(cell) !== false
const notTrue = (cell: string) => truth(cell) !== true
/** A number under 18, or something that is no number; an empty cell stays in. */
const underEighteen = (cell: string) => {
  const text = cell.trim()
  if (text === '') return false
  return !/^-?\d+(\.\d+)?$/.test(text) || Number(text) < 18
}

/** The columns that decide who is left out (by their name as the page compares it), and what leaves a person out of each. */
const COLUMNS = new Map<string, { reason: LeftOutReason; leavesOut: (cell: string) => boolean }>([
  ['selfexcludedever', { reason: 'self_excluded', leavesOut: notFalse }],
  ['isselfexcluded', { reason: 'self_excluded', leavesOut: notFalse }],
  ['ageatdataend', { reason: 'under_18', leavesOut: underEighteen }],
  ['anydisabled', { reason: 'disabled', leavesOut: notFalse }],
  ['alldisabled', { reason: 'disabled', leavesOut: notFalse }],
  ['isflaggedforfraud', { reason: 'fraud', leavesOut: notFalse }],
  ['istestinguser', { reason: 'test_or_demo', leavesOut: notFalse }],
  ['isdemoaccount', { reason: 'test_or_demo', leavesOut: notFalse }],
  ['marketable', { reason: 'not_marketable', leavesOut: notTrue }]
])

/** A column that decides who is left out by a rule. */
export function isLeaveOutColumn(header: string): boolean {
  return COLUMNS.has(normalizeHeader(header))
}

/**
 * A column that is only used to leave people out (or, like the end date of a self-exclusion, belongs
 * with those): it is not offered in the matching, never matched, and no value of it is imported.
 */
export function isSafeguardColumn(header: string): boolean {
  return isLeaveOutColumn(header) || normalizeHeader(header) === 'selfexclusionenddate'
}

export interface LeaveOutResult {
  /** The people that are left, in their order. The same array when nobody is left out. */
  rows: string[][]
  /** How many people each reason left out; a person is counted once, at the first reason that applies. */
  counts: Record<LeftOutReason, number>
  /** All the people left out. */
  total: number
}

/**
 * The people a file must not import: who is not marketable, has excluded themselves, is under 18,
 * has a disabled account, is flagged for fraud, or is a test or demo account, read from the columns
 * of the file that say so. "Anything but" is the rule: for a flag anything but false (an empty cell
 * included) leaves a person out, for Marketable anything but true, for the age a number under 18 or
 * a value that is no number. A column with nothing in it for every person is ignored: the file does
 * not say. Pure: it reads the file and answers numbers and the people that are left, never who was
 * left out.
 */
export function leaveOut(headers: readonly string[], rows: string[][]): LeaveOutResult {
  const counts = Object.fromEntries(LEFT_OUT_REASONS.map((reason) => [reason, 0])) as Record<LeftOutReason, number>
  const checks: { index: number; reason: LeftOutReason; leavesOut: (cell: string) => boolean }[] = []
  headers.forEach((header, index) => {
    const column = COLUMNS.get(normalizeHeader(header))
    if (column && rows.some((row) => (row[index] ?? '').trim() !== '')) checks.push({ index, ...column })
  })
  if (checks.length === 0) return { rows, counts, total: 0 }
  checks.sort((a, b) => LEFT_OUT_REASONS.indexOf(a.reason) - LEFT_OUT_REASONS.indexOf(b.reason))

  const kept: string[][] = []
  for (const row of rows) {
    const found = checks.find((check) => check.leavesOut(row[check.index] ?? ''))
    if (found) counts[found.reason]++
    else kept.push(row)
  }
  return { rows: kept.length === rows.length ? rows : kept, counts, total: rows.length - kept.length }
}
