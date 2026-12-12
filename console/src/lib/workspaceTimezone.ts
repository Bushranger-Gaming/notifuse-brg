import dayjs from './dayjs'
import { getBrowserTimezone } from './timezoneNormalizer'

/**
 * The one place that decides which timezone a console page shows.
 *
 * The rule: a workspace's own timezone setting is the zone every page defaults to, whatever
 * zone the browser is in. The browser's zone is only the fallback for a workspace that has no
 * (usable) timezone, and UTC is the last resort when even the browser does not report one.
 * Nothing in the console reads the browser's zone to pick a default any other way; the
 * create-workspace and setup screens are the exception, because there is no workspace yet
 * (see getBrowserTimezone's callers).
 *
 * `useWorkspaceTimezone` (src/hooks/useWorkspaceTimezone.ts) is the React side of this file.
 */

/** True when `zone` names a timezone the runtime can format in. */
export function isValidTimezone(zone: string | null | undefined): zone is string {
  if (!zone) return false
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: zone })
    return true
  } catch {
    return false
  }
}

/**
 * The zone a page shows for a workspace: the workspace's timezone setting, else the
 * browser's zone, else UTC.
 */
export function resolveWorkspaceTimezone(workspaceTimezone: string | null | undefined): string {
  if (isValidTimezone(workspaceTimezone)) return workspaceTimezone
  const browserTimezone = getBrowserTimezone()
  return isValidTimezone(browserTimezone) ? browserTimezone : 'UTC'
}

/** The moment `value` in `timezone`, as a dayjs. An unknown zone reads as the workspace default. */
export function inTimezone(value: dayjs.ConfigType, timezone: string | null | undefined): dayjs.Dayjs {
  return dayjs(value).tz(resolveWorkspaceTimezone(timezone))
}

/** `value` formatted with a dayjs format string, on the wall clock of `timezone`. */
export function formatInTimezone(
  value: dayjs.ConfigType,
  timezone: string | null | undefined,
  format: string
): string {
  return inTimezone(value, timezone).format(format)
}

/** Now (or `now`, for tests), on the wall clock of `timezone`. */
export function nowInTimezone(timezone: string | null | undefined, now?: Date): dayjs.Dayjs {
  return inTimezone(now, timezone)
}

/**
 * Whole calendar days from today until `value`, both read on the wall clock of `timezone`:
 * 0 means `value` is today, 1 tomorrow, negative in the past. A truncated 24-hour duration
 * would call 23 hours until midnight "0 days" regardless of what the clocks say, so the
 * count is taken between calendar dates instead — 23:00 today to 01:00 tomorrow is 1 day.
 */
export function calendarDaysUntil(
  value: dayjs.ConfigType,
  timezone: string | null | undefined,
  now?: Date
): number {
  return inTimezone(value, timezone)
    .startOf('day')
    .diff(nowInTimezone(timezone, now).startOf('day'), 'day')
}

/**
 * The calendar date of `value` on the wall clock of `timezone`, in the reader's locale
 * (what `toLocaleDateString()` gives, but for the workspace's zone instead of the browser's).
 */
export function formatDateInTimezone(
  value: string | number | Date,
  timezone: string | null | undefined
): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return ''
  return date.toLocaleDateString(undefined, { timeZone: resolveWorkspaceTimezone(timezone) })
}

/**
 * True when the wall time `date` `time` (e.g. `'2026-03-08'`, `'02:30'`) actually exists on
 * `timezone`'s clock. A zone that springs forward skips its wall times whole: New York's
 * 02:30 on the morning of the change never happens, and serialising it anyway would save
 * 03:30 an hour later without anyone choosing that. A zone that falls back repeats wall
 * times; dayjs resolves the duplicate to the later (standard-time) occurrence, which this
 * helper accepts — one of the two is as good a reading of "01:30" as any.
 */
export function localWallTimeExists(date: string, time: string, timezone: string): boolean {
  if (!isValidTimezone(timezone)) return false
  const wall = `${date} ${time}`
  return dayjs.tz(wall, timezone).format('YYYY-MM-DD HH:mm') === wall
}

/**
 * The zone a person picked for a workspace during this visit, by workspace id. Memory only:
 * it is never written to localStorage, the URL or the server, so a reload (or a sign-out)
 * puts every page back on the workspace's own timezone.
 */
const sessionChoices = new Map<string, string>()
const sessionListeners = new Set<() => void>()

export function getSessionTimezone(workspaceId: string | undefined): string | undefined {
  return workspaceId ? sessionChoices.get(workspaceId) : undefined
}

export function setSessionTimezone(workspaceId: string, timezone: string): void {
  if (!isValidTimezone(timezone) || sessionChoices.get(workspaceId) === timezone) return
  sessionChoices.set(workspaceId, timezone)
  sessionListeners.forEach((listener) => listener())
}

/** Forget every pick, so each workspace is back on its own timezone. */
export function clearSessionTimezones(): void {
  if (sessionChoices.size === 0) return
  sessionChoices.clear()
  sessionListeners.forEach((listener) => listener())
}

export function subscribeSessionTimezones(listener: () => void): () => void {
  sessionListeners.add(listener)
  return () => {
    sessionListeners.delete(listener)
  }
}
