import type { EmailValidationJob, EmailValidationStageResult } from '../../services/api/emailValidation'
import type { EmailValidationJobStatus, EmailValidationRow } from '../../services/api/emailValidationJob'
import type { EmailValidationTotals } from '../../services/api/emailValidationChecks'
import { counts, job, status } from './fixtures'

/**
 * A check's outcome word for an address nobody could check is "not checked" (an upload's is "added, not checked"). The row
 * type of the import page lists the words of the first rounds; the cast goes when it lists this one.
 */
const NOT_CHECKED = 'not checked' as string as EmailValidationRow['outcome']

/** A check as the server serves it. Only made-up names: a check's job carries no address. */
export function checkJob(overrides: Partial<EmailValidationJob> = {}): EmailValidationJob {
  return job({
    id: 'check-1',
    kind: 'check',
    name: 'judge-leads-dec.csv',
    list_ids: [],
    created_at: '2026-12-11T12:02:00Z',
    finished_at: '2026-12-11T12:09:00Z',
    counts: counts({
      total: 40,
      checked: 40,
      passed: 29,
      passed_safe: 22,
      passed_risky: 4,
      skipped_delivered: 3,
      rejected: 11,
      inserted: 0
    }),
    rejects: { invalid: 3, syntax: 3, disposable: 2, role: 2, typo_domain: 1 },
    ...overrides
  })
}

/** A check that is moving: 1,846 of 5,000 decided. */
export function runningCheck(overrides: Partial<EmailValidationJob> = {}): EmailValidationJob {
  return checkJob({
    id: 'check-run',
    name: 'cold-list.csv',
    state: 'running',
    finished_at: undefined,
    counts: counts({
      total: 5000,
      checked: 1846,
      staged: 3123,
      unknown_retrying: 31,
      passed: 1454,
      passed_safe: 1302,
      passed_risky: 100,
      skipped_delivered: 52,
      rejected: 392
    }),
    rejects: { invalid: 168, syntax: 74, disposable: 61, no_mail_domain: 39, role: 27, typo_domain: 23 },
    eta: { rows_ahead: 0, seconds_per_probe: 15, finish_at: '2026-12-12T22:00:00Z' },
    ...overrides
  })
}

/** What the job poll answers for a job, with a validator that is on and answering. */
export function jobPoll(
  jobOverrides: Partial<EmailValidationJob> = {},
  base: EmailValidationJob = checkJob()
): EmailValidationJobStatus {
  return {
    job: { ...base, ...jobOverrides },
    validator: { configured: true, on: true, reachable: true, probes_today: 0, daily_capacity: 0, pace_per_minute: 0 }
  }
}

/** One address of a check. Made-up addresses only. */
export function row(overrides: Partial<EmailValidationRow> = {}): EmailValidationRow {
  return {
    id: 1,
    row: 1,
    email: 'qa+judge0001@example.test',
    state: 'passed',
    outcome: 'passed',
    result: 'safe',
    stage: 'probe',
    checked_at: '2026-12-11T12:03:00Z',
    ...overrides
  }
}

/** The rows of a small finished check: one of each thing a row can be. */
export function sampleRows(): EmailValidationRow[] {
  return [
    row({ id: 1, row: 1, email: 'qa+safe0001@example.test' }),
    row({ id: 2, row: 2, email: 'qa+risky0002@example.test', result: 'risky', detail: 'catch_all' }),
    row({ id: 3, row: 3, email: 'qa+delivered0003@example.test', result: 'delivered', stage: 'rules' }),
    row({
      id: 4,
      row: 4,
      email: 'not-an-address-4',
      state: 'rejected',
      outcome: 'rejected',
      result: undefined,
      reason_code: 'syntax',
      reason: 'The email address is not valid: it needs one @, a name before it and a real domain after it',
      stage: 'rules'
    }),
    row({
      id: 5,
      row: 5,
      email: 'qa+typo0005@gmial.example.test',
      state: 'rejected',
      outcome: 'rejected',
      result: undefined,
      reason_code: 'typo_domain',
      reason: 'The domain gmial.example.test looks like a typo of gmail.example.test',
      suggestion: 'qa+typo0005@gmail.example.test',
      stage: 'rules'
    }),
    row({
      id: 6,
      row: 6,
      email: 'qa+yahoo0006@example.test',
      state: 'passed',
      outcome: NOT_CHECKED,
      result: 'not_checked',
      reason_code: 'not_checked',
      reason: "We can't check Yahoo mailboxes",
      stage: 'rules'
    }),
    row({ id: 7, row: 7, email: 'qa+wait0007@example.test', state: 'waiting', outcome: 'pending', result: undefined, stage: undefined, checked_at: undefined }),
    row({ id: 8, row: 8, email: 'qa+retry0008@example.test', state: 'retry', outcome: 'pending', result: undefined, attempts: 1 }),
    row({ id: 9, row: 9, email: 'qa+gone0009@example.test', state: 'cancelled', outcome: 'cancelled', result: undefined, stage: undefined, checked_at: undefined })
  ]
}

/**
 * The two kinds of skipped row the server sends: already a contact, and not to be mailed. (An address delivered to before
 * is not a skipped row: it passes, with the result "delivered".)
 */
export function skippedRows(): EmailValidationRow[] {
  const skipped = { state: 'skipped', result: undefined, stage: 'rules' as const }
  return [
    row({ id: 21, row: 21, email: 'qa+crm0021@example.test', ...skipped, outcome: 'already in CRM', reason_code: 'already_contact' }),
    row({ id: 22, row: 22, email: 'qa+mute0022@example.test', ...skipped, outcome: 'suppressed', reason_code: 'suppressed' })
  ]
}

/**
 * The rows the round-5 server gives a check for an address on the suppression list: state skipped, the outcome word
 * "suppressed", reason code suppressed, the cause in the detail, no time (it was never checked).
 */
export function suppressedRows(): EmailValidationRow[] {
  const left = { state: 'skipped', outcome: 'suppressed' as const, result: undefined, reason_code: 'suppressed', stage: 'rules' as const, checked_at: undefined }
  return [
    row({ id: 31, row: 31, email: 'qa+bounced0031@example.test', ...left, detail: 'suppressed_bounced', reason: 'This address hard-bounced before and stays suppressed' }),
    row({ id: 32, row: 32, email: 'qa+complained0032@example.test', ...left, detail: 'suppressed_complained', reason: 'This address complained about our email and stays suppressed' })
  ]
}

/** The answer of a dry run that stages nothing. */
export function stageResult(overrides: Partial<EmailValidationStageResult> = {}): EmailValidationStageResult {
  return {
    dry_run: true,
    content_hash: 'hash-1',
    total_rows: 9,
    new_rows: 8,
    already_in_job: 0,
    duplicates_in_file: 1,
    unusable: 0,
    ...overrides
  }
}

/** The last 30 days of a workspace that has been checking. */
export function totals(overrides: Partial<EmailValidationTotals> = {}): EmailValidationTotals {
  return {
    days: 30,
    passed: 3330,
    passed_safe: 2800,
    passed_risky: 330,
    skipped_delivered: 200,
    rejected: 750,
    rejects_by_reason: { invalid: 301, syntax: 138, disposable: 112, no_mail_domain: 76, role: 47, typo_domain: 44, unknown: 32 },
    by_day: [],
    ...overrides
  }
}

export { status }
