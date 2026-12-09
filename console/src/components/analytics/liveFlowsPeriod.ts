import dayjs from '../../lib/dayjs'
import type { AutomationStatsRange } from '../automations/AutomationStatsDrawer'

/**
 * The instants the dashboard's period stands for, in the chart's timezone: the start of the
 * first day, and the last millisecond before the day the range ends on (the page passes
 * tomorrow so that today is in). An unknown timezone reads as UTC.
 */
export function liveFlowsPeriod(
  timeRange: [string, string],
  timezone: string
): AutomationStatsRange {
  const label = `${dayjs(timeRange[0]).format('ll')} – ${dayjs(timeRange[1])
    .subtract(1, 'day')
    .format('ll')}`
  const bounds = (zone: string) => ({
    from: dayjs.tz(timeRange[0], zone).toISOString(),
    to: dayjs.tz(timeRange[1], zone).subtract(1, 'millisecond').toISOString()
  })
  try {
    return { ...bounds(timezone), label }
  } catch {
    return { ...bounds('UTC'), label }
  }
}
