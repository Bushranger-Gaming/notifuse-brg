import { describe, it, expect } from 'vitest'
import {
  anyNotChecked,
  canStartCold,
  classifyValidatorProblem,
  doneCount,
  isActive,
  jobDurationMs,
  jobProgressPercent,
  jobStatus,
  jobTotals,
  nextCheckAt,
  optionalFigures,
  rowsAhead,
  splitDuration,
  startedByName,
  validatorState
} from './jobDisplay'
import { counts, job, status } from './fixtures'

describe('jobStatus', () => {
  it('reads each state of a job', () => {
    expect(jobStatus(job({ state: 'finished' }))).toEqual({ kind: 'finished' })
    expect(jobStatus(job({ state: 'cancelled' }))).toEqual({ kind: 'cancelled' })
    expect(jobStatus(job({ state: 'paused' }))).toEqual({ kind: 'paused' })
    expect(jobStatus(job({ state: 'running' }))).toEqual({ kind: 'running' })
  })

  it('says a running job with a waiting reason is waiting, and why', () => {
    expect(jobStatus(job({ state: 'running', waiting_reason: 'daily_cap' }))).toEqual({
      kind: 'waiting',
      reason: 'daily_cap'
    })
    expect(jobStatus(job({ state: 'running', waiting_reason: 'validator_unreachable' }))).toEqual({
      kind: 'waiting',
      reason: 'validator_unreachable'
    })
  })

  it('reads checking_rules, the free rules at work, as a job that runs and not one that waits', () => {
    expect(jobStatus(job({ state: 'running', waiting_reason: 'checking_rules' }))).toEqual({ kind: 'running' })
  })

  it('reads a waiting reason it does not know as plain waiting', () => {
    expect(jobStatus(job({ state: 'running', waiting_reason: 'something_new' }))).toEqual({ kind: 'waiting', reason: 'something_new' })
  })

  it('reads the waiting reason "paused" as the paused state', () => {
    expect(jobStatus(job({ state: 'running', waiting_reason: 'paused' }))).toEqual({ kind: 'paused' })
  })
})

describe('nextCheckAt', () => {
  const eta = { rows_ahead: 0, seconds_per_probe: 15, next_start_at: '2026-12-13T00:00:00+10:00' }

  it('is the server\'s next start of a job that waits for the daily cap or for its turn', () => {
    expect(nextCheckAt(job({ state: 'running', waiting_reason: 'daily_cap', eta }))).toBe(eta.next_start_at)
    expect(nextCheckAt(job({ state: 'running', waiting_reason: 'queued', eta }))).toBe(eta.next_start_at)
  })

  it('names none when the server sends no time, null, as it does while the validator is down', () => {
    expect(nextCheckAt(job({ state: 'running', waiting_reason: 'daily_cap', eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: null, finish_at: null } }))).toBeUndefined()
    expect(nextCheckAt(job({ state: 'running', waiting_reason: 'queued', eta: { rows_ahead: 0, seconds_per_probe: 15 } }))).toBeUndefined()
  })

  it('names none for a validator that is off or not answering, or for a job that is not waiting', () => {
    expect(nextCheckAt(job({ state: 'running', waiting_reason: 'validator_off', eta }))).toBeUndefined()
    expect(nextCheckAt(job({ state: 'running', waiting_reason: 'validator_unreachable', eta }))).toBeUndefined()
    expect(nextCheckAt(job({ state: 'running', eta }))).toBeUndefined()
    expect(nextCheckAt(job({ state: 'finished', eta }))).toBeUndefined()
  })
})

describe('isActive', () => {
  it('is true for a job that runs or is paused, and false once it ended', () => {
    expect(isActive({ state: 'running' })).toBe(true)
    expect(isActive({ state: 'paused' })).toBe(true)
    expect(isActive({ state: 'finished' })).toBe(false)
    expect(isActive({ state: 'cancelled' })).toBe(false)
  })
})

describe('doneCount', () => {
  it('is everybody except those still waiting, retrying or cancelled: the people left alone are done', () => {
    // 2,000 staged: 780 checked, 1,000 already in the CRM, 200 suppressed, 20 still waiting.
    expect(doneCount(counts({ total: 2000, staged: 20, checked: 780, already_in_crm: 1000, suppressed: 200 }))).toBe(1980)
    expect(doneCount(counts({ total: 5000, staged: 3123, unknown_retrying: 31, checked: 1846 }))).toBe(1846)
  })

  it('does not count the people a cancelled job never decided', () => {
    expect(doneCount(counts({ total: 800, checked: 490, cancelled: 310 }))).toBe(490)
  })

  it('is never below 0', () => {
    expect(doneCount(counts({ total: 10, staged: 30 }))).toBe(0)
  })
})

describe('jobProgressPercent', () => {
  it('is the people done over the people staged, rounded', () => {
    expect(jobProgressPercent(job({ state: 'running', counts: counts({ total: 5000, staged: 3123, unknown_retrying: 31, checked: 1846 }) }))).toBe(37)
  })

  it('counts the people already in the CRM and the suppressed ones as done, which the server leaves out of checked', () => {
    // 1,980 of 2,000 are done, 780 of them checked: the old reading was 39%.
    expect(
      jobProgressPercent(job({ state: 'running', counts: counts({ total: 2000, staged: 20, checked: 780, already_in_crm: 1000, suppressed: 200 }) }))
    ).toBe(99)
  })

  it('does not count what a cancelled job never decided', () => {
    expect(jobProgressPercent(job({ state: 'cancelled', counts: counts({ total: 800, checked: 490, cancelled: 310 }) }))).toBe(61)
  })

  it('never reads 100 while the job still runs, and always 100 once it finished', () => {
    expect(jobProgressPercent(job({ state: 'running', counts: counts({ total: 10, checked: 10 }) }))).toBe(99)
    expect(jobProgressPercent(job({ state: 'finished', counts: counts({ total: 10, checked: 7 }) }))).toBe(100)
  })

  it('is 0 for a job with no rows', () => {
    expect(jobProgressPercent(job({ state: 'running', counts: counts() }))).toBe(0)
  })
})


describe('jobTotals', () => {
  it('keeps the addresses that skipped the probe apart from the ones that passed it', () => {
    const totals = jobTotals(
      counts({ total: 3000, passed: 2250, passed_safe: 2000, passed_risky: 120, skipped_delivered: 130, rejected: 750, inserted: 2250 })
    )
    expect(totals).toMatchObject({ staged: 3000, passed: 2120, rejected: 750, skipped: 130, notChecked: 0 })
  })

  it('counts a missing not_checked as 0, and keeps it out of passed', () => {
    expect(jobTotals(counts({ passed_safe: 10 })).notChecked).toBe(0)
    const totals = jobTotals(counts({ total: 20, passed: 10, passed_safe: 10, not_checked: 6, inserted: 16 }))
    expect(totals.notChecked).toBe(6)
    expect(totals.passed).toBe(10)
    expect(totals.added).toBe(16)
  })
})

describe('optionalFigures', () => {
  it('lists the figures some job has, in the order the columns come, and none for jobs that have none', () => {
    expect(optionalFigures([job(), job({ counts: counts({ not_checked: 0, already_in_crm: 0 }) })])).toEqual([])
    expect(
      optionalFigures([job({ counts: counts({ suppressed: 2 }) }), job({ counts: counts({ not_checked: 5 }) }), job({ counts: counts({ already_in_crm: 1 }) })])
    ).toEqual(['notChecked', 'alreadyInCrm', 'suppressed'])
  })

  it('reads the new counts as 0 when the server sends none', () => {
    const totals = jobTotals(counts({ total: 10 }))
    expect(totals.alreadyInCrm).toBe(0)
    expect(totals.suppressed).toBe(0)
    expect(jobTotals(counts({ already_in_crm: 3, suppressed: 4 }))).toMatchObject({ alreadyInCrm: 3, suppressed: 4 })
  })
})

describe('anyNotChecked', () => {
  it('is true only when a job has contacts added without a check', () => {
    expect(anyNotChecked([job(), job({ counts: counts({ not_checked: 0 }) })])).toBe(false)
    expect(anyNotChecked([job(), job({ counts: counts({ not_checked: 3 }) })])).toBe(true)
  })
})

describe('startedByName', () => {
  it('is the part of the email before the @, and a user id as it is', () => {
    expect(startedByName('adrian@example.test')).toBe('adrian')
    expect(startedByName('0f8e2c9a-user-id')).toBe('0f8e2c9a-user-id')
    expect(startedByName(undefined)).toBe('')
  })
})

describe('job duration', () => {
  const now = Date.parse('2026-12-11T20:00:00Z')

  it('counts a finished job from its start to its end', () => {
    expect(jobDurationMs(job({ created_at: '2026-12-11T10:00:00Z', finished_at: '2026-12-11T11:30:00Z' }), now)).toBe(90 * 60000)
  })

  it('counts an active job up to now', () => {
    expect(jobDurationMs(job({ state: 'running', created_at: '2026-12-11T12:16:00Z', finished_at: undefined }), now)).toBe(464 * 60000)
  })

  it('has no end for a job that ended without a finish time', () => {
    expect(jobDurationMs(job({ state: 'finished', finished_at: undefined }), now)).toBeNull()
  })

  it('splits a duration into days, hours and minutes', () => {
    expect(splitDuration((34 * 60) * 60000)).toEqual({ days: 1, hours: 10, minutes: 0 })
    expect(splitDuration((3 * 60 + 5) * 60000)).toEqual({ days: 0, hours: 3, minutes: 5 })
    expect(splitDuration(4 * 60000)).toEqual({ days: 0, hours: 0, minutes: 4 })
  })
})

describe('rowsAhead', () => {
  it('adds up what the running jobs still have to check', () => {
    expect(
      rowsAhead([
        job({ state: 'running', counts: counts({ staged: 100, unknown_retrying: 5 }) }),
        job({ id: 'j2', state: 'running', counts: counts({ staged: 50 }) }),
        job({ id: 'j3', state: 'finished', counts: counts({ staged: 0 }) }),
        job({ id: 'j4', state: 'paused', counts: counts({ staged: 900 }) })
      ])
    ).toBe(155)
  })
})

describe('validatorState', () => {
  it('waits for the status', () => {
    expect(validatorState(undefined)).toBe('loading')
  })

  it('reads a checker that is on and answering as ok', () => {
    expect(validatorState(status())).toBe('ok')
    expect(canStartCold('ok')).toBe(true)
  })

  it('reads no integration, a switched-off one and an unreachable one as blocked', () => {
    expect(validatorState(status({ configured: false, on: false, reachable: undefined, last_test: undefined }))).toBe('not_configured')
    expect(validatorState(status({ on: false }))).toBe('off')
    expect(validatorState(status({ reachable: false }))).toBe('unreachable')
    for (const state of ['not_configured', 'off', 'unreachable', 'test_failed', 'loading'] as const) {
      expect(canStartCold(state)).toBe(false)
    }
  })

  it('blocks on a failed test only while the endpoint has not been asked since', () => {
    const failed = { at: '2026-12-11T04:11:00Z', ok: false, error: 'Unreachable' }
    expect(validatorState(status({ reachable: undefined, last_test: failed }))).toBe('test_failed')
    expect(validatorState(status({ reachable: true, last_test: failed }))).toBe('ok')
  })
})

describe('classifyValidatorProblem', () => {
  it('reads a resolver or connection failure as an address that cannot be reached', () => {
    expect(classifyValidatorProblem('the probe could not be reached: dial tcp: lookup validator.invalid on 127.0.0.11:53: no such host')).toBe('unreachable')
    expect(classifyValidatorProblem('Unreachable')).toBe('unreachable')
    expect(classifyValidatorProblem('context deadline exceeded')).toBe('unreachable')
  })

  it('reads the words the server itself gives for a failed test or call', () => {
    // internal/service/email_validation_service.go, classifyProbeError
    expect(classifyValidatorProblem('The endpoint did not answer in time')).toBe('unreachable')
    expect(classifyValidatorProblem('The endpoint answered HTTP 502')).toBe('unreachable')
    expect(classifyValidatorProblem('The endpoint answered HTTP 403')).toBe('refused')
    expect(classifyValidatorProblem('The endpoint URL is not valid')).toBe('other')
  })

  it('reads a refused token as a refusal, before anything else in the same words', () => {
    expect(classifyValidatorProblem('Access token rejected')).toBe('refused')
    expect(classifyValidatorProblem('the endpoint answered 403 Forbidden')).toBe('refused')
  })

  it('leaves what it does not know as other', () => {
    expect(classifyValidatorProblem('something odd')).toBe('other')
    expect(classifyValidatorProblem(undefined)).toBe('other')
  })
})
