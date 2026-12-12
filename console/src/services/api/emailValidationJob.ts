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
/** The words the server puts on a row: the contract lists passed, rejected, skipped, cancelled and pending; it answers "already in CRM", "suppressed" and "added, not checked" too. */
export type EmailValidationRowOutcome =
  | 'passed'
  | 'rejected'
  | 'cancelled'
  | 'pending'
  | 'skipped'
  | 'already in CRM'
  | 'suppressed'
  | 'added, not checked'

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
  attempts?: number
  last_error?: string
  checked_at?: string
}

/** What one group of Microsoft domains is counted by: its checks without an answer, of its last ones, against its limit. */
export interface EmailValidationLaneCount {
  silent: number
  of: number
  /** The most checks without an answer the group may have among its last ones; one more stops the checks. */
  max?: number
}

/**
 * The Microsoft checks' brake, in the status and in a job's `validator`. They stop themselves when too many of
 * a group's last 30 checks got no answer, and stay stopped until a workspace owner starts them again. Absent
 * while they never stopped.
 *
 * Two groups are counted apart: outlook.com alone, and every other Microsoft domain. The field names of the two
 * counts and of the one that stopped the checks are the page's assumption until the server names them; every
 * read of them is in `microsoftLane.ts`, which is the one file to change.
 */
export interface EmailValidationLaneStop {
  stopped: boolean
  since?: string
  /** Checks without an answer it stopped with, out of `of` of the lane's last checks (the round before the two groups). */
  silent?: number
  of?: number
  max?: number
  /** The group that stopped the checks: outlook.com, or the other Microsoft domains. */
  stopped_by?: string
  outlook?: EmailValidationLaneCount
  others?: EmailValidationLaneCount
  /** The server's sentence, in English only ("4 of the last 22 checks got no answer"); the page words it itself. */
  text?: string
  restarted_at?: string
  /** The owner's email, or the user id of an account with none. */
  restarted_by?: string
  restart_reason?: string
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
  microsoft_lane?: EmailValidationLaneStop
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

/** Starts the Microsoft checks again. Workspace owners only, never an API key; the reason is at least 10 characters. */
export const restartEmailValidationMicrosoftLane = (
  workspaceId: string,
  reason: string
): Promise<{ success: boolean }> =>
  api.post<{ success: boolean }>('/api/emailValidation.restartMicrosoftLane', {
    workspace_id: workspaceId,
    reason
  })
