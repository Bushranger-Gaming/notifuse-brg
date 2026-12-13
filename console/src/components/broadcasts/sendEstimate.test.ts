import { describe, expect, it } from 'vitest'
import type { Broadcast } from '../../services/api/broadcast'
import type { SenderDomainView } from '../../services/api/senderDomains'
import type { Workspace } from '../../services/api/types'
import { estimateSend, sendingAddresses } from './sendEstimate'

const workspace = {
  settings: { marketing_email_provider_id: 'int-1' },
  integrations: [
    {
      id: 'int-1',
      type: 'email',
      email_provider: {
        kind: 'smtp',
        senders: [
          { id: 's1', email: 'a@news.example.com', name: 'A', is_default: true },
          { id: 's2', email: 'b@promo.example.com', name: 'B' }
        ]
      }
    }
  ]
} as unknown as Workspace

const broadcast = (test_settings: object) => ({ test_settings }) as unknown as Broadcast
const view = (domain: string, more: object) => ({ domain, binding_limit: 'domain_cap', sent_today: 0, ...more }) as unknown as SenderDomainView
const news = [{ email: 'a@news.example.com', share: 1 }]
// 11:00 in Brisbane: the sending day turned at 08:00 and turns again at 22:00 UTC
const now = new Date('2026-12-13T01:00:00Z')

describe('sendingAddresses', () => {
  it('splits a pool by its weights, and a test evenly between its variations', () => {
    const pool = { mode: 'sequential', senders: [{ sender_id: 's1', weight: 75 }, { sender_id: 's2', weight: 25 }] }
    expect(sendingAddresses(broadcast({ variations: [{ sender_pool: pool }] }), workspace)).toEqual([
      { email: 'a@news.example.com', share: 0.75 },
      { email: 'b@promo.example.com', share: 0.25 }
    ])
    expect(sendingAddresses(broadcast({ enabled: true, variations: [{ sender_pool: pool }, { sender_id: 's2' }] }), workspace)).toEqual([
      { email: 'a@news.example.com', share: 0.375 },
      { email: 'b@promo.example.com', share: 0.625 }
    ])
  })

  it('uses the default sender when nothing names one, and answers null for one that is gone', () => {
    expect(sendingAddresses(broadcast({ variations: [{}] }), workspace)).toEqual(news)
    expect(sendingAddresses(broadcast({ variations: [{ sender_id: 'gone' }] }), workspace)).toBeNull()
  })
})

describe('estimateSend', () => {
  const on = (people: number, domains: SenderDomainView[], startsAt = now, addresses = news) =>
    estimateSend(people, addresses, domains, startsAt, now, '22:00')

  it('fits a send into what is left of today, and counts the days after it', () => {
    const domains = [view('news.example.com', { pace_per_day: 1000, sent_today: 400 })]
    // 100 of 1,000 a day are a tenth of a day: 2 hours and 24 minutes
    expect(on(100, domains)).toEqual({ status: 'day', day: new Date('2026-12-13T03:24:00Z'), days: 0 })
    expect(on(600, domains)).toMatchObject({ days: 0 })
    expect(on(601, domains)).toEqual({ status: 'day', day: new Date('2026-12-13T22:01:26.399Z'), days: 1 })
    // The last of a full day leave at its end, not at its start
    expect(on(1600, domains)).toEqual({ status: 'day', day: new Date('2026-12-14T21:59:59.999Z'), days: 1 })
    expect(on(1601, domains)).toMatchObject({ days: 2 })
  })

  it('gives a send of a later day that whole day', () => {
    const later = new Date('2026-12-15T00:00:00Z')
    expect(on(1000, [view('news.example.com', { pace_per_day: 1000, sent_today: 900 })], later)).toMatchObject({ days: 0 })
  })

  it('goes by the slowest domain, adding up the senders that share one', () => {
    const addresses = [
      { email: 'a@news.example.com', share: 0.25 },
      { email: 'c@news.example.com', share: 0.25 },
      { email: 'b@promo.example.com', share: 0.5 }
    ]
    const domains = [view('news.example.com', { pace_per_day: 100 }), view('promo.example.com', { pace_per_day: 10000 })]
    expect(on(600, domains, now, addresses)).toMatchObject({ days: 2 })
  })

  it('has no limit to count for a domain nothing holds', () => {
    expect(on(1_000_000, [view('news.example.com', { binding_limit: 'none' })])).toMatchObject({ days: 0 })
  })

  it('never guesses: a stopped sender, an unknown domain and an older server say so', () => {
    expect(on(10, [view('news.example.com', { binding_limit: 'held', pace_per_day: 0 })])).toEqual({ status: 'stopped', domains: ['news.example.com'] })
    expect(on(10, [])).toEqual({ status: 'unknown' })
    expect(on(10, [view('news.example.com', {})])).toEqual({ status: 'unknown' })
  })
})
