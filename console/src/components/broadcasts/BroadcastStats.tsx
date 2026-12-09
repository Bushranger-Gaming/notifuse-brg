import { useQuery } from '@tanstack/react-query'
import React, { useEffect } from 'react'
import { useLingui } from '@lingui/react/macro'
import { getBroadcastStats } from '../../services/api/messages_history'
import { useNavigate } from '@tanstack/react-router'
import type { Workspace } from '../../services/api/types'
import { isSmtpMarketingProvider } from '../../lib/emailTracking'
import { MessageStatTiles } from '../common/MessageStatTiles'

export interface ProgressStats {
  remaining: number
  processed: number
  enqueuedCount: number
  sentCount: number
  failedCount: number
  /**
   * Rows still on their way out: pending, processing, paused, or failed with
   * attempts left. Undefined when the queue could not be read — callers fall back
   * to the message-history arithmetic rather than claiming the campaign is done.
   */
  inFlight?: number
  /** Rows that spent every attempt. These recipients were given up on. */
  failedTerminal?: number
}

interface BroadcastStatsProps {
  workspaceId: string
  broadcastId: string
  workspace?: Workspace
  enqueuedCount?: number
  broadcastStatus?: string
  onStatsUpdate?: (stats: ProgressStats) => void
}

export function BroadcastStats({
  workspaceId,
  broadcastId,
  workspace,
  enqueuedCount,
  broadcastStatus,
  onStatsUpdate
}: BroadcastStatsProps) {
  useLingui()
  const navigate = useNavigate()

  const { data, isLoading } = useQuery({
    queryKey: ['broadcast-stats', workspaceId, broadcastId],
    queryFn: async () => {
      return getBroadcastStats(workspaceId, broadcastId)
    },
    // Stop polling for terminal states where stats won't change.
    refetchInterval:
      broadcastStatus === 'cancelled' || broadcastStatus === 'failed' ? false : 5000
  })

  const stats = data?.stats || {
    total_sent: 0,
    total_delivered: 0,
    total_opened: 0,
    total_clicked: 0,
    total_failed: 0,
    total_bounced: 0,
    total_complained: 0,
    total_unsubscribed: 0
  }

  // The queue is the authority on whether the campaign has finished; the stats
  // below only describe the attempts message history recorded.
  const queue = data?.queue

  // Calculate remaining
  const processed = stats.total_sent + stats.total_failed
  const remaining = enqueuedCount ? Math.max(0, enqueuedCount - processed) : 0

  // Notify parent of stats changes using a ref to avoid re-renders
  const onStatsUpdateRef = React.useRef(onStatsUpdate)
  useEffect(() => {
    onStatsUpdateRef.current = onStatsUpdate
  })

  useEffect(() => {
    if (enqueuedCount !== undefined) {
      onStatsUpdateRef.current?.({
        remaining,
        processed,
        enqueuedCount,
        sentCount: stats.total_sent,
        failedCount: stats.total_failed,
        inFlight: queue && queue.pending + queue.processing + queue.paused + queue.failed_retrying,
        failedTerminal: queue?.failed_terminal
      })
    }
    // Every dependency is a number on purpose: `queue` is a freshly parsed object on
    // each 5s poll, so depending on it re-ran this effect — and re-rendered every
    // broadcast card — even when nothing had changed.
  }, [
    remaining,
    processed,
    enqueuedCount,
    stats.total_sent,
    stats.total_failed,
    queue?.pending,
    queue?.processing,
    queue?.paused,
    queue?.failed_retrying,
    queue?.failed_terminal
  ])

  // Check if marketing provider is SMTP
  const isSmtpProvider = isSmtpMarketingProvider(workspace)

  // Function to navigate to logs page with specific filter
  const navigateToLogs = (filterType: string) => {
    const searchParams = new URLSearchParams()
    searchParams.set('broadcast_id', broadcastId)

    if (filterType !== 'sent') {
      searchParams.set(filterType, 'true')
    }

    const url = `/console/workspace/${workspaceId}/logs?${searchParams.toString()}`
    navigate({ to: url as string & {} })
  }

  return (
    <MessageStatTiles
      stats={stats}
      isLoading={isLoading}
      feedbackUnavailable={isSmtpProvider}
      onFilterClick={navigateToLogs}
    />
  )
}
