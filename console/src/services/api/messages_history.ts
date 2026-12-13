import { api } from './client'

/**
 * Channel-specific delivery options for email
 * Structure allows future extension for SMS/push without breaking changes
 */
export interface ChannelOptions {
  // Email options
  from_address?: string
  from_name?: string
  cc?: string[]
  bcc?: string[]
  reply_to?: string
}

export interface MessageData {
  data: Record<string, unknown>
  metadata?: Record<string, unknown>
}

export interface MessageHistory {
  id: string
  external_id?: string
  contact_email: string
  broadcast_id?: string
  /** The flow that sent it; a message has a broadcast or a flow, or neither. */
  automation_id?: string
  list_id?: string
  template_id: string
  template_version: number
  channel: string
  // The provider's own explanation of a failure. Named status_info because
  // that is the field the API returns; nothing was ever sent under the name
  // `error`, which is why this column read blank for every message.
  status_info?: string
  message_data: MessageData
  channel_options?: ChannelOptions

  // Event timestamps
  sent_at: string
  delivered_at?: string
  failed_at?: string
  opened_at?: string
  clicked_at?: string
  bounced_at?: string
  complained_at?: string
  unsubscribed_at?: string

  // System timestamps
  created_at: string
  updated_at: string
}

export interface MessageListParams {
  cursor?: string
  limit?: number

  // Filters
  id?: string
  external_id?: string
  list_id?: string
  channel?: string
  contact_email?: string
  broadcast_id?: string
  automation_id?: string
  template_id?: string
  is_sent?: boolean
  is_delivered?: boolean
  is_failed?: boolean
  /** We never asked a provider: a check of ours stopped the email. */
  is_skipped?: boolean
  /** Failed, and not skipped: the provider did not take the email. */
  is_refused?: boolean
  is_opened?: boolean
  is_clicked?: boolean
  is_bounced?: boolean
  is_complained?: boolean
  is_unsubscribed?: boolean

  // Time range filters
  sent_after?: string
  sent_before?: string
  updated_after?: string
  updated_before?: string
}

export interface MessageListResult {
  messages: MessageHistory[]
  next_cursor?: string
  has_more: boolean
}

/**
 * Lists message history with pagination and filtering
 */
export function listMessages(
  workspaceId: string,
  params: MessageListParams
): Promise<MessageListResult> {
  // Convert params object to URLSearchParams for query string
  const queryParams = new URLSearchParams()
  queryParams.append('workspace_id', workspaceId)

  // Add all other params that are defined
  if (params.cursor) queryParams.append('cursor', params.cursor)
  if (params.limit) queryParams.append('limit', String(params.limit))
  if (params.id) queryParams.append('id', params.id)
  if (params.external_id) queryParams.append('external_id', params.external_id)
  if (params.list_id) queryParams.append('list_id', params.list_id)
  if (params.channel) queryParams.append('channel', params.channel)
  if (params.contact_email) queryParams.append('contact_email', params.contact_email)
  if (params.broadcast_id) queryParams.append('broadcast_id', params.broadcast_id)
  if (params.automation_id) queryParams.append('automation_id', params.automation_id)
  if (params.template_id) queryParams.append('template_id', params.template_id)
  if (params.is_sent !== undefined) queryParams.append('is_sent', String(params.is_sent))
  if (params.is_delivered !== undefined)
    queryParams.append('is_delivered', String(params.is_delivered))
  if (params.is_failed !== undefined) queryParams.append('is_failed', String(params.is_failed))
  if (params.is_skipped !== undefined) queryParams.append('is_skipped', String(params.is_skipped))
  if (params.is_refused !== undefined) queryParams.append('is_refused', String(params.is_refused))
  if (params.is_opened !== undefined) queryParams.append('is_opened', String(params.is_opened))
  if (params.is_clicked !== undefined) queryParams.append('is_clicked', String(params.is_clicked))
  if (params.is_bounced !== undefined) queryParams.append('is_bounced', String(params.is_bounced))
  if (params.is_complained !== undefined)
    queryParams.append('is_complained', String(params.is_complained))
  if (params.is_unsubscribed !== undefined)
    queryParams.append('is_unsubscribed', String(params.is_unsubscribed))
  if (params.sent_after) queryParams.append('sent_after', params.sent_after)
  if (params.sent_before) queryParams.append('sent_before', params.sent_before)
  if (params.updated_after) queryParams.append('updated_after', params.updated_after)
  if (params.updated_before) queryParams.append('updated_before', params.updated_before)

  return api.get<MessageListResult>(`/api/messages.list?${queryParams.toString()}`)
}

/**
 * Stats for each message status in a broadcast
 * Matches MessageHistoryStatusSum from the backend
 */
export interface MessageHistoryStatusSum {
  total_sent: number
  total_delivered: number
  total_bounced: number
  total_complained: number
  total_failed: number
  total_opened: number
  total_clicked: number
  total_unsubscribed: number
  // Sent emails that carried the open pixel / tracked links: the denominators
  // of the open and click rates.
  total_opens_tracked?: number
  total_clicks_tracked?: number
}

/**
 * Response from the broadcast stats endpoint
 */
// What the queue is still holding for one broadcast. Absent when the queue could not
// be read, which the caller must treat as "unknown" rather than as "nothing left".
export interface BroadcastQueueCounts {
  pending: number
  processing: number
  paused: number
  /** Still has attempts left; it will be picked up again on its own. */
  failed_retrying: number
  /** Has spent every attempt. Only an explicit retry revives it. */
  failed_terminal: number
}

export interface BroadcastStatsResult {
  broadcast_id: string
  stats: MessageHistoryStatusSum
  queue?: BroadcastQueueCounts
}

/**
 * Gets statistics for a specific broadcast
 */
export function getBroadcastStats(
  workspaceId: string,
  broadcastId: string
): Promise<BroadcastStatsResult> {
  const queryParams = new URLSearchParams()
  queryParams.append('workspace_id', workspaceId)
  queryParams.append('broadcast_id', broadcastId)

  return api.get<BroadcastStatsResult>(`/api/messages.broadcastStats?${queryParams.toString()}`)
}

/**
 * Response from the broadcast variation stats endpoint (one A/B variation)
 */
export interface BroadcastVariationStatsResult {
  broadcast_id: string
  template_id: string
  stats: MessageHistoryStatusSum
}

/**
 * Gets aggregate statistics for a single variation (template) of a broadcast.
 * Available regardless of broadcast status, so it powers per-variation metrics after a
 * broadcast has finished sending (when the A/B testResults endpoint no longer applies).
 */
export function getBroadcastVariationStats(
  workspaceId: string,
  broadcastId: string,
  templateId: string
): Promise<BroadcastVariationStatsResult> {
  const queryParams = new URLSearchParams()
  queryParams.append('workspace_id', workspaceId)
  queryParams.append('broadcast_id', broadcastId)
  queryParams.append('template_id', templateId)

  return api.get<BroadcastVariationStatsResult>(
    `/api/messages.broadcastVariationStats?${queryParams.toString()}`
  )
}

/**
 * Per-URL click stats for a broadcast
 * Matches LinkClickStats from the backend
 */
export interface LinkClickStats {
  url: string
  total_clicks: number
  unique_clicks: number
}

/**
 * Response from the broadcast link stats endpoint
 */
export interface BroadcastLinkStatsResult {
  link_stats: LinkClickStats[]
}

/**
 * Gets per-link click statistics for a specific broadcast.
 * Pass templateId to scope the breakdown to a single A/B variation (the template its
 * messages were sent with); omit it for the whole broadcast.
 */
export function getBroadcastLinkStats(
  workspaceId: string,
  broadcastId: string,
  templateId?: string
): Promise<BroadcastLinkStatsResult> {
  const queryParams = new URLSearchParams()
  queryParams.append('workspace_id', workspaceId)
  queryParams.append('broadcast_id', broadcastId)
  if (templateId) queryParams.append('template_id', templateId)

  return api.get<BroadcastLinkStatsResult>(
    `/api/messages.broadcastLinkStats?${queryParams.toString()}`
  )
}

/**
 * One email step of a flow: the messages the flow sent with one template.
 * message_history records no node id, so the template is the step. Name and
 * subject are absent when that template version no longer exists.
 */
export interface AutomationStepStats {
  template_id: string
  template_name?: string
  template_subject?: string
  stats: MessageHistoryStatusSum
}

/**
 * Response from the automation stats endpoint
 */
export interface AutomationStatsResult {
  automation_id: string
  stats: MessageHistoryStatusSum
  steps: AutomationStepStats[]
}

/**
 * Gets message statistics for a flow: totals over all its messages plus the same
 * numbers per email step. Optional from/to (ISO 8601) restrict the sends counted.
 */
export function getAutomationStats(
  workspaceId: string,
  automationId: string,
  from?: string,
  to?: string
): Promise<AutomationStatsResult> {
  const queryParams = new URLSearchParams()
  queryParams.append('workspace_id', workspaceId)
  queryParams.append('automation_id', automationId)
  if (from) queryParams.append('from', from)
  if (to) queryParams.append('to', to)

  return api.get<AutomationStatsResult>(`/api/messages.automationStats?${queryParams.toString()}`)
}

/**
 * One live flow's message totals, as messages.automationsSummary answers them: the same
 * numbers the totals of messages.automationStats carry for that flow.
 */
export interface AutomationMessageSummary {
  automation_id: string
  stats: MessageHistoryStatusSum
}

/**
 * Response from the automations summary endpoint: one entry per live flow of the
 * workspace, flows with no message in range included (with zero totals).
 */
export interface AutomationsSummaryResult {
  automations: AutomationMessageSummary[]
}

/**
 * Gets the message totals of every live flow of the workspace in one request. Optional
 * from/to (ISO 8601) restrict the sends counted, as they do for a single flow.
 */
export function getAutomationsSummary(
  workspaceId: string,
  from?: string,
  to?: string
): Promise<AutomationsSummaryResult> {
  const queryParams = new URLSearchParams()
  queryParams.append('workspace_id', workspaceId)
  if (from) queryParams.append('from', from)
  if (to) queryParams.append('to', to)

  return api.get<AutomationsSummaryResult>(
    `/api/messages.automationsSummary?${queryParams.toString()}`
  )
}

/**
 * Response from the automation link stats endpoint
 */
export interface AutomationLinkStatsResult {
  link_stats: LinkClickStats[]
}

/**
 * Gets per-link click statistics for a flow.
 * Pass templateId to scope the breakdown to a single email step (the template its
 * messages were sent with); omit it for the whole flow. Optional from/to (ISO 8601)
 * restrict the sends counted.
 */
export function getAutomationLinkStats(
  workspaceId: string,
  automationId: string,
  templateId?: string,
  from?: string,
  to?: string
): Promise<AutomationLinkStatsResult> {
  const queryParams = new URLSearchParams()
  queryParams.append('workspace_id', workspaceId)
  queryParams.append('automation_id', automationId)
  if (templateId) queryParams.append('template_id', templateId)
  if (from) queryParams.append('from', from)
  if (to) queryParams.append('to', to)

  return api.get<AutomationLinkStatsResult>(
    `/api/messages.automationLinkStats?${queryParams.toString()}`
  )
}
