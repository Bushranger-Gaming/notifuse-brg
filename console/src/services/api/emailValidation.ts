import { api } from './client'

/** The probe's verdict for an address. */
export type EmailValidationStatus = 'safe' | 'risky' | 'invalid' | 'unknown'

/** Why a connection test did not reach a verdict, for the console to word. */
export type EmailValidationErrorCode =
  | 'access_rejected'
  | 'unreachable'
  | 'bad_endpoint'
  | 'http_status'
  | 'bad_answer'
  | 'busy'
  | 'not_configured'

/**
 * Body of POST /api/emailValidation.testConnection. Every field left out falls back to the
 * stored integration named by integration_id, so a form that has not been saved can be tested
 * and a stored secret never has to leave the server to be tested.
 */
export interface TestEmailValidationRequest {
  workspace_id: string
  integration_id?: string
  endpoint_url?: string
  access_client_id?: string
  access_client_secret?: string
}

/**
 * What Test connection found. A refused token, an unreachable endpoint and a verdict are all
 * a 200: the outcome is in the body, so a failed test is `reachable: false`, not a rejection.
 */
export interface TestEmailValidationResult {
  /** True when the probe answered a check with a verdict. */
  reachable: boolean
  /** The verdict for the test address; absent when the probe was not reached. */
  status?: EmailValidationStatus
  sub_reasons?: string[]
  /** The probe's own version. */
  reacher_version?: string
  /** Set when the probe was not reached. */
  error_code?: EmailValidationErrorCode
  /** The failure in plain words, e.g. "Access token rejected". */
  error?: string
  /** The status of an answer that was not a verdict. */
  http_status?: number
  duration_ms: number
  /** The fixed address that was checked: the operator's QA inbox, chosen by the server. */
  test_address: string
}

/** One probe of the server's fixed test address through the given (or stored) endpoint and token. */
export const testEmailValidationConnection = (
  req: TestEmailValidationRequest
): Promise<TestEmailValidationResult> =>
  api.post<TestEmailValidationResult>('/api/emailValidation.testConnection', req)

// ---- the verified (cold) upload ---------------------------------------------------------------------

/** What an upload does with an address that is already a contact of the workspace. */
export type ExistingContactsMode = 'skip' | 'update'

/** The provider groups the pace and the method are set for. */
export type EmailValidationGroup = 'gmail' | 'apple' | 'microsoft' | 'yahoo' | 'other'

/** Why a running job is not moving; absent when it is. */
export type EmailValidationWaitingReason =
  | 'checking_rules'
  | 'validator_off'
  | 'validator_unreachable'
  | 'daily_cap'
  | 'queued'
  | 'paused'
  /** zen.spamhaus.org lists the probe's IP: nothing new is asked while it does. */
  | 'probe_ip_listed'
  /** The last control check failed less than five minutes ago: nothing new is asked yet. */
  | 'control_inbox_failed'
  /** Everything left is Microsoft's and the Microsoft lane stopped itself: an owner starts it again. */
  | 'microsoft_stopped'
  /** Every address left waits for its time (a retry, or an answer the trust guard doubted). */
  | 'waiting_for_retry'

/**
 * The Microsoft (web) lane's brake, in the status and in a job's `validator`: it stops when more than
 * 3 of its last 30 checks got no answer, stays stopped until a workspace owner starts it again.
 */
export interface EmailValidationLaneStop {
  stopped: boolean
  since?: string
  /** Checks without an answer it stopped with, of `of` of the lane's last checks. */
  silent?: number
  of?: number
  /** For example "4 of the last 22 checks got no answer". */
  text?: string
  restarted_at?: string
  restarted_by?: string
  restart_reason?: string
}

/** Starts the Microsoft lane again (workspace owners only, never an API key; a reason of 10+ characters). */
export const restartMicrosoftLane = (workspaceId: string, reason: string): Promise<{ success: boolean }> =>
  api.post<{ success: boolean }>('/api/emailValidation.restartMicrosoftLane', {
    workspace_id: workspaceId,
    reason
  })

/** The progress of a job, in the words of the page. */
export interface EmailValidationCounts {
  total: number
  staged: number
  /** Decided: passed, not checked or rejected. */
  checked: number
  /** passed_safe + passed_risky + skipped_delivered; never includes not_checked. */
  passed: number
  passed_safe: number
  passed_risky: number
  skipped_delivered: number
  /** Added without a mailbox check (the provider's method is off). Part of inserted, never of passed. */
  not_checked: number
  rejected: number
  /** Refused because the address is on the suppression list; counted apart from rejected. */
  suppressed: number
  /** Left alone because the address was a contact already; not part of checked or passed. */
  already_in_crm: number
  unknown_retrying: number
  /** Decided to pass and waiting to be inserted. */
  approved: number
  cancelled: number
  /**
   * Passed and not-checked rows written to the contacts. For every job, at every stage:
   * total = inserted + rejected + already_in_crm + suppressed + cancelled + staged + unknown_retrying + approved.
   */
  inserted: number
}

/** The ETA of a job: only the addresses that need a mailbox check are in it. */
export interface EmailValidationEta {
  rows_ahead: number
  seconds_per_probe: number
  /** Checks a minute per provider group; 0 means the group is not asked. */
  pace_per_group: Partial<Record<EmailValidationGroup, number>>
  pending_by_group: Partial<Record<EmailValidationGroup, number>>
  /** Addresses that need no mailbox check, left out of every figure. */
  no_check: number
  groups: Partial<
    Record<EmailValidationGroup, { pending: number; pace_per_minute: number; finish_at?: string }>
  >
  /** Absent while the validator is down. */
  next_start_at?: string
  finish_at?: string
  cap_resets_at?: string
}

export interface EmailValidationJob {
  id: string
  kind: 'upload' | 'check'
  name: string
  state: 'running' | 'paused' | 'cancelled' | 'finished'
  waiting_reason?: EmailValidationWaitingReason
  /** Every list a passed contact is subscribed to: all of them or none. */
  list_ids: string[]
  existing_contacts?: ExistingContactsMode
  created_at: string
  finished_at?: string
  counts: EmailValidationCounts
  rejects: Record<string, number>
  eta?: EmailValidationEta
}

/** The answer of a stage (the `verified` of contacts.import) or of a dry run. */
export interface EmailValidationStageResult {
  dry_run: boolean
  /** Empty for a dry run, and when every address was already in a job. */
  job_id?: string
  content_hash: string
  total_rows: number
  /** Staged to be checked (or would be). */
  new_rows: number
  already_in_job: number
  /** Left alone because they are contacts already (existing_contacts "skip"). */
  already_in_crm: number
  /** Refused because they are on the suppression list. */
  suppressed: number
  duplicates_in_file: number
  unusable: number
  same_file_job?: { id: string; name: string; state: string; created_at: string }
  job?: EmailValidationJob
}
