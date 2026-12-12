import { api } from './client'
import type { EmailValidationStageResult } from './emailValidation'
import type { EmailValidationRow } from './emailValidationJob'

// ---------------------------------------------------------------------------------------------
// Check a list and Validation status: the calls only those two tabs make. They live in their own
// module, away from the history's, so that the console's main bundle (which carries the history's
// calls for the Integrations page) does not grow with them: only the area's lazy chunk imports this.
// One job's status, its rows' shape and pause / resume / cancel are the import page's own
// (`emailValidationJob.ts`): a check is read through the same calls.
// ---------------------------------------------------------------------------------------------

/** A page of a job's rows; `next_after_id` is the `after_id` of the page after it. */
export interface EmailValidationRowsPage {
  rows: EmailValidationRow[]
  next_after_id: number
}

/** One workspace day of the roll-up. */
export interface EmailValidationDayTotals {
  day: string
  passed_safe: number
  passed_risky: number
  skipped_delivered: number
  rejected: number
  not_checked?: number
}

/** GET /api/emailValidation.totals: what was checked over the last days. */
export interface EmailValidationTotals {
  days: number
  /** safe + risky + skipped_delivered. */
  passed: number
  passed_safe: number
  passed_risky: number
  skipped_delivered: number
  /** Added without a mailbox check; its own number, never part of `passed`. A server that sends none means 0. */
  not_checked?: number
  /** Left alone because the address was already a contact. Never part of `passed` or `rejected`. A server that sends none means 0. */
  already_in_crm?: number
  /** Refused because the address is on the suppression list. Never part of `rejected`. A server that sends none means 0. */
  suppressed?: number
  rejected: number
  rejects_by_reason: Record<string, number>
  by_day: EmailValidationDayTotals[]
}

/** Body of POST /api/emailValidation.check: pasted addresses, or the text of an uploaded CSV. */
export interface CheckEmailListRequest {
  workspace_id: string
  name?: string
  emails?: string[]
  /** The text of a CSV: the first column of each line; a first line with no @ is a header. */
  csv?: string
  dry_run?: boolean
}

/**
 * Check a list: stages the addresses for the same checks as an upload and inserts nothing. With
 * `dry_run` it only answers how many are new, and stages nothing.
 */
export const checkEmailList = (req: CheckEmailListRequest): Promise<EmailValidationStageResult> =>
  api.post<EmailValidationStageResult>('/api/emailValidation.check', req)

/** A page of a job's rows in order; `states` narrows them to those row states, `results` to those results (safe, risky, delivered, not_checked). */
export const listEmailValidationJobRows = async (
  workspaceId: string,
  jobId: string,
  options: { afterId?: number; limit?: number; states?: string[]; results?: string[] } = {}
): Promise<EmailValidationRowsPage> => {
  const params = new URLSearchParams({ workspace_id: workspaceId, job_id: jobId })
  if (options.afterId) params.set('after_id', String(options.afterId))
  if (options.limit) params.set('limit', String(options.limit))
  if (options.states && options.states.length > 0) params.set('state', options.states.join(','))
  if (options.results && options.results.length > 0) params.set('result', options.results.join(','))
  const page = await api.get<Partial<EmailValidationRowsPage>>(`/api/emailValidation.jobRows?${params}`)
  return { rows: page.rows ?? [], next_after_id: page.next_after_id ?? 0 }
}

/** What was passed, rejected and not checked over the last days (30 unless told). */
export const getEmailValidationTotals = (workspaceId: string, days?: number): Promise<EmailValidationTotals> => {
  const params = new URLSearchParams({ workspace_id: workspaceId })
  if (days) params.set('days', String(days))
  return api.get<EmailValidationTotals>(`/api/emailValidation.totals?${params}`)
}
