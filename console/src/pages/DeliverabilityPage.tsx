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
  complaintLevel,
  hardBounceLevel,
  type RateLevel
} from '../components/deliverability/rateLevels'
import { ErrorAlert } from '../components/common/ErrorAlert'
import { Count } from '../components/common/Count'
import { formatRate } from '../lib/format'

const { Text } = Typography

/** Formats a day's numbers for the table. */
function dayRow(day: DeliverabilityDay) {
  return {
    key: day.date,
    date: day.date,
    sent: day.sent,
    delivered: day.delivered,
    deliveredRate: formatRate(day.delivered, day.sent),
    bounceHard: day.bounce_hard,
    bounceHardRate: formatRate(day.bounce_hard, day.sent),
    bounceSoft: day.bounce_soft,
    bounceSoftRate: formatRate(day.bounce_soft, day.sent),
    complaint: day.complaint,
    complaintRate: formatRate(day.complaint, day.sent),
    bounceHardLevel: hardBounceLevel(day.bounce_hard, day.sent),
    complaintLevel: complaintLevel(day.complaint, day.sent)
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
  const [range, setRange] = useState<[Dayjs, Dayjs]>([
    dayjs().utc().subtract(6, 'day'),
    dayjs().utc()
  ])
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
    queryKey: ['deliverability-daily', workspaceId, from, to],
    queryFn: () => getDailyStats(workspaceId ?? '', from, to),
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
    queryKey: ['deliverability-reasons', workspaceId, from, to],
    queryFn: () => getTopBounceReasons(workspaceId ?? '', from, to, 10),
    enabled: Boolean(workspaceId),
    staleTime: 60000,
    refetchOnWindowFocus: false,
    placeholderData: keepPreviousData
  })

  // A count and its share of the emails sent, in one cell: eight columns of
  // counts and rates forced a sideways scroll at the width this card gets. A rate over
  // its limit also carries a word, so the warning never rests on colour alone.
  const countWithRate = (count: number, share: string, level: RateLevel = 'ok') => (
    <span>
      <Count value={count} />
      <span className="text-xs text-gray-500 tabular-nums">{` · ${share}`}</span>
      {level !== 'ok' && (
        <Tag className="ml-2 mr-0" color={level === 'high' ? 'red' : 'orange'}>
          {level === 'high' ? t`High` : t`Elevated`}
        </Tag>
      )}
    </span>
  )

  const dayColumns: ColumnsType<DayRow> = [
    { title: t`Date (UTC)`, dataIndex: 'date', key: 'date' },
    { title: t`Sent`, dataIndex: 'sent', key: 'sent', align: 'right' },
    {
      title: t`Delivered`,
      key: 'delivered',
      align: 'right',
      render: (_, row) => countWithRate(row.delivered, row.deliveredRate)
    },
    {
      title: t`Hard bounces`,
      key: 'bounceHard',
      align: 'right',
      render: (_, row) => countWithRate(row.bounceHard, row.bounceHardRate, row.bounceHardLevel)
    },
    {
      title: t`Soft bounces`,
      key: 'bounceSoft',
      align: 'right',
      render: (_, row) => countWithRate(row.bounceSoft, row.bounceSoftRate)
    },
    {
      title: t`Complaints`,
      key: 'complaint',
      align: 'right',
      render: (_, row) => countWithRate(row.complaint, row.complaintRate, row.complaintLevel)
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
              setRange([value[0], value[1]])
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
                {t`Each figure is a count and its share of the emails sent. Complaints are marked Elevated above 0.1% and High from 0.3%; hard bounces, above 2% and above 5%.`}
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
