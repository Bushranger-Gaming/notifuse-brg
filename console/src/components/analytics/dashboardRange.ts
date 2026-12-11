import dayjs from '../../lib/dayjs'
import { nowInTimezone } from '../../lib/workspaceTimezone'

export type DashboardPeriod = '7D' | '14D' | '30D' | '90D'

const PERIOD_DAYS: Record<DashboardPeriod, number> = { '7D': 7, '14D': 14, '30D': 30, '90D': 90 }

/**
 * The dashboard's period as [first day, last day], both YYYY-MM-DD. The last day is today,
 * and the first is the day the period starts on, so "14D" is exactly 14 calendar days, all
 * counted in the dashboard's timezone — a browser in Malta at 21:00 on the 11th is already
 * on the 12th in Brisbane. The days are counted on the dates themselves, so a
 * daylight-saving change in the period never moves a bound.
 *
 * Consumers that need instants build them from these days: an aggregate `inDateRange`
 * filter takes the full instants from `dashboardRangeBounds`, while a bucketed
 * `timeDimensions.dateRange` takes the bare days and lets the server widen them in the
 * query's timezone (pkg/analytics/sql_builder.go). Analytics' date-only end bounds are
 * inclusive, so ending on today keeps today inside every period without counting a
 * tomorrow that has no rows yet.
 */
export function dashboardTimeRange(
  period: DashboardPeriod,
  timezone: string,
  now?: Date
): [string, string] {
  const today = nowInTimezone(timezone, now).format('YYYY-MM-DD')
  // Calendar arithmetic on the date text itself, so a DST change never moves a bound.
  const first = dayjs.utc(today).subtract((PERIOD_DAYS[period] ?? 30) - 1, 'day')
  return [first.format('YYYY-MM-DD'), today]
}

/**
 * The period's bounds as the RFC3339 instants an `inDateRange` filter needs. The server
 * compares filter values verbatim (it does NOT read the query's `timezone` for them), so a
 * bare YYYY-MM-DD would be read in the database session's zone and cut the day at the wrong
 * hour for any workspace east or west of it. `to` is the end of the last day in `timezone`,
 * so the filter covers the same span the chart's bare-day range does. An unknown timezone
 * reads as UTC.
 */
export function dashboardRangeBounds(
  timeRange: [string, string],
  timezone: string
): [string, string] {
  const read = (zone: string): [string, string] => [
    dayjs.tz(timeRange[0], zone).startOf('day').toISOString(),
    dayjs.tz(timeRange[1], zone).endOf('day').toISOString()
  ]
  try {
    return read(timezone)
  } catch {
    return read('UTC')
  }
}
