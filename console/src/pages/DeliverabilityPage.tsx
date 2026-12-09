import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useParams } from '@tanstack/react-router'
import { Card, Col, DatePicker, Row, Table, Tabs, Typography } from 'antd'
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
  type RateKind
} from '../components/deliverability/deliverabilityThresholds'

const { Text } = Typography

// The rate a day's outcome is shown as, or an em dash when it sent nothing:
// a rate over zero would read as a percentage of an unknown denominator.
function rate(part: number, whole: number): string {
  if (whole <= 0) return '—'
  return ((part / whole) * 100).toFixed(1) + '%'
}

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
    sent: day.sent,
    delivered: day.delivered,
    deliveredRate: rate(day.delivered, day.sent),
    bounceHard: day.bounce_hard,
    bounceHardRate: rate(day.bounce_hard, day.sent),
    bounceHardPct: ratePct(day.bounce_hard, day.sent),
    bounceSoft: day.bounce_soft,
    bounceSoftRate: rate(day.bounce_soft, day.sent),
    complaint: day.complaint,
    complaintRate: rate(day.complaint, day.sent),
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
  const [range, setRange] = useState<[Dayjs, Dayjs]>([
    dayjs().utc().subtract(6, 'day'),
    dayjs().utc()
  ])
  // Where the amber and red of the rates begin is the owners' to set, under Settings, Sending rules.
  const thresholds = useDeliverabilityThresholds(workspaceId)
  const from = range[0].format('YYYY-MM-DD')
  const to = range[1].format('YYYY-MM-DD')

  const { data: stats, isLoading: statsLoading } = useQuery({
    queryKey: ['deliverability-daily', workspaceId, from, to],
    queryFn: () => getDailyStats(workspaceId ?? '', from, to),
    enabled: Boolean(workspaceId),
    staleTime: 60000,
    refetchOnWindowFocus: false
  })

  const { data: reasons, isLoading: reasonsLoading } = useQuery({
    queryKey: ['deliverability-reasons', workspaceId, from, to],
    queryFn: () => getTopBounceReasons(workspaceId ?? '', from, to, 10),
    enabled: Boolean(workspaceId),
    staleTime: 60000,
    refetchOnWindowFocus: false
  })

  // The rate as text, in amber or red when the workspace's thresholds say so.
  const flaggedRate =
    (kind: RateKind, pct: (row: DayRow) => number | null) => (text: string, row: DayRow) => {
      const status = rateStatus(kind, pct(row), thresholds)
      if (status === 'ok') return text
      return (
        <Text strong type={status === 'red' ? 'danger' : 'warning'} data-rate-status={status}>
          {text}
        </Text>
      )
    }

  const dayColumns: ColumnsType<DayRow> = [
    { title: t`Date (UTC)`, dataIndex: 'date', key: 'date' },
    { title: t`Sent`, dataIndex: 'sent', key: 'sent', align: 'right' },
    { title: t`Delivered`, dataIndex: 'delivered', key: 'delivered', align: 'right' },
    { title: t`Delivered rate`, dataIndex: 'deliveredRate', key: 'deliveredRate', align: 'right' },
    { title: t`Hard bounce`, dataIndex: 'bounceHard', key: 'bounceHard', align: 'right' },
    {
      title: t`Hard bounce rate`,
      dataIndex: 'bounceHardRate',
      key: 'bounceHardRate',
      align: 'right',
      render: flaggedRate('hard_bounce', (row) => row.bounceHardPct)
    },
    { title: t`Soft bounce`, dataIndex: 'bounceSoft', key: 'bounceSoft', align: 'right' },
    { title: t`Soft bounce rate`, dataIndex: 'bounceSoftRate', key: 'bounceSoftRate', align: 'right' },
    { title: t`Complaint`, dataIndex: 'complaint', key: 'complaint', align: 'right' },
    {
      title: t`Complaint rate`,
      dataIndex: 'complaintRate',
      key: 'complaintRate',
      align: 'right',
      render: flaggedRate('complaint', (row) => row.complaintPct)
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
          {t`Daily delivery outcomes and the contacts suppressed by bounces and complaints`}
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
            <Table<DayRow>
              rowKey="date"
              columns={dayColumns}
              dataSource={(stats?.days || []).map(dayRow)}
              loading={statsLoading}
              pagination={false}
              size="small"
              scroll={{ x: true }}
            />
          </Card>
        </Col>
        <Col xs={24} lg={8}>
          <Card title={t`Top bounce reasons`} styles={{ body: { padding: 0 } }}>
            <Table<BounceReasonCount>
              rowKey="reason"
              columns={reasonColumns}
              dataSource={reasons?.reasons || []}
              loading={reasonsLoading}
              pagination={false}
              size="small"
            />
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
