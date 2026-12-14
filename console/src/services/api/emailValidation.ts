import { api } from './client'
import type { EmailValidationBrake, EmailValidationLaneStop } from './emailValidationJob'

/**
 * Whether Microsoft's special reply still counts as "this mailbox exists". Distrusted when an invented address got the
 * same reply; trusted again once the switches are saved off and back on. Unconfirmed when the test with an invented address
 * got no good answer again after the checks' rest: the reply is read as an unknown until a test is good (it ends by
 * itself, or at once with a good test, a pause or a start by hand). `text` is the server's, written for developers.
 */
export interface EmailValidationSpecialAnswer {
  state: 'ok' | 'distrusted' | 'unconfirmed'
  since?: string
  text?: string
}

/**
 * How a "safe" at hotmail.com, hotmail.fr and hotmail.nl is read while the test with an invented address at hotmail.com
 * stays bad after the checks' rest: the person passes as "accepts all", at most 50 people a day. Absent otherwise. `text` is the
 * server's, written for developers.
 */
export interface EmailValidationHotmailAnswer {
  state: 'unconfirmed'
  since?: string
  text?: string
}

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
  /**
   * The checker server of the list the test is for; 0 and 1 are the first. A successful test of a
   * server clears the fault that blocked it, so a saved server other than the first names it.
   */
  server_id?: number
  /** A server not saved yet: the result must not be noted on server 1, so the flag always goes with it. */
  new_server?: boolean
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

// ---------------------------------------------------------------------------------------------
// Verified uploads: the jobs, the validator's status and the stage (dry run) of a cold import.
// The shapes are the server's (internal/domain/email_validation.go); a field it adds later is
// optional here until the server sends it.
// ---------------------------------------------------------------------------------------------

export type EmailValidationJobState = 'running' | 'paused' | 'cancelled' | 'finished'

/** Why a running job is not moving. A reason the console does not know is shown as plain waiting. */
export type EmailValidationWaitingReason =
  | 'validator_off'
  | 'validator_unreachable'
  | 'daily_cap'
  | 'queued'
  | 'paused'
  // The free rules are still running: normal progress, not a problem.
  | 'checking_rules'
  // The validator's server is on a block list: nothing new is asked while it is.
  | 'probe_ip_listed'
  // The validator failed our own test address a few minutes ago: nothing new is asked yet.
  | 'control_inbox_failed'
  // Everything left is Microsoft's and the Microsoft checks stopped themselves: an owner starts them again.
  | 'microsoft_stopped'
  // Everything left belongs to providers an owner paused: their people wait, decided by nothing, until it is set back.
  | 'provider_paused'
  // Every address left waits for its time (a second try, or an answer that was doubted).
  | 'waiting_for_retry'
  // Every checker server that is on rests, or is asked one question again, because its port 25 stalled: nothing is asked until the first is tried again.
  | 'port_25_stalls'
  | (string & {})

export interface EmailValidationJobCounts {
  /** The rows staged in the job. */
  total: number
  /** Waiting for a check (the rules or a probe slot), unknown retries not included. */
  staged: number
  /** Decided: passed or rejected. */
  checked: number
  /** safe + risky + skipped_delivered. */
  passed: number
  passed_safe: number
  passed_risky: number
  /** Passed without a probe because an earlier email to the address was delivered. */
  skipped_delivered: number
  rejected: number
  /** The probe could not tell once; waiting for the one retry. */
  unknown_retrying: number
  /** Left undecided by a cancelled job. */
  cancelled: number
  /** Passed rows already written to the contacts. */
  inserted: number
  /**
   * Added without a mailbox check because the checker cannot judge the provider (Yahoo, today).
   * Counted inside `inserted`, never inside `passed`. A server that does not send it yet means 0.
   */
  not_checked?: number
  /**
   * People who were already in the CRM and were left alone (the default): not checked, not changed,
   * not added. A server that does not send it yet means 0.
   */
  already_in_crm?: number
  /** People refused before any check because they are suppressed. A server that does not send it yet means 0. */
  suppressed?: number
  /**
   * Decided to pass and not inserted yet: inside the passed counters, never inside `inserted`. A running
   * import has some; a finished one has none. A server that does not send it yet means 0.
   */
  approved?: number
}

/** One way Microsoft people are asked, as the server counts it for a job (`microsoft_lanes` of the estimate). */
export interface EmailValidationEtaLane {
  /** The job's people still to check this way. */
  pending: number
  /** Checks a minute; 0 when this way asks nobody. */
  pace_per_minute: number
  /** Only when this way is asked less than once a minute. */
  seconds_between_checks?: number
  /** Absent while this way is stopped or asks nobody. */
  finish_at?: string
}

export interface EmailValidationJobEta {
  /** The addresses of earlier jobs that are probed first. */
  rows_ahead: number
  seconds_per_probe: number
  /** When the job's next probe can start; absent or null when nothing waits for one or the validator cannot run. */
  next_start_at?: string | null
  /** When the last probe of the job is expected to start; absent or null while the validator is down. */
  finish_at?: string | null
  /** The next workspace-timezone midnight, when the daily count starts again. */
  cap_resets_at?: string | null
  /** This job's addresses still to ask, per provider group (gmail, apple, microsoft, yahoo, other). */
  pending_by_group?: Record<string, number>
  /** Checks a minute per provider group; 0 means the group is not asked, and a group asked less than once a minute shows 1. */
  pace_per_group?: Record<string, number>
  /** The groups asked less than once a minute, with the seconds between two checks (microsoft: 180). Only slow groups are in it. */
  seconds_between_checks?: Record<string, number>
  /** Addresses that need no mailbox check (their provider's method is off), left out of every figure. */
  no_check?: number
  /** This job's addresses still to decide at a provider an owner paused, per group; they wait, and no time covers them. */
  paused_by_group?: Record<string, number>
  /** Each provider group's own part. */
  groups?: Record<string, { pending: number; pace_per_minute: number; finish_at?: string }>
  /**
   * Microsoft people still to check, by the way they are asked: `ms_mail` (Microsoft's mail server) and `web`
   * (Microsoft's web page). Absent from an older server, while Microsoft is paused (its people are then in
   * `paused_by_group`), when its method is off and when no Microsoft person is left. With both ways in use,
   * `pace_per_group.microsoft` is the web way's only and the group's end is the later of the two. The server may
   * name another way (for example `port25`, Microsoft asked by plain SMTP): the console has no name for it.
   */
  microsoft_by_lane?: Record<string, number | undefined>
  /**
   * The same by way, with each way's own pace and end; the newest server only. It has a key for each way that has
   * undecided people of the job, also when only one way is in use; absent in the same cases as `microsoft_by_lane`.
   * The names the console knows are `ms_mail` and `web`; any other name is a way it has no name for.
   */
  microsoft_lanes?: Record<string, EmailValidationEtaLane | undefined>
}

export interface EmailValidationJob {
  id: string
  kind: 'upload' | 'check'
  name: string
  content_hash?: string
  list_ids: string[]
  state: EmailValidationJobState
  waiting_reason?: EmailValidationWaitingReason
  /** What the upload does with an address that is already a contact (uploads). */
  existing_contacts?: ExistingContactsMode
  /** Who started it: the signed-in user's email, or their id when they have none. */
  created_by?: string
  created_at: string
  finished_at?: string
  counts: EmailValidationJobCounts
  /** Rejected rows by reason code. */
  rejects: Record<string, number>
  /** People of the CRM whose mailbox was checked less than 30 days ago: not asked again, and counted in passed or rejected. */
  checked_recently?: number
  /**
   * People without a mailbox check who are ready and join the lists mixed in with the checked ones. They are in
   * counts.approved and counts.not_checked, not yet in counts.inserted.
   */
  ready_unchecked?: number
  eta?: EmailValidationJobEta
}

export interface EmailValidationJobsResponse {
  jobs: EmailValidationJob[]
}

export interface EmailValidationLastTest {
  at: string
  ok: boolean
  status?: string
  error?: string
}

export interface EmailValidationDnsbl {
  zone: string
  listed?: boolean
  cant_tell: boolean
  detail?: string
}

/** GET /api/emailValidation.status: the validator's status block. */
/** What one checker server did today at one provider. */
export interface EmailValidationServerProviderDay {
  /** The checks it started: the even split over the servers goes by these. */
  starts: number
  /** The checks that got an answer about the person. */
  answers: number
  /** The final noes. */
  noes?: number
  /** The ids of the servers it lets catch up at this provider. */
  waits_for?: number[]
}

/** One checker server in the status: whether it can check now, and its numbers of today. */
export interface EmailValidationServerStatus {
  id: number
  name?: string
  /** Its own switch; false as well for one that was taken out and still has numbers of today. */
  on: boolean
  can_ask: boolean
  /** Why it can't check now, in the server's English, without an address or a token. */
  why_not?: string
  checks_today: number
  checks_per_minute: number
  noes_today: number
  last_success_at?: string
  last_error?: string
  last_error_at?: string
  listed_at?: string
  /** Its port 25 stalled: it rests until then and is tried again by itself. */
  resting_until?: string
  probe_ip?: string
  /** By provider: the groups, and microsoft_mail for Microsoft asked at its mail server. */
  providers?: Record<string, EmailValidationServerProviderDay>
  avg_seconds_per_check_last_hour?: number
  /** The people who wait for a second check by exactly this server; everybody else belongs to no server. */
  waiting_for_second_check: number
}

export interface EmailValidationStatusBlock {
  /** The checker servers, one each; an older server does not send it. */
  servers?: EmailValidationServerStatus[]
  /** The workspace has an email validation integration. */
  configured: boolean
  /** The integration is switched on. */
  on: boolean
  /** The cached answer of the reachability call; absent when it was never asked. */
  reachable?: boolean
  reachable_error?: string
  reacher_version?: string
  checked_at?: string
  probe_ip?: string
  dnsbl: EmailValidationDnsbl[]
  probes_today: number
  daily_capacity: number
  pace_per_minute: number
  /** The integration's cap of probes a day; null when it has none (only the pace limits). */
  daily_cap: number | null
  cap_resets_at?: string
  last_error?: string
  last_error_at?: string
  /** Why the worker stopped asking on purpose (an answer came by a method that was not chosen); a successful Test connection clears it. */
  blocked?: string
  last_success_at?: string
  last_test?: EmailValidationLastTest
  /** The Microsoft checks' brake; absent while they never stopped. */
  microsoft_lane?: EmailValidationLaneStop
  /** The same stop of the checks at Microsoft's mail server; an older server sends neither this nor `special_answer`. */
  microsoft_mail_lane?: EmailValidationLaneStop
  /** Whether Microsoft's special reply is still trusted; an older server sends neither this nor `microsoft_mail_lane`. */
  special_answer?: EmailValidationSpecialAnswer
  /** How a yes from hotmail.com is read; absent while it is believed. */
  hotmail_answer?: EmailValidationHotmailAnswer
  /** The providers an owner paused in the settings. */
  paused_groups?: string[]
  /** The provider groups whose answers are not trusted for now; empty when none. */
  brakes?: EmailValidationBrake[] | null
  /**
   * The people of running and paused uploads who still wait (staged, waiting or retry), by provider group.
   * A group that is not in it has nobody waiting; no map at all means the server did not say.
   */
  waiting_by_group?: Record<string, number> | null
  /** The workspace's timezone, the one the daily count resets in. */
  timezone: string
}

/** What a cold import does with people who are already in the CRM. */
export type ExistingContactsMode = 'skip' | 'update'

export interface EmailValidationJobRef {
  id: string
  name: string
  state: EmailValidationJobState
  created_at: string
}

/** The answer of a stage, a dry run included. */
export interface EmailValidationStageResult {
  dry_run: boolean
  /** Empty for a dry run, and when every address was already in a job. */
  job_id?: string
  /** The sha256 of the sorted, normalised addresses. */
  content_hash: string
  /** The rows of the request that carry an address. */
  total_rows: number
  /** Staged, or would be. */
  new_rows: number
  /** Skipped because an earlier upload holds them. */
  already_in_job: number
  /** The repeats of an address inside the request. */
  duplicates_in_file: number
  /** Staged as rejected at once: no usable address or contact fields. */
  unusable: number
  /** People already in the CRM: skipped, or updated when `existing_contacts` is "update". 0 until the server sends it. */
  already_in_crm?: number
  /** People refused before any check because they are suppressed. 0 until the server sends it. */
  suppressed?: number
  /** The earlier upload with the same content hash. */
  same_file_job?: EmailValidationJobRef
  job?: EmailValidationJob
}

/** The validator's status block of a workspace. */
export const getEmailValidationStatus = (workspaceId: string): Promise<EmailValidationStatusBlock> =>
  api.get<EmailValidationStatusBlock>(
    `/api/emailValidation.status?${new URLSearchParams({ workspace_id: workspaceId })}`
  )

/** The jobs of a workspace, newest first, with their counters. It never counts rows server side. */
export const listEmailValidationJobs = async (
  workspaceId: string,
  options: { kind?: 'upload' | 'check'; limit?: number } = {}
): Promise<EmailValidationJob[]> => {
  const params = new URLSearchParams({ workspace_id: workspaceId })
  if (options.kind) params.set('kind', options.kind)
  if (options.limit) params.set('limit', String(options.limit))
  const answer = await api.get<EmailValidationJobsResponse>(`/api/emailValidation.jobs?${params}`)
  return answer.jobs ?? []
}

/**
 * One job's CSV report, with the file name the server gave it. `only: 'rejected'` keeps the same
 * columns and only the rejected rows.
 */
export const downloadEmailValidationReport = (
  workspaceId: string,
  jobId: string,
  options: { only?: 'rejected' } = {}
): Promise<{ blob: Blob; filename: string | null }> => {
  const params = new URLSearchParams({ workspace_id: workspaceId, job_id: jobId })
  if (options.only) params.set('only', options.only)
  return api.downloadFile(`/api/emailValidation.jobReport?${params}`)
}

/**
 * What a connection test found, read the one way every reader of the answer reads it: the
 * probe was reached, or the token it rejected, or the endpoint that could not be reached, or
 * a refusal in the server's own words. Both places that show a test (the form's Test
 * connection and the integrations table's Last test) start here.
 */
export type ValidationTestVerdict =
  | { kind: 'ok' }
  | { kind: 'access_rejected' }
  | { kind: 'unreachable' }
  | { kind: 'refused'; message: string }

export const validationTestVerdict = (result: TestEmailValidationResult): ValidationTestVerdict => {
  if (result.reachable) return { kind: 'ok' }
  if (result.error_code === 'access_rejected') return { kind: 'access_rejected' }
  if (result.error_code === 'unreachable') return { kind: 'unreachable' }
  return { kind: 'refused', message: result.error || '' }
}
