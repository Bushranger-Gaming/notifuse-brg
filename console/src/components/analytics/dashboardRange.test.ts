import { describe, it, expect } from 'vitest'
import { browserIsIn } from '../../__tests__/browserTimezone'
import { dashboardRangeBounds, dashboardTimeRange } from './dashboardRange'

browserIsIn('Europe/Malta')

// 20:00 UTC on 11 December 2026: the 11th in Malta (21:00) and the 12th in Brisbane (06:00)
const NOW = new Date('2026-12-11T20:00:00Z')

describe('dashboardTimeRange', () => {
  it('ends today on the wall clock of the dashboard zone', () => {
    expect(dashboardTimeRange('14D', 'Australia/Brisbane', NOW)).toEqual([
      '2026-11-29',
      '2026-12-12'
    ])
    expect(dashboardTimeRange('14D', 'Europe/Malta', NOW)).toEqual(['2026-11-28', '2026-12-11'])
  })

  it('counts exactly the chosen number of days back from today', () => {
    expect(dashboardTimeRange('7D', 'UTC', NOW)).toEqual(['2026-12-05', '2026-12-11'])
    expect(dashboardTimeRange('30D', 'UTC', NOW)).toEqual(['2026-11-12', '2026-12-11'])
    expect(dashboardTimeRange('90D', 'UTC', NOW)).toEqual(['2026-09-13', '2026-12-11'])
  })

  it('counts days on the dates, so a daylight-saving change inside the period moves nothing', () => {
    // Sydney moves its clocks forward on 4 October 2026: it is noon on the 5th there
    const now = new Date('2026-10-05T01:00:00Z')
    expect(dashboardTimeRange('7D', 'Australia/Sydney', now)).toEqual(['2026-09-29', '2026-10-05'])
  })
})

describe('dashboardRangeBounds', () => {
  it('widens the days to whole-day instants in the dashboard zone, not the browser zone', () => {
    // The browser is in Malta; the bounds must still be Brisbane's midnight. On the old
    // bare-date filter the server read the bounds in its own session zone and cut the
    // first and last day at the wrong hour.
    const [from, to] = dashboardRangeBounds(['2026-11-29', '2026-12-12'], 'Australia/Brisbane')
    expect(from).toBe('2026-11-28T14:00:00.000Z') // 29 Nov 00:00 in Brisbane (UTC+10)
    expect(to).toBe('2026-12-12T13:59:59.999Z') // 12 Dec 23:59:59.999 in Brisbane
  })

  it('crosses a daylight-saving boundary with the zone, not a fixed offset', () => {
    // Brisbane has no DST but Sydney does: 29 Nov is UTC+11 (AEDT) and 3 Dec falls back to
    // UTC+10 (AEST) on the 4th, so the start instant must move with the wall clock.
    const [from] = dashboardRangeBounds(['2026-11-29', '2026-12-03'], 'Australia/Sydney')
    expect(from).toBe('2026-11-28T13:00:00.000Z') // 29 Nov 00:00 AEDT (UTC+11)
  })

  it('reads an unknown timezone as UTC', () => {
    const [from, to] = dashboardRangeBounds(['2026-12-05', '2026-12-11'], 'Mars/Olympus')
    expect(from).toBe('2026-12-05T00:00:00.000Z')
    expect(to).toBe('2026-12-11T23:59:59.999Z')
  })
})
