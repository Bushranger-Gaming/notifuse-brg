import React, { useState } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Alert, Button, Card, Empty, Skeleton, Table, Tag, Tooltip, Typography } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { useLingui } from '@lingui/react/macro'
import numbro from 'numbro'
import { activeJourneys } from '../../lib/automationJourneys'
import { ApiError } from '../../services/api/errors'
import { automationApi } from '../../services/api/automation'
import type { Automation } from '../../services/api/automation'
import { getAutomationsSummary } from '../../services/api/messages_history'
import type { MessageHistoryStatusSum } from '../../services/api/messages_history'
import type { Workspace } from '../../services/api/types'
import { AutomationStatsDrawer } from '../automations/AutomationStatsDrawer'
import { liveFlowsPeriod } from './liveFlowsPeriod'
import { describeVariationRate, toVariationMetrics } from '../broadcasts/variationMetrics'
import { resolveWorkspaceTimezone } from '../../lib/workspaceTimezone'

const { Text } = Typography

interface LiveFlowsTableProps {
  workspace: Workspace
  // The dashboard's period as the chart takes it: [first day, day after the last], both
  // YYYY-MM-DD in `timezone`.
  timeRange: [string, string]
  timezone?: string
}

// One live flow: the flow itself, its current counts, and its message totals for the period.
interface LiveFlowRow {
  id: string
  automation: Automation
  enrolled: number
  active: number
  stats: MessageHistoryStatusSum
}

const ZERO_STATS: MessageHistoryStatusSum = {
  total_sent: 0,
  total_delivered: 0,
  total_bounced: 0,
  total_complained: 0,
  total_failed: 0,
  total_opened: 0,
  total_clicked: 0,
  total_unsubscribed: 0,
  total_opens_tracked: 0,
  total_clicks_tracked: 0
}

const STAT_KEYS = Object.keys(ZERO_STATS) as (keyof MessageHistoryStatusSum)[]

const formatCount = (value: number): string => numbro(value).format({ thousandSeparated: true })

// The drawer's rule for delivery feedback: when any message in scope has it (delivered,
// bounced or complained), delivered, bounced and complaints are all numbers (a 0 is a real
// 0); with none at all they are all "-".
const hasFeedback = (s: MessageHistoryStatusSum): boolean =>
  s.total_delivered + s.total_bounced + s.total_complained > 0

// Open and click rates are shares of the sent emails that carried the pixel or the
// tracked links, as in the flow's drawer; -1 stands for "no rate" so those rows sort last.
const openRate = (s: MessageHistoryStatusSum): number => {
  const m = toVariationMetrics(s)
  return m && m.opens_tracked ? m.open_rate : -1
}
const clickRate = (s: MessageHistoryStatusSum): number => {
  const m = toVariationMetrics(s)
  return m && m.clicks_tracked ? m.click_rate : -1
}
// Unsubscribes are a share of the emails sent, as in the drawer's tile.
const unsubRate = (s: MessageHistoryStatusSum): number =>
  s.total_sent > 0 ? s.total_unsubscribed / s.total_sent : -1

const sumStats = (rows: LiveFlowRow[]): MessageHistoryStatusSum => {
  const total = { ...ZERO_STATS }
  for (const row of rows) {
    for (const key of STAT_KEYS) {
      total[key] += row.stats[key] ?? 0
    }
  }
  return total
}

/**
 * The dashboard's "Live flows": one row per live automation with its current counts
 * (enrolled, active: what the automations table shows) and its message totals for the
 * dashboard's period (the numbers and percent bases of the flow's stats drawer), a total
 * row at the bottom, and the flow's name opening that drawer for the same period. All
 * flows' totals come from one request, never one per flow.
 */
export const LiveFlowsTable: React.FC<LiveFlowsTableProps> = ({
  workspace,
  timeRange,
  timezone
}) => {
  const { t } = useLingui()
  const [statsAutomation, setStatsAutomation] = useState<Automation | undefined>(undefined)

  const period = liveFlowsPeriod(timeRange, timezone || resolveWorkspaceTimezone(workspace.settings.timezone))

  const flowsQuery = useQuery({
    queryKey: ['live-flows', workspace.id],
    queryFn: async () => {
      const response = await automationApi.list({
        workspace_id: workspace.id,
        status: ['live'],
        sort: 'name:asc'
      })
      return response.automations
    }
  })

  const summaryQuery = useQuery({
    queryKey: ['live-flows-summary', workspace.id, period.from, period.to],
    queryFn: () => getAutomationsSummary(workspace.id, period.from, period.to),
    // The totals walk the period's messages: keep them for a minute rather than recount on
    // every visit to the dashboard, and do not retry a failed count (the Retry button does).
    staleTime: 60_000,
    retry: false,
    placeholderData: keepPreviousData
  })

  // Both reads are needed, the flows (automations) and their message totals (message
  // history), and the server refuses either with a 403. A member who lacks one would only
  // ever see that refusal, so the section does not appear for them. Asking the server, not
  // the member list, keeps the dashboard from fetching the workspace's members a second time.
  const forbidden = [flowsQuery.error, summaryQuery.error].some(
    (e) => e instanceof ApiError && e.status === 403
  )
  if (forbidden) return null

  const isLoading = flowsQuery.isLoading || summaryQuery.isLoading
  const isError = flowsQuery.isError || summaryQuery.isError
  const error = flowsQuery.error ?? summaryQuery.error
  const errorMessage = error instanceof Error ? error.message : error ? String(error) : ''

  const summaryById = new Map(
    (summaryQuery.data?.automations ?? []).map((entry) => [entry.automation_id, entry.stats])
  )
  const rows: LiveFlowRow[] = (flowsQuery.data ?? []).map((automation) => ({
    id: automation.id,
    automation,
    enrolled: automation.stats?.enrolled ?? 0,
    // A flow the summary has no entry for (it went live after the totals were read) reads
    // as no messages yet.
    active: activeJourneys(automation.stats),
    stats: summaryById.get(automation.id) ?? ZERO_STATS
  }))
  const totals = sumStats(rows)
  const totalEnrolled = rows.reduce((sum, row) => sum + row.enrolled, 0)
  const totalActive = rows.reduce((sum, row) => sum + row.active, 0)

  const dash = <span className="text-gray-400">-</span>
  const countCell = (value: number) => <span className="tabular-nums">{formatCount(value)}</span>

  // An open or click rate cell: the share of the flow's tracked emails, with the tracked
  // count spelled out whenever it is not the whole of what was sent.
  const rateCell = (s: MessageHistoryStatusSum, kind: 'open' | 'click') => {
    const metrics = toVariationMetrics(s)
    if (!metrics) return dash
    const described =
      kind === 'open'
        ? describeVariationRate(metrics.open_rate, metrics.recipients, metrics.opens_tracked)
        : describeVariationRate(metrics.click_rate, metrics.recipients, metrics.clicks_tracked)
    return (
      <span className="tabular-nums whitespace-nowrap">
        {described.text}
        {described.trackedShare !== undefined && (
          <span className="text-xs text-gray-400 ml-1">{t`of ${formatCount(described.tracked)} tracked`}</span>
        )}
      </span>
    )
  }

  const unsubCell = (s: MessageHistoryStatusSum) =>
    s.total_sent > 0 ? (
      <span className="tabular-nums">{`${((s.total_unsubscribed / s.total_sent) * 100).toFixed(1)}%`}</span>
    ) : (
      dash
    )

  // Bounced and Complaints are counts, "Not reported" while nothing in scope has delivery feedback.
  const feedbackCell = (s: MessageHistoryStatusSum, kind: 'bounced' | 'complained') => {
    if (s.total_sent === 0) return dash
    if (hasFeedback(s)) return countCell(kind === 'bounced' ? s.total_bounced : s.total_complained)
    return (
      <Tooltip
        title={
          kind === 'bounced'
            ? t`The sending service reported no bounces for these emails. Some services never do.`
            : t`The sending service reported no complaints for these emails. Some services never do.`
        }
      >
        <span className="text-xs text-gray-500 whitespace-nowrap">{t`Not reported`}</span>
      </Tooltip>
    )
  }

  const byNumber =
    (value: (row: LiveFlowRow) => number) =>
    (a: LiveFlowRow, b: LiveFlowRow): number =>
      value(a) - value(b) || a.automation.name.localeCompare(b.automation.name)
  // A column that reads "-" without feedback sorts those rows lowest.
  const feedbackCount = (row: LiveFlowRow, kind: 'bounced' | 'complained'): number =>
    hasFeedback(row.stats) ? (kind === 'bounced' ? row.stats.total_bounced : row.stats.total_complained) : -1

  const columns: ColumnsType<LiveFlowRow> = [
    {
      title: t`Flow`,
      key: 'flow',
      sorter: (a, b) => a.automation.name.localeCompare(b.automation.name),
      sortDirections: ['ascend', 'descend'],
      render: (_: unknown, row: LiveFlowRow) => (
        <div style={{ minWidth: 200, maxWidth: 300 }}>
          <Tooltip title={t`Stats`} placement="topLeft">
            <Button
              type="link"
              size="small"
              style={{ padding: 0, height: 'auto', maxWidth: 300 }}
              onClick={() => setStatsAutomation(row.automation)}
            >
              <Text strong ellipsis style={{ color: 'inherit', maxWidth: 280 }}>
                {row.automation.name}
              </Text>
            </Button>
          </Tooltip>
          {(row.automation.category || (row.automation.tags ?? []).length > 0) && (
            <div className="mt-1 flex flex-wrap gap-1">
              {row.automation.category && <Tag className="m-0">{row.automation.category}</Tag>}
              {(row.automation.tags ?? []).map((tag) => (
                <Tag key={tag} color="geekblue" className="m-0">
                  {tag}
                </Tag>
              ))}
            </div>
          )}
        </div>
      )
    },
    {
      title: t`Enrolled`,
      key: 'enrolled',
      align: 'right',
      sorter: byNumber((row) => row.enrolled),
      sortDirections: ['descend', 'ascend'],
      render: (_: unknown, row: LiveFlowRow) => countCell(row.enrolled)
    },
    {
      title: (
        <Tooltip title={t`Contacts currently in the flow`}>
          <span>{t`Active`}</span>
        </Tooltip>
      ),
      key: 'active',
      align: 'right',
      sorter: byNumber((row) => row.active),
      sortDirections: ['descend', 'ascend'],
      render: (_: unknown, row: LiveFlowRow) => countCell(row.active)
    },
    {
      title: t`Sent`,
      key: 'sent',
      align: 'right',
      defaultSortOrder: 'descend',
      sorter: byNumber((row) => row.stats.total_sent),
      sortDirections: ['descend', 'ascend'],
      render: (_: unknown, row: LiveFlowRow) => countCell(row.stats.total_sent)
    },
    {
      title: t`Opens %`,
      key: 'opens',
      align: 'right',
      sorter: byNumber((row) => openRate(row.stats)),
      sortDirections: ['descend', 'ascend'],
      render: (_: unknown, row: LiveFlowRow) => rateCell(row.stats, 'open')
    },
    {
      title: t`Clicks %`,
      key: 'clicks',
      align: 'right',
      sorter: byNumber((row) => clickRate(row.stats)),
      sortDirections: ['descend', 'ascend'],
      render: (_: unknown, row: LiveFlowRow) => rateCell(row.stats, 'click')
    },
    {
      title: t`Bounced`,
      key: 'bounced',
      align: 'right',
      sorter: byNumber((row) => feedbackCount(row, 'bounced')),
      sortDirections: ['descend', 'ascend'],
      render: (_: unknown, row: LiveFlowRow) => feedbackCell(row.stats, 'bounced')
    },
    {
      title: t`Complaints`,
      key: 'complaints',
      align: 'right',
      sorter: byNumber((row) => feedbackCount(row, 'complained')),
      sortDirections: ['descend', 'ascend'],
      render: (_: unknown, row: LiveFlowRow) => feedbackCell(row.stats, 'complained')
    },
    {
      title: t`Unsub. %`,
      key: 'unsubscribed',
      align: 'right',
      sorter: byNumber((row) => unsubRate(row.stats)),
      sortDirections: ['descend', 'ascend'],
      render: (_: unknown, row: LiveFlowRow) => unsubCell(row.stats)
    },
    {
      // Message sends that failed delivery, not the failed journeys of the automations table.
      title: (
        <Tooltip title={t`Failed message sends, not failed contact journeys`}>
          <span>{t`Failed`}</span>
        </Tooltip>
      ),
      key: 'failed',
      align: 'right',
      sorter: byNumber((row) => row.stats.total_failed),
      sortDirections: ['descend', 'ascend'],
      render: (_: unknown, row: LiveFlowRow) => countCell(row.stats.total_failed)
    }
  ]

  const retry = () => {
    void flowsQuery.refetch()
    void summaryQuery.refetch()
  }

  let body: React.ReactNode
  if (isError) {
    body = (
      <Alert
        type="error"
        showIcon
        title={t`Could not load the live flows`}
        description={errorMessage || undefined}
        action={
          <Button size="small" onClick={retry}>
            {t`Retry`}
          </Button>
        }
      />
    )
  } else if (isLoading) {
    body = (
      <div data-testid="live-flows-skeleton">
        <Skeleton active paragraph={{ rows: 4 }} />
      </div>
    )
  } else if (rows.length === 0) {
    body = <Empty description={t`No live flows`} image={Empty.PRESENTED_IMAGE_SIMPLE} />
  } else {
    body = (
      <Table<LiveFlowRow>
        rowKey="id"
        columns={columns}
        dataSource={rows}
        loading={summaryQuery.isFetching || flowsQuery.isFetching}
        pagination={false}
        size="small"
        showSorterTooltip={false}
        scroll={{ x: 'max-content' }}
        summary={() => (
          <Table.Summary.Row data-testid="live-flows-total">
            <Table.Summary.Cell index={0}>
              <Text strong>{t`Total`}</Text>
            </Table.Summary.Cell>
            <Table.Summary.Cell index={1} align="right">
              <strong>{countCell(totalEnrolled)}</strong>
            </Table.Summary.Cell>
            <Table.Summary.Cell index={2} align="right">
              <strong>{countCell(totalActive)}</strong>
            </Table.Summary.Cell>
            <Table.Summary.Cell index={3} align="right">
              <strong>{countCell(totals.total_sent)}</strong>
            </Table.Summary.Cell>
            <Table.Summary.Cell index={4} align="right">
              <strong>{rateCell(totals, 'open')}</strong>
            </Table.Summary.Cell>
            <Table.Summary.Cell index={5} align="right">
              <strong>{rateCell(totals, 'click')}</strong>
            </Table.Summary.Cell>
            <Table.Summary.Cell index={6} align="right">
              <strong>{feedbackCell(totals, 'bounced')}</strong>
            </Table.Summary.Cell>
            <Table.Summary.Cell index={7} align="right">
              <strong>{feedbackCell(totals, 'complained')}</strong>
            </Table.Summary.Cell>
            <Table.Summary.Cell index={8} align="right">
              <strong>{unsubCell(totals)}</strong>
            </Table.Summary.Cell>
            <Table.Summary.Cell index={9} align="right">
              <strong>{countCell(totals.total_failed)}</strong>
            </Table.Summary.Cell>
          </Table.Summary.Row>
        )}
      />
    )
  }

  return (
    <Card title={t`Live flows`}>
      <Text type="secondary" className="block mb-3">
        {t`Enrolled and Active are current counts. The other columns cover the selected period.`}
      </Text>
      {body}
      <AutomationStatsDrawer
        open={!!statsAutomation}
        onClose={() => setStatsAutomation(undefined)}
        workspaceId={workspace.id}
        automation={statsAutomation}
        range={period}
      />
    </Card>
  )
}
