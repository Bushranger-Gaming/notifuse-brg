import { describe, expect, it } from 'vitest'
import type { EmailProvider, Sender, ThrottleSettings } from '../../services/api/types'
import type { SenderDomainView } from '../../services/api/senderDomains'
import {
  effectiveDailyCap,
  integrationDomains,
  senderDomains,
  sentLast24h,
  sharedWith,
  worstHold
} from './emailIntegrationRows'

const sendersOf = (...emails: string[]): Sender[] =>
  emails.map((email, index) => ({
    id: `sender_${index}`,
    email,
    name: 'Acme',
    is_default: index === 0
  }))

const domainView = (domain: string, patch: Partial<SenderDomainView> = {}): SenderDomainView =>
  ({
    domain,
    daily_cap: 480,
    state: 'active',
    has_record: true,
    updated_at: '2026-12-10T00:05:00Z',
    updated_by: 'migration',
    integrations: [{ integration_id: 'int_1', integration_name: 'Cold sends', sender_addresses: [] }],
    pools: [],
    last_24h: { sent: 412, delivered: 410, deferred: 1, bounced: 1 },
    ...patch
  }) as SenderDomainView

const providerOf = (patch: Partial<EmailProvider> = {}): EmailProvider =>
  ({
    kind: 'sendgrid',
    senders: sendersOf('hello@example.com'),
    rate_limit_per_minute: 25,
    ...patch
  }) as EmailProvider

describe('effectiveDailyCap', () => {
  it('reads the rate limit as a day when nothing else limits it', () => {
    // 25 a minute is 36,000 a day.
    expect(effectiveDailyCap(providerOf({ rate_limit_per_minute: 25 }), [])).toEqual({
      perDay: 36000,
      limitedBy: 'rate',
      allHeld: false,
      whenReleased: 36000
    })
  })

  it('multiplies the throttle by the windows that fit in a day, floor, and caps the rate', () => {
    // 100 per 60 minutes: 24 windows of 86400 / 3600, so 2,400 a day, under the rate's 36,000.
    const throttled = providerOf({
      rate_limit_per_minute: 25,
      throttle: {
        enabled: true,
        per_destination: true,
        max_per_window: 100,
        window_seconds: 3600,
        spread_randomly: false
      }
    })
    expect(effectiveDailyCap(throttled, []).perDay).toBe(2400)
    expect(effectiveDailyCap(throttled, []).limitedBy).toBe('throttle')
  })

  it('floors a window that does not divide the day', () => {
    // The server's own windows all divide the day; a hand-written record need not. A window of
    // 3601 seconds fits 23 times in 86400 (24 would need 86424), so 5 each is 115 a day.
    const throttled = providerOf({
      // Not one of the server's own windows on purpose; the cast names that.
      throttle: {
        enabled: true,
        per_destination: false,
        max_per_window: 5,
        window_seconds: 3601,
        spread_randomly: false
      } as unknown as ThrottleSettings
    })
    expect(effectiveDailyCap(throttled, []).perDay).toBe(115)
  })

  it('ignores a throttle that is switched off', () => {
    const throttled = providerOf({
      throttle: {
        enabled: false,
        per_destination: true,
        max_per_window: 100,
        window_seconds: 3600,
        spread_randomly: false
      }
    })
    expect(effectiveDailyCap(throttled, []).limitedBy).toBe('rate')
  })

  it('sums the caps of the domains that may send', () => {
    // 480 + 976 = 1,456 a day, under the rate's 36,000 and the throttle's 2,400.
    const throttled = providerOf({
      rate_limit_per_minute: 25,
      throttle: {
        enabled: true,
        per_destination: true,
        max_per_window: 100,
        window_seconds: 3600,
        spread_randomly: false
      }
    })
    const cap = effectiveDailyCap(throttled, [
      domainView('mail.example.com', { daily_cap: 480 }),
      domainView('shop.example.org', { daily_cap: 976 })
    ])
    expect(cap.perDay).toBe(1456)
    expect(cap.limitedBy).toBe('domain')
  })

  it('leaves a held domain out of the sum', () => {
    const views = [
      domainView('mail.example.com', { daily_cap: 480 }),
      domainView('bad.example.net', { daily_cap: 976, state: 'held_manual' })
    ]
    const cap = effectiveDailyCap(providerOf({ rate_limit_per_minute: 10 }), views)
    expect(cap.perDay).toBe(480)
    expect(cap.limitedBy).toBe('domain')
  })

  it('says nothing of a domain cap while a may-send domain has no record', () => {
    // A domain no record holds has no cap of its own; the sum would invent one.
    const views = [
      domainView('mail.example.com', { daily_cap: 480 }),
      domainView('new.example.com', { has_record: false, daily_cap: 0 })
    ]
    const cap = effectiveDailyCap(providerOf({ rate_limit_per_minute: 10 }), views)
    expect(cap.limitedBy).toBe('rate')
    expect(cap.perDay).toBe(14400)
  })

  it('is 0 now, with the released cap named, while every domain is held', () => {
    const views = [
      domainView('a.example.com', { daily_cap: 2000, state: 'held_blocklist' }),
      domainView('b.example.com', { daily_cap: 1000, state: 'held_manual' })
    ]
    const cap = effectiveDailyCap(providerOf({ rate_limit_per_minute: 10 }), views)
    expect(cap.allHeld).toBe(true)
    expect(cap.perDay).toBe(0)
    expect(cap.whenReleased).toBe(3000)
  })

  it('is not all held while any domain may send, and names no released cap then', () => {
    const views = [
      domainView('a.example.com', { daily_cap: 2000, state: 'held_gate' }),
      domainView('b.example.com', { daily_cap: 1000 })
    ]
    const cap = effectiveDailyCap(providerOf({ rate_limit_per_minute: 10 }), views)
    expect(cap.allHeld).toBe(false)
    expect(cap.perDay).toBe(1000)
    expect(cap.whenReleased).toBe(1000)
  })

  it('a domain with no views at all is limited by whatever else is in force', () => {
    const cap = effectiveDailyCap(providerOf({ rate_limit_per_minute: 40 }), [])
    expect(cap.perDay).toBe(57600)
    expect(cap.allHeld).toBe(false)
  })

  describe('the tie goes to the domain, then the throttle', () => {
    const throttleOf = (maxPerWindow: number, windowSeconds: number): ThrottleSettings =>
      ({
        enabled: true,
        per_destination: true,
        max_per_window: maxPerWindow,
        window_seconds: windowSeconds,
        spread_randomly: false
      }) as ThrottleSettings

    it('a domain cap that ties the throttle is named the domain cap', () => {
      // Throttle: 100 per 900 seconds is 9,600 a day; domain: 4,800 + 4,800.
      const provider = providerOf({
        rate_limit_per_minute: 25,
        throttle: throttleOf(100, 900)
      })
      const views = [
        domainView('a.example.com', { daily_cap: 4800 }),
        domainView('b.example.com', { daily_cap: 4800 })
      ]
      expect(effectiveDailyCap(provider, views).limitedBy).toBe('domain')
    })

    it('a throttle that ties the rate is named the throttle', () => {
      // Rate: 10 a minute is 14,400; throttle: 50 per 300 seconds is 288 windows of 50, exactly 14,400.
      const provider = providerOf({
        rate_limit_per_minute: 10,
        throttle: throttleOf(50, 300)
      })
      expect(effectiveDailyCap(provider, []).limitedBy).toBe('throttle')
    })

    it('a domain cap that ties the rate is named the domain cap', () => {
      // Rate: 10 a minute is 14,400; domain: 14,400 on one record.
      const provider = providerOf({ rate_limit_per_minute: 10 })
      const views = [domainView('a.example.com', { daily_cap: 14400 })]
      expect(effectiveDailyCap(provider, views).limitedBy).toBe('domain')
    })
  })
})

describe('integrationDomains', () => {
  it('maps the senders to the records their domains hold, each domain once, in order', () => {
    const views = [
      domainView('shop.example.org'),
      domainView('mail.example.com'),
      domainView('other.example.net')
    ]
    const senders = sendersOf(
      'news@mail.example.com',
      'hello@mail.example.com',
      'offers@shop.example.org'
    )
    expect(integrationDomains(senders, views).map((view) => view.domain)).toEqual([
      'mail.example.com',
      'shop.example.org'
    ])
  })

  it('leaves out a sender whose domain no record holds', () => {
    expect(integrationDomains(sendersOf('hi@nowhere.example'), [domainView('mail.example.com')])).toEqual(
      []
    )
  })

  it('reads the domain after the last @, lower-cased, and nothing for a bare address', () => {
    const views = [domainView('mail.example.com')]
    expect(integrationDomains(sendersOf('"a@b"@MAIL.Example.com'), views)).toHaveLength(1)
    expect(integrationDomains(sendersOf('not-an-address'), views)).toEqual([])
  })
})

describe('senderDomains', () => {
  it('lists each mail domain once, in the order its first sender appears', () => {
    expect(
      senderDomains(sendersOf('a@two.example', 'b@one.example', 'c@two.example', 'd@three.example'))
    ).toEqual(['two.example', 'one.example', 'three.example'])
  })

  it('is empty without senders', () => {
    expect(senderDomains(undefined)).toEqual([])
    expect(senderDomains([])).toEqual([])
  })
})

describe('worstHold', () => {
  it('is undefined while every domain may send', () => {
    expect(worstHold([domainView('a.example.com'), domainView('b.example.com')])).toBeUndefined()
  })

  it('picks the one hold there is', () => {
    const views = [domainView('a.example.com', { state: 'held_manual' })]
    expect(worstHold(views)?.domain).toBe('a.example.com')
  })

  it('a blocklist listing outranks the bounce gate and a person', () => {
    const views = [
      domainView('a.example.com', { state: 'held_manual' }),
      domainView('b.example.com', { state: 'held_gate' }),
      domainView('c.example.com', { state: 'held_blocklist' })
    ]
    expect(worstHold(views)?.domain).toBe('c.example.com')
  })

  it('the bounce gate outranks a person', () => {
    const views = [
      domainView('a.example.com', { state: 'held_manual' }),
      domainView('b.example.com', { state: 'held_gate' })
    ]
    expect(worstHold(views)?.domain).toBe('b.example.com')
  })
})

describe('sentLast24h', () => {
  it('adds the sends of the domains it is given', () => {
    const views = [
      domainView('a.example.com', { last_24h: { sent: 312, delivered: 310, deferred: 1, bounced: 1 } }),
      domainView('b.example.com', { last_24h: { sent: 452, delivered: 450, deferred: 1, bounced: 1 } })
    ]
    expect(sentLast24h(views)).toBe(764)
  })

  it('is 0 with nothing to add', () => {
    expect(sentLast24h([])).toBe(0)
  })
})

describe('sharedWith', () => {
  it('names the other integrations a domain sends from, with their names', () => {
    const views = [
      domainView('news.example.com', {
        integrations: [
          { integration_id: 'int_1', integration_name: 'Cold sends', sender_addresses: [] },
          { integration_id: 'int_2', integration_name: 'Postal', sender_addresses: [] }
        ]
      }),
      domainView('own.example.com', {
        integrations: [{ integration_id: 'int_1', integration_name: 'Cold sends', sender_addresses: [] }]
      })
    ]
    expect(sharedWith(views, 'int_1')).toEqual([
      { domain: 'news.example.com', otherName: 'Postal' }
    ])
  })

  it('is empty while every domain is this integration’s alone', () => {
    const views = [
      domainView('a.example.com', {
        integrations: [{ integration_id: 'int_1', integration_name: 'Cold sends', sender_addresses: [] }]
      })
    ]
    expect(sharedWith(views, 'int_1')).toEqual([])
  })
})
