import dayjs from '../../lib/dayjs'
import { formatInTimezone, inTimezone } from '../../lib/workspaceTimezone'
import { NO_DATA } from '../../lib/format'

/**
 * When an import started, on the workspace's clock: "11 Dec, 22:02", with the year when it is
 * not this year's. NO_DATA for a missing or unreadable value.
 */
export function formatStarted(
  value: string | undefined,
  timezone: string | null | undefined,
  now: Date = new Date()
): string {
  if (!value || !dayjs(value).isValid()) return NO_DATA
  const sameYear =
    formatInTimezone(value, timezone, 'YYYY') === formatInTimezone(now, timezone, 'YYYY')
  return formatInTimezone(value, timezone, sameYear ? 'D MMM, HH:mm' : 'D MMM YYYY, HH:mm')
}

/** True when the two moments are on the same calendar day of the workspace's clock. */
export function isSameDay(
  a: string | Date,
  b: string | Date,
  timezone: string | null | undefined
): boolean {
  return inTimezone(a, timezone).format('YYYY-MM-DD') === inTimezone(b, timezone).format('YYYY-MM-DD')
}

/** The clock time of a moment on the workspace's clock: "14:02". */
export function formatClock(value: string, timezone: string | null | undefined): string {
  return dayjs(value).isValid() ? formatInTimezone(value, timezone, 'HH:mm') : NO_DATA
}

/** The day and clock time of a moment on the workspace's clock: "Sun 13 Dec, 00:00". */
export function formatDayAndClock(value: string, timezone: string | null | undefined): string {
  return dayjs(value).isValid() ? formatInTimezone(value, timezone, 'ddd D MMM, HH:mm') : NO_DATA
}
