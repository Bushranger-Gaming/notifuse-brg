import { useQuery } from '@tanstack/react-query'
import { Typography } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { getBroadcastLinkStats } from '../../services/api/messages_history'
import { LinkClicksTable } from '../common/LinkClicksTable'

const { Text } = Typography

interface BroadcastLinkStatsProps {
  workspaceId: string
  broadcastId: string
  // Scopes the breakdown to a single A/B variation (the template its messages were sent
  // with). Omit for the whole broadcast.
  templateId?: string
  // Denominator for the per-link click rate — the emails of this variation that
  // carried tracked links (the same figure the variation's Clicks % is computed from).
  recipients?: number
  enabled?: boolean
}

export function BroadcastLinkStats({
  workspaceId,
  broadcastId,
  templateId,
  recipients = 0,
  enabled = true
}: BroadcastLinkStatsProps) {
  const { t } = useLingui()

  // Per-link breakdown for this variation. Mounted only when the variation row is
  // expanded (antd renders expandedRowRender lazily), so the JSONB aggregation runs on
  // expand rather than for every broadcast on the list. No polling; kept fresh for a
  // minute so re-renders don't refire it.
  const { data, isLoading, isError } = useQuery({
    queryKey: ['broadcast-link-stats', workspaceId, broadcastId, templateId ?? ''],
    queryFn: () => getBroadcastLinkStats(workspaceId, broadcastId, templateId),
    enabled,
    staleTime: 60_000,
    retry: false
  })

  // Older servers answer this route with an empty 200 body, which makes the API client
  // throw while parsing. Degrade to a quiet notice instead of a broken expanded row.
  if (isError) {
    return (
      <div className="py-2">
        <Text type="secondary">{t`Per-link click data is not available.`}</Text>
      </div>
    )
  }

  return (
    <LinkClicksTable
      linkStats={data?.link_stats ?? []}
      isLoading={isLoading}
      recipients={recipients}
      emptyText={t`No link clicks recorded for this variation yet`}
    />
  )
}
