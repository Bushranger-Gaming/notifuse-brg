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
  /** The people that are left, in their order (each with all their rows). The same array when nobody is left out. */
  rows: string[][]
  /** How many people each reason left out; a person is counted once, at the first reason that applies to any of their rows. */
  counts: Record<LeftOutReason, number>
  /** All the people left out. */
  total: number
  /** All the people of the file, counted the same way (counted for real only when somebody can be left out; else the rows). */
  everybody: number
}

/** The address of a row as it is compared: trimmed, in lower case. */
const normalAddress = (cell: string | undefined) => (cell ?? '').trim().toLowerCase()

/**
 * The people a file must not import: who is not marketable, has excluded themselves, is under 18,
 * has a disabled account, is flagged for fraud, or is a test or demo account, read from the columns
 * of the file that say so. "Anything but" is the rule: for a flag anything but false (an empty cell
 * included) leaves a person out, for Marketable anything but true, for the age a number under 18 or
 * a value that is no number. A column with nothing in it for every person is ignored: the file does
 * not say.
 *
 * It goes by person, not by row: rows with the same address (trimmed, in lower case) are one person,
 * in the column the person matched to Email and in the columns named EmailNormalized and Email, so
 * a person left out on one of their rows is left out on all of them, and is counted once, at the first
 * reason in the order among their rows. A row without an address is a person of its own. Pure: it
 * reads the file and answers numbers and the people that are left, never who was left out.
 */
export function leaveOut(headers: readonly string[], rows: string[][], emailHeaders: readonly string[] = []): LeaveOutResult {
  const counts = Object.fromEntries(LEFT_OUT_REASONS.map((reason) => [reason, 0])) as Record<LeftOutReason, number>
  const checks: { index: number; order: number; leavesOut: (cell: string) => boolean }[] = []
  const addressColumns: number[] = []
  headers.forEach((header, index) => {
    const name = normalizeHeader(header)
    if (emailHeaders.includes(header) || name === 'emailnormalized' || name === 'email') addressColumns.push(index)
    const column = COLUMNS.get(name)
    if (column && rows.some((row) => (row[index] ?? '').trim() !== '')) {
      checks.push({ index, order: LEFT_OUT_REASONS.indexOf(column.reason), leavesOut: column.leavesOut })
    }
  })
  if (checks.length === 0) return { rows, counts, total: 0, everybody: rows.length }

  // The people: rows that share an address are one.
  const person = Array.from(rows, (_, row) => row)
  const root = (row: number) => {
    while (person[row] !== row) row = person[row] = person[person[row]]
    return row
  }
  const owner = new Map<string, number>()
  rows.forEach((row, at) => {
    for (const column of addressColumns) {
      const address = normalAddress(row[column])
      if (address === '') continue
      const first = owner.get(address)
      if (first === undefined) owner.set(address, at)
      else person[root(at)] = root(first)
    }
  })

  // Each row's own first reason (in the order of the reasons), and for a person the first among their rows.
  const reasonOf = new Map<number, number>()
  rows.forEach((row, at) => {
    let own = Infinity
    for (const check of checks) if (check.order < own && check.leavesOut(row[check.index] ?? '')) own = check.order
    if (own === Infinity) return
    const who = root(at)
    reasonOf.set(who, Math.min(reasonOf.get(who) ?? own, own))
  })
  for (const order of reasonOf.values()) counts[LEFT_OUT_REASONS[order]]++
  const kept = rows.filter((_, at) => !reasonOf.has(root(at)))
  return {
    rows: kept.length === rows.length ? rows : kept,
    counts,
    total: reasonOf.size,
    everybody: new Set(rows.map((_, at) => root(at))).size
  }
}
