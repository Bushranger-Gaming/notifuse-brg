import { useState } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { useParams } from '@tanstack/react-router'
import { Card, Col, DatePicker, Row, Table, Tabs, Tag, Typography } from 'antd'
import { useLingui } from '@lingui/react/macro'
import type { ColumnsType } from 'antd/es/table'
import type { Dayjs } from 'dayjs'
import dayjs from '../lib/dayjs'
import {
  getDailyStats,
  getTopBounceReasons,
  type BounceReasonCount,
  type DeliverabilityDay
} from '../services/api/deliverability'
import { SuppressedTable } from '../components/deliverability/SuppressedTable'
import {
  rateStatus,
  useDeliverabilityThresholds,
  type RateKind,
  type RateStatus
} from '../components/deliverability/deliverabilityThresholds'
import { ErrorAlert } from '../components/common/ErrorAlert'
import { Count } from '../components/common/Count'
import { formatRate } from '../lib/format'
import { useWorkspaceTimezone } from '../hooks/useWorkspaceTimezone'

const { Text } = Typography

// The same rate as a number, for the thresholds to read; null for a day that sent nothing.
function ratePct(part: number, whole: number): number | null {
  if (whole <= 0) return null
  return (part / whole) * 100
}

/** Formats a day's numbers for the table. */
function dayRow(day: DeliverabilityDay) {
  return {
    key: day.date,
    date: day.date,
    // Emails went out and nothing came back about any of them: a sending service that reports nothing
    // (our Postal). Zeros would read as a day without a single delivery.
    reported: day.sent === 0 || day.delivered + day.bounce_hard + day.bounce_soft + day.complaint > 0,
    sent: day.sent,
    delivered: day.delivered,
    deliveredRate: formatRate(day.delivered, day.sent),
    bounceHard: day.bounce_hard,
    bounceHardRate: formatRate(day.bounce_hard, day.sent),
    bounceHardPct: ratePct(day.bounce_hard, day.sent),
    bounceSoft: day.bounce_soft,
    bounceSoftRate: formatRate(day.bounce_soft, day.sent),
    complaint: day.complaint,
    complaintRate: formatRate(day.complaint, day.sent),
    complaintPct: ratePct(day.complaint, day.sent)
  }
}

type DayRow = ReturnType<typeof dayRow>

/**
 * Deliverability: what happened to the emails this workspace sent, per day, and
 * who was taken out of the audience by a bounce, a complaint or an opt-out.
 */
export function DeliverabilityPage() {
  const { t } = useLingui()
  const { workspaceId } = useParams({ strict: false })
  const timezone = useWorkspaceTimezone(workspaceId)
  // Until a range is picked: the last seven days where the workspace is
  const [picked, setPicked] = useState<[Dayjs, Dayjs] | null>(null)
  const today = dayjs().tz(timezone)
  const range = picked ?? [today.subtract(6, 'day'), today]
  // Where the amber and red of the rates begin is the owners' to set, under Settings, Sending rules.
  const thresholds = useDeliverabilityThresholds(workspaceId)
  const from = range[0].format('YYYY-MM-DD')
  const to = range[1].format('YYYY-MM-DD')

  const {
    data: stats,
    isError: statsError,
    error: statsFailure,
    refetch: refetchStats,
    isRefetching: statsRefetching,
    isFetching: statsFetching
  } = useQuery({
    queryKey: ['deliverability-daily', workspaceId, from, to, timezone],
    queryFn: () => getDailyStats(workspaceId ?? '', from, to, timezone),
    enabled: Boolean(workspaceId),
    staleTime: 60000,
    refetchOnWindowFocus: false,
    // Changing the range keeps the rows on screen, under a small spinner, until the new
    // ones arrive; only the first load has nothing to show
    placeholderData: keepPreviousData
  })

  const {
    data: reasons,
    isError: reasonsError,
    error: reasonsFailure,
    refetch: refetchReasons,
    isRefetching: reasonsRefetching,
    isFetching: reasonsFetching
  } = useQuery({
    queryKey: ['deliverability-reasons', workspaceId, from, to, timezone],
    queryFn: () => getTopBounceReasons(workspaceId ?? '', from, to, timezone, 10),
    enabled: Boolean(workspaceId),
    staleTime: 60000,
    refetchOnWindowFocus: false,
    placeholderData: keepPreviousData
  })

  // A count and its share of the emails sent, in one cell: eight columns of
  // counts and rates forced a sideways scroll at the width this card gets. A rate over
  // its thresholds is coloured and also carries a word, so the warning never rests on
  // colour alone.
  const countWithRate = (count: number, share: string, status: RateStatus = 'ok') => (
    <span>
      <Count value={count} />
      <span className="text-xs tabular-nums">
        {' · '}
        {status === 'ok' ? (
          <span className="text-gray-500">{share}</span>
        ) : (
          <Text strong type={status === 'red' ? 'danger' : 'warning'} data-rate-status={status}>
            {share}
          </Text>
        )}
      </span>
      {status !== 'ok' && (
        <Tag className="ml-2 mr-0" color={status === 'red' ? 'red' : 'orange'}>
          {status === 'red' ? t`High` : t`Elevated`}
        </Tag>
      )}
    </span>
  )

  const statusOf = (kind: RateKind, pct: number | null) => rateStatus(kind, pct, thresholds)
  const {
    complaint_amber_pct: complaintAmber,
    complaint_red_pct: complaintRed,
    hard_bounce_amber_pct: hardBounceAmber,
    hard_bounce_red_pct: hardBounceRed
  } = thresholds

  const notReported = <span className="text-gray-500">{t`Not reported`}</span>

  const dayColumns: ColumnsType<DayRow> = [
    { title: t`Date`, dataIndex: 'date', key: 'date' },
    { title: t`Sent`, dataIndex: 'sent', key: 'sent', align: 'right' },
    {
      title: t`Delivered`,
      key: 'delivered',
      align: 'right',
      render: (_, row) => (row.reported ? countWithRate(row.delivered, row.deliveredRate) : notReported)
    },
    {
      title: t`Hard bounces`,
      key: 'bounceHard',
      align: 'right',
      render: (_, row) => !row.reported ? notReported : countWithRate(row.bounceHard, row.bounceHardRate, statusOf('hard_bounce', row.bounceHardPct))
    },
    {
      title: t`Soft bounces`,
      key: 'bounceSoft',
      align: 'right',
      render: (_, row) => (row.reported ? countWithRate(row.bounceSoft, row.bounceSoftRate) : notReported)
    },
    {
      title: t`Complaints`,
      key: 'complaint',
      align: 'right',
      render: (_, row) => !row.reported ? notReported : countWithRate(row.complaint, row.complaintRate, statusOf('complaint', row.complaintPct))
    }
  ]

  if (!workspaceId) {
    return <div>{t`Loading...`}</div>
  }

  const reasonColumns: ColumnsType<BounceReasonCount> = [
    { title: t`Bounce reason`, dataIndex: 'reason', key: 'reason', ellipsis: true },
    { title: t`Count`, dataIndex: 'count', key: 'count', align: 'right', width: 100 }
  ]

  return (
    <div className="p-6">
      <div className="mb-6">
        <div className="text-2xl font-medium">{t`Deliverability`}</div>
        <Text type="secondary">
          {t`Daily delivery outcomes, and the contacts who bounced, complained or unsubscribed.`}
        </Text>
      </div>

      <div className="mb-6">
        <DatePicker.RangePicker
          value={range}
          onChange={(value) => {
            if (value && value[0] && value[1]) {
              setPicked([value[0], value[1]])
            }
          }}
          allowClear={false}
        />
      </div>

      <Row gutter={[16, 16]}>
        <Col xs={24} lg={16}>
          <Card title={t`Daily outcomes`} styles={{ body: { padding: 0 } }}>
            {/* A failed load is not "nothing bounced": an empty table here would read
                as good news on the page that exists to catch bad news. */}
            {statsError ? (
              <div className="p-4">
                <ErrorAlert
                  title={t`Could not load the daily outcomes`}
                  error={statsFailure}
                  onRetry={() => void refetchStats()}
                  retrying={statsRefetching}
                />
              </div>
            ) : (
              <Table<DayRow>
                rowKey="date"
                columns={dayColumns}
                dataSource={(stats?.days || []).map(dayRow)}
                loading={statsFetching}
                pagination={false}
                size="small"
                scroll={{ x: true }}
                locale={{ emptyText: t`No emails were sent in this period` }}
              />
            )}
            {!statsError && (
              <div className="px-4 py-2 text-xs text-gray-500">
                {t`Each figure is a count and its share of the emails sent. A rate is marked Elevated from ${complaintAmber}% of complaints or ${hardBounceAmber}% of hard bounces, and High from ${complaintRed}% or ${hardBounceRed}%. These limits are set under Sending rules.`}
              </div>
            )}
          </Card>
        </Col>
        <Col xs={24} lg={8}>
          <Card title={t`Top bounce reasons`} styles={{ body: { padding: 0 } }}>
            {reasonsError ? (
              <div className="p-4">
                <ErrorAlert
                  title={t`Could not load the bounce reasons`}
                  error={reasonsFailure}
                  onRetry={() => void refetchReasons()}
                  retrying={reasonsRefetching}
                />
              </div>
            ) : (
              <Table<BounceReasonCount>
                rowKey="reason"
                columns={reasonColumns}
                dataSource={reasons?.reasons || []}
                loading={reasonsFetching}
                pagination={false}
                size="small"
                locale={{ emptyText: t`No bounces in this period` }}
              />
            )}
          </Card>
        </Col>
        <Col span={24}>
          <Card title={t`Suppressed contacts`} styles={{ body: { paddingTop: 8 } }}>
            <Tabs
              items={[
                {
                  key: 'suppressed',
                  label: t`Bounced and complained`,
                  children: <SuppressedTable workspaceId={workspaceId} status="suppressed" />
                },
                {
                  key: 'unsubscribed',
                  label: t`Unsubscribed`,
                  children: <SuppressedTable workspaceId={workspaceId} status="unsubscribed" />
                }
              ]}
            />
          </Card>
        </Col>
      </Row>
    </div>
  )
}
