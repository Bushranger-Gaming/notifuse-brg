import React, { useState } from 'react'
import { Table, Badge, Button, Tooltip, Popconfirm, Tag, Space, Typography } from 'antd'
import type { ColumnsType } from 'antd/es/table'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import { faCirclePause, faTrashCan, faPenToSquare, faChartBar, faMoon } from '@fortawesome/free-regular-svg-icons'
import { useLingui } from '@lingui/react/macro'
import dayjs from '../../lib/dayjs'
import { AutomationFlowViewer } from './AutomationFlowViewer'
import { automationApi } from '../../services/api/automation'
import { activeJourneys } from '../../lib/automationJourneys'
import type {
  Automation,
  AutomationStatus,
  AutomationNodeStats
} from '../../services/api/automation'
import type { UserPermissions, Sender } from '../../services/api/workspace'
import type { List } from '../../services/api/list'
import type { Segment } from '../../services/api/segment'
import type { Template } from '../../services/api/types'
import { Count } from '../common/Count'
import { ClassificationLine } from '../common/ClassificationLine'
import type { SenderPool } from '../../services/api/senderPool'
import { useSenderPoolLabel } from '../../hooks/useSenderPool'

const { Text } = Typography

// The sender an automation's email nodes send through, resolved to name and address
// where the workspace's data allows it. Existing data only — the email node's
// from_override or sender_id, or its template's sender — never an invented field.
const automationSender = (
  automation: Automation,
  templates: Template[],
  senders: Sender[],
  poolLabel: (pool: SenderPool) => string
): string | undefined => {
  const resolve = (senderID: string): string | undefined => {
    if (!senderID) return undefined
    const sender = senders.find((s) => s.id === senderID)
    return sender ? `${sender.name} <${sender.email}>` : senderID
  }
  for (const node of automation.nodes || []) {
    if (node.type !== 'email') continue
    const config = node.config as Record<string, unknown>
    // A sender pool takes precedence over the sender of the node
    const pool = config.sender_pool as SenderPool | undefined
    if (pool) return poolLabel(pool)
    const fromOverride = typeof config.from_override === 'string' ? config.from_override : ''
    if (fromOverride) return fromOverride
    const senderID = typeof config.sender_id === 'string' ? config.sender_id : ''
    if (senderID) return resolve(senderID)
    // An email node without its own sender falls back to its template's.
    const templateID = typeof config.template_id === 'string' ? config.template_id : ''
    const template = templates.find((t) => t.id === templateID)
    if (template?.email?.sender_id) return resolve(template.email.sender_id)
  }
  return undefined
}

interface AutomationsTableProps {
  automations: Automation[]
  lists: List[]
  segments?: Segment[]
  templates: Template[]
  // The senders of the workspace's email providers, for the sender column.
  senders?: Sender[]
  permissions: UserPermissions | null
  workspaceId: string
  loading?: boolean
  onActivate: (automation: Automation) => void
  onPause: (automation: Automation) => void
  onDelete: (automation: Automation) => void
  onEdit: (automation: Automation) => void
  // Opens the flow's message statistics (the same tiles and per-step rows a
  // broadcast's detail view shows). Read-only, so no write permission gate.
  onStats: (automation: Automation) => void
  // Opens the flow's night pause, live or not. Everyone may read it; saving needs write.
  onNightPause?: (automation: Automation) => void
}

// One expanded row's flow: the node stats are fetched when the row opens, the way
// AutomationCard's stats drawer does, and the viewer sizes itself through the same
// onHeightCalculated callback.
function ExpandedFlow({
  automation,
  workspaceId
}: {
  automation: Automation
  workspaceId: string
}) {
  const [nodeStats, setNodeStats] = useState<Record<string, AutomationNodeStats> | null>(null)
  const [statsLoading, setStatsLoading] = useState(true)
  const [flowHeight, setFlowHeight] = useState(300)

  React.useEffect(() => {
    let cancelled = false
    setStatsLoading(true)
    automationApi
      .getNodeStats({ workspace_id: workspaceId, automation_id: automation.id })
      .then((response) => {
        if (!cancelled) setNodeStats(response.node_stats)
      })
      .catch(() => {
        // Empty rather than null, so the row does not refetch on every render.
        if (!cancelled) setNodeStats({})
      })
      .finally(() => {
        if (!cancelled) setStatsLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [workspaceId, automation.id])

  return (
    <div style={{ height: Math.max(flowHeight, 200), overflowX: 'auto' }}>
      <AutomationFlowViewer
        automation={automation}
        nodeStats={nodeStats}
        loading={statsLoading}
        onHeightCalculated={setFlowHeight}
      />
    </div>
  )
}

export const AutomationsTable: React.FC<AutomationsTableProps> = ({
  automations,
  lists,
  segments = [],
  templates,
  senders = [],
  permissions,
  workspaceId,
  loading = false,
  onActivate,
  onPause,
  onDelete,
  onEdit,
  onStats,
  onNightPause
}) => {
  const { t } = useLingui()
  const poolLabel = useSenderPoolLabel()

  const canWrite = !!permissions?.automations?.write

  const statusBadge = (status: AutomationStatus) => {
    switch (status) {
      case 'draft':
        return <Badge status="default" text={t`Draft`} />
      case 'live':
        return <Badge status="processing" text={t`Live`} />
      case 'paused':
        return <Badge status="warning" text={t`Paused`} />
      default:
        return <Badge status="default" text={status} />
    }
  }

  const listName = (automation: Automation) =>
    automation.list_id
      ? lists.find((l) => l.id === automation.list_id)?.name || automation.list_id
      : t`No list`

  const triggerDisplay = (automation: Automation) => {
    const event = automation.trigger?.event_kind
    if (!event) return <span className="text-gray-500">{t`No trigger configured`}</span>
    let filter: string | undefined
    // A list trigger on the automation's own list is already shown in the List column.
    if (
      event.startsWith('list.') &&
      automation.trigger?.list_id &&
      automation.trigger.list_id !== automation.list_id
    ) {
      filter = lists.find((l) => l.id === automation.trigger?.list_id)?.name || automation.trigger.list_id
    } else if (event.startsWith('segment.') && automation.trigger?.segment_id) {
      filter =
        segments.find((s) => s.id === automation.trigger?.segment_id)?.name ||
        automation.trigger.segment_id
    } else if (event === 'custom_event' && automation.trigger?.custom_event_name) {
      filter = automation.trigger.custom_event_name
    }
    return (
      <Space size={4} wrap>
        <Tag color="blue">{event}</Tag>
        {filter && <Tag>{filter}</Tag>}
      </Space>
    )
  }

  // The sender column is omitted when no automation on the page resolves one: a column
  // of dashes says nothing.
  const anySender = automations.some((a) => automationSender(a, templates, senders, poolLabel) !== undefined)

  const rowActions = (automation: Automation) => (
    <Space size="small">
      <Tooltip title={t`Stats`}>
        <Button
          type="text"
          size="small"
          aria-label={t`Stats`}
          icon={<FontAwesomeIcon icon={faChartBar} style={{ opacity: 0.7 }} />}
          onClick={() => onStats(automation)}
          data-testid="automation-stats-button"
        />
      </Tooltip>
      {onNightPause && automation.night_pause && (
        <Tooltip title={t`Night pause`}>
          <Button
            type="text"
            size="small"
            aria-label={t`Night pause`}
            icon={<FontAwesomeIcon icon={faMoon} style={{ opacity: 0.7 }} />}
            onClick={() => onNightPause(automation)}
            data-testid="automation-night-pause-button"
          />
        </Tooltip>
      )}
      {(automation.status === 'draft' || automation.status === 'paused') && (
        <Tooltip
          title={
            !canWrite
              ? t`You don't have write permission for automations`
              : t`Edit Automation`
          }
        >
          <Button
            type="text"
            size="small"
            aria-label={t`Edit automation`}
            icon={<FontAwesomeIcon icon={faPenToSquare} style={{ opacity: 0.7 }} />}
            onClick={() => onEdit(automation)}
            disabled={!canWrite}
          />
        </Tooltip>
      )}
      {(automation.status === 'draft' || automation.status === 'paused') && (
        <Popconfirm
          title={t`Activate automation?`}
          description={t`The automation will start processing contacts that match the trigger.`}
          onConfirm={() => onActivate(automation)}
          okText={t`Yes, activate`}
          cancelText={t`Cancel`}
          disabled={!canWrite}
        >
          <Button type="primary" size="small" disabled={!canWrite}>
            {t`Activate`}
          </Button>
        </Popconfirm>
      )}
      {automation.status === 'live' && (
        <Popconfirm
          title={t`Pause automation?`}
          description={t`The automation will stop processing new contacts.`}
          onConfirm={() => onPause(automation)}
          okText={t`Yes, pause`}
          cancelText={t`Cancel`}
          disabled={!canWrite}
        >
          <Button
            type="text"
            size="small"
            aria-label={t`Pause automation`}
            icon={<FontAwesomeIcon icon={faCirclePause} style={{ opacity: 0.7 }} />}
            disabled={!canWrite}
          />
        </Popconfirm>
      )}
      {(automation.status === 'draft' || automation.status === 'paused') && (
        <Popconfirm
          title={t`Delete automation?`}
          description={t`This action cannot be undone.`}
          onConfirm={() => onDelete(automation)}
          okText={t`Yes, delete`}
          okButtonProps={{ danger: true }}
          cancelText={t`Cancel`}
          disabled={!canWrite}
        >
          <Button
            type="text"
            size="small"
            aria-label={t`Delete automation`}
            icon={<FontAwesomeIcon icon={faTrashCan} style={{ opacity: 0.7 }} />}
            disabled={!canWrite}
          />
        </Popconfirm>
      )}
    </Space>
  )

  // Column budget: at 1440 px the content area is about 1140 px wide, and the columns shown there
  // (expand, name, status, trigger, list, enrolled, active, actions incl. stats and night pause) add up
  // to about 1100, so the table fits without scrolling. The other stats, sender and updated join
  // from 1600 px (xxl). No column is fixed: sticky cells over a scrolling table let the cells
  // underneath show through.
  const columns: ColumnsType<Automation> = [
    {
      // Name carries the grouping underneath it (category, then tags), so the table needs no
      // separate category and tags columns.
      title: t`Name`,
      dataIndex: 'name',
      key: 'name',
      width: 268,
      render: (_: unknown, record: Automation) => (
        <div style={{ width: 244 }}>
          <Tooltip title={record.name} placement="topLeft">
            <Text strong ellipsis style={{ display: 'block', maxWidth: 244 }}>
              {record.name}
            </Text>
          </Tooltip>
          <ClassificationLine category={record.category} tags={record.tags} className="mt-1" />
        </div>
      )
    },
    {
      title: t`Status`,
      dataIndex: 'status',
      key: 'status',
      width: 100,
      render: (_: unknown, record: Automation) => statusBadge(record.status)
    },
    {
      title: t`Trigger`,
      key: 'trigger',
      width: 170,
      responsive: ['md'],
      render: (_: unknown, record: Automation) => triggerDisplay(record)
    },
    {
      title: t`List`,
      key: 'list',
      width: 140,
      ellipsis: true,
      // Same breakpoint as Trigger: the trigger cell leaves the automation's own list to this column.
      responsive: ['md'],
      render: (_: unknown, record: Automation) => listName(record)
    },
    ...(anySender
      ? [
          {
            title: t`Sender`,
            key: 'sender',
            width: 200,
            ellipsis: true,
            responsive: ['xxl'],
            render: (_: unknown, record: Automation) => automationSender(record, templates, senders, poolLabel)
          } as ColumnsType<Automation>[number]
        ]
      : []),
    {
      title: t`Enrolled`,
      key: 'enrolled',
      width: 80,
      align: 'right',
      responsive: ['sm'],
      render: (_: unknown, record: Automation) => <Count value={record.stats?.enrolled ?? 0} />
    },
    {
      title: t`Active`,
      key: 'active',
      width: 70,
      align: 'right',
      responsive: ['lg'],
      render: (_: unknown, record: Automation) => <Count value={activeJourneys(record.stats)} />
    },
    {
      title: t`Completed`,
      key: 'completed',
      width: 100,
      align: 'right',
      responsive: ['xxl'],
      render: (_: unknown, record: Automation) => <Count value={record.stats?.completed ?? 0} />
    },
    {
      // Contact journeys that failed, not failed message sends (the stats drawer
      // shows those): renamed so the two numbers are not mistaken for each other.
      title: (
        <Tooltip title={t`Contacts whose journey through this flow failed`}>
          <span tabIndex={0} className="cursor-help">
            {t`Failed journeys`}
          </span>
        </Tooltip>
      ),
      key: 'failed',
      width: 130,
      align: 'right',
      responsive: ['xxl'],
      render: (_: unknown, record: Automation) => <Count value={record.stats?.failed ?? 0} />
    },
    {
      title: t`Exited`,
      key: 'exited',
      width: 70,
      align: 'right',
      responsive: ['xxl'],
      render: (_: unknown, record: Automation) => <Count value={record.stats?.exited ?? 0} />
    },
    {
      title: t`Updated`,
      key: 'updated_at',
      width: 120,
      responsive: ['xxl'],
      render: (_: unknown, record: Automation) => dayjs(record.updated_at).fromNow()
    },
    {
      title: t`Actions`,
      key: 'actions',
      width: 228,
      render: (_: unknown, record: Automation) => rowActions(record)
    }
  ]

  return (
    <Table<Automation>
      rowKey="id"
      columns={columns}
      dataSource={automations}
      loading={loading}
      pagination={false}
      size="middle"
      // The table scrolls inside its own box; the page itself never scrolls sideways.
      scroll={{ x: 'max-content' }}
      expandable={{
        expandRowByClick: false,
        expandedRowRender: (record) => <ExpandedFlow automation={record} workspaceId={workspaceId} />
      }}
      locale={{
        emptyText: t`No automations found`
      }}
    />
  )
}
