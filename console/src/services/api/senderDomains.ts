import { api } from './client'

/**
 * One sending domain's record and its read-only context, as `GET /api/senderDomains.list`
 * answers it. The warm-up and blocklist fields are absent until the controllers that own
 * them write the first value through the API.
 */
export interface SenderDomain {
  domain: string
  /** The most emails the domain may send per 24-hour sliding window. */
  daily_cap: number
  warmup_day?: number
  /** One of warming, held, stepped_back, warm, off; absent when the domain was never added. */
  warmup_status?: string
  warmup_gates_enabled?: boolean
  warmup_hold?: boolean
  warmup_start_date?: string
  /** Why the last warm-up decision was what it was. */
  last_reason?: string
  /** The domain checkers' verdict: listed or clear; absent before the first check. */
  blocklist_status?: string
  blocklist_since?: string
  blocklist_checked_at?: string
  /** What the provider's own API says about the domain. Read-only everywhere. */
  vendor_info?: unknown
  /** Whether the domain may send: active, or held by whoever the word after held_ names. */
  state: string
  /** Why the domain is held, in the holder's own words; absent while it is active. */
  state_reason?: string
  /** When the current state began. */
  state_since?: string
  /** The user or API key that wrote the state. */
  state_by?: string
  /** When a hold ends by itself; absent when nothing but a release ends it. */
  state_resumes_at?: string
  updated_at: string
  /** The user or API key that wrote the record last. */
  updated_by: string
}

/** One place a domain is sent from: the integration and the senders of it on the domain. */
export interface SenderDomainUse {
  integration_id: string
  integration_name: string
  sender_addresses: string[]
}

/** The domain's sends of the day behind now, read from message history. */
export interface SenderDomainStats {
  sent: number
  delivered: number
  deferred: number
  bounced: number
}

/** A broadcast or an automation whose sender pool has a sender on the domain. */
export interface SenderDomainPool {
  kind: 'broadcast' | 'automation'
  id: string
  name: string
}

/**
 * What the 5% stop counts of the current sending day: its own sends and hard bounces (the
 * skipped platforms' mail left out, unless the domain's own word is true, which counts all its
 * mail), the rate it reads, and how many emails it leaves out. Absent when the day could not be
 * read; sent_today and hard_bounced_today stay all mail whatever this says.
 */
export interface BounceStopToday {
  sent: number
  hard_bounced: number
  /** That pair as a percentage; absent on a day the stop counts no sends of. */
  rate_pct?: number
  /** How many of the day's emails the stop leaves out. */
  left_out: number
  /** The names of the domain's integrations that report nothing to us; empty when all do. */
  no_results: string[]
}

export interface SenderDomainView {
  domain: string
  daily_cap: number
  warmup_day?: number
  warmup_status?: string
  warmup_gates_enabled?: boolean
  warmup_hold?: boolean
  warmup_start_date?: string
  last_reason?: string
  blocklist_status?: string
  blocklist_since?: string
  blocklist_checked_at?: string
  vendor_info?: unknown
  /** Whether the domain may send: active, or held by whoever the word after held_ names. */
  state: string
  /** Why the domain is held, in the holder's own words; absent while it is active. */
  state_reason?: string
  /** When the current state began. */
  state_since?: string
  /** The user or API key that wrote the state. */
  state_by?: string
  /** When a hold ends by itself; absent when nothing but a release ends it. */
  state_resumes_at?: string
  updated_at: string
  updated_by: string
  /** False when no sender_domains row holds the domain: it sends as it always did. */
  has_record: boolean
  integrations: SenderDomainUse[]
  /** The broadcasts still to send and the automations whose sender pool uses the domain. */
  pools: SenderDomainPool[]
  last_24h: SenderDomainStats
  /**
   * Whether the 5% stop applies to this domain: by its own word, or the workspace's
   * bounce_stop_scope when the word is absent. False also for a domain every integration of
   * which sends through a platform the workspace's bounce_stop_skip_platforms leaves out —
   * bounce_stop_skipped_platform names it then.
   */
  bounce_stop_applies?: boolean
  /** The platform that leaves this domain's mail out of the 5% stop; absent for every other domain. */
  bounce_stop_skipped_platform?: string
  /** The stop applies but sees nothing: no integration that sends for the domain reports results to us. */
  bounce_stop_blind?: boolean
  /** What the 5% stop counts of the current sending day; absent when the day could not be read. */
  bounce_stop_today?: BounceStopToday
}

export interface ListSenderDomainsResponse {
  sender_domains: SenderDomainView[]
}

/**
 * The fields a write may name; every one is optional and an absent one is kept. The
 * blocklist fields and vendor_info are not here on purpose: the server refuses them to
 * everything but an API key, and the console never sends them.
 */
export interface UpdateSenderDomainRequest {
  workspace_id: string
  domain: string
  daily_cap?: number
  warmup_day?: number
  warmup_status?: string
  warmup_gates_enabled?: boolean
  warmup_hold?: boolean
  warmup_start_date?: string
  last_reason?: string
  /** held_manual to hold the domain (its reason required), active to release it. */
  state?: string
  state_reason?: string
  /** Answers what the write would do, `release` included, and writes nothing; needs no reason. */
  preview?: boolean
}

/**
 * What a release of held mail does before any of it goes. `cancelled` is the total; the two
 * causes overlap for a player who is both, so they are not to be added up.
 */
export interface ReleaseCounts {
  released_waiting: number
  cancelled: number
  cancelled_self_excluded: number
  cancelled_disabled: number
  already_going_out: number
}

export interface UpdateSenderDomainResponse {
  sender_domain: SenderDomain
  /** All zero for a write that releases nothing. */
  release?: ReleaseCounts
}

export const senderDomainService = {
  list: (workspaceId: string) =>
    api.get<ListSenderDomainsResponse>(
      `/api/senderDomains.list?workspace_id=${encodeURIComponent(workspaceId)}`
    ),

  update: (data: UpdateSenderDomainRequest) =>
    api.post<UpdateSenderDomainResponse>('/api/senderDomains.update', data)
}
