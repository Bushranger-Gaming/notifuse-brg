import type { EmailProvider, Sender } from '../../services/api/types'
import type { WebhookRegistrationStatus } from '../../services/api/webhook_registration'
import type { SenderDomainView } from '../../services/api/senderDomains'
import { SenderDomainOfEmail } from '../../utils/senderDomain'
import { isSenderDomainHeld } from './senderDomainRows'

/**
 * Whether the provider tells us of bounces and complaints. "Registered" alone does not say so:
 * a webhook can be registered for deliveries only, be switched off at the provider, or answer
 * with an error, and then an address that bounces is mailed again.
 */
export function webhookHealth(
  status: WebhookRegistrationStatus | undefined
): 'reports' | 'incomplete' | 'unregistered' {
  if (!status?.is_registered) return 'unregistered'
  const hears = (event: 'bounce' | 'complaint') =>
    (status.endpoints ?? []).some((endpoint) => endpoint.event_type === event && endpoint.active)
  return !status.error && hears('bounce') && hears('complaint') ? 'reports' : 'incomplete'
}

/** Which of the three daily limits in force is the lowest, and so the one that stops a send. */
export type DailyCapLimit = 'domain' | 'throttle' | 'rate'

export interface EffectiveDailyCap {
  /** The most emails the integration may send in a day; 0 while every domain is held. */
  perDay: number
  limitedBy: DailyCapLimit
  /** True when the integration has domains and every one of them is held. */
  allHeld: boolean
  /** The cap that applies once every held domain is released; meaningful only while allHeld. */
  whenReleased: number
}

const MINUTES_PER_DAY = 1440
const SECONDS_PER_DAY = 86400

/** The rate limit read as a day: rate_limit_per_minute x the minutes in a day. */
const ratePerDay = (provider: EmailProvider): number =>
  (provider.rate_limit_per_minute || 25) * MINUTES_PER_DAY

/**
 * The throttle read as a day: how many of its windows fit in one, times the limit of each.
 * Undefined while the throttle is off: no limit of its own is in force.
 */
const throttlePerDay = (provider: EmailProvider): number | undefined => {
  const throttle = provider.throttle
  if (!throttle?.enabled) return undefined
  return Math.floor(SECONDS_PER_DAY / throttle.window_seconds) * throttle.max_per_window
}

/**
 * The lowest of the limits named, as the number a send stops at. A tie is not a coincidence
 * the reader should be asked to unpick: the domain's cap is named first (it is the one a
 * person set for the domain itself), then the throttle's, then the rate's.
 */
const lowest = (
  domain: number | undefined,
  throttle: number | undefined,
  rate: number
): { perDay: number; limitedBy: DailyCapLimit } => {
  if (domain !== undefined && (throttle === undefined || domain <= throttle) && domain <= rate) {
    return { perDay: domain, limitedBy: 'domain' }
  }
  if (throttle !== undefined && throttle <= rate) {
    return { perDay: throttle, limitedBy: 'throttle' }
  }
  return { perDay: rate, limitedBy: 'rate' }
}

/**
 * The daily cap in force for one email integration: the lowest of the rate limit read as a
 * day, the throttle read as a day, and the caps of the integration's own domains added up.
 *
 * The domain cap is the sum of daily_cap over the domains that may send, and says nothing
 * while any of those has no record of its own (a domain no record holds sends without a
 * limit: adding its nothing in would read as a cap there is not). While every domain is
 * held there is nothing to send at all, so the cap now is 0 and `whenReleased` names the one
 * that comes back.
 */
export function effectiveDailyCap(
  provider: EmailProvider,
  views: readonly SenderDomainView[]
): EffectiveDailyCap {
  const rate = ratePerDay(provider)
  const throttle = throttlePerDay(provider)
  const maySend = views.filter((view) => !isSenderDomainHeld(view))
  const allHeld = views.length > 0 && maySend.length === 0
  const sumOfCap = (list: readonly SenderDomainView[]): number | undefined =>
    list.length > 0 && list.every((view) => view.has_record)
      ? list.reduce((sum, view) => sum + view.daily_cap, 0)
      : undefined
  const now = lowest(sumOfCap(maySend), throttle, rate)
  const released = lowest(sumOfCap(views), throttle, rate)
  return {
    perDay: allHeld ? 0 : now.perDay,
    limitedBy: now.limitedBy,
    allHeld,
    whenReleased: allHeld ? released.perDay : now.perDay
  }
}

/**
 * The domain records of the senders of one email integration, each domain once, in the order
 * its first sender appears. A sender whose domain no record holds is simply not here.
 */
export function integrationDomains(
  senders: readonly Sender[] | undefined,
  views: readonly SenderDomainView[]
): SenderDomainView[] {
  const viewByDomain = new Map(views.map((view) => [view.domain, view]))
  const found: SenderDomainView[] = []
  for (const sender of senders ?? []) {
    const domain = SenderDomainOfEmail(sender.email)
    const view = domain ? viewByDomain.get(domain) : undefined
    if (view && !found.includes(view)) found.push(view)
  }
  return found
}

/** The mail domains of the senders of one integration, each once, in the order they appear. */
export function senderDomains(senders: readonly Sender[] | undefined): string[] {
  const domains: string[] = []
  for (const sender of senders ?? []) {
    const domain = SenderDomainOfEmail(sender.email)
    if (domain && !domains.includes(domain)) domains.push(domain)
  }
  return domains
}

/** A blocklist listing outranks the bounce gate's hold, which outranks a person's. */
const HOLD_RANK: Record<string, number> = { held_blocklist: 3, held_gate: 2, held_manual: 1 }

/**
 * The held domain whose hold is the worst one the integration carries: a blocklist listing
 * first, then the bounce gate's, then a person's. Undefined when every domain may send.
 */
export function worstHold(views: readonly SenderDomainView[]): SenderDomainView | undefined {
  let worst: SenderDomainView | undefined
  for (const view of views) {
    if (!isSenderDomainHeld(view)) continue
    if (!worst || (HOLD_RANK[view.state] ?? 0) > (HOLD_RANK[worst.state] ?? 0)) {
      worst = view
    }
  }
  return worst
}

/** How many emails the integration's domains sent over the last 24 hours, added up. */
export function sentLast24h(views: readonly SenderDomainView[]): number {
  return views.reduce((sum, view) => sum + view.last_24h.sent, 0)
}

/** A domain of this integration that another integration sends from too. */
export interface SharedDomain {
  domain: string
  /** The other integration's name, as the domain's own record spells it. */
  otherName: string
}

/**
 * The domains of this integration that another integration sends from as well. What they
 * count is shared: the 24-hour sends of such a domain include the other integration's.
 */
export function sharedWith(
  views: readonly SenderDomainView[],
  integrationId: string
): SharedDomain[] {
  const shared: SharedDomain[] = []
  for (const view of views) {
    for (const use of view.integrations) {
      if (use.integration_id !== integrationId) {
        shared.push({ domain: view.domain, otherName: use.integration_name })
      }
    }
  }
  return shared
}
