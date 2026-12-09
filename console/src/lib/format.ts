import dayjs from './dayjs'

/** What a figure reads as when there is nothing to show: one glyph on every page, an en dash. */
export const NO_DATA = '–'

/**
 * A whole number with its thousands separators, in the reader's locale. NO_DATA for a count
 * that did not arrive (missing, null, NaN or infinite), so one absent field in a payload reads
 * as no data instead of throwing and taking the page down with it.
 */
export function formatCount(count: number | null | undefined): string {
  if (typeof count !== 'number' || !Number.isFinite(count)) return NO_DATA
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
export function formatRate(part: number | null | undefined, whole: number | null | undefined): string {
  if (typeof part !== 'number' || typeof whole !== 'number') return NO_DATA
  if (!whole || whole < 0) return NO_DATA
  const percentage = (part / whole) * 100
  return Number.isFinite(percentage) ? formatPercent(percentage) : NO_DATA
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
