import { api } from './client'

/** One day's delivery outcome, whole messages, not rates: the page divides by
 * sent itself so a day that sent nothing can show a dash rather than NaN. */
export interface DeliverabilityDay {
  date: string
  sent: number
  delivered: number
  bounce_hard: number
  bounce_soft: number
  /** Throttling deferrals: the provider asked us to slow down. Not bounces. */
  deferred: number
  complaint: number
}

export interface DailyStatsResult {
  days: DeliverabilityDay[]
}

export interface BounceReasonCount {
  reason: string
  count: number
}

export interface TopBounceReasonsResult {
  reasons: BounceReasonCount[]
}

/** One contact-list row a delivery outcome took out of the sending audience. */
export interface SuppressedContact {
  email: string
  list_id: string
  list_name?: string
  status: string
  reason?: string
  date?: string
  /** On a bounced row of the table grouped by address: the status re-enabling it would
   * restore. Absent when its history does not show it was subscribed before the bounce, so
   * re-enabling it is refused. */
  restore_status?: 'active' | 'pending'
}

export interface SuppressedListParams {
  status: string
  search?: string
  cursor?: string
  limit?: number
}

export interface SuppressedListResult {
  contacts: SuppressedContact[]
  next_cursor?: string
  has_more: boolean
}

/** One email address of the suppressed table with every list that put it there:
 * a hard bounce marks every list the address is on, so they are shown together. */
export interface SuppressedAddress {
  email: string
  /** The status every list shares, or "mixed" when they differ. */
  status: string
  list_count: number
  /** The most recent reason any of the lists recorded. */
  reason?: string
  /** The most recent change among the lists. */
  date?: string
  lists: SuppressedContact[]
}

export interface SuppressedAddressResult {
  addresses: SuppressedAddress[]
  next_cursor?: string
  has_more: boolean
}

/** What happened to one list of a re-enable request. */
export type ReenableOutcome = 'reenabled' | 'refused' | 'not_found' | 'failed'

export interface ReenableListResult {
  list_id: string
  outcome: ReenableOutcome
  /** The status the list came back to, or the one it has when it was refused. */
  status?: string
  /** Why a list was refused, in words an operator can act on. */
  reason?: string
}

export interface ReenableResult {
  /** True only when every requested list was re-enabled. */
  success: boolean
  results: ReenableListResult[]
}

/** Per-day sent/delivered/bounce/complaint counts for a UTC date range (inclusive). */
export function getDailyStats(
  workspaceId: string,
  from: string,
  to: string
): Promise<DailyStatsResult> {
  const queryParams = new URLSearchParams()
  queryParams.append('workspace_id', workspaceId)
  queryParams.append('from', from)
  queryParams.append('to', to)
  return api.get<DailyStatsResult>(`/api/deliverability.dailyStats?${queryParams.toString()}`)
}

/** The most frequent bounce explanations of the range, most frequent first.
 * Deferral reasons join them only when includeDeferred is set: a deferral is not
 * a bounce, so it is opt-in. */
export function getTopBounceReasons(
  workspaceId: string,
  from: string,
  to: string,
  limit?: number,
  includeDeferred?: boolean
): Promise<TopBounceReasonsResult> {
  const queryParams = new URLSearchParams()
  queryParams.append('workspace_id', workspaceId)
  queryParams.append('from', from)
  queryParams.append('to', to)
  if (limit) queryParams.append('limit', String(limit))
  if (includeDeferred) queryParams.append('include_deferred', 'true')
  return api.get<TopBounceReasonsResult>(
    `/api/deliverability.topBounceReasons?${queryParams.toString()}`
  )
}

/** Pages the suppressed contacts of a tab: "suppressed" (bounced or complained)
 * or "unsubscribed". */
export function listSuppressed(
  workspaceId: string,
  params: SuppressedListParams
): Promise<SuppressedListResult> {
  const queryParams = new URLSearchParams()
  queryParams.append('workspace_id', workspaceId)
  queryParams.append('status', params.status)
  if (params.search) queryParams.append('search', params.search)
  if (params.cursor) queryParams.append('cursor', params.cursor)
  if (params.limit) queryParams.append('limit', String(params.limit))
  return api.get<SuppressedListResult>(`/api/deliverability.suppressedList?${queryParams.toString()}`)
}

/** Pages the suppressed table one entry per address, each with its lists, so an
 * address on several lists is one row and never split across two pages. */
export function listSuppressedByAddress(
  workspaceId: string,
  params: SuppressedListParams
): Promise<SuppressedAddressResult> {
  const queryParams = new URLSearchParams()
  queryParams.append('workspace_id', workspaceId)
  queryParams.append('status', params.status)
  queryParams.append('group', 'email')
  if (params.search) queryParams.append('search', params.search)
  if (params.cursor) queryParams.append('cursor', params.cursor)
  if (params.limit) queryParams.append('limit', String(params.limit))
  return api.get<SuppressedAddressResult>(`/api/deliverability.suppressedList?${queryParams.toString()}`)
}

/** Moves an address on the given lists from bounced back to the status each had before the
 * bounce (active, or pending for a double opt-in never confirmed). The lists are judged one
 * by one: a list that is no longer bounced, or whose history does not show it was subscribed
 * before the bounce, is refused in its own result and never stops the others. A server error
 * answers 500, which rejects. */
export function reenableSuppressed(
  workspaceId: string,
  email: string,
  listIds: string[]
): Promise<ReenableResult> {
  return api.post<ReenableResult>('/api/deliverability.reenable', {
    workspace_id: workspaceId,
    email,
    list_ids: listIds
  })
}
