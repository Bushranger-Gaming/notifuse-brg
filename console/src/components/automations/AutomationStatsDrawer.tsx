import { useQuery } from '@tanstack/react-query'
import { Alert, Drawer, Empty, Table, Tooltip, Typography } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { useLingui } from '@lingui/react/macro'
import {
  getAutomationLinkStats,
  getAutomationStats,
  AutomationStepStats
} from '../../services/api/messages_history'
import type { Automation } from '../../services/api/automation'
import type { Workspace } from '../../services/api/types'
import { isSmtpMarketingProvider } from '../../lib/emailTracking'
import { MessageStatTiles } from '../common/MessageStatTiles'
import type { FeedbackUnavailable } from '../common/MessageStatTiles'
import { LinkClicksTable } from '../common/LinkClicksTable'
import {
  describeVariationRate,
  toVariationMetrics
} from '../broadcasts/variationMetrics'

const { Text } = Typography

interface AutomationStatsDrawerProps {
  open: boolean
  onClose: () => void
  workspaceId: string
  automation: Automation | undefined
  // Used only as the webhook-support fallback of the feedback tiles; the tiles
  // themselves decide from the flow's own data (see feedbackUnavailable below).
  workspace?: Workspace
}

// Per-link clicks of one email step. Mounted only when the step row is expanded
// (antd renders expandedRowRender lazily), so the JSONB aggregation runs on expand.
function StepLinks({
  workspaceId,
  automationId,
  templateId,
  recipients
}: {
  workspaceId: string
  automationId: string
  templateId: string
  // The step's tracked-clicks base, the same figure its Clicks % is computed from.
  recipients: number
}) {
  const { t } = useLingui()

  const { data, isLoading, isError } = useQuery({
    queryKey: ['automation-link-stats', workspaceId, automationId, templateId],
    queryFn: () => getAutomationLinkStats(workspaceId, automationId, templateId),
    staleTime: 60_000,
    retry: false
  })

  // An older server answering this route with an empty 200 body makes the API client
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
      emptyText={t`No link clicks recorded for this step yet`}
    />
  )
}

/**
 * A flow's message statistics: the same tiles a broadcast's detail view shows for
 * its totals, then one row per email step (message_history records no node id, so
 * the template each message was sent with is the step) with its links expandable.
 */
export function AutomationStatsDrawer({
  open,
  onClose,
  workspaceId,
  automation,
  workspace
}: AutomationStatsDrawerProps) {
  const { t } = useLingui()

  const automationId = automation?.id || ''
  const enabled = open && !!automationId

  const { data, isLoading, isError, error } = useQuery({
    queryKey: ['automation-stats', workspaceId, automationId],
    queryFn: () => getAutomationStats(workspaceId, automationId),
    enabled,
    staleTime: 60_000,
    retry: false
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
  const steps = data?.steps ?? []

  // Feedback availability comes from the data, not from the workspace's default
  // provider: a step can send through another integration. The numbers show when
  // any message in scope has the timestamp set, or when a webhook-capable provider
  // is configured (the workspace default as the proxy for it); otherwise "-".
  // Per step the same rule on that step's own messages.
  const providerSupportsWebhooks = !isSmtpMarketingProvider(workspace)
  const stepFeedbackAvailable = (step: AutomationStepStats): boolean =>
    step.stats.total_bounced > 0 || providerSupportsWebhooks
  const feedbackUnavailable: FeedbackUnavailable = {
    delivered: !(stats.total_delivered > 0 || providerSupportsWebhooks),
    bounced: !(stats.total_bounced > 0 || providerSupportsWebhooks),
    complained: !(stats.total_complained > 0 || providerSupportsWebhooks)
  }

  const errorMessage = error instanceof Error ? error.message : error ? String(error) : ''

  // An open or click rate cell: the share of the step's tracked emails, with the
  // tracked count spelled out whenever it is not the whole step.
  const rateCell = (step: AutomationStepStats, kind: 'open' | 'click') => {
    const metrics = toVariationMetrics(step.stats)
    if (!metrics) return <span className="text-gray-400">-</span>
    const described =
      kind === 'open'
        ? describeVariationRate(metrics.open_rate, metrics.recipients, metrics.opens_tracked)
        : describeVariationRate(metrics.click_rate, metrics.recipients, metrics.clicks_tracked)
    return (
      <span className="tabular-nums">
        {described.text}
        {described.trackedShare !== undefined && (
          <span className="text-xs text-gray-400 ml-1">{t`of ${described.tracked} tracked`}</span>
        )}
      </span>
    )
  }

  const columns: ColumnsType<AutomationStepStats> = [
    {
      title: t`Email step`,
      key: 'template',
      render: (_: unknown, record: AutomationStepStats) => (
        <div style={{ minWidth: 200 }}>
          <Text strong ellipsis style={{ display: 'block', maxWidth: 260 }}>
            {record.template_name || record.template_id}
          </Text>
          {record.template_subject && (
            <Tooltip title={record.template_subject}>
              <Text type="secondary" ellipsis style={{ display: 'block', maxWidth: 260 }}>
                {record.template_subject}
              </Text>
            </Tooltip>
          )}
          <Text type="secondary" className="text-xs">
            {record.template_id}
          </Text>
        </div>
      )
    },
    {
      title: t`Sent`,
      dataIndex: ['stats', 'total_sent'],
      key: 'sent',
      width: 70,
      align: 'right',
      render: (value: number) => <span className="tabular-nums">{value}</span>
    },
    {
      title: t`Opens`,
      key: 'opens',
      width: 110,
      align: 'right',
      render: (_: unknown, record: AutomationStepStats) => rateCell(record, 'open')
    },
    {
      title: t`Clicks`,
      key: 'clicks',
      width: 110,
      align: 'right',
      render: (_: unknown, record: AutomationStepStats) => rateCell(record, 'click')
    },
    {
      // Message sends that failed delivery — not the failed journeys the
      // automations table's "Failed journeys" column counts.
      title: (
        <Tooltip title={t`Failed message sends, not failed contact journeys`}>
          <span>{t`Failed`}</span>
        </Tooltip>
      ),
      dataIndex: ['stats', 'total_failed'],
      key: 'failed',
      width: 70,
      align: 'right',
      render: (value: number) => <span className="tabular-nums">{value}</span>
    },
    {
      title: t`Bounced`,
      dataIndex: ['stats', 'total_bounced'],
      key: 'bounced',
      width: 80,
      align: 'right',
      render: (value: number, record: AutomationStepStats) =>
        stepFeedbackAvailable(record) ? (
          <span className="tabular-nums">{value}</span>
        ) : (
          <span className="text-gray-400">-</span>
        )
    },
    {
      title: t`Unsub.`,
      dataIndex: ['stats', 'total_unsubscribed'],
      key: 'unsubscribed',
      width: 70,
      align: 'right',
      render: (value: number) => <span className="tabular-nums">{value}</span>
    }
  ]

  return (
    <Drawer
      title={t`Stats — ${automation?.name || ''}`}
      open={open}
      onClose={onClose}
      width={760}
      destroyOnHidden
    >
      <div className="space-y-6">
        {/* A failed load (403, network, server) is an error, not "no messages":
            only a successful empty answer shows the empty state. */}
        {isError ? (
          <Alert
            type="error"
            showIcon
            title={t`Could not load the stats for this flow`}
            description={errorMessage || undefined}
          />
        ) : (
          <>
            <MessageStatTiles
              stats={stats}
              isLoading={isLoading}
              feedbackUnavailable={feedbackUnavailable}
            />

            {!isLoading && steps.length === 0 ? (
              <Empty description={t`No messages sent for this flow yet`} className="py-8" />
            ) : (
              <div>
                <Text strong className="block mb-2">
                  {t`Email steps`}
                </Text>
                <Table<AutomationStepStats>
                  rowKey="template_id"
                  columns={columns}
                  dataSource={steps}
                  loading={isLoading}
                  pagination={false}
                  size="small"
                  scroll={{ x: 'max-content' }}
                  locale={{
                    emptyText: t`No messages sent for this flow yet`
                  }}
                  expandable={{
                    expandRowByClick: false,
                    expandedRowRender: (record) => (
                      <StepLinks
                        workspaceId={workspaceId}
                        automationId={automationId}
                        templateId={record.template_id}
                        recipients={toVariationMetrics(record.stats)?.clicks_tracked ?? 0}
                      />
                    )
                  }}
                />
              </div>
            )}
          </>
        )}
      </div>
    </Drawer>
  )
}
