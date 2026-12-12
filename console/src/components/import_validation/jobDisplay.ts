import type {
  EmailValidationJob,
  EmailValidationJobCounts,
  EmailValidationStatusBlock
} from '../../services/api/emailValidation'

/** What the Status column of a job says, before any words are put to it. */
export type JobStatusKind = 'running' | 'waiting' | 'paused' | 'finished' | 'cancelled'

export interface JobStatus {
  kind: JobStatusKind
  /** The server's reason a running job is not moving; absent for a job that moves. */
  reason?: string
}

/**
 * Where a job stands. A running job with a waiting reason is waiting, and a reason of "paused"
 * on a running job is the same as the paused state: the two are one thing to the person reading.
 */
export function jobStatus(job: Pick<EmailValidationJob, 'state' | 'waiting_reason'>): JobStatus {
  switch (job.state) {
    case 'finished':
      return { kind: 'finished' }
    case 'cancelled':
      return { kind: 'cancelled' }
    case 'paused':
      return { kind: 'paused' }
    default:
      if (job.waiting_reason === 'paused') return { kind: 'paused' }
      // The free rules are running: the job moves, it is not waiting for anything.
      if (job.waiting_reason === 'checking_rules') return { kind: 'running' }
      return job.waiting_reason ? { kind: 'waiting', reason: job.waiting_reason } : { kind: 'running' }
  }
}

/**
 * When the server says a waiting job checks again, or undefined. A validator that is off or not
 * answering has no next check to name: the server's time for it is only "now".
 */
export function nextCheckAt(
  job: Pick<EmailValidationJob, 'state' | 'waiting_reason' | 'eta'>
): string | undefined {
  const status = jobStatus(job)
  if (status.kind !== 'waiting') return undefined
  if (status.reason === 'validator_off' || status.reason === 'validator_unreachable') return undefined
  // The server sends null while the validator is down: no time to show.
  return job.eta?.next_start_at || undefined
}

/** True while the job still has work the server is doing or waiting to do. */
export function isActive(job: Pick<EmailValidationJob, 'state'>): boolean {
  return job.state === 'running' || job.state === 'paused'
}

/**
 * The people of a job that are done: everybody except those still waiting for a check, those waiting for the retry and
 * those a cancelled job never decided. That is the people checked (passed, not checked or rejected) and the people
 * already in the CRM or suppressed, whom the server counts in the job's total and leaves out of `checked`. Progress is
 * counted in this, so a job whose people were mostly in the CRM reads as done when it is, and the heading, the percent
 * and the bar all say the same number. Never below 0.
 */
export function doneCount(
  counts: Pick<EmailValidationJobCounts, 'total' | 'staged' | 'unknown_retrying' | 'cancelled'>
): number {
  return Math.max(0, (counts.total ?? 0) - (counts.staged ?? 0) - (counts.unknown_retrying ?? 0) - (counts.cancelled ?? 0))
}

/**
 * How far along a job is, as a whole percentage: the people done over the people staged.
 * A job that moves never shows 100: its last addresses are still being written to the list.
 */
export function jobProgressPercent(
  job: Pick<EmailValidationJob, 'state' | 'counts'>
): number {
  if (job.state === 'finished') return 100
  const { total } = job.counts
  if (!total || total <= 0) return 0
  const percent = Math.round((doneCount(job.counts) / total) * 100)
  return job.state === 'running' ? Math.min(percent, 99) : Math.min(percent, 100)
}

/** The figures the history shows for a job, read from its counters. */
export interface JobTotals {
  staged: number
  /** Passed the probe: safe or risky. The addresses that skipped it are counted apart. */
  passed: number
  rejected: number
  /** Passed without a probe because an earlier email to the address was delivered. */
  skipped: number
  /** Added without a mailbox check: the checker cannot judge the provider. 0 when the server sends none. */
  notChecked: number
  /** People already in the CRM, left alone. 0 when the server sends none. */
  alreadyInCrm: number
  /** People refused before any check because they are suppressed. 0 when the server sends none. */
  suppressed: number
  /** What is in the list so far: passed, skipped and not checked. */
  added: number
}

export function jobTotals(counts: EmailValidationJobCounts): JobTotals {
  const passed = (counts.passed_safe ?? 0) + (counts.passed_risky ?? 0)
  const skipped = counts.skipped_delivered ?? 0
  const notChecked = counts.not_checked ?? 0
  return {
    staged: counts.total ?? 0,
    passed,
    rejected: counts.rejected ?? 0,
    skipped,
    notChecked,
    alreadyInCrm: counts.already_in_crm ?? 0,
    suppressed: counts.suppressed ?? 0,
    added: counts.inserted ?? passed + skipped + notChecked
  }
}

/** The figures the history shows only for the jobs that have one, each with the column it gets. */
export type OptionalFigure = 'notChecked' | 'alreadyInCrm' | 'suppressed'

/** Which of the optional figures any of the jobs has: a column shows only then. */
export function optionalFigures(jobs: ReadonlyArray<Pick<EmailValidationJob, 'counts'>>): OptionalFigure[] {
  const found: OptionalFigure[] = []
  if (jobs.some((job) => (job.counts.not_checked ?? 0) > 0)) found.push('notChecked')
  if (jobs.some((job) => (job.counts.already_in_crm ?? 0) > 0)) found.push('alreadyInCrm')
  if (jobs.some((job) => (job.counts.suppressed ?? 0) > 0)) found.push('suppressed')
  return found
}

/** True when any of the jobs has contacts added without a check: the column shows only then. */
export function anyNotChecked(jobs: ReadonlyArray<Pick<EmailValidationJob, 'counts'>>): boolean {
  return jobs.some((job) => (job.counts.not_checked ?? 0) > 0)
}

/**
 * Who started a job, as the table shows it: the part of the email before the @. A value with no @
 * (a user id) is shown as it is.
 */
export function startedByName(createdBy: string | undefined): string {
  if (!createdBy) return ''
  const at = createdBy.indexOf('@')
  return at > 0 ? createdBy.slice(0, at) : createdBy
}

/** The elapsed time of a job in the units the history uses. */
export interface JobDuration {
  days: number
  hours: number
  minutes: number
}

/**
 * How long a job took, or has been going: since it was created until it finished, or until `now`
 * while it is active. A cancelled job counts up to its end, which is when it was last updated and
 * is reported as `finished_at`. Null when there is no end to count to.
 */
export function jobDurationMs(
  job: Pick<EmailValidationJob, 'state' | 'created_at' | 'finished_at'>,
  now: number
): number | null {
  const started = Date.parse(job.created_at)
  if (Number.isNaN(started)) return null
  const endText = job.finished_at
  const end = endText ? Date.parse(endText) : isActive(job) ? now : NaN
  if (Number.isNaN(end)) return null
  return Math.max(0, end - started)
}

export function splitDuration(ms: number): JobDuration {
  const totalMinutes = Math.floor(ms / 60000)
  return {
    days: Math.floor(totalMinutes / 1440),
    hours: Math.floor((totalMinutes % 1440) / 60),
    minutes: totalMinutes % 60
  }
}

/** The addresses of earlier jobs that the server will check before a new one: the FIFO queue. */
export function rowsAhead(jobs: ReadonlyArray<EmailValidationJob>): number {
  return jobs
    .filter((job) => job.state === 'running')
    .reduce((sum, job) => sum + Math.max(0, (job.counts.staged ?? 0) + (job.counts.unknown_retrying ?? 0)), 0)
}

/** Why a cold import cannot start, or null when it can. */
export type ValidatorBlock = 'not_configured' | 'off' | 'unreachable' | 'test_failed'

/** The validator as the console reads it from the status block. */
export type ValidatorState = 'loading' | 'ok' | ValidatorBlock

/**
 * Whether the validator can take a cold import: an integration that is set up, switched on, and
 * not known to be down. A reachability answer is newer than the last test, so a failed test
 * blocks only while the endpoint has not been asked since.
 */
export function validatorState(status: EmailValidationStatusBlock | undefined): ValidatorState {
  if (!status) return 'loading'
  if (!status.configured) return 'not_configured'
  if (!status.on) return 'off'
  if (status.reachable === false) return 'unreachable'
  if (status.reachable === undefined && status.last_test && !status.last_test.ok) return 'test_failed'
  return 'ok'
}

/** True when a cold import can start. A status still loading does not block: the page waits for it. */
export function canStartCold(state: ValidatorState): boolean {
  return state === 'ok'
}

/** What went wrong with the validator, as far as its words tell. */
export type ValidatorProblem = 'unreachable' | 'refused' | 'other'

/**
 * Sorts the server's own words about a failed test or a failed reachability call into the few
 * things a person can act on. The words themselves (a resolver's "no such host", a refused token)
 * are for a Details control, not for the page.
 */
export function classifyValidatorProblem(raw: string | undefined): ValidatorProblem {
  const text = (raw ?? '').toLowerCase()
  if (/access token|token rejected|forbidden|unauthori[sz]ed|\b40[13]\b/.test(text)) return 'refused'
  if (/dial tcp|no such host|could not be reached|unreachable|connection refused|timed out|timeout|deadline|lookup|did not answer in time|answered http 5\d\d/.test(text)) {
    return 'unreachable'
  }
  return 'other'
}
