import type { IntegrationHealthEntry } from '../../services/api/workspace'

/** What the page knows of an integration's webhooks. */
export type WebhookRead = 'loading' | 'failed' | 'reports' | 'incomplete' | 'unregistered'

/** The read of what an integration sent: on its way, failed, not offered by this server, or the answer. */
export type SendsRead =
  | { state: 'loading' }
  | { state: 'failed' }
  | { state: 'unsupported' }
  | { state: 'read'; since: string; entry: IntegrationHealthEntry }

export type SendsVerdict =
  /** Sends failed in the last hour. */
  | { kind: 'errors'; at?: string; count: number }
  /** The last thing the provider answered was a refusal, longer ago than an hour. */
  | { kind: 'last_failed'; at: string }
  /** The last email went out, and none failed in the last hour. */
  | { kind: 'ok'; at: string }
  /** The provider took no email since the server started: neither good nor bad. */
  | { kind: 'none'; since: string; badAddresses?: number }

/**
 * What an integration's sends say of it. An error outranks a send, because one email that went
 * out does not undo the ones that did not; and with no send at all nothing is called OK.
 */
export function sendsVerdict(since: string, entry: IntegrationHealthEntry): SendsVerdict {
  const errors = entry.errors_last_hour ?? 0
  // By the count alone: an answer that lacks the time is still not OK.
  if (errors > 0) return { kind: 'errors', at: entry.last_error_at ?? undefined, count: errors }
  if (
    entry.last_error_at &&
    (!entry.last_sent_at || Date.parse(entry.last_error_at) > Date.parse(entry.last_sent_at))
  ) {
    return { kind: 'last_failed', at: entry.last_error_at }
  }
  if (entry.last_sent_at) return { kind: 'ok', at: entry.last_sent_at }
  // Bad addresses alone say nothing of the provider, and are said beside it.
  const badAddresses = entry.recipient_errors_last_hour ?? 0
  return badAddresses > 0 ? { kind: 'none', since, badAddresses } : { kind: 'none', since }
}

export type HealthRow =
  | { kind: 'loading' }
  | { kind: 'failed' }
  | { kind: 'errors'; at?: string; count: number; error?: string; errorClass?: string }
  | { kind: 'last_failed'; at: string; error?: string; errorClass?: string }
  | { kind: 'webhooks'; webhook: 'unregistered' | 'incomplete' | 'failed'; sends?: SendsVerdict }
  | { kind: 'ok'; at: string }
  | { kind: 'none'; since: string; badAddresses?: number }
  /** A server that does not answer the sends: what the webhooks say is all there is. */
  | { kind: 'reports' }
  | { kind: 'smtp' }

/**
 * The one thing the Health cell says: failing sends first, then bounces that go unreported
 * (an address that bounced is mailed again), then the last send. SMTP has no webhooks, which
 * is how it works and no fault of the integration.
 */
export function healthRow(kind: string, webhook: WebhookRead | undefined, sends: SendsRead): HealthRow {
  const verdict = sends.state === 'read' ? sendsVerdict(sends.since, sends.entry) : undefined
  if (sends.state === 'read' && (verdict?.kind === 'errors' || verdict?.kind === 'last_failed')) {
    return {
      ...verdict,
      error: sends.entry.last_error ?? undefined,
      errorClass: sends.entry.last_error_class ?? undefined
    }
  }
  if (kind !== 'smtp') {
    if (webhook === undefined || webhook === 'loading') return { kind: 'loading' }
    if (webhook === 'failed' && !verdict) return { kind: 'failed' }
    if (webhook !== 'reports') return { kind: 'webhooks', webhook, sends: verdict }
  }
  if (verdict) return verdict.kind === 'ok' || verdict.kind === 'none' ? verdict : { kind: 'failed' }
  if (sends.state === 'loading') return { kind: 'loading' }
  if (sends.state === 'failed') return { kind: 'failed' }
  return kind === 'smtp' ? { kind: 'smtp' } : { kind: 'reports' }
}
