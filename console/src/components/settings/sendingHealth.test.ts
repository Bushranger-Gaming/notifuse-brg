import { describe, expect, it } from 'vitest'
import type { IntegrationHealthEntry } from '../../services/api/workspace'
import { healthRow, sendsVerdict, type SendsRead } from './sendingHealth'

const SINCE = '2026-12-12T04:00:00Z'
const entry = (over: Partial<IntegrationHealthEntry> = {}): IntegrationHealthEntry => ({
  last_sent_at: null,
  errors_last_hour: null,
  recipient_errors_last_hour: null,
  last_error: null,
  last_error_class: null,
  last_error_at: null,
  waiting: 0,
  ...over
})
const read = (over: Partial<IntegrationHealthEntry> = {}): SendsRead => ({
  state: 'read',
  since: SINCE,
  entry: entry(over)
})

const SENT = '2026-12-12T04:36:00Z'
const LATER = '2026-12-12T04:40:00Z'

describe('sendsVerdict', () => {
  it('never calls an integration OK that has sent nothing', () => {
    expect(sendsVerdict(SINCE, entry())).toEqual({ kind: 'none', since: SINCE })
    expect(sendsVerdict(SINCE, entry({ waiting: 40 }))).toEqual({ kind: 'none', since: SINCE })
  })

  it('is OK with a send and no error in the hour', () => {
    expect(sendsVerdict(SINCE, entry({ last_sent_at: SENT, errors_last_hour: 0 }))).toEqual({
      kind: 'ok',
      at: SENT
    })
  })

  it('names errors of the last hour even when an email went out after them', () => {
    expect(
      sendsVerdict(SINCE, entry({ last_sent_at: LATER, errors_last_hour: 4, last_error_at: SENT }))
    ).toEqual({ kind: 'errors', at: SENT, count: 4 })
  })

  it('is not OK with errors whose time the answer lacks', () => {
    expect(sendsVerdict(SINCE, entry({ last_sent_at: SENT, errors_last_hour: 7 }))).toEqual({
      kind: 'errors',
      at: undefined,
      count: 7
    })
  })

  it('is not OK when the last answer was a refusal, longer ago than an hour', () => {
    expect(
      sendsVerdict(SINCE, entry({ last_sent_at: SENT, errors_last_hour: 0, last_error_at: LATER }))
    ).toEqual({ kind: 'last_failed', at: LATER })
    expect(sendsVerdict(SINCE, entry({ errors_last_hour: 0, last_error_at: LATER }))).toEqual({
      kind: 'last_failed',
      at: LATER
    })
  })

  it('does not blame the provider for bad addresses', () => {
    expect(
      sendsVerdict(SINCE, entry({ last_sent_at: SENT, errors_last_hour: 0, recipient_errors_last_hour: 4 }))
    ).toEqual({ kind: 'ok', at: SENT })
    expect(sendsVerdict(SINCE, entry({ errors_last_hour: 0, recipient_errors_last_hour: 4 }))).toEqual({
      kind: 'none',
      since: SINCE,
      badAddresses: 4
    })
  })

  it('is OK again once an email went out after the last error', () => {
    expect(
      sendsVerdict(SINCE, entry({ last_sent_at: LATER, errors_last_hour: 0, last_error_at: SENT }))
    ).toEqual({ kind: 'ok', at: LATER })
  })
})

describe('healthRow', () => {
  const ok = read({ last_sent_at: SENT, errors_last_hour: 0 })
  const refused = read({ errors_last_hour: 4, last_error_at: SENT, last_error: '401 Unauthorized' })

  it('puts failing sends before anything the webhooks say, also while those are being read', () => {
    for (const webhook of ['reports', 'unregistered', 'failed', 'loading'] as const) {
      expect(healthRow('mailgun', webhook, refused)).toMatchObject({
        kind: 'errors',
        count: 4,
        error: '401 Unauthorized'
      })
    }
    expect(healthRow('smtp', undefined, refused)).toMatchObject({ kind: 'errors' })
  })

  it('says bounces go unreported before it says OK', () => {
    expect(healthRow('mailgun', 'unregistered', ok)).toMatchObject({ kind: 'webhooks', webhook: 'unregistered' })
    expect(healthRow('mailgun', 'incomplete', ok)).toMatchObject({ kind: 'webhooks', webhook: 'incomplete' })
    expect(healthRow('mailgun', 'reports', ok)).toEqual({ kind: 'ok', at: SENT })
  })

  it('never says OK while the webhooks are unread', () => {
    expect(healthRow('mailgun', 'loading', ok)).toEqual({ kind: 'loading' })
    expect(healthRow('mailgun', 'failed', ok)).toMatchObject({ kind: 'webhooks', webhook: 'failed' })
    expect(healthRow('mailgun', 'failed', { state: 'failed' })).toEqual({ kind: 'failed' })
  })

  it('asks SMTP for no webhooks', () => {
    expect(healthRow('smtp', undefined, ok)).toEqual({ kind: 'ok', at: SENT })
    expect(healthRow('smtp', undefined, read())).toEqual({ kind: 'none', since: SINCE })
    expect(healthRow('smtp', undefined, { state: 'loading' })).toEqual({ kind: 'loading' })
    expect(healthRow('smtp', undefined, { state: 'failed' })).toEqual({ kind: 'failed' })
  })

  it('shows what it showed before for a server without the route', () => {
    const none: SendsRead = { state: 'unsupported' }
    expect(healthRow('smtp', undefined, none)).toEqual({ kind: 'smtp' })
    expect(healthRow('mailgun', 'reports', none)).toEqual({ kind: 'reports' })
    expect(healthRow('mailgun', 'unregistered', none)).toMatchObject({ kind: 'webhooks' })
    expect(healthRow('mailgun', 'failed', none)).toEqual({ kind: 'failed' })
  })
})
