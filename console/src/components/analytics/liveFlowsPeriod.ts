import dayjs from '../../lib/dayjs'
import type { AutomationStatsRange } from '../automations/AutomationStatsDrawer'

/**
 * The instants the dashboard's period stands for, read the way the email metrics chart
 * above reads it (pkg/analytics/sql_builder.go): timeRange is [first day, last day], both
 * YYYY-MM-DD, and a bare date names a whole day in the selected timezone, so the period runs
 * from the start of the first day up to, and not including, the start of the day after the
 * last. AnalyticsPage passes tomorrow in the browser's own timezone as the last day, which is
 * how today ends up inside the range whichever timezone is selected; this does not assume
 * the last day is tomorrow in the selected timezone. `to` is exclusive.
 *
 * An unknown timezone reads as UTC. The label names the days the period covers, with the
 * last day clamped to today in the selected timezone (`now` is only there for tests).
 */
export function liveFlowsPeriod(
  timeRange: [string, string],
  timezone: string,
  now: Date = new Date()
): AutomationStatsRange {
  // Calendar arithmetic on the date text itself, so a daylight-saving change never moves it.
  const dayAfterLast = dayjs.utc(timeRange[1]).add(1, 'day').format('YYYY-MM-DD')
  const read = (zone: string) => {
    const today = dayjs(now).tz(zone).format('YYYY-MM-DD')
    return {
      from: dayjs.tz(timeRange[0], zone).toISOString(),
      to: dayjs.tz(dayAfterLast, zone).toISOString(),
      today
    }
  }
  let bounds: ReturnType<typeof read>
  try {
    bounds = read(timezone)
  } catch {
    bounds = read('UTC')
  }

  const lastDay = timeRange[1] < bounds.today ? timeRange[1] : bounds.today
  const endDay = lastDay < timeRange[0] ? timeRange[0] : lastDay
  const label = `${dayjs(timeRange[0]).format('ll')} \u2013 ${dayjs(endDay).format('ll')}`
  return { from: bounds.from, to: bounds.to, label }
}
