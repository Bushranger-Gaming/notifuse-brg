import dayjs from '../../lib/dayjs'
import { nowInTimezone } from '../../lib/workspaceTimezone'

export type DashboardPeriod = '7D' | '14D' | '30D' | '90D'

const PERIOD_DAYS: Record<DashboardPeriod, number> = { '7D': 7, '14D': 14, '30D': 30, '90D': 90 }

/**
 * The dashboard's period as [first day, last day], both YYYY-MM-DD. The last day is tomorrow
 * (so today is always inside the range), and "today" is today on the wall clock of the
 * dashboard's timezone, not of the browser: a browser in Malta at 21:00 on the 11th is
 * already on the 12th in Brisbane. The days are counted on the dates themselves, so a
 * daylight-saving change in the period never moves a bound.
 */
export function dashboardTimeRange(
  period: DashboardPeriod,
  timezone: string,
  now?: Date
): [string, string] {
  const today = nowInTimezone(timezone, now).format('YYYY-MM-DD')
  const last = dayjs.utc(today).add(1, 'day')
  const first = last.subtract(PERIOD_DAYS[period] ?? 30, 'day')
  return [first.format('YYYY-MM-DD'), last.format('YYYY-MM-DD')]
}
