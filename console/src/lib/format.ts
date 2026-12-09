import dayjs from './dayjs'

/** What a figure reads as when there is nothing to show: one glyph on every page, an en dash. */
export const NO_DATA = '–'

/** A whole number with its thousands separators, in the reader's locale. */
export function formatCount(count: number): string {
  return count.toLocaleString()
}

/**
 * A percentage the way every rate is shown: whole numbers from 10% up and for zero, one
 * decimal below that, so a small rate is not rounded away ("0.4%" reads as 0.4%, not 0%).
 */
export function formatPercent(percentage: number): string {
  return percentage === 0 || percentage >= 10
    ? `${Math.round(percentage)}%`
    : `${percentage.toFixed(1)}%`
}

/**
 * `part` as a percentage of `whole`, or NO_DATA when there is no whole to take a share of:
 * a rate over zero would read as a percentage of an unknown denominator.
 */
export function formatRate(part: number, whole: number): string {
  if (!whole || whole < 0) return NO_DATA
  return formatPercent((part / whole) * 100)
}

/**
 * A date and time the way every table shows it: `2026-12-09 15:42`, in the browser's time
 * zone (or UTC when asked). NO_DATA for a missing or unreadable value, so a dash never
 * stands in for a date in one place and an empty cell in another.
 */
export function formatDate(
  value: string | Date | null | undefined,
  options: { utc?: boolean } = {}
): string {
  if (!value) return NO_DATA
  const date = options.utc ? dayjs(value).utc() : dayjs(value)
  return date.isValid() ? date.format('YYYY-MM-DD HH:mm') : NO_DATA
}
