import { describe, it, expect } from 'vitest'
import {
  bounceBar,
  cityOf,
  endlessGrowth,
  formatPercent,
  historyBars,
  historyDayLabel,
  isPercentIn,
  isStoppedToday,
  isWholeFrom,
  lastJudgedDay,
  lastScaleDay,
  sameSteps,
  currentDayStart,
  endsToday,
  sendingDayOf,
  sendingDayStart,
  stepRows,
  stopsSummary,
  tomorrowNote,
  tomorrowsLimit,
  validateSteps,
  warmupColumn,
  warmupProgress
} from './warmupRules'
import type { SenderHistoryDay, WarmupStep } from '../../services/api/senderDomains'

const STEPS: WarmupStep[] = [
  { until_day: 5, growth_pct: 25 },
  { until_day: 10, growth_pct: 15 },
  { until_day: 14, growth_pct: 10 },
  { until_day: null, growth_pct: 3 }
]

const day = (date: string, sent: number, extra: Partial<SenderHistoryDay> = {}): SenderHistoryDay => ({
  date,
  sent,
  bounced_pct: 0,
  ...extra
})

/** A workspace whose day turns at midnight UTC. */
const UTC_DAY = sendingDayOf({ sending_day_reset_utc: '00:00' })

describe('the scale', () => {
  it('ends on the largest last day of its steps, never a constant', () => {
    expect(lastScaleDay(STEPS)).toBe(14)
    expect(
      lastScaleDay([
        { until_day: 7, growth_pct: 20 },
        { until_day: null, growth_pct: 5 }
      ])
    ).toBe(7)
    expect(lastScaleDay([{ until_day: null, growth_pct: 5 }])).toBeUndefined()
    expect(lastScaleDay(undefined)).toBeUndefined()
  })

  it('grows forever by the growth of its last step', () => {
    expect(endlessGrowth(STEPS)).toBe(3)
    expect(endlessGrowth([])).toBeUndefined()
    expect(endlessGrowth(undefined)).toBeUndefined()
  })

  it('says day 12 of 14 inside the scale, and the endless growth after it', () => {
    expect(warmupProgress(12, STEPS)).toEqual({ kind: 'inside', day: 12, total: 14 })
    expect(warmupProgress(1, STEPS)).toEqual({ kind: 'inside', day: 1, total: 14 })
    expect(warmupProgress(14, STEPS)).toEqual({ kind: 'inside', day: 14, total: 14 })
    expect(warmupProgress(15, STEPS)).toEqual({ kind: 'beyond', day: 15, growthPct: 3 })
    expect(warmupProgress(23, STEPS)).toEqual({ kind: 'beyond', day: 23, growthPct: 3 })
  })

  it('says nothing when the day or the scale is not known', () => {
    expect(warmupProgress(undefined, STEPS)).toBeUndefined()
    expect(warmupProgress(12, undefined)).toBeUndefined()
    expect(warmupProgress(12, [])).toBeUndefined()
  })

  it('works out the first day of each step from the step before', () => {
    expect(stepRows(STEPS)).toEqual([
      { from: 2, until: 5, growth: 25 },
      { from: 6, until: 10, growth: 15 },
      { from: 11, until: 14, growth: 10 },
      { from: 15, until: null, growth: 3 }
    ])
  })

  it('leaves a first day empty when the step before has no whole last day', () => {
    expect(
      stepRows([
        { until_day: null, growth_pct: 25 },
        { until_day: 10, growth_pct: 15 },
        { until_day: null, growth_pct: 3 }
      ]).map((row) => row.from)
    ).toEqual([2, undefined, 11])
  })
})

describe('validateSteps', () => {
  it('has nothing to say about the default scale', () => {
    expect(validateSteps(STEPS)).toEqual([{}, {}, {}, {}])
  })

  it('refuses last days of 5 then 4, and 5 then 5: they must rise strictly', () => {
    expect(
      validateSteps([
        { until_day: 5, growth_pct: 25 },
        { until_day: 4, growth_pct: 15 },
        { until_day: null, growth_pct: 3 }
      ])
    ).toEqual([{}, { until: 'not_rising' }, {}])
    expect(
      validateSteps([
        { until_day: 5, growth_pct: 25 },
        { until_day: 5, growth_pct: 15 },
        { until_day: null, growth_pct: 3 }
      ])
    ).toEqual([{}, { until: 'not_rising' }, {}])
  })

  it('takes 5 then 6', () => {
    expect(
      validateSteps([
        { until_day: 5, growth_pct: 25 },
        { until_day: 6, growth_pct: 15 },
        { until_day: null, growth_pct: 3 }
      ])
    ).toEqual([{}, {}, {}])
  })

  it('wants the first last day to be 2 or more, and whole', () => {
    const last = { until_day: null, growth_pct: 3 }
    expect(validateSteps([{ until_day: 1, growth_pct: 25 }, last])[0]).toEqual({ until: 'too_small' })
    expect(validateSteps([{ until_day: 2, growth_pct: 25 }, last])[0]).toEqual({})
    expect(validateSteps([{ until_day: 5.5, growth_pct: 25 }, last])[0]).toEqual({ until: 'not_whole' })
    expect(validateSteps([{ until_day: null, growth_pct: 25 }, last])[0]).toEqual({ until: 'missing' })
  })

  it('wants growth from 0 to 100, both included', () => {
    const last = { until_day: null, growth_pct: 3 }
    expect(validateSteps([{ until_day: 5, growth_pct: 0 }, last])[0]).toEqual({})
    expect(validateSteps([{ until_day: 5, growth_pct: 100 }, last])[0]).toEqual({})
    expect(validateSteps([{ until_day: 5, growth_pct: 100.5 }, last])[0]).toEqual({ growth: 'range' })
    expect(validateSteps([{ until_day: 5, growth_pct: -1 }, last])[0]).toEqual({ growth: 'range' })
    expect(validateSteps([{ until_day: 5, growth_pct: null }, last])[0]).toEqual({ growth: 'missing' })
    expect(validateSteps([{ until_day: 5, growth_pct: 25 }, { until_day: null, growth_pct: 101 }])[1]).toEqual({
      growth: 'range'
    })
  })

  it('wants the last step to have no last day', () => {
    expect(
      validateSteps([
        { until_day: 5, growth_pct: 25 },
        { until_day: 9, growth_pct: 3 }
      ])[1]
    ).toEqual({ until: 'must_be_empty' })
  })
})

describe('numbers a person types', () => {
  it('knows a percentage in range, both ends included', () => {
    expect(isPercentIn(0, 0, 90)).toBe(true)
    expect(isPercentIn(90, 0, 90)).toBe(true)
    expect(isPercentIn(90.1, 0, 90)).toBe(false)
    expect(isPercentIn(-0.1, 0, 90)).toBe(false)
    expect(isPercentIn(null, 0, 90)).toBe(false)
    expect(isPercentIn(undefined, 0, 90)).toBe(false)
    expect(isPercentIn(Number.NaN, 0, 90)).toBe(false)
  })

  it('knows a whole number from a minimum', () => {
    expect(isWholeFrom(1, 1)).toBe(true)
    expect(isWholeFrom(500, 1)).toBe(true)
    expect(isWholeFrom(0, 1)).toBe(false)
    expect(isWholeFrom(2.5, 1)).toBe(false)
    expect(isWholeFrom(null, 1)).toBe(false)
  })
})

describe('sameSteps', () => {
  it('compares by content, not by identity', () => {
    expect(sameSteps(STEPS, STEPS.map((step) => ({ ...step })))).toBe(true)
  })

  it('sees a changed last day, a changed growth and a changed length', () => {
    expect(sameSteps(STEPS, [{ ...STEPS[0], until_day: 6 }, ...STEPS.slice(1)])).toBe(false)
    expect(sameSteps(STEPS, [{ ...STEPS[0], growth_pct: 26 }, ...STEPS.slice(1)])).toBe(false)
    expect(sameSteps(STEPS, STEPS.slice(1))).toBe(false)
  })

  it('treats an absent scale as only the same as an absent scale', () => {
    expect(sameSteps(undefined, undefined)).toBe(true)
    expect(sameSteps(undefined, STEPS)).toBe(false)
  })
})

describe('the sending day', () => {
  it('names the city after the "/" with "_" as a space', () => {
    expect(cityOf('Australia/Brisbane')).toBe('Brisbane')
    expect(cityOf('America/Argentina/Buenos_Aires')).toBe('Buenos Aires')
    expect(cityOf('UTC')).toBe('UTC')
  })

  it('starts when the sending rules say: 22:00 UTC is 08:00 in Brisbane', () => {
    const at = new Date('2026-12-12T03:00:00Z')
    expect(sendingDayStart('Australia/Brisbane', sendingDayOf({ sending_day_reset_utc: '22:00' }), at)).toEqual({
      time: '08:00',
      city: 'Brisbane',
      utc: '22:00'
    })
  })

  it('starts at 22:00 UTC when the rules name no time, or one nobody can read', () => {
    const at = new Date('2026-12-12T03:00:00Z')
    for (const rules of [{}, { sending_day_reset_utc: '25:00' }]) {
      expect(sendingDayStart('Australia/Brisbane', sendingDayOf(rules), at)).toEqual({
        time: '08:00',
        city: 'Brisbane',
        utc: '22:00'
      })
    }
  })

  it('knows when the running day began, on either side of the turn', () => {
    const day = sendingDayOf({ sending_day_reset_utc: '22:00' })
    expect(currentDayStart(day, new Date('2026-12-12T21:59:59Z')).toISOString()).toBe('2026-12-11T22:00:00.000Z')
    expect(currentDayStart(day, new Date('2026-12-12T22:00:00Z')).toISOString()).toBe('2026-12-12T22:00:00.000Z')
  })

  it('keeps the old turn until a change takes over, and then one longer day, as the server does', () => {
    const day = sendingDayOf({
      sending_day_reset_utc: '22:00',
      sending_day_reset_change: { previous_utc: '00:00', effective_from: '2026-12-13T00:00:00Z' }
    })
    const began = (now: string) => currentDayStart(day, new Date(now)).toISOString()
    expect(began('2026-12-12T23:00:00Z')).toBe('2026-12-12T00:00:00.000Z')
    expect(began('2026-12-13T23:00:00Z')).toBe('2026-12-13T00:00:00.000Z')
    expect(began('2026-12-14T22:30:00Z')).toBe('2026-12-14T22:00:00.000Z')
    // The dates in Brisbane: the days before the change, the longer day, and the first whole day after it.
    const label = (date: string) => historyDayLabel(date, day, 'Australia/Brisbane')
    expect(['2026-12-12', '2026-12-13', '2026-12-14'].map(label)).toEqual(['12 Dec', '13 Dec', '15 Dec'])
  })

  it('names the old time until a change of it is in force', () => {
    const day = sendingDayOf({
      sending_day_reset_utc: '06:00',
      sending_day_reset_change: { previous_utc: '22:00', effective_from: '2026-12-13T22:00:00Z' }
    })
    const at = (now: string) => sendingDayStart('Australia/Brisbane', day, new Date(now))
    expect(at('2026-12-13T21:59:59Z')).toEqual({ time: '08:00', city: 'Brisbane', utc: '22:00' })
    expect(at('2026-12-13T22:00:00Z')).toEqual({ time: '16:00', city: 'Brisbane', utc: '06:00' })
  })

  it('follows the clock of the zone, daylight saving included', () => {
    expect(sendingDayStart('America/New_York', UTC_DAY, new Date('2026-12-12T03:00:00Z')).time).toBe('19:00')
    expect(sendingDayStart('America/New_York', UTC_DAY, new Date('2026-07-12T03:00:00Z')).time).toBe('20:00')
    expect(sendingDayStart('UTC', UTC_DAY, new Date('2026-12-12T03:00:00Z')).time).toBe('00:00')
  })
})

describe('tomorrow', () => {
  const clean = { tomorrows_cap_if_clean: 3268, tomorrows_cap_if_bad: 2228 }
  const stopped = { state: 'held_gate', state_resumes_at: '2026-12-13T00:00:00Z' }

  it('is stopped today only by the gate with an end the server named', () => {
    expect(isStoppedToday(stopped)).toBe(true)
    expect(isStoppedToday({ state: 'held_gate' })).toBe(false)
    expect(isStoppedToday({ state: 'held_manual', state_resumes_at: '2026-12-13T00:00:00Z' })).toBe(false)
    expect(isStoppedToday({ state: 'active' })).toBe(false)
  })

  it('shows the clean limit, and the bad one for a domain stopped today', () => {
    expect(tomorrowsLimit({ state: 'active', ...clean })).toBe(3268)
    expect(tomorrowsLimit({ ...stopped, ...clean })).toBe(2228)
    expect(tomorrowsLimit({ state: 'active' })).toBeUndefined()
  })

  it('finds the newest day the warm-up judged', () => {
    const history = [
      day('2026-12-12', 100),
      day('2026-12-11', 90, { outcome: 'grew' }),
      day('2026-12-10', 80, { outcome: 'held' })
    ]
    expect(lastJudgedDay(history)?.date).toBe('2026-12-11')
    expect(lastJudgedDay([day('2026-12-12', 0)])).toBeUndefined()
    // The server sends today with an empty outcome: it is judged once it is over.
    expect(
      lastJudgedDay([day('2026-12-12', 10, { outcome: '' }), day('2026-12-11', 90, { outcome: 'held' })])?.date
    ).toBe('2026-12-11')
    expect(lastJudgedDay(undefined)).toBeUndefined()
  })

  it('says both limits on an ordinary day', () => {
    expect(tomorrowNote({ state: 'active', ...clean })).toEqual({ kind: 'both', clean: 3268, bad: 2228 })
  })

  it('says that a domain held by hand stays, and what it would have grown to', () => {
    const held = { tomorrows_cap_if_clean: 625, tomorrows_cap_if_bad: 500, tomorrows_cap_without_hold: 781 }
    expect(tomorrowNote({ state: 'active', ...held })).toEqual({ kind: 'held_by_hand', limit: 625, grown: 781, bad: 500 })
    // Also when yesterday was held for another reason: the hold is what decides tomorrow.
    const history = [day('2026-12-12', 10, { outcome: '' }), day('2026-12-11', 90, { outcome: 'held' })]
    expect(tomorrowNote({ state: 'active', ...held, history, last_reason: 'x' })?.kind).toBe('held_by_hand')
    expect(tomorrowNote({ ...stopped, ...held })?.kind).toBe('bad_day')
  })

  it('says the bad day for a domain stopped today', () => {
    expect(tomorrowNote({ ...stopped, tomorrows_cap_if_clean: 781, tomorrows_cap_if_bad: 586 })).toEqual({
      kind: 'bad_day',
      limit: 586
    })
  })

  it('gives the reason of the newest judged day when it held the limit', () => {
    expect(
      tomorrowNote({
        state: 'active',
        ...clean,
        last_reason: '28 of 500 sent; the limit grows once 50% of it is used',
        history: [day('2026-12-12', 140, { outcome: 'held', happened: 'held at day 1' })]
      })
    ).toEqual({
      kind: 'held',
      reason: '28 of 500 sent; the limit grows once 50% of it is used',
      clean: 3268,
      bad: 2228
    })
  })

  it('ignores a held day that a later day has overtaken', () => {
    expect(
      tomorrowNote({
        state: 'active',
        ...clean,
        history: [
          day('2026-12-12', 140, { outcome: 'grew', happened: 'grew to day 6' }),
          day('2026-12-11', 140, { outcome: 'held', happened: 'Stayed at 500' })
        ]
      })
    ).toEqual({ kind: 'both', clean: 3268, bad: 2228 })
  })

  it('says nothing when the server did not answer the limits', () => {
    expect(tomorrowNote({ state: 'active' })).toBeUndefined()
    expect(tomorrowNote({ ...stopped })).toBeUndefined()
  })
})

describe('the bounce bar', () => {
  it('runs from 0 to twice the threshold, with the threshold in the middle', () => {
    const calm = bounceBar(1.6, 5)
    expect(calm.fillPercent).toBeCloseTo(16, 6)
    expect(calm).toMatchObject({ markPercent: 50, over: false })
    const stopped = bounceBar(6.2, 5)
    expect(stopped.fillPercent).toBeCloseTo(62, 6)
    expect(stopped).toMatchObject({ markPercent: 50, over: true })
  })

  it('is red from the threshold on, the threshold itself included', () => {
    expect(bounceBar(4.9, 5).over).toBe(false)
    expect(bounceBar(5, 5).over).toBe(true)
  })

  it('never fills past its end, and is empty with no rate', () => {
    expect(bounceBar(12, 5).fillPercent).toBe(100)
    expect(bounceBar(undefined, 5)).toEqual({ fillPercent: 0, markPercent: 50, over: false })
    expect(bounceBar(2, 4).fillPercent).toBe(25)
  })

  it('shows a rate with one decimal', () => {
    expect(formatPercent(1.6)).toBe('1.6')
    expect(formatPercent(5)).toBe('5.0')
    expect(formatPercent(0.04)).toBe('0.0')
  })
})

describe('the last 14 days', () => {
  it('labels a UTC day as it is, without converting it', () => {
    expect(historyDayLabel('2026-12-08', UTC_DAY, 'UTC')).toBe('8 Dec')
    expect(historyDayLabel('2026-11-29', UTC_DAY, 'UTC')).toBe('29 Nov')
  })

  it('draws the oldest day left and today right, tall by sends against the largest day', () => {
    const bars = historyBars([
      day('2026-12-12', 50),
      day('2026-12-11', 200),
      day('2026-12-10', 100)
    ], UTC_DAY, 'UTC')
    expect(bars.map((bar) => bar.label)).toEqual(['10 Dec', '11 Dec', '12 Dec'])
    expect(bars.map((bar) => bar.heightPercent)).toEqual([50, 100, 25])
  })

  it('tells stopped, no emails, stayed the same and sent apart', () => {
    const bars = historyBars([
      day('2026-12-12', 140, { outcome: 'held' }),
      day('2026-12-11', 700, { stopped: true, bounced_pct: 6.2 }),
      day('2026-12-10', 0),
      day('2026-12-09', 600, { outcome: 'grew' }),
      day('2026-12-08', 0, { outcome: 'held' })
    ], UTC_DAY, 'UTC')
    expect(bars.map((bar) => bar.kind)).toEqual(['none', 'sent', 'none', 'stopped', 'held'])
  })

  it('keeps what the tooltip says: the limit, the bounce share and what happened', () => {
    const [bar] = historyBars([
      day('2026-12-12', 764, { limit: 781, bounced_pct: 6.2, happened: 'stopped at 11:12', stopped: true })
    ], UTC_DAY, 'UTC')
    expect(bar).toMatchObject({ sent: 764, limit: 781, bouncedPct: 6.2, happened: 'stopped at 11:12' })
  })

  it('draws no more than 14 days, the newest ones', () => {
    const history = Array.from({ length: 16 }, (_, index) =>
      day(`2026-12-${String(16 - index).padStart(2, '0')}`, 10)
    )
    const bars = historyBars(history, UTC_DAY, 'UTC')
    expect(bars).toHaveLength(14)
    expect(bars[0].date).toBe('2026-12-03')
    expect(bars[13].date).toBe('2026-12-16')
  })

  it('draws nothing for no history', () => {
    expect(historyBars(undefined, UTC_DAY, 'UTC')).toEqual([])
    expect(historyBars([], UTC_DAY, 'UTC')).toEqual([])
  })

  it('counts the stops, oldest first, with the share that bounced', () => {
    expect(
      stopsSummary([
        day('2026-12-12', 764, { stopped: true, bounced_pct: 6.2 }),
        day('2026-12-10', 500, { stopped: false }),
        day('2026-12-08', 500, { stopped: true, bounced_pct: 5.4 })
      ], UTC_DAY, 'UTC')
    ).toEqual({
      count: 2,
      days: [
        { label: '8 Dec', pct: 5.4 },
        { label: '12 Dec', pct: 6.2 }
      ]
    })
  })

  it('counts no stops when the server says none stopped, and guesses nothing when it does not say', () => {
    expect(stopsSummary([day('2026-12-12', 764, { stopped: false })], UTC_DAY, 'UTC')).toEqual({ count: 0, days: [] })
    expect(stopsSummary([day('2026-12-12', 764)], UTC_DAY, 'UTC')).toBeUndefined()
    expect(stopsSummary(undefined, UTC_DAY, 'UTC')).toBeUndefined()
  })
})

describe('warmupColumn', () => {
  it('is absent for a server without the new fields', () => {
    expect(warmupColumn({})).toBeUndefined()
  })

  it('says off when the warm-up is off', () => {
    expect(warmupColumn({ warmup_enabled: false, warmup_day: 4, warmup_steps: STEPS })).toEqual({ kind: 'off' })
  })

  it('says day 12 growing inside the scale', () => {
    expect(warmupColumn({ warmup_enabled: true, warmup_day: 12, warmup_steps: STEPS })).toEqual({
      kind: 'on',
      day: 12,
      outcome: 'growing',
      growthPct: undefined
    })
  })

  it('says day 23 growing 3% a day after the scale', () => {
    expect(warmupColumn({ warmup_enabled: true, warmup_day: 23, warmup_steps: STEPS })).toEqual({
      kind: 'on',
      day: 23,
      outcome: 'growing',
      growthPct: 3
    })
  })

  it('says the limit stayed after a held day and was cut after a bad one', () => {
    expect(
      warmupColumn({
        warmup_enabled: true,
        warmup_day: 3,
        warmup_steps: STEPS,
        history: [day('2026-12-12', 10, { outcome: 'held' })]
      })
    ).toMatchObject({ outcome: 'stayed', growthPct: undefined })
    expect(
      warmupColumn({
        warmup_enabled: true,
        warmup_day: 23,
        warmup_steps: STEPS,
        history: [day('2026-12-12', 10, { outcome: 'stepped_back' })]
      })
    ).toMatchObject({ outcome: 'cut', growthPct: undefined })
  })
})

describe('the history when the day starts at 22:00 UTC', () => {
  const day = sendingDayOf({ sending_day_reset_utc: '22:00' })

  it('names a day by the date in Brisbane when it began, not by its UTC date', () => {
    expect(historyDayLabel('2026-12-12', day, 'Australia/Brisbane')).toBe('13 Dec')
    expect(historyDayLabel('2026-12-12', day, 'UTC')).toBe('12 Dec')
  })

  it('knows today by the sending day, not by the UTC date', () => {
    const history = [{ date: '2026-12-12' }] as never
    expect(endsToday(history, day, new Date('2026-12-13T03:00:00Z'))).toBe(true)
    expect(endsToday(history, day, new Date('2026-12-13T22:30:00Z'))).toBe(false)
  })
})
