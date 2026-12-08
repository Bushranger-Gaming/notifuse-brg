import { describe, it, expect } from 'vitest'
import type { DestinationSlowdown, ThrottleSettings } from '../../services/api/types'
import {
  buildThrottle,
  filterActiveSlowdowns,
  throttleFormValuesFrom,
  THROTTLE_WINDOW_SECONDS
} from './destinationThrottle'

const saved: ThrottleSettings = {
  enabled: true,
  per_destination: true,
  max_per_window: 200,
  window_seconds: 900,
  spread_randomly: true
}

describe('throttleFormValuesFrom', () => {
  it('reads every field of a saved block', () => {
    expect(throttleFormValuesFrom(saved)).toEqual(saved)
  })

  it('starts a fresh form off, per destination, an hour window, with no limit chosen for the owner', () => {
    expect(throttleFormValuesFrom(undefined)).toEqual({
      enabled: false,
      per_destination: true,
      max_per_window: undefined,
      window_seconds: 3600,
      spread_randomly: false
    })
  })
})

describe('buildThrottle', () => {
  it('builds the contract block from the form values', () => {
    expect(buildThrottle(saved, false)).toEqual({
      enabled: true,
      per_destination: true,
      max_per_window: 200,
      window_seconds: 900,
      spread_randomly: true
    })
  })

  it('sends no block while throttling is off and never was on', () => {
    expect(buildThrottle({ ...saved, enabled: false }, false)).toBeUndefined()
    expect(buildThrottle(undefined, false)).toBeUndefined()
  })

  it('keeps a block that is switched off when the integration already had one', () => {
    expect(buildThrottle({ ...saved, enabled: false }, true)).toEqual({ ...saved, enabled: false })
  })

  it('drops a switched-off block whose limit is unusable rather than saving a value the server rejects', () => {
    expect(buildThrottle({ ...saved, enabled: false, max_per_window: null }, true)).toBeUndefined()
    expect(buildThrottle({ ...saved, enabled: false, max_per_window: 0 }, true)).toBeUndefined()
  })

  it('sends a switched-on block even with a bad limit, so the server names the problem', () => {
    expect(buildThrottle({ ...saved, max_per_window: null }, false)?.enabled).toBe(true)
  })

  it('falls back to the hour window when none is chosen', () => {
    expect(buildThrottle({ ...saved, window_seconds: undefined }, false)?.window_seconds).toBe(3600)
  })

  it('reads unset switches as off, not as whatever the form last held', () => {
    const block = buildThrottle({ enabled: true, max_per_window: 10 }, false)
    expect(block?.per_destination).toBe(false)
    expect(block?.spread_randomly).toBe(false)
  })
})

describe('THROTTLE_WINDOW_SECONDS', () => {
  it('is the four sizes the server accepts', () => {
    expect([...THROTTLE_WINDOW_SECONDS]).toEqual([60, 300, 900, 3600])
  })
})

describe('filterActiveSlowdowns', () => {
  const now = Date.parse('2026-12-08T12:00:00Z')
  const entry = (patch: Partial<DestinationSlowdown>): DestinationSlowdown => ({
    group: 'gmail',
    factor: 0.5,
    until: '2026-12-08T13:00:00Z',
    reason: '',
    ...patch
  })

  it('keeps entries that end in the future, in order', () => {
    const list = [entry({ group: 'gmail' }), entry({ group: 'apple' })]
    expect(filterActiveSlowdowns(list, now).map((s) => s.group)).toEqual(['gmail', 'apple'])
  })

  it('drops entries that have ended, including one ending exactly now', () => {
    const list = [
      entry({ group: 'gmail', until: '2026-12-08T11:59:59Z' }),
      entry({ group: 'yahoo', until: '2026-12-08T12:00:00Z' }),
      entry({ group: 'apple' })
    ]
    expect(filterActiveSlowdowns(list, now).map((s) => s.group)).toEqual(['apple'])
  })

  it('drops an entry whose end time cannot be read', () => {
    expect(filterActiveSlowdowns([entry({ until: 'soon' })], now)).toEqual([])
  })

  it('treats a missing list as empty', () => {
    expect(filterActiveSlowdowns(undefined, now)).toEqual([])
    expect(filterActiveSlowdowns(null, now)).toEqual([])
  })
})
