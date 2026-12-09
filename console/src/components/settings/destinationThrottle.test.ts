import { describe, it, expect } from 'vitest'
import type { DestinationSlowdown, ThrottleSettings } from '../../services/api/types'
import {
  buildThrottle,
  filterActiveSlowdowns,
  groupLimitEntries,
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
    expect(throttleFormValuesFrom(saved)).toEqual({ ...saved, group_limits: {} })
  })

  it('starts a fresh form off, per destination, an hour window, with no limit chosen for the owner', () => {
    expect(throttleFormValuesFrom(undefined)).toEqual({
      enabled: false,
      per_destination: true,
      max_per_window: undefined,
      window_seconds: 3600,
      spread_randomly: false,
      group_limits: {}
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

describe('group limits', () => {
  const researched = { gmail: 15, microsoft: 20, yahoo: 10, apple: 20, other: 50 }
  const withLimits: ThrottleSettings = { ...saved, max_per_window: 30, group_limits: researched }

  it('reads the saved limits of the groups into the form', () => {
    expect(throttleFormValuesFrom(withLimits).group_limits).toEqual(researched)
  })

  it('starts a block that has none with every group empty', () => {
    expect(throttleFormValuesFrom(saved).group_limits).toEqual({})
    expect(throttleFormValuesFrom(undefined).group_limits).toEqual({})
  })

  it('writes the limits back under group_limits, keyed by group', () => {
    expect(buildThrottle(throttleFormValuesFrom(withLimits), true)).toEqual(withLimits)
  })

  it('sends only the groups that have a limit, so an empty one uses max_per_window', () => {
    const block = buildThrottle(
      { ...saved, group_limits: { gmail: 15, microsoft: null, yahoo: undefined, other: 50 } },
      false
    )
    expect(block?.group_limits).toEqual({ gmail: 15, other: 50 })
  })

  it('sends no group_limits key when no group has one', () => {
    expect(buildThrottle({ ...saved, group_limits: {} }, false)).not.toHaveProperty('group_limits')
    expect(buildThrottle({ ...saved, group_limits: { gmail: null } }, false)).not.toHaveProperty(
      'group_limits'
    )
    expect(buildThrottle(saved, false)).not.toHaveProperty('group_limits')
  })

  it('leaves out a name that is not one of the five groups', () => {
    const block = buildThrottle(
      { ...saved, group_limits: { gmail: 15, aol: 5 } as Record<string, number> },
      false
    )
    expect(block?.group_limits).toEqual({ gmail: 15 })
  })

  it('sends a limit that is not usable, so the server names the problem', () => {
    expect(
      buildThrottle({ ...saved, group_limits: { gmail: 0, yahoo: -3 } }, false)?.group_limits
    ).toEqual({ gmail: 0, yahoo: -3 })
  })

  it('drops a limit that cannot work while per destination is off: nobody reads it, nobody can see it', () => {
    expect(
      buildThrottle({ ...saved, per_destination: false, group_limits: { gmail: 0, yahoo: 10, apple: -2 } }, false)
        ?.group_limits
    ).toEqual({ yahoo: 10 })
  })

  it('keeps the limits while per destination is off: the server keeps them and does not read them', () => {
    expect(
      buildThrottle({ ...throttleFormValuesFrom(withLimits), per_destination: false }, false)?.group_limits
    ).toEqual(researched)
  })

  it('keeps the limits of a block that is switched off', () => {
    expect(
      buildThrottle({ ...throttleFormValuesFrom(withLimits), enabled: false }, true)
    ).toEqual({ ...withLimits, enabled: false })
  })

  it('lists the limits in the order of the groups, whatever order they were saved in', () => {
    expect(
      groupLimitEntries({ other: 50, gmail: 15, yahoo: 10 })
    ).toEqual([
      ['gmail', 15],
      ['yahoo', 10],
      ['other', 50]
    ])
    expect(groupLimitEntries(undefined)).toEqual([])
    expect(groupLimitEntries({})).toEqual([])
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
