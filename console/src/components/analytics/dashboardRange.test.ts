import { describe, it, expect } from 'vitest'
import { browserIsIn } from '../../__tests__/browserTimezone'
import { dashboardTimeRange } from './dashboardRange'

browserIsIn('Europe/Malta')

// 20:00 UTC on 11 December 2026: the 11th in Malta (21:00) and the 12th in Brisbane (06:00)
const NOW = new Date('2026-12-11T20:00:00Z')

describe('dashboardTimeRange', () => {
  it('ends tomorrow on the wall clock of the dashboard zone', () => {
    expect(dashboardTimeRange('14D', 'Australia/Brisbane', NOW)).toEqual([
      '2026-11-29',
      '2026-12-13'
    ])
    expect(dashboardTimeRange('14D', 'Europe/Malta', NOW)).toEqual(['2026-11-28', '2026-12-12'])
  })

  it('counts the chosen number of days back from the last day', () => {
    expect(dashboardTimeRange('7D', 'UTC', NOW)).toEqual(['2026-12-05', '2026-12-12'])
    expect(dashboardTimeRange('30D', 'UTC', NOW)).toEqual(['2026-11-12', '2026-12-12'])
    expect(dashboardTimeRange('90D', 'UTC', NOW)).toEqual(['2026-09-13', '2026-12-12'])
  })

  it('counts days on the dates, so a daylight-saving change inside the period moves nothing', () => {
    // Sydney moves its clocks forward on 4 October 2026: it is noon on the 5th there
    const now = new Date('2026-10-05T01:00:00Z')
    expect(dashboardTimeRange('7D', 'Australia/Sydney', now)).toEqual(['2026-09-29', '2026-10-06'])
  })
})
