import type { EmailValidationDnsbl, EmailValidationJobCounts } from '../../services/api/emailValidation'
import type { EmailValidationRow } from '../../services/api/emailValidationChecks'

/** The groups the results table can be narrowed to. */
export type RowFilter = 'all' | 'passed' | 'rejected' | 'waiting' | 'cancelled'

/** The row states the server filters by for each group. An empty list is every row. */
export const FILTER_STATES: Record<RowFilter, string[]> = {
  all: [],
  passed: ['passed', 'approved'],
  rejected: ['rejected'],
  waiting: ['staged', 'waiting', 'retry'],
  cancelled: ['cancelled']
}

/** What a row of the results is, before any words are put to it. */
export type RowTone = 'passed' | 'delivered' | 'skipped' | 'rejected' | 'not_checked' | 'retry' | 'waiting' | 'cancelled'

/** Why the server left an address out without checking it. */
export type SkipReason = 'already_contact' | 'suppressed'

/**
 * The reason of a skipped row, from its reason code or, failing that, its reason, when it is one of
 * the two the server gives: the address is already a contact, or it must not be mailed (unsubscribed,
 * complained or bounced). Null for anything else.
 */
export function skipReason(row: Pick<EmailValidationRow, 'reason_code' | 'reason'>): SkipReason | null {
  for (const value of [row.reason_code, row.reason]) {
    const code = (value ?? '').trim().toLowerCase()
    if (code === 'already_contact' || code === 'suppressed') return code
  }
  return null
}

/**
 * Where one address stands. An address at a provider the validator cannot judge is its own thing
 * (never passed, never rejected); a pass is split into one that was probed and one that skipped
 * the probe because an earlier email to it was delivered.
 */
export function rowTone(
  row: Pick<EmailValidationRow, 'outcome' | 'result' | 'reason_code' | 'reason' | 'state'>
): RowTone {
  if (row.outcome === 'not_checked' || row.result === 'not_checked' || row.reason_code === 'not_checked') {
    return 'not_checked'
  }
  // A skipped row was left out: already a contact or not to be mailed (neutral), and only one with
  // neither reason is an address that was delivered to before.
  if (row.state === 'skipped') return skipReason(row) ? 'skipped' : 'delivered'
  switch (row.outcome) {
    case 'rejected':
      return 'rejected'
    case 'passed':
      return row.result === 'delivered' ? 'delivered' : 'passed'
    case 'cancelled':
      return 'cancelled'
    default:
      return row.state === 'retry' ? 'retry' : 'waiting'
  }
}

/** How a block list answered about the validator's server. "Can't tell" is never "not listed". */
export type BlocklistVerdict = 'listed' | 'not_listed' | 'cant_tell'

export function blocklistVerdict(list: Pick<EmailValidationDnsbl, 'listed' | 'cant_tell'>): BlocklistVerdict {
  // The server could not trust its own answer (the canary entry did not answer as listed): any
  // "listed" or "not listed" beside that flag is not something to show.
  if (list.cant_tell) return 'cant_tell'
  if (list.listed === true) return 'listed'
  if (list.listed === false) return 'not_listed'
  return 'cant_tell'
}

/**
 * How much of today's capacity has been used, as a whole percentage, or null when there is no
 * capacity to measure against (the validator is not set up or is switched off).
 */
export function capacityPercent(probesToday: number | undefined, capacity: number | undefined): number | null {
  if (typeof capacity !== 'number' || !Number.isFinite(capacity) || capacity <= 0) return null
  const used = Math.max(0, probesToday ?? 0)
  return Math.min(100, Math.round((used / capacity) * 100))
}

/** One coloured stretch of the bar over a check's counts. */
export interface BarSegment {
  key: 'passed' | 'delivered' | 'not_checked' | 'rejected'
  count: number
  /** Its share of the addresses, 0 to 100. */
  percent: number
}

/**
 * The stretches of the bar for a check: passed (safe and risky), already delivered, not checked,
 * rejected. A part with nothing in it has no stretch; a missing field is 0. Their shares never add
 * up to more than 100%: when the parts outgrow the total (counters read at different moments, or
 * a server that counts a person twice), the bar is shared out over the parts instead.
 */
export function barSegments(counts: EmailValidationJobCounts): BarSegment[] {
  const total = counts.total ?? 0
  if (total <= 0) return []
  const parts: Array<[BarSegment['key'], number]> = [
    ['passed', (counts.passed_safe ?? 0) + (counts.passed_risky ?? 0)],
    ['delivered', counts.skipped_delivered ?? 0],
    ['not_checked', counts.not_checked ?? 0],
    ['rejected', counts.rejected ?? 0]
  ]
  const shown = parts.filter(([, count]) => count > 0)
  const whole = Math.max(total, shown.reduce((sum, [, count]) => sum + count, 0))
  return shown.map(([key, count]) => ({ key, count, percent: (count / whole) * 100 }))
}

/** One line of the rejects by reason. */
export interface RejectLine {
  code: string
  count: number
  /** Its share of all the rejects listed, 0 to 100. */
  percent: number
}

/** The rejects by reason, most first; a reason with nothing in it is left out. */
export function rejectLines(rejects: Record<string, number> | undefined): RejectLine[] {
  const entries = Object.entries(rejects ?? {}).filter(([, count]) => typeof count === 'number' && count > 0)
  const sum = entries.reduce((total, [, count]) => total + count, 0)
  return entries
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .map(([code, count]) => ({ code, count, percent: sum > 0 ? (count / sum) * 100 : 0 }))
}

/** A reason code the page has no words for, made readable: "no_such_thing" -> "No such thing". */
export function humanizeCode(code: string): string {
  const text = code.replace(/[_-]+/g, ' ').trim()
  return text === '' ? text : text.charAt(0).toUpperCase() + text.slice(1)
}

/** True when a reason from the server is words, not a code it forgot to put into words. */
export function isWords(reason: string | undefined): reason is string {
  const text = (reason ?? '').trim()
  return text !== '' && !/^[a-z0-9_]+$/.test(text)
}

/** The figures of a check's summary, read from its counters. A missing field is 0. */
export interface CheckFigures {
  total: number
  /** Passed the probe: safe or risky. */
  passed: number
  safe: number
  risky: number
  /** Passed without a probe because an earlier email to the address was delivered. */
  delivered: number
  /** Not checked: the validator cannot judge the provider. Shown only above 0. */
  notChecked: number
  rejected: number
  /** Still to be decided: waiting for a check, or for its one retry. */
  waiting: number
  /** Decided: passed, rejected. */
  checked: number
  cancelled: number
}

export function checkFigures(counts: EmailValidationJobCounts): CheckFigures {
  const safe = counts.passed_safe ?? 0
  const risky = counts.passed_risky ?? 0
  return {
    total: counts.total ?? 0,
    passed: safe + risky,
    safe,
    risky,
    delivered: counts.skipped_delivered ?? 0,
    notChecked: counts.not_checked ?? 0,
    rejected: counts.rejected ?? 0,
    waiting: (counts.staged ?? 0) + (counts.unknown_retrying ?? 0),
    checked: counts.checked ?? safe + risky + (counts.skipped_delivered ?? 0) + (counts.rejected ?? 0),
    cancelled: counts.cancelled ?? 0
  }
}
