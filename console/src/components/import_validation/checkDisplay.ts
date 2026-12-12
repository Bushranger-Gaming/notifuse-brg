import type { EmailValidationDnsbl } from '../../services/api/emailValidation'

// What a check shares with the page of an import (the figures, the bar, the estimate, the rejects, the tone
// and the words of a row) is read from `job/jobPage.ts`, `job/reasons.ts` and `job/LiveFeed.tsx`. What is
// here is only what a check alone has: the groups of its results and the validator's status page.

/** The groups the results table can be narrowed to. */
export type RowFilter = 'all' | 'passed' | 'notChecked' | 'rejected' | 'leftAlone' | 'waiting' | 'cancelled'

/** The row states the server filters by for each group. An empty list is every row. */
export const FILTER_STATES: Record<RowFilter, string[]> = {
  all: [],
  passed: ['passed'],
  // The server keeps a not-checked address as passed: it is told apart by its result.
  notChecked: [],
  rejected: ['rejected'],
  // Addresses the server left alone without checking: already contacts, or on the suppression list.
  leftAlone: ['skipped'],
  waiting: ['staged', 'waiting', 'retry'],
  cancelled: ['cancelled']
}

/** The results the server filters by, besides the states: a passed row is passed by a probe or an earlier delivery, a not-checked one by neither. */
export const FILTER_RESULTS: Partial<Record<RowFilter, string[]>> = {
  passed: ['safe', 'risky', 'delivered'],
  notChecked: ['not_checked']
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

/** True when a reason from the server is words, not a code it forgot to put into words. */
export function isWords(reason: string | undefined): reason is string {
  const text = (reason ?? '').trim()
  return text !== '' && !/^[a-z0-9_]+$/.test(text)
}
