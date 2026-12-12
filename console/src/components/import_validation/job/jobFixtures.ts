import type { EmailValidationJob } from '../../../services/api/emailValidation'
import type {
  EmailValidationJobStatus,
  EmailValidationLaneStop,
  EmailValidationRow,
  EmailValidationValidatorSummary
} from '../../../services/api/emailValidationJob'
import { counts, job } from '../fixtures'

/** The validator's summary in a job poll, for a checker that is on and answering. */
export function validator(overrides: Partial<EmailValidationValidatorSummary> = {}): EmailValidationValidatorSummary {
  return {
    configured: true,
    on: true,
    reachable: true,
    probes_today: 1384,
    daily_capacity: 2000,
    pace_per_minute: 4,
    ...overrides
  }
}

/** The Microsoft checks, stopped since 11 Dec 18:30 UTC (04:30 on 12 Dec in Brisbane) with 4 of their last 22 unanswered. */
export function stoppedLane(overrides: Partial<EmailValidationLaneStop> = {}): EmailValidationLaneStop {
  return {
    stopped: true,
    since: '2026-12-11T18:30:00Z',
    silent: 4,
    of: 22,
    text: '4 of the last 22 checks got no answer',
    ...overrides
  }
}

/**
 * The Microsoft checks stopped by window B, outlook.com alone: 16 of its last 30 got no answer and the limit is 15.
 * Window A (the other Microsoft domains) is fine. The flat count is the one of the window that stopped it.
 */
export function stoppedByOutlook(overrides: Partial<EmailValidationLaneStop> = {}): EmailValidationLaneStop {
  return {
    stopped: true,
    since: '2026-12-11T18:30:00Z',
    silent: 16,
    of: 30,
    text: '16 of the last 30 checks got no answer',
    stopped_by: 'window_b',
    window_a: { silent: 1, of: 30, max: 5 },
    window_b: { silent: 16, of: 30, max: 15 },
    ...overrides
  }
}

/**
 * The Microsoft checks stopped by window A, every Microsoft domain except outlook.com: 6 of its last 30 got no answer
 * and the limit is 5. outlook.com is fine.
 */
export function stoppedByOthers(overrides: Partial<EmailValidationLaneStop> = {}): EmailValidationLaneStop {
  return {
    stopped: true,
    since: '2026-12-11T18:30:00Z',
    silent: 6,
    of: 30,
    text: '6 of the last 30 checks got no answer',
    stopped_by: 'window_a',
    window_a: { silent: 6, of: 30, max: 5 },
    window_b: { silent: 2, of: 30, max: 15 },
    ...overrides
  }
}

/** A poll answer for a job. */
export function poll(
  jobOverrides: Partial<EmailValidationJob> = {},
  validatorOverrides: Partial<EmailValidationValidatorSummary> = {}
): EmailValidationJobStatus {
  return { job: runningJob(jobOverrides), validator: validator(validatorOverrides) }
}

/**
 * The running import of the design: 5,000 rows, 1,846 decided (1,302 safe, 100 risky, 52 skipped,
 * 392 rejected), 31 waiting for their one retry and 3,123 waiting for a check.
 */
export function runningJob(overrides: Partial<EmailValidationJob> = {}): EmailValidationJob {
  return job({
    // The id the tests route to (see jobPageMocks): a page reads and refreshes the job it was opened on.
    id: 'job-1',
    name: 'cold-batch-dec.csv',
    state: 'running',
    created_by: 'adrian@example.test',
    created_at: '2026-12-11T12:02:00Z',
    finished_at: undefined,
    list_ids: ['list-cold'],
    counts: counts({
      total: 5000,
      staged: 3123,
      checked: 1846,
      passed: 1454,
      passed_safe: 1302,
      passed_risky: 100,
      skipped_delivered: 52,
      rejected: 392,
      unknown_retrying: 31,
      inserted: 1454
    }),
    rejects: {
      invalid: 168,
      syntax: 74,
      disposable: 61,
      no_mail_domain: 39,
      role: 27,
      typo_domain: 23
    },
    eta: {
      rows_ahead: 0,
      seconds_per_probe: 15,
      next_start_at: '2026-12-11T19:47:00Z',
      finish_at: '2026-12-12T22:00:00Z',
      cap_resets_at: '2026-12-12T14:00:00Z'
    },
    ...overrides
  })
}

/** The finished import of the design: 3,000 rows, 2,250 added (1,830 safe, 290 risky, 130 skipped), 750 rejected. */
export function finishedJob(overrides: Partial<EmailValidationJob> = {}): EmailValidationJob {
  return job({
    id: 'job-finished',
    name: 'cold-batch-3.csv',
    state: 'finished',
    created_by: 'adrian@example.test',
    created_at: '2026-12-08T11:40:00Z',
    finished_at: '2026-12-09T21:25:00Z',
    list_ids: ['list-cold'],
    counts: counts({
      total: 3000,
      checked: 3000,
      passed: 2250,
      passed_safe: 1830,
      passed_risky: 290,
      skipped_delivered: 130,
      rejected: 750,
      inserted: 2250
    }),
    rejects: {
      invalid: 301,
      syntax: 138,
      disposable: 112,
      no_mail_domain: 76,
      role: 47,
      typo_domain: 44,
      unknown: 32
    },
    ...overrides
  })
}

/** An import cancelled part way: 800 rows, 500 added, 90 rejected, 310 never checked. */
export function cancelledJob(overrides: Partial<EmailValidationJob> = {}): EmailValidationJob {
  return job({
    id: 'job-cancelled',
    name: 'cold-batch-1.csv',
    state: 'cancelled',
    created_by: 'tony@example.test',
    created_at: '2026-12-01T08:22:00Z',
    finished_at: '2026-12-01T10:52:00Z',
    list_ids: ['list-cold'],
    counts: counts({
      total: 800,
      checked: 490,
      passed: 410,
      passed_safe: 390,
      passed_risky: 10,
      skipped_delivered: 10,
      rejected: 90,
      cancelled: 310,
      inserted: 500
    }),
    rejects: { invalid: 60, syntax: 30 },
    eta: undefined,
    ...overrides
  })
}

/** A feed entry. Only made-up addresses at example.test: the feed is the one place the page shows them. */
export function feedRow(overrides: Partial<EmailValidationRow> = {}): EmailValidationRow {
  return {
    id: 1,
    row: 1,
    email: 'qa+cold1847@example.test',
    state: 'passed',
    outcome: 'passed',
    result: 'safe',
    stage: 'probe',
    checked_at: '2026-12-11T19:46:41Z',
    ...overrides
  }
}

/** The design's live feed: a safe pass, three rule rejects, a risky pass, a skip and a mailbox that does not exist. */
export function feedRows(): EmailValidationRow[] {
  return [
    feedRow({ id: 10, email: 'qa+cold1847@example.test' }),
    feedRow({
      id: 9,
      email: 'qa+cold1846@example.test',
      state: 'rejected',
      outcome: 'rejected',
      result: undefined,
      reason_code: 'disposable',
      reason: 'The domain is a disposable email service',
      stage: 'rules',
      checked_at: '2026-12-11T19:46:41Z'
    }),
    feedRow({
      id: 8,
      email: 'qa+cold1845@example.test',
      state: 'rejected',
      outcome: 'rejected',
      result: undefined,
      reason_code: 'typo_domain',
      reason: 'The domain looks like a typo',
      suggestion: 'qa+cold1845@gmail.com',
      stage: 'rules',
      checked_at: '2026-12-11T19:46:40Z'
    }),
    feedRow({
      id: 7,
      email: 'qa+cold1844@example.test',
      result: 'risky',
      reason_code: 'catch_all',
      reason: 'Passed with a caveat: catch all',
      checked_at: '2026-12-11T19:46:26Z'
    }),
    feedRow({
      id: 6,
      email: 'qa+cold1842@example.test',
      result: 'delivered',
      stage: 'rules',
      checked_at: '2026-12-11T19:46:11Z'
    }),
    feedRow({
      id: 5,
      email: 'qa+cold1841@example.test',
      state: 'rejected',
      outcome: 'rejected',
      result: undefined,
      reason_code: 'invalid',
      reason: 'The mail server says this mailbox does not exist',
      checked_at: '2026-12-11T19:45:56Z'
    })
  ]
}
