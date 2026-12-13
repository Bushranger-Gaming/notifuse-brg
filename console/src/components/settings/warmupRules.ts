import dayjs from '../../lib/dayjs'
import { inTimezone, resolveWorkspaceTimezone } from '../../lib/workspaceTimezone'
import type {
  SenderDomainView,
  SenderHistoryDay,
  WarmupStep
} from '../../services/api/senderDomains'
import type { SendingRules } from '../../services/api/workspace'

/**
 * The rules of the warm-up card, as pure functions. The server owns every limit: nothing
 * here works out a day's cap, it only picks which of the numbers the server answered to show,
 * and checks the scale the way the server will before it is sent.
 */

/** A step as the form holds it: either number may be empty while a person types. */
export interface StepDraft {
  until_day: number | null
  growth_pct: number | null
}

/** The first day a growth step can cover: day 1 is the start limit. */
export const FIRST_STEP_DAY = 2

/** The server's bounds, which the form checks first so a refusal comes from the field. */
export const MAX_GROWTH_PCT = 100
export const MAX_BAD_DAY_CUT_PCT = 90
export const MAX_MIN_USE_PCT = 100
export const MIN_STOP_THRESHOLD_PCT = 1
export const MAX_STOP_THRESHOLD_PCT = 50

/** The days of history the card draws. */
export const HISTORY_DAYS = 14

/** The last day any step covers, the "14" of "Day 12 of 14"; undefined for a scale with no end only. */
export function lastScaleDay(steps: readonly WarmupStep[] | undefined): number | undefined {
  const days = (steps ?? [])
    .map((step) => step.until_day)
    .filter((day): day is number => typeof day === 'number')
  return days.length === 0 ? undefined : Math.max(...days)
}

/** The growth of the last step, the one that goes on forever. */
export function endlessGrowth(steps: readonly WarmupStep[] | undefined): number | undefined {
  return steps && steps.length > 0 ? steps[steps.length - 1].growth_pct : undefined
}

export type WarmupProgress =
  | { kind: 'inside'; day: number; total: number }
  | { kind: 'beyond'; day: number; growthPct: number }

/**
 * Where a domain is on its scale: inside it ("Day 12 of 14") while the day is within the
 * last step that has an end, beyond it ("Day 23, growing 3% a day") after. Undefined when the
 * day or the scale is not known.
 */
export function warmupProgress(
  day: number | undefined,
  steps: readonly WarmupStep[] | undefined
): WarmupProgress | undefined {
  if (day === undefined || day === null) return undefined
  const growthPct = endlessGrowth(steps)
  if (growthPct === undefined) return undefined
  const total = lastScaleDay(steps)
  return total !== undefined && day <= total
    ? { kind: 'inside', day, total }
    : { kind: 'beyond', day, growthPct }
}

export interface StepRow {
  /** The first day the step covers, worked out from the step before; undefined when that one is not a whole number. */
  from: number | undefined
  until: number | null
  growth: number | null
}

/** The lines of "How the limit grows": the first day of a step is the day after the step before ended. */
export function stepRows(steps: readonly StepDraft[]): StepRow[] {
  return steps.map((step, index) => {
    const before = index === 0 ? undefined : steps[index - 1].until_day
    return {
      from:
        index === 0
          ? FIRST_STEP_DAY
          : typeof before === 'number' && Number.isInteger(before)
            ? before + 1
            : undefined,
      until: step.until_day,
      growth: step.growth_pct
    }
  })
}

export type UntilFault = 'missing' | 'not_whole' | 'too_small' | 'not_rising' | 'must_be_empty'
export type GrowthFault = 'missing' | 'range'

export interface StepFaults {
  until?: UntilFault
  growth?: GrowthFault
}

/** Whether `value` is a number from `min` to `max`, both included. */
export const isPercentIn = (value: number | null | undefined, min: number, max: number): boolean =>
  typeof value === 'number' && Number.isFinite(value) && value >= min && value <= max

/**
 * What the server would refuse in the scale, per step: last days are whole numbers from 2 and
 * strictly rising, percentages 0 to 100, and the last step has no last day. An entry is
 * empty for a step with nothing wrong.
 */
export function validateSteps(steps: readonly StepDraft[]): StepFaults[] {
  return steps.map((step, index) => {
    const faults: StepFaults = {}
    const isLast = index === steps.length - 1
    if (isLast) {
      if (step.until_day !== null && step.until_day !== undefined) faults.until = 'must_be_empty'
    } else if (step.until_day === null || step.until_day === undefined) {
      faults.until = 'missing'
    } else if (!Number.isInteger(step.until_day)) {
      faults.until = 'not_whole'
    } else {
      const before = index === 0 ? undefined : steps[index - 1].until_day
      if (index === 0) {
        if (step.until_day < FIRST_STEP_DAY) faults.until = 'too_small'
      } else if (typeof before === 'number' && Number.isInteger(before)) {
        // The step before is judged on its own line.
        if (step.until_day <= before) faults.until = 'not_rising'
      } else if (step.until_day < FIRST_STEP_DAY) {
        faults.until = 'too_small'
      }
    }
    if (step.growth_pct === null || step.growth_pct === undefined) faults.growth = 'missing'
    else if (!isPercentIn(step.growth_pct, 0, MAX_GROWTH_PCT)) faults.growth = 'range'
    return faults
  })
}

/** The scale with every missing last day written as the null the server reads as no end. */
export function withNullEnd(steps: readonly StepDraft[] | undefined): StepDraft[] | undefined {
  return steps?.map((step) => ({ until_day: step.until_day ?? null, growth_pct: step.growth_pct }))
}

/** Whether two scales are the same by content, so a drawer opened and saved untouched writes nothing. */
export function sameSteps(
  a: readonly StepDraft[] | undefined,
  b: readonly StepDraft[] | undefined
): boolean {
  if (a === undefined || b === undefined) return a === b
  return (
    a.length === b.length &&
    a.every(
      (step, index) =>
        step.until_day === b[index].until_day && step.growth_pct === b[index].growth_pct
    )
  )
}

/** The city of a timezone name: the part after the "/", "_" read as a space. "Australia/Brisbane" gives "Brisbane". */
export function cityOf(timezone: string): string {
  const name = timezone.slice(timezone.lastIndexOf('/') + 1)
  return name.replace(/_/g, ' ')
}

const DAY_MS = 24 * 60 * 60 * 1000

/** The turn of a sending day nobody has changed: 22:00 UTC, 08:00 in Brisbane (internal/domain/sending_day.go). */
const DEFAULT_RESET = 22 * 60 * 60 * 1000

/** "22:00" as the milliseconds after midnight UTC; a missing or unreadable value is the default, as on the server. */
const resetOffset = (value: string | undefined): number => {
  const parts = /^([01]\d|2[0-3]):([0-5]\d)$/.exec(value ?? '')
  return parts ? (Number(parts[1]) * 60 + Number(parts[2])) * 60 * 1000 : DEFAULT_RESET
}

const utcDate = (at: number): string => new Date(at).toISOString().slice(0, 10)

/** The start of the sending day that holds `at`, for a reset that does not change. */
const plainDayStart = (at: number, offset: number): number =>
  Math.floor((at - offset) / DAY_MS) * DAY_MS + offset

/**
 * When the sending day turns, as the server reads it (internal/domain/sending_day.go): from one
 * reset to the next, and while a change of the reset takes over, the old one until `from`.
 */
export interface SendingDay {
  offset: number
  change?: { previous: number; from: number }
}

export function sendingDayOf(
  rules: Pick<SendingRules, 'sending_day_reset_utc' | 'sending_day_reset_change'>
): SendingDay {
  const offset = resetOffset(rules.sending_day_reset_utc)
  const from = Date.parse(rules.sending_day_reset_change?.effective_from ?? '')
  return Number.isNaN(from)
    ? { offset }
    : { offset, change: { previous: resetOffset(rules.sending_day_reset_change?.previous_utc), from } }
}

/** When the sending day that holds `now` began. */
export function currentDayStart(day: SendingDay, now: Date = new Date()): Date {
  const at = now.getTime()
  const { offset, change } = day
  if (!change) return new Date(plainDayStart(at, offset))
  if (at < change.from) return new Date(plainDayStart(at, change.previous))
  // The first day under the new reset never shares a date with the day after it: then it is one day longer.
  let end = plainDayStart(change.from, offset) + DAY_MS
  if (utcDate(end) === utcDate(change.from)) end += DAY_MS
  return new Date(at < end ? change.from : plainDayStart(at, offset))
}

/** When a day of the history began: the server names a day by the UTC date its start falls on. */
export function dayStartOf(date: string, day: SendingDay): Date {
  const midnight = Date.parse(`${date}T00:00:00Z`)
  const { offset, change } = day
  if (change) {
    if (date === utcDate(change.from)) return new Date(change.from)
    if (midnight < change.from) return new Date(midnight + change.previous)
  }
  return new Date(midnight + offset)
}

/**
 * When the sending day begins on the workspace's clock, with the name of the zone's city and the
 * same moment in UTC: "08:00", "Brisbane", "22:00". `now` decides which date's offset applies, and
 * whether a change of the reset is in force yet: until then the days still begin at the old one.
 */
export function sendingDayStart(
  timezone: string,
  day: SendingDay,
  now: Date = new Date()
): { time: string; city: string; utc: string } {
  const zone = resolveWorkspaceTimezone(timezone)
  const { offset, change } = day
  const inForce = change && now.getTime() < change.from ? change.previous : offset
  const turns = new Date(Date.parse(`${utcDate(now.getTime())}T00:00:00Z`) + inForce)
  return {
    time: inTimezone(turns, zone).format('HH:mm'),
    city: cityOf(zone),
    utc: dayjs.utc(turns).format('HH:mm')
  }
}

/** The stop of the day is the state the gate holds a domain in, with an end the server named. */
export const isStoppedToday = (
  view: Pick<SenderDomainView, 'state' | 'state_resumes_at'>
): boolean => view.state === 'held_gate' && Boolean(view.state_resumes_at)

/**
 * The newest day the warm-up judged: the first of the history, which comes newest first, that
 * has an outcome. Today has an empty one, because it is judged only once it is over.
 */
export function lastJudgedDay(
  history: readonly SenderHistoryDay[] | undefined
): SenderHistoryDay | undefined {
  return (history ?? []).find((day) => Boolean(day.outcome))
}

/**
 * The number under "Tomorrow's limit": the clean one, except for a domain stopped today,
 * which tomorrow starts from the bad day's. Never worked out here.
 */
export function tomorrowsLimit(
  view: Pick<
    SenderDomainView,
    'state' | 'state_resumes_at' | 'tomorrows_cap_if_clean' | 'tomorrows_cap_if_bad'
  >
): number | undefined {
  return isStoppedToday(view) ? view.tomorrows_cap_if_bad : view.tomorrows_cap_if_clean
}

export type TomorrowNote =
  | { kind: 'bad_day'; limit: number }
  | { kind: 'held_by_hand'; limit: number; grown: number; bad?: number }
  | { kind: 'held'; reason?: string; clean?: number; bad?: number }
  | { kind: 'both'; clean: number; bad: number }

/**
 * The sentence under the three numbers. A domain stopped today says tomorrow's limit follows
 * from the bad day. One somebody holds says that it stays, and what it would have grown to. Otherwise both numbers, after the reason the server gave when the newest
 * judged day held the limit. Undefined when the server did not answer them.
 */
export function tomorrowNote(
  view: Pick<
    SenderDomainView,
    | 'state'
    | 'state_resumes_at'
    | 'tomorrows_cap_if_clean'
    | 'tomorrows_cap_if_bad'
    | 'tomorrows_cap_without_hold'
    | 'history'
    | 'last_reason'
  >
): TomorrowNote | undefined {
  if (isStoppedToday(view)) {
    return view.tomorrows_cap_if_bad === undefined
      ? undefined
      : { kind: 'bad_day', limit: view.tomorrows_cap_if_bad }
  }
  // The server answers the number without the hold only while somebody holds the warm-up.
  if (view.tomorrows_cap_without_hold !== undefined && view.tomorrows_cap_if_clean !== undefined) {
    return {
      kind: 'held_by_hand',
      limit: view.tomorrows_cap_if_clean,
      grown: view.tomorrows_cap_without_hold,
      bad: view.tomorrows_cap_if_bad
    }
  }
  const judged = lastJudgedDay(view.history)
  // The log of the day only says "held at day 1"; why is the engine's last reason.
  if (judged?.outcome === 'held') {
    return { kind: 'held', reason: view.last_reason || undefined, clean: view.tomorrows_cap_if_clean, bad: view.tomorrows_cap_if_bad }
  }
  if (view.tomorrows_cap_if_clean === undefined || view.tomorrows_cap_if_bad === undefined) {
    return undefined
  }
  return { kind: 'both', clean: view.tomorrows_cap_if_clean, bad: view.tomorrows_cap_if_bad }
}

export interface BounceBar {
  /** How full the bar is, 0 to 100: the bar runs from 0 to twice the threshold. */
  fillPercent: number
  /** Where the threshold mark sits, 0 to 100: always the middle. */
  markPercent: number
  /** Red from the threshold on. */
  over: boolean
}

export function bounceBar(rate: number | undefined, threshold: number): BounceBar {
  const filled = rate === undefined || rate < 0 ? 0 : (rate * 100) / (threshold * 2)
  return {
    fillPercent: Math.min(filled, 100),
    markPercent: 50,
    over: rate !== undefined && rate >= threshold
  }
}

/** "6.2", one decimal, as the table shows a bounce rate. */
export const formatPercent = (value: number): string => value.toFixed(1)

/**
 * "8 Dec": the date on the workspace's clock when the sending day began. The server names the day by
 * its UTC date, which in Brisbane is the date before once the day starts at 22:00 UTC.
 */
export const historyDayLabel = (date: string, day: SendingDay, timezone: string): string =>
  inTimezone(dayStartOf(date, day), resolveWorkspaceTimezone(timezone)).format('D MMM')

export type BarKind = 'sent' | 'stopped' | 'held' | 'none'

export interface HistoryBar {
  date: string
  label: string
  kind: BarKind
  /** Height against the largest day of the window, 0 to 100. */
  heightPercent: number
  sent: number
  limit?: number
  bouncedPct: number
  happened?: string
}

/**
 * The days to draw, oldest first, today last. A stopped day is red, a day with no emails a
 * short grey line, a day the limit stayed the same outlined, any other purple. Height is the
 * day's sends against the largest of the days drawn.
 */
export function historyBars(
  history: readonly SenderHistoryDay[] | undefined,
  sendingDay: SendingDay,
  timezone: string
): HistoryBar[] {
  const days = [...(history ?? []).slice(0, HISTORY_DAYS)].reverse()
  const largest = Math.max(0, ...days.map((day) => day.sent))
  return days.map((day) => ({
    date: day.date,
    label: historyDayLabel(day.date, sendingDay, timezone),
    kind: day.stopped
      ? 'stopped'
      : day.sent === 0
        ? 'none'
        : day.outcome === 'held'
          ? 'held'
          : 'sent',
    heightPercent: largest > 0 ? (day.sent / largest) * 100 : 0,
    sent: day.sent,
    limit: day.limit,
    bouncedPct: day.bounced_pct,
    happened: day.happened
  }))
}

/**
 * Whether the daily stop works for the domain: what the server worked out from the domain's own
 * choice and the workspace's setting. Undefined when the server has no stop at all.
 */
export const stopApplies = (
  view: Pick<SenderDomainView, 'bounce_stop_applies' | 'bounce_stop_enabled'>
): boolean | undefined => view.bounce_stop_applies ?? view.bounce_stop_enabled ?? undefined

/** Whether the newest day drawn is the sending day running now. */
export const endsToday = (
  history: readonly SenderHistoryDay[] | undefined,
  sendingDay: SendingDay,
  now: Date = new Date()
): boolean => history?.[0]?.date === utcDate(currentDayStart(sendingDay, now).getTime())

export interface StopsSummary {
  count: number
  /** The stopped days, oldest first, with the share that bounced. */
  days: { label: string; pct: number }[]
}

/**
 * The stops of the window. Undefined when the server sends no `stopped` on any day: "no stops"
 * would then be a guess.
 */
export function stopsSummary(
  history: readonly SenderHistoryDay[] | undefined,
  sendingDay: SendingDay,
  timezone: string
): StopsSummary | undefined {
  const days = [...(history ?? []).slice(0, HISTORY_DAYS)].reverse()
  if (days.every((day) => day.stopped === undefined)) return undefined
  const stopped = days.filter((day) => day.stopped)
  return {
    count: stopped.length,
    days: stopped.map((day) => ({ label: historyDayLabel(day.date, sendingDay, timezone), pct: day.bounced_pct }))
  }
}

export type WarmupColumn =
  | { kind: 'off' }
  | {
      kind: 'on'
      day?: number
      /** A held or cut day says so; any other day is growing. */
      outcome: 'growing' | 'stayed' | 'cut'
      /** The endless growth, once the day is past the last step with an end. */
      growthPct?: number
    }

/** What the table's Warm-up column says; undefined for a server without the new fields. */
export function warmupColumn(
  view: Pick<SenderDomainView, 'warmup_enabled' | 'warmup_day' | 'warmup_steps' | 'history'>
): WarmupColumn | undefined {
  if (view.warmup_enabled === undefined) return undefined
  if (!view.warmup_enabled) return { kind: 'off' }
  const judged = lastJudgedDay(view.history)?.outcome
  const outcome = judged === 'held' ? 'stayed' : judged === 'stepped_back' ? 'cut' : 'growing'
  const progress = warmupProgress(view.warmup_day, view.warmup_steps)
  return {
    kind: 'on',
    day: view.warmup_day,
    outcome,
    growthPct: outcome === 'growing' && progress?.kind === 'beyond' ? progress.growthPct : undefined
  }
}

/** Whether `value` is a whole number of at least `min`. */
export const isWholeFrom = (value: number | null | undefined, min: number): boolean =>
  typeof value === 'number' && Number.isInteger(value) && value >= min

/**
 * Whether the limit per minute on the integration is what holds the domain back today, lower than its
 * own limit. `perDay` is the server's estimate of what that allows in a day, read from its sentence
 * (it sends the number nowhere else); a sentence without one leaves it out.
 */
export function heldByIntegrationRate(
  view: Pick<SenderDomainView, 'binding_limit' | 'binding_limit_text'>
): { perDay?: number } | undefined {
  if (view.binding_limit !== 'provider_rate') return undefined
  const found = /(\d[\d,]*) a day/.exec(view.binding_limit_text ?? '')
  return found ? { perDay: Number(found[1].replace(/,/g, '')) } : {}
}
