import { describe, it, expect } from 'vitest'
import { POLL_MS } from '../hooks'
import { counts } from '../fixtures'
import { jobStatus, nextCheckAt } from '../jobDisplay'
import {
  barSegments,
  feedTone,
  filterFeed,
  jobControls,
  jobEstimate,
  jobFigures,
  isCheckingRules,
  jobPollInterval,
  laneStopped,
  mailWayGoesOn,
  microsoftHeld,
  microsoftMailHeld,
  microsoftMailWaiting,
  microsoftWaiting,
  onlyMailWayStopped,
  onlyMicrosoftLeft,
  showWebStop,
  timesLeaveOut,
  reasonLength,
  rejectLines,
  restartedByName
} from './jobPage'
import { cancelledJob, feedRow, feedRows, finishedJob, runningJob, stoppedByOthers, stoppedByOutlook, stoppedLane } from './jobFixtures'
import { readLane } from './microsoftLane'

describe('jobFigures', () => {
  it('reads the running import of the design: probe passes apart from skips, waiting plus retrying undecided', () => {
    const figures = jobFigures(runningJob())
    expect(figures).toMatchObject({
      total: 5000,
      checked: 1846,
      safe: 1302,
      risky: 100,
      passed: 1402,
      skipped: 52,
      rejected: 392,
      retrying: 31,
      added: 1454,
      undecided: 3154,
      notChecked: 0,
      cancelled: 0
    })
  })

  it('keeps not checked apart from passed, and reads a missing counter as 0', () => {
    const job = runningJob({ counts: counts({ total: 100, passed_safe: 40, inserted: 50, not_checked: 10 }) })
    const figures = jobFigures(job)
    expect(figures.notChecked).toBe(10)
    expect(figures.passed).toBe(40)
    expect(figures.added).toBe(50)
    expect(jobFigures(runningJob()).notChecked).toBe(0)
  })

  it('counts skipped (already delivered) from the server\'s skipped counter alone, apart from the people left alone', () => {
    const figures = jobFigures(finishedJob({ counts: counts({ total: 100, passed_safe: 30, skipped_delivered: 10, inserted: 40, rejected: 5, already_in_crm: 41, suppressed: 14 }) }))
    expect(figures.skipped).toBe(10)
    expect(figures).toMatchObject({ alreadyInCrm: 41, suppressed: 14, added: 40 })
    // total = inserted + rejected + already in the CRM + suppressed: nobody twice.
    expect(figures.added + figures.rejected + figures.alreadyInCrm + figures.suppressed).toBe(figures.total)
    expect(jobFigures(finishedJob({ counts: counts({ total: 100, already_in_crm: 41, suppressed: 14 }) })).skipped).toBe(0)
  })

  it('reads people already in the CRM and suppressed people as figures of their own, 0 when the server sends none', () => {
    const both = jobFigures(finishedJob({ counts: counts({ total: 100, passed_safe: 40, inserted: 40, rejected: 5, already_in_crm: 41, suppressed: 14 }) }))
    expect(both).toMatchObject({ alreadyInCrm: 41, suppressed: 14, passed: 40, added: 40, rejected: 5 })
    // staged = added + rejected + already in the CRM + suppressed: neither is passed, added or rejected.
    expect(both.added + both.rejected + both.alreadyInCrm + both.suppressed).toBe(both.total)
    expect(jobFigures(runningJob())).toMatchObject({ alreadyInCrm: 0, suppressed: 0 })
    expect(jobFigures(runningJob({ counts: counts({ already_in_crm: undefined, suppressed: undefined }) }))).toMatchObject({ alreadyInCrm: 0, suppressed: 0 })
  })

  it('reads the approved people apart: counted as checked and passed, not as added', () => {
    const figures = jobFigures(runningJob({ counts: counts({ total: 100, passed_safe: 30, inserted: 20, approved: 10 }) }))
    expect(figures).toMatchObject({ approved: 10, passed: 30, added: 20 })
    expect(jobFigures(runningJob()).approved).toBe(0)
  })

  it('counts the rejects the probe could not tell twice', () => {
    expect(jobFigures(finishedJob()).unknownAfterRetry).toBe(32)
    expect(jobFigures(runningJob()).unknownAfterRetry).toBe(0)
  })
})

describe('barSegments', () => {
  it('draws passed, skipped, rejected and retrying in the order of the design, as shares of the rows', () => {
    const segments = barSegments(jobFigures(runningJob()))
    expect(segments.map((segment) => segment.kind)).toEqual(['passed', 'skipped', 'rejected', 'retrying'])
    expect(segments[0].percent).toBeCloseTo(28.04, 1)
    expect(segments[2].percent).toBeCloseTo(7.84, 1)
  })

  it('gives not checked its own segment, between skipped and rejected', () => {
    const job = finishedJob({ counts: counts({ total: 100, passed_safe: 50, skipped_delivered: 10, not_checked: 20, rejected: 20, inserted: 80 }) })
    expect(barSegments(jobFigures(job)).map((segment) => segment.kind)).toEqual(['passed', 'skipped', 'notChecked', 'rejected'])
  })

  it('gives people already in the CRM and suppressed people their own segments, before rejected', () => {
    const job = finishedJob({ counts: counts({ total: 100, passed_safe: 40, inserted: 40, rejected: 5, already_in_crm: 41, suppressed: 14 }) })
    const segments = barSegments(jobFigures(job))
    expect(segments.map((segment) => segment.kind)).toEqual(['passed', 'alreadyInCrm', 'suppressed', 'rejected'])
    expect(segments.reduce((sum, segment) => sum + segment.percent, 0)).toBeCloseTo(100, 5)
  })

  it('never passes the bar and shows a sliver for anything above zero', () => {
    const over = barSegments({ ...jobFigures(runningJob()), total: 10, passed: 9, rejected: 9, skipped: 0, retrying: 0 })
    expect(over.reduce((sum, segment) => sum + segment.percent, 0)).toBeLessThanOrEqual(100)
    const tiny = barSegments({ ...jobFigures(runningJob()), total: 100000, passed: 0, skipped: 0, rejected: 1, retrying: 0 })
    expect(tiny[0].percent).toBeGreaterThanOrEqual(0.5)
    expect(barSegments({ ...jobFigures(runningJob()), total: 0 })).toEqual([])
  })
})

describe('rejectLines', () => {
  it('sorts the reasons by size with their share of the rejected addresses and a bar against the largest', () => {
    const lines = rejectLines(runningJob())
    expect(lines.map((line) => line.code)).toEqual(['invalid', 'syntax', 'disposable', 'no_mail_domain', 'role', 'typo_domain'])
    expect(lines[0]).toMatchObject({ count: 168, share: 43, bar: 100 })
    expect(lines[1]).toMatchObject({ count: 74, share: 19 })
    expect(lines[1].bar).toBeCloseTo(44.05, 1)
  })

  it('leaves out a reason with no rejects, and has none when nothing was rejected', () => {
    expect(rejectLines(runningJob({ rejects: { invalid: 0, syntax: 3 } })).map((line) => line.code)).toEqual(['syntax'])
    expect(rejectLines(runningJob({ rejects: {} }))).toEqual([])
  })
})

describe('jobControls', () => {
  it('pauses a running import, resumes a paused one and cancels either; an ended one has no controls', () => {
    expect(jobControls({ state: 'running' })).toEqual({ pause: true, resume: false, cancel: true })
    expect(jobControls({ state: 'paused' })).toEqual({ pause: false, resume: true, cancel: true })
    expect(jobControls({ state: 'finished' })).toEqual({ pause: false, resume: false, cancel: false })
    expect(jobControls({ state: 'cancelled' })).toEqual({ pause: false, resume: false, cancel: false })
  })
})

describe('jobPollInterval', () => {
  it('reads every five seconds only while the job runs and the tab is visible', () => {
    expect(POLL_MS).toBe(5000)
    expect(jobPollInterval({ state: 'running' }, true)).toBe(POLL_MS)
    expect(jobPollInterval({ state: 'running' }, false)).toBe(false)
    expect(jobPollInterval({ state: 'paused' }, true)).toBe(false)
    expect(jobPollInterval({ state: 'finished' }, true)).toBe(false)
    expect(jobPollInterval({ state: 'cancelled' }, true)).toBe(false)
    expect(jobPollInterval(undefined, true)).toBe(false)
  })
})

describe('jobEstimate', () => {
  it('takes the finish time from the server for a job that moves', () => {
    expect(jobEstimate(runningJob()).finishAt).toBe('2026-12-12T22:00:00Z')
  })

  it('keeps the server estimate for a job waiting on the daily cap or on another import', () => {
    const cap = jobEstimate(runningJob({ waiting_reason: 'daily_cap' }))
    expect(cap.finishAt).toBe('2026-12-12T22:00:00Z')
    expect(cap.nextCheckAt).toBe('2026-12-11T19:47:00Z')
    const queued = jobEstimate(runningJob({ waiting_reason: 'queued', eta: { rows_ahead: 800, seconds_per_probe: 15, finish_at: '2026-12-13T01:00:00Z' } }))
    expect(queued).toMatchObject({ finishAt: '2026-12-13T01:00:00Z', rowsAhead: 800 })
  })

  it('shows none while the validator is off or not answering, whatever times the server sends', () => {
    for (const waiting_reason of ['validator_off', 'validator_unreachable']) {
      const estimate = jobEstimate(runningJob({ waiting_reason }))
      expect(estimate.finishAt).toBeUndefined()
      expect(estimate.nextCheckAt).toBeUndefined()
    }
  })

  it('shows none for a paused, finished or cancelled job, and none where the server gives none', () => {
    expect(jobEstimate(runningJob({ state: 'paused', waiting_reason: 'paused', eta: undefined })).finishAt).toBeUndefined()
    expect(jobEstimate(finishedJob()).finishAt).toBeUndefined()
    expect(jobEstimate(cancelledJob()).finishAt).toBeUndefined()
    expect(jobEstimate(runningJob({ eta: undefined }))).toEqual({ rowsAhead: 0, finishAt: undefined, nextCheckAt: undefined })
  })
})

describe('the free rules, a reason the page does not know and times the server leaves out', () => {
  it('reads checking_rules as normal progress: a job that moves, with its estimate', () => {
    const job = runningJob({ waiting_reason: 'checking_rules' })
    expect(jobStatus(job)).toEqual({ kind: 'running' })
    expect(isCheckingRules(job)).toBe(true)
    expect(jobEstimate(job).finishAt).toBe('2026-12-12T22:00:00Z')
    // Only a running job is checking the free rules.
    expect(isCheckingRules(runningJob())).toBe(false)
    expect(isCheckingRules(runningJob({ state: 'paused', waiting_reason: 'checking_rules' }))).toBe(false)
  })

  it('reads a reason it does not know as plain waiting, with no estimate it cannot vouch for', () => {
    const job = runningJob({ waiting_reason: 'something_new', eta: { rows_ahead: 0, seconds_per_probe: 15, finish_at: '2026-12-12T22:00:00Z' } })
    expect(jobStatus(job)).toEqual({ kind: 'waiting', reason: 'something_new' })
    expect(isCheckingRules(job)).toBe(false)
    expect(jobEstimate(job).finishAt).toBeUndefined()
  })

  it('takes a null time as no time, whatever the job waits for', () => {
    const nulls = { rows_ahead: 0, seconds_per_probe: 15, next_start_at: null, finish_at: null, cap_resets_at: null }
    for (const waiting_reason of [undefined, 'validator_unreachable', 'validator_off', 'daily_cap', 'queued', 'checking_rules', 'something_new']) {
      const job = runningJob({ waiting_reason, eta: nulls })
      expect(jobEstimate(job)).toEqual({ rowsAhead: 0, finishAt: undefined, nextCheckAt: undefined, capResetsAt: undefined })
      expect(nextCheckAt(job)).toBeUndefined()
    }
  })
})

describe('the live feed', () => {
  it('reads each entry as passed safe, passed risky, skipped, rejected, retrying or added unchecked', () => {
    const [safe, rejected, , risky, delivered] = feedRows()
    expect(feedTone(safe)).toBe('safe')
    expect(feedTone(rejected)).toBe('rejected')
    expect(feedTone(risky)).toBe('risky')
    expect(feedTone(delivered)).toBe('delivered')
    expect(feedTone(feedRow({ state: 'retry', outcome: 'pending', result: undefined }))).toBe('retry')
    expect(feedTone(feedRow({ outcome: 'passed', result: 'not_checked', reason_code: 'not_checked' }))).toBe('notChecked')
    expect(feedTone(feedRow({ state: 'waiting', outcome: 'pending', result: undefined }))).toBe('other')
  })

  it('tells a skipped row left alone from a skipped row that was already delivered, by its reason', () => {
    const skipped = { state: 'skipped', outcome: 'already in CRM' as const, result: undefined }
    // The two reasons the server gives people it leaves alone read as left alone, never as delivered.
    expect(feedTone({ ...skipped, reason_code: 'already_contact' })).toBe('leftAlone')
    expect(feedTone({ ...skipped, outcome: 'suppressed', reason_code: 'suppressed' })).toBe('leftAlone')
    // A skipped row with no such reason (the server sends none) is read as an already delivered one, as before.
    expect(feedTone({ ...skipped, reason_code: undefined })).toBe('delivered')
    expect(feedTone({ ...skipped, reason_code: '' })).toBe('delivered')
    expect(feedTone({ ...skipped, outcome: 'pending', reason_code: 'something_else' })).toBe('delivered')
    // An address an earlier email was delivered to passes with the result delivered, and a rejected row with those reasons stays rejected.
    expect(feedTone(feedRow({ result: 'delivered' }))).toBe('delivered')
    expect(feedTone(feedRow({ state: 'rejected', outcome: 'rejected', result: undefined, reason_code: 'suppressed' }))).toBe('rejected')
  })

  it('reads "added, not checked" of an upload and "not checked" of a check as the same: nobody was asked', () => {
    const row = { state: 'passed', result: undefined, reason_code: undefined }
    expect(feedTone({ ...row, outcome: 'added, not checked' })).toBe('notChecked')
    expect(feedTone({ ...row, outcome: 'not checked' })).toBe('notChecked')
    expect(feedTone({ ...row, outcome: 'passed', result: 'not_checked' })).toBe('notChecked')
    expect(feedTone({ ...row, outcome: 'passed' })).toBe('safe')
  })

  it('filters in the page: all, rejected, retrying', () => {
    const rows = [...feedRows(), feedRow({ id: 99, state: 'retry', outcome: 'pending', result: undefined })]
    expect(filterFeed(rows, 'all')).toHaveLength(7)
    expect(filterFeed(rows, 'rejected').map((row) => row.id)).toEqual([9, 8, 5])
    expect(filterFeed(rows, 'retrying').map((row) => row.id)).toEqual([99])
  })
})

describe('the figure done and the figure checked', () => {
  it('counts done as the people neither waiting, retrying nor cancelled, the people left alone included', () => {
    const figures = jobFigures({
      counts: counts({ total: 2000, staged: 20, checked: 780, already_in_crm: 1000, suppressed: 200 }),
      rejects: {}
    })
    expect(figures.done).toBe(1980)
    expect(jobFigures(runningJob()).done).toBe(1846)
    expect(jobFigures({ counts: counts({ total: 800, checked: 490, cancelled: 310 }), rejects: {} }).done).toBe(490)
    expect(jobFigures({ counts: counts({ total: 5, staged: 9 }), rejects: {} }).done).toBe(0)
  })

  it('leaves the people added without a check out of checked: they have their own figure', () => {
    const figures = jobFigures({ counts: counts({ total: 950, checked: 430, not_checked: 40, staged: 300, unknown_retrying: 10, already_in_crm: 150, suppressed: 60 }), rejects: {} })
    expect(figures.checked).toBe(390)
    expect(figures.notChecked).toBe(40)
    expect(figures.done).toBe(640)
  })
})

describe('the Microsoft stop', () => {
  const eta = (microsoft?: number) => ({
    rows_ahead: 0,
    seconds_per_probe: 15,
    pending_by_group: microsoft === undefined ? undefined : { microsoft, gmail: 10 }
  })

  it('is stopped only where the server says stopped', () => {
    expect(laneStopped(undefined)).toBe(false)
    expect(laneStopped(stoppedLane({ stopped: false }))).toBe(false)
    expect(laneStopped(stoppedLane())).toBe(true)
  })

  it('counts the people of the job who wait for Microsoft, none where the server does not say', () => {
    expect(microsoftWaiting(runningJob({ eta: eta(840) }))).toBe(840)
    expect(microsoftWaiting(runningJob({ eta: eta(0) }))).toBe(0)
    expect(microsoftWaiting(runningJob({ eta: eta() }))).toBe(0)
    expect(microsoftWaiting(runningJob({ eta: undefined }))).toBe(0)
  })

  it('holds a job back only when it is stopped and somebody of the job waits, or the server says all that is left is Microsoft', () => {
    const lane = { microsoft_lane: stoppedLane() }
    expect(microsoftHeld(runningJob({ eta: eta(5) }), lane)).toBe(true)
    expect(microsoftHeld(runningJob({ eta: eta(0) }), lane)).toBe(false)
    expect(microsoftHeld(runningJob({ eta: eta() }), lane)).toBe(false)
    expect(microsoftHeld(runningJob({ eta: eta(0), waiting_reason: 'microsoft_stopped' }), lane)).toBe(true)
    // Not stopped, or no word of it: nothing is held.
    expect(microsoftHeld(runningJob({ eta: eta(5) }), { microsoft_lane: stoppedLane({ stopped: false }) })).toBe(false)
    expect(microsoftHeld(runningJob({ eta: eta(5) }), {})).toBe(false)
    expect(microsoftHeld(runningJob({ eta: eta(5) }), undefined)).toBe(false)
    expect(onlyMicrosoftLeft(runningJob({ waiting_reason: 'microsoft_stopped' }))).toBe(true)
    expect(onlyMicrosoftLeft(runningJob())).toBe(false)
  })

  describe('where the server tells the ways', () => {
    const told = (by?: { ms_mail?: number; web?: number }, lanes?: { ms_mail?: number; web?: number }, reason?: string) =>
      runningJob({
        waiting_reason: reason as never,
        eta: {
          rows_ahead: 0,
          seconds_per_probe: 15,
          pending_by_group: { microsoft: 200, gmail: 10 },
          microsoft_by_lane: by,
          microsoft_lanes: lanes && {
            ...(lanes.ms_mail !== undefined ? { ms_mail: { pending: lanes.ms_mail, pace_per_minute: 1 } } : {}),
            ...(lanes.web !== undefined ? { web: { pending: lanes.web, pace_per_minute: 1 } } : {})
          }
        }
      })
    const web = { microsoft_lane: stoppedLane() }
    const mail = { microsoft_mail_lane: stoppedLane() }
    const both = { ...web, ...mail }

    it('counts the people of the web way: lanes first, then the by-lane counts, else the group', () => {
      expect(microsoftWaiting(told({ ms_mail: 80, web: 120 }, { ms_mail: 80, web: 120 }))).toBe(120)
      expect(microsoftWaiting(told({ ms_mail: 80, web: 120 }))).toBe(120)
      expect(microsoftWaiting(told({ ms_mail: 200 }))).toBe(0)
      expect(microsoftWaiting(told(undefined, { ms_mail: 200 }))).toBe(0)
      expect(microsoftWaiting(told({ ms_mail: 80, web: 120 }, { ms_mail: 200 }))).toBe(0)
      expect(microsoftWaiting(told(undefined, undefined))).toBe(200)
      expect(microsoftMailWaiting(told({ ms_mail: 80, web: 120 }))).toBe(80)
      expect(microsoftMailWaiting(told({ web: 200 }))).toBe(0)
      expect(microsoftMailWaiting(told())).toBe(0)
    })

    it('holds with the web way only when it is stopped and has people, whatever the reason says', () => {
      expect(microsoftHeld(told({ ms_mail: 80, web: 120 }), web)).toBe(true)
      expect(microsoftHeld(told({ ms_mail: 200 }), web)).toBe(false)
      expect(microsoftHeld(told({ ms_mail: 200 }, undefined, 'microsoft_stopped'), web)).toBe(false)
      expect(microsoftHeld(told({ ms_mail: 200, web: 0 }, undefined, 'microsoft_stopped'), web)).toBe(false)
      expect(showWebStop(told({ ms_mail: 200 }, undefined, 'microsoft_stopped'), both)).toBe(false)
      expect(showWebStop(told({ ms_mail: 80, web: 120 }, undefined, 'microsoft_stopped'), both)).toBe(true)
      // A server of today: the reason alone shows it, as it did.
      expect(showWebStop(told(undefined, undefined, 'microsoft_stopped'), {})).toBe(true)
      expect(showWebStop(told(undefined, undefined), {})).toBe(false)
    })

    it('holds with the mail server way only when it is stopped and has people', () => {
      expect(microsoftMailHeld(told({ ms_mail: 80, web: 120 }), mail)).toBe(true)
      expect(microsoftMailHeld(told({ web: 200 }), mail)).toBe(false)
      expect(microsoftMailHeld(told(), mail)).toBe(false)
      expect(microsoftMailHeld(told({ ms_mail: 80 }), { microsoft_mail_lane: stoppedLane({ stopped: false }) })).toBe(false)
      expect(mailWayGoesOn(told({ ms_mail: 80, web: 120 }), {})).toBe(true)
      expect(mailWayGoesOn(told({ ms_mail: 80, web: 120 }), both)).toBe(false)
    })

    it('knows the job waits for the mail server way alone', () => {
      expect(onlyMailWayStopped(told({ ms_mail: 80 }, undefined, 'microsoft_stopped'), mail)).toBe(true)
      expect(onlyMailWayStopped(told({ ms_mail: 80, web: 0 }, undefined, 'microsoft_stopped'), both)).toBe(true)
      expect(onlyMailWayStopped(told({ ms_mail: 80, web: 120 }, undefined, 'microsoft_stopped'), both)).toBe(false)
      expect(onlyMailWayStopped(told({ ms_mail: 80 }), mail)).toBe(false)
      expect(onlyMailWayStopped(told({ web: 80 }, undefined, 'microsoft_stopped'), mail)).toBe(false)
      expect(onlyMailWayStopped(told(undefined, undefined, 'microsoft_stopped'), mail)).toBe(false)
    })

    it('says what the times leave out', () => {
      const ways = told({ ms_mail: 80, web: 120 })
      expect(timesLeaveOut(ways, web)).toBe('web')
      expect(timesLeaveOut(ways, mail)).toBe('mail')
      expect(timesLeaveOut(ways, both)).toBe('microsoft')
      expect(timesLeaveOut(ways, {})).toBe('nothing')
      expect(timesLeaveOut(told({ ms_mail: 200 }), mail)).toBe('microsoft')
      expect(timesLeaveOut(told({ ms_mail: 200 }), web)).toBe('nothing')
      expect(timesLeaveOut(told({ ms_mail: 80, web: 120 }, undefined, 'microsoft_stopped'), both)).toBe('nothing')
    })

    it('changes nothing for a server of today', () => {
      const today = runningJob({ eta: eta(5) })
      expect(timesLeaveOut(today, web)).toBe('microsoft')
      expect(timesLeaveOut(today, mail)).toBe('nothing')
      expect(timesLeaveOut(today, {})).toBe('nothing')
      expect(microsoftMailWaiting(today)).toBe(0)
      expect(microsoftMailHeld(today, mail)).toBe(false)
    })
  })

  it('counts a reason in characters, not counting the spaces around it', () => {
    expect(reasonLength('')).toBe(0)
    expect(reasonLength('   ten chars   ')).toBe(9)
    expect(reasonLength('Microsoft answers again')).toBe(23)
    // One emoji is one character to a person, though it is two code units.
    expect(reasonLength('ok \u{1F44D}')).toBe(4)
  })

  it('names the owner by what is before the @, and leaves a user id out', () => {
    expect(restartedByName('owner@example.test')).toBe('owner')
    expect(restartedByName('7c1e9a40-0000-4000-8000-000000000001')).toBe('')
    expect(restartedByName('@example.test')).toBe('')
    expect(restartedByName(undefined)).toBe('')
  })

  it('gives the waiting reasons of the last round a status of waiting, and a time only where the server gives one', () => {
    for (const reason of ['microsoft_stopped', 'waiting_for_retry', 'probe_ip_listed', 'control_inbox_failed']) {
      const job = runningJob({
        waiting_reason: reason,
        eta: {
          rows_ahead: 0,
          seconds_per_probe: 15,
          next_start_at: '2026-12-12T00:15:00Z',
          finish_at: '2026-12-12T22:00:00Z'
        }
      })
      expect(jobStatus(job)).toEqual({ kind: 'waiting', reason })
      // The server's times, as they are; the estimate adds no finish time to a job that is waiting for something else.
      expect(jobEstimate(job).finishAt).toBeUndefined()
      expect(nextCheckAt(job)).toBe('2026-12-12T00:15:00Z')
    }
    expect(
      nextCheckAt(runningJob({ waiting_reason: 'microsoft_stopped', eta: { rows_ahead: 0, seconds_per_probe: 15 } }))
    ).toBeUndefined()
  })
})

describe('what stopped the Microsoft checks', () => {
  it('reads window B, outlook.com alone, as the group outlook with its own count and limit', () => {
    expect(readLane(stoppedByOutlook())).toEqual({ group: 'outlook', silent: 16, of: 30, max: 15 })
  })

  it('reads window A, every other Microsoft domain, as the group other with its own count and limit', () => {
    expect(readLane(stoppedByOthers())).toEqual({ group: 'other', silent: 6, of: 30, max: 5 })
  })

  it('reads the window the server names, not one it guesses from the numbers', () => {
    const same = { silent: 9, of: 30, max: 5 }
    expect(readLane(stoppedByOutlook({ window_a: same, window_b: { ...same, max: 15 } }))).toMatchObject({ group: 'outlook', max: 15 })
    expect(readLane(stoppedByOthers({ window_a: same, window_b: { ...same, max: 15 } }))).toMatchObject({ group: 'other', max: 5 })
  })

  it('reads the flat count of the one stopped lane, with no group, when the server names none', () => {
    expect(readLane(stoppedLane())).toEqual({ group: undefined, silent: 4, of: 22, max: undefined })
    expect(readLane({ stopped: true })).toEqual({ group: undefined, silent: undefined, of: undefined, max: undefined })
  })

  it('reads a name it does not know as no group, with the flat count', () => {
    expect(readLane(stoppedByOutlook({ stopped_by: 'window_c' }))).toEqual({ group: undefined, silent: 16, of: 30, max: undefined })
    // The old guess is not a name: nothing in "outlook" is read.
    expect(readLane(stoppedByOutlook({ stopped_by: 'outlook' }))).toEqual({ group: undefined, silent: 16, of: 30, max: undefined })
  })

  it('reads the flat count when the window it names is not in the answer', () => {
    expect(readLane({ stopped: true, stopped_by: 'window_b', silent: 4, of: 22 })).toEqual({
      group: undefined,
      silent: 4,
      of: 22,
      max: undefined
    })
  })
})
