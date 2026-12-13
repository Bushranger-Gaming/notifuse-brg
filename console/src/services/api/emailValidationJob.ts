import { api } from './client'
import type {
  EmailValidationJob,
  EmailValidationLastTest
} from './emailValidation'

// ---------------------------------------------------------------------------------------------
// One import: the status a page polls, the live feed and the three actions. The shapes are the
// server's (internal/domain/email_validation.go). Kept apart from emailValidation.ts, which the
// other pages of the area also extend.
// ---------------------------------------------------------------------------------------------

/** What became of an address of a job. */
/**
 * The words the server puts on a row. A row left alone has one of its own ("already in CRM", "suppressed"; the row's
 * state is `skipped`). An address added without a check is "added, not checked" in an upload and "not checked" in a
 * check, which adds nobody.
 */
export type EmailValidationRowOutcome =
  | 'passed'
  | 'rejected'
  | 'cancelled'
  | 'pending'
  | 'already in CRM'
  | 'suppressed'
  | 'added, not checked'
  | 'not checked'

/** How an address that passed passed: the probe said safe, risky, or an earlier email was delivered. */
export type EmailValidationRowResult = 'safe' | 'risky' | 'delivered' | 'not_checked' | (string & {})

/**
 * One address of a job as the server serves it: only through the feed, the rows page and the
 * report, all behind a sign-in. The only place the console shows one is the live feed.
 */
export interface EmailValidationRow {
  id: number
  row: number
  email: string
  /** staged, waiting, retry, approved, passed, rejected or cancelled. */
  state: string
  outcome: EmailValidationRowOutcome
  result?: EmailValidationRowResult
  reason_code?: string
  /** The reason in the server's words. */
  reason?: string
  /** The probe's sub-reasons, comma separated. */
  detail?: string
  /** The corrected address of a typo. */
  suggestion?: string
  stage?: 'rules' | 'probe' | (string & {})
  /** gmail, apple, microsoft, yahoo or other. */
  provider_group?: string
  attempts?: number
  last_error?: string
  checked_at?: string
  /** When a row in state retry is asked again (its retry time): the second check of a person Microsoft's mail server said does not exist is due then. */
  asked_again_at?: string
}

/**
 * One window of the Microsoft lane's stop: its checks without an answer among its last `of` (at most 30), since
 * the lane was last started, and the limit that stops it (more than `max` without an answer).
 */
export interface EmailValidationLaneWindow {
  silent: number
  of: number
  max: number
}

/**
 * The Microsoft checks' brake, in the status and in a job's `validator`. Two windows are counted apart and either
 * one stops the whole lane, which rests and goes on by itself, or when a workspace owner starts it before that: window A is every
 * Microsoft domain except outlook.com, window B is outlook.com alone. Absent while the lane never stopped.
 */
export interface EmailValidationLaneStop {
  stopped: boolean
  since?: string
  /** When the stopped checks go on by themselves, and the length of that rest; set while they are stopped. */
  resumes_at?: string
  rest_hours?: number
  /** People asked a second time after a check without an answer, and how many got one then. */
  second_tries?: { asked: number; answered: number }
  /** The count of the window that stopped it ("6 of the last 25"), the same as that window's own. */
  silent?: number
  of?: number
  /** The server's sentence, in English only ("6 of the last 25 checks got no answer"); the page words it itself. */
  text?: string
  window_a?: EmailValidationLaneWindow
  window_b?: EmailValidationLaneWindow
  /** The window that stopped the lane, set while it is stopped. A name the page does not know reads as no window. */
  stopped_by?: 'window_a' | 'window_b' | (string & {})
  restarted_at?: string
  /** The owner's email, the user id of an account with none, or "automatic": by itself after its rest. */
  restarted_by?: string
  restart_reason?: string
  /**
   * Mail-server lane only, and only when more than 0: how many people were rejected as invalid, every one of them on a second
   * confirmation, in the 12 hours before the last spell of refusals was proven. Their refusals may have been the spell's, so
   * somebody looks at them. A stop of another kind makes it absent. No address is in it.
   */
  rejected_before?: number
}

/**
 * One provider whose answers are not trusted for now: too many of its last answers said invalid, so those
 * addresses are asked again later and nobody is rejected on them alone.
 */
export interface EmailValidationBrake {
  /** gmail, apple, microsoft, yahoo or other. */
  provider_group: string
  invalid: number
  of: number
  since?: string
}

/** The part of the validator's status a job poll carries. */
export interface EmailValidationValidatorSummary {
  configured: boolean
  on: boolean
  /** The cached answer of the reachability call; absent when it was never asked. */
  reachable?: boolean
  checked_at?: string
  /** The last failure of a probe or of the reachability call, in words, with no address. */
  last_error?: string
  last_test?: EmailValidationLastTest
  /** Why the worker stopped asking on purpose (an answer came by a method that was not chosen); a successful Test connection clears it. */
  blocked?: string
  /** The probes started today (the workspace's day), across every import and check. */
  probes_today: number
  /** The workspace's daily cap on checks; null (or absent) when it has none. */
  daily_cap?: number | null
  daily_capacity: number
  pace_per_minute: number
  /** Why nothing new is asked though the validator is on; the job's `waiting_reason` says the same. */
  hold?: 'probe_ip_listed' | 'control_inbox_failed' | (string & {})
  /** When the validator's own test address is tried again (`control_inbox_failed` only). */
  hold_until?: string
  /** The stop of the checks through Microsoft's web page; absent while they never stopped. */
  microsoft_lane?: EmailValidationLaneStop
  /** The stop of the checks at Microsoft's mail server; absent while they never stopped and from a server that does not know that way. */
  microsoft_mail_lane?: EmailValidationLaneStop
  /** The providers whose answers are not trusted for now; empty or absent when there are none. */
  brakes?: EmailValidationBrake[] | null
}

/** GET /api/emailValidation.job: small, read from counters, meant to be polled. */
export interface EmailValidationJobStatus {
  job: EmailValidationJob
  validator: EmailValidationValidatorSummary
}

export const getEmailValidationJob = (
  workspaceId: string,
  jobId: string
): Promise<EmailValidationJobStatus> =>
  api.get<EmailValidationJobStatus>(
    `/api/emailValidation.job?${new URLSearchParams({ workspace_id: workspaceId, job_id: jobId })}`
  )

/** The last 50 decisions of a job that is running or paused, newest first. Empty once it ended. */
export const getEmailValidationFeed = async (
  workspaceId: string,
  jobId: string
): Promise<EmailValidationRow[]> => {
  const answer = await api.get<{ feed: EmailValidationRow[] | null }>(
    `/api/emailValidation.feed?${new URLSearchParams({ workspace_id: workspaceId, job_id: jobId })}`
  )
  return answer.feed ?? []
}

export type EmailValidationJobAction = 'pause' | 'resume' | 'cancel'

/** Pause a running job, resume a paused one, or end one. The server answers 409 when the state does not fit. */
export const actOnEmailValidationJob = (
  action: EmailValidationJobAction,
  workspaceId: string,
  jobId: string
): Promise<{ success: boolean }> =>
  api.post<{ success: boolean }>(`/api/emailValidation.${action}Job`, {
    workspace_id: workspaceId,
    job_id: jobId
  })

/**
 * Starts one way of the Microsoft checks again: `web` (Microsoft's web page) or `ms_mail` (its mail server). The way is
 * always named, because the server starts every stopped one when it is left out. Workspace owners only, never an API
 * key; the reason is at least 10 characters.
 */
export const restartEmailValidationMicrosoftLane = (
  workspaceId: string,
  lane: 'web' | 'ms_mail',
  reason: string
): Promise<{ success: boolean }> =>
  api.post<{ success: boolean }>('/api/emailValidation.restartMicrosoftLane', {
    workspace_id: workspaceId,
    lane,
    reason
  })
