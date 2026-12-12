import { api } from './client'
import type {
  EmailValidationJob,
  EmailValidationLastTest,
  EmailValidationStageResult
} from './emailValidation'

// ---------------------------------------------------------------------------------------------
// Check a list and Validation status: the calls only those two tabs make. They live in their own
// module, away from the history's, so that the console's main bundle (which carries the history's
// calls for the Integrations page) does not grow with them: only the area's lazy chunk imports this.
// The shapes are the server's (internal/domain/email_validation.go); a field it adds later is
// optional here until the server sends it.
// ---------------------------------------------------------------------------------------------

/**
 * What a row of a job says about its address. `outcome`, `result` and `reason_code` all read
 * `not_checked` for an address the checker cannot judge (its provider is one it cannot ask).
 */
export type EmailValidationRowOutcome = 'passed' | 'rejected' | 'cancelled' | 'pending' | 'not_checked'

/** One address of a job, as the rows and the live feed serve it. Only in an authenticated answer. */
export interface EmailValidationRow {
  id: number
  /** The row's place in the file. */
  row: number
  email: string
  state: string
  outcome: EmailValidationRowOutcome
  /** safe, risky or delivered for a pass; not_checked for an address that was not checked. */
  result?: string
  reason_code?: string
  /** The reason in words, from the server. */
  reason?: string
  /** The probe's sub-reasons, comma separated (catch_all, full_inbox, disabled, no_mx, role, disposable). */
  detail?: string
  /** The corrected address of a typo domain. */
  suggestion?: string
  stage?: 'rules' | 'probe'
  attempts?: number
  last_error?: string
  checked_at?: string
}

/** A page of a job's rows; `next_after_id` is the `after_id` of the page after it. */
export interface EmailValidationRowsPage {
  rows: EmailValidationRow[]
  next_after_id: number
}

/** The validator's part of a job poll. */
export interface EmailValidationValidatorSummary {
  configured: boolean
  on: boolean
  reachable?: boolean
  checked_at?: string
  last_error?: string
  last_test?: EmailValidationLastTest
  probes_today: number
  daily_capacity: number
  pace_per_minute: number
}

/** GET /api/emailValidation.job: the small status a page reads every few seconds. */
export interface EmailValidationJobStatus {
  job: EmailValidationJob
  validator: EmailValidationValidatorSummary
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

/** One job's counters, state and estimate: two key reads on the server, made to be polled. */
export const getEmailValidationJob = (
  workspaceId: string,
  jobId: string
): Promise<EmailValidationJobStatus> =>
  api.get<EmailValidationJobStatus>(
    `/api/emailValidation.job?${new URLSearchParams({ workspace_id: workspaceId, job_id: jobId })}`
  )

/** A page of a job's rows in order; `states` narrows them to those row states. */
export const listEmailValidationJobRows = async (
  workspaceId: string,
  jobId: string,
  options: { afterId?: number; limit?: number; states?: string[] } = {}
): Promise<EmailValidationRowsPage> => {
  const params = new URLSearchParams({ workspace_id: workspaceId, job_id: jobId })
  if (options.afterId) params.set('after_id', String(options.afterId))
  if (options.limit) params.set('limit', String(options.limit))
  if (options.states && options.states.length > 0) params.set('state', options.states.join(','))
  const page = await api.get<Partial<EmailValidationRowsPage>>(`/api/emailValidation.jobRows?${params}`)
  return { rows: page.rows ?? [], next_after_id: page.next_after_id ?? 0 }
}

/** What was passed, rejected and not checked over the last days (30 unless told). */
export const getEmailValidationTotals = (workspaceId: string, days?: number): Promise<EmailValidationTotals> => {
  const params = new URLSearchParams({ workspace_id: workspaceId })
  if (days) params.set('days', String(days))
  return api.get<EmailValidationTotals>(`/api/emailValidation.totals?${params}`)
}

/** Pause, resume or end a job. A job already ended answers 409. */
export const changeEmailValidationJob = (
  action: 'pause' | 'resume' | 'cancel',
  workspaceId: string,
  jobId: string
): Promise<{ success: boolean }> =>
  api.post<{ success: boolean }>(`/api/emailValidation.${action}Job`, {
    workspace_id: workspaceId,
    job_id: jobId
  })
