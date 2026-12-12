import { describe, it, expect } from 'vitest'
import { browserIsIn } from '../../__tests__/browserTimezone'
import { publicationPayload } from './PublishModal'
import dayjs from '../../lib/dayjs'

// What lands in the publish call must be the instant the operator picked on the picked
// zone's clock — and a wall time the zone skips must be refused, not silently shifted an
// hour. The "browser" here is in Malta; nothing below may depend on it.
browserIsIn('Europe/Malta')

const values = (date: string, time: string, timezone: string) => ({
  publication_date: dayjs(`${date}T12:00:00Z`),
  publication_time: time,
  timezone
})

describe('publicationPayload', () => {
  it('saves the picked wall time as an instant on the picked zone clock', () => {
    const saved = publicationPayload(values('2026-06-01', '09:30', 'Australia/Brisbane'))
    expect('payload' in saved && saved.payload).toEqual({
      published_at: '2026-05-31T23:30:00.000Z', // 09:30 in Brisbane is 23:30 the day before, UTC
      timezone: 'Australia/Brisbane'
    })
  })

  it('refuses a wall time a spring-forward change skips, instead of saving an hour later', () => {
    // New York springs forward on 8 March 2026, 02:00 -> 03:00: 02:30 never happens, and
    // the old code saved it as 03:30 anyway
    const saved = publicationPayload(values('2026-03-08', '02:30', 'America/New_York'))
    expect('problem' in saved).toBe(true)
    if ('problem' in saved) expect(saved.problem).toContain('does not exist in America/New_York')
  })

  it('accepts a wall time a fall-back change repeats, read as its later occurrence', () => {
    // New York falls back on 1 November 2026, 02:00 -> 01:00: 01:30 happens twice
    const saved = publicationPayload(values('2026-11-01', '01:30', 'America/New_York'))
    expect('payload' in saved && saved.payload.published_at).toBe('2026-11-01T06:30:00.000Z')
  })
})
