import type { Automation, AutomationStatus } from '../../services/api/automation'
import type {
  EmailValidationJob,
  EmailValidationJobCounts,
  EmailValidationStatusBlock
} from '../../services/api/emailValidation'

/** Counters of a job with nothing decided yet; a test overrides what it is about. */
export function counts(overrides: Partial<EmailValidationJobCounts> = {}): EmailValidationJobCounts {
  return {
    total: 0,
    staged: 0,
    checked: 0,
    passed: 0,
    passed_safe: 0,
    passed_risky: 0,
    skipped_delivered: 0,
    rejected: 0,
    unknown_retrying: 0,
    cancelled: 0,
    inserted: 0,
    ...overrides
  }
}

/** A job as the server serves it. Only made-up names: a job carries no address. */
export function job(overrides: Partial<EmailValidationJob> = {}): EmailValidationJob {
  return {
    id: 'job-1',
    kind: 'upload',
    name: 'cold-batch-dec.csv',
    list_ids: ['list-1'],
    state: 'finished',
    created_by: 'adrian@example.test',
    created_at: '2026-12-11T12:02:00Z',
    finished_at: '2026-12-11T19:46:00Z',
    counts: counts({
      total: 5000,
      checked: 5000,
      passed: 3500,
      passed_safe: 3400,
      passed_risky: 100,
      skipped_delivered: 800,
      rejected: 700,
      inserted: 4300
    }),
    rejects: {},
    ...overrides
  }
}

/** The validator's status block of a workspace whose checker is on and answering. */
export function status(overrides: Partial<EmailValidationStatusBlock> = {}): EmailValidationStatusBlock {
  return {
    configured: true,
    on: true,
    reachable: true,
    dnsbl: [],
    probes_today: 0,
    daily_capacity: 0,
    pace_per_minute: 0,
    daily_cap: 0,
    timezone: 'Australia/Brisbane',
    last_test: { at: '2026-12-11T04:02:00Z', ok: true, status: 'safe' },
    ...overrides
  }
}

/** An automation as the server serves it, with only what its trigger and its status say. */
export function flow(
  name: string,
  status: AutomationStatus,
  trigger: { event_kind: string; list_id?: string; segment_id?: string },
  overrides: Partial<Automation> = {}
): Automation {
  return {
    id: `flow-${name.toLowerCase().replace(/[^a-z0-9]+/g, '-')}`,
    workspace_id: 'ws1',
    name,
    status,
    list_id: '',
    trigger: { frequency: 'once', ...trigger },
    root_node_id: 'root',
    nodes: [],
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    ...overrides
  }
}
