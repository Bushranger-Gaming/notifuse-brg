import { useQuery } from '@tanstack/react-query'
import { Drawer, Empty, Table, Tooltip, Typography } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { useLingui } from '@lingui/react/macro'
import {
  getAutomationLinkStats,
  getAutomationStats,
  AutomationStepStats
} from '../../services/api/messages_history'
import type { Automation } from '../../services/api/automation'
import { MessageStatTiles } from '../common/MessageStatTiles'
import type { FeedbackUnavailable } from '../common/MessageStatTiles'
import { LinkClicksTable } from '../common/LinkClicksTable'
import { ErrorAlert } from '../common/ErrorAlert'
import { Count } from '../common/Count'
import { NO_DATA, formatPercent } from '../../lib/format'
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
      subject="step"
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
  automation
}: AutomationStatsDrawerProps) {
  const { t } = useLingui()

  const automationId = automation?.id || ''
  const enabled = open && !!automationId

  const { data, isLoading, isError, error, refetch, isRefetching } = useQuery({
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

  // Feedback availability comes from the data only: a step can send through any
  // integration, so the workspace's default provider says nothing about it. When any
  // message in scope has delivery feedback (delivered, bounced or complained), all three
  // show as numbers (a 0 is then a real 0); with none at all they show "-". Per step
  // the same rule on that step's own messages.
  const hasFeedback = (s: { total_delivered: number; total_bounced: number; total_complained: number }) =>
    s.total_delivered + s.total_bounced + s.total_complained > 0
  const stepFeedbackAvailable = (step: AutomationStepStats): boolean =>
    step.stats ? hasFeedback(step.stats) : false
  const flowFeedback = hasFeedback(stats)
  const feedbackUnavailable: FeedbackUnavailable = {
    delivered: !flowFeedback,
    bounced: !flowFeedback,
    complained: !flowFeedback
  }

  // An open or click rate cell: the share of the step's tracked emails, with the
  // tracked count spelled out whenever it is not the whole step.
  const rateCell = (step: AutomationStepStats, kind: 'open' | 'click') => {
    const metrics = toVariationMetrics(step.stats)
    if (!metrics) return <span className="text-gray-500">{NO_DATA}</span>
    const described =
      kind === 'open'
        ? describeVariationRate(metrics.open_rate, metrics.recipients, metrics.opens_tracked)
        : describeVariationRate(metrics.click_rate, metrics.recipients, metrics.clicks_tracked)
    // The same rounding as the tiles above: one rule for a rate on this screen
    const rate = kind === 'open' ? metrics.open_rate : metrics.click_rate
    return (
      <span className="tabular-nums">
        {described.text === '-' ? NO_DATA : formatPercent(rate * 100)}
        {described.trackedShare !== undefined && (
          <span className="text-xs text-gray-500 ml-1">{t`of ${described.tracked} tracked`}</span>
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
      render: (value: number) => <Count value={value} />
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
          <span tabIndex={0} className="cursor-help">
            {t`Failed`}
          </span>
        </Tooltip>
      ),
      dataIndex: ['stats', 'total_failed'],
      key: 'failed',
      width: 70,
      align: 'right',
      render: (value: number) => <Count value={value} />
    },
    {
      title: t`Bounced`,
      dataIndex: ['stats', 'total_bounced'],
      key: 'bounced',
      width: 80,
      align: 'right',
      render: (value: number, record: AutomationStepStats) =>
        stepFeedbackAvailable(record) ? (
          <Count value={value} />
        ) : (
          <span className="text-gray-500">{NO_DATA}</span>
        )
    },
    {
      title: t`Unsub.`,
      dataIndex: ['stats', 'total_unsubscribed'],
      key: 'unsubscribed',
      width: 70,
      align: 'right',
      render: (value: number) => <Count value={value} />
    }
  ]

  return (
    <Drawer
      title={t`Stats for ${automation?.name || ''}`}
      open={open}
      onClose={onClose}
      width={760}
      destroyOnHidden
    >
      <div className="space-y-6">
        {/* A failed load (403, network, server) is an error, not "no messages":
            only a successful empty answer shows the empty state. */}
        {isError ? (
          <ErrorAlert
            title={t`Could not load the stats for this automation`}
            error={error}
            onRetry={() => void refetch()}
            retrying={isRefetching}
          />
        ) : (
          <>
            <MessageStatTiles
              stats={stats}
              isLoading={isLoading}
              feedbackUnavailable={feedbackUnavailable}
              compact
            />

            {!isLoading && steps.length === 0 ? (
              <Empty description={t`This automation has not sent any messages yet`} className="py-8" />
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
                    emptyText: t`This automation has not sent any messages yet`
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
