import { api } from './client'

/** One day's delivery outcome, whole messages, not rates: the page divides by
 * sent itself so a day that sent nothing can show a dash rather than NaN. */
export interface DeliverabilityDay {
  date: string
  sent: number
  delivered: number
  bounce_hard: number
  bounce_soft: number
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

/** The most frequent bounce explanations of the range, most frequent first. */
export function getTopBounceReasons(
  workspaceId: string,
  from: string,
  to: string,
  limit?: number
): Promise<TopBounceReasonsResult> {
  const queryParams = new URLSearchParams()
  queryParams.append('workspace_id', workspaceId)
  queryParams.append('from', from)
  queryParams.append('to', to)
  if (limit) queryParams.append('limit', String(limit))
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

/**
 * Moves one live membership from bounced back to the status it had before the bounce
 * (active, or pending for a double opt-in never confirmed). Answers 409 when it is not
 * bounced or when its status before the bounce cannot be established.
 */
export function reenableSuppressed(
  workspaceId: string,
  email: string,
  listId: string
): Promise<{ success: boolean; status?: string }> {
  return api.post<{ success: boolean; status?: string }>('/api/deliverability.reenable', {
    workspace_id: workspaceId,
    email,
    list_id: listId
  })
}
