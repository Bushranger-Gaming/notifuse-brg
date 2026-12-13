import React, { useMemo } from 'react'
import { useLingui } from '@lingui/react/macro'
import { Table, Tag, Tooltip, Button, Spin, Empty, Space } from 'antd'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import {
  faPaperPlane,
  faCircleCheck,
  faCircleXmark,
  faArrowPointer,
  faBan,
  faTriangleExclamation,
  faRefresh
} from '@fortawesome/free-solid-svg-icons'
import { faEye, faFaceFrown } from '@fortawesome/free-regular-svg-icons'
import dayjs from '../../lib/dayjs'
import { MessageHistory } from '../../services/api/messages_history'
import { sendOutcome, useSendReason } from './sendOutcome'
import TemplatePreviewDrawer from '../templates/TemplatePreviewDrawer'
import { templatesApi } from '../../services/api/template'
import { Workspace, Integration } from '../../services/api/types'
import { useQuery } from '@tanstack/react-query'
import { useMessageNames } from './useMessageNames'
import { MessageColumnsSelector } from './MessageColumnsSelector'
import { formatInTimezone, resolveWorkspaceTimezone } from '../../lib/workspaceTimezone'

const STORAGE_KEY = 'message_columns_visibility_v2'

// Width of the Error column of a single-line table, in px. A longer message ends in an ellipsis.
const ERROR_COLUMN_WIDTH = 240

// How many metadata pairs fit inline before the rest collapse into a +N tag.
const METADATA_TAGS_SHOWN = 2
const METADATA_VALUE_MAX = 24

// Metadata is caller-supplied and unconstrained — the send API takes any JSON map — so a
// value that is not a string or a number has to be serialized before it reaches a text
// node, or React renders it as [object Object].
const formatMetadataValue = (value: unknown): string => {
  if (value === null || value === undefined) return ''
  if (typeof value === 'string') return value
  if (typeof value === 'number' || typeof value === 'boolean') return String(value)
  return JSON.stringify(value)
}

const truncateMetadataValue = (value: string): string =>
  value.length > METADATA_VALUE_MAX ? value.substring(0, METADATA_VALUE_MAX) + '...' : value

// Template preview button component that handles its own loading state
interface TemplatePreviewButtonProps {
  templateId: string
  templateVersion?: number
  workspace: Workspace
  templateData: Record<string, unknown>
  messageHistory: MessageHistory
}

const TemplatePreviewButton: React.FC<TemplatePreviewButtonProps> = ({
  templateId,
  templateVersion,
  workspace,
  templateData,
  messageHistory
}) => {
  const { t } = useLingui()

  // Use React Query to fetch the template data
  const { data, isLoading } = useQuery({
    queryKey: ['template', workspace.id, templateId, templateVersion],
    queryFn: async () => {
      const response = await templatesApi.get({
        workspace_id: workspace.id,
        id: templateId,
        version: templateVersion
      })

      if (!response.template) {
        throw new Error('Failed to load template')
      }

      return response.template
    },
    enabled: !!workspace.id && !!templateId,
    staleTime: 60 * 60 * 1000, // 1 hour
    retry: 1
  })

  if (!data || isLoading) {
    return null
  }

  return (
    <TemplatePreviewDrawer
      record={data}
      workspace={workspace}
      templateData={templateData}
      messageHistory={messageHistory}
    >
      <Tooltip title={t`Preview message`}>
        <Button type="text" className="opacity-70" icon={<FontAwesomeIcon icon={faEye} />} />
      </Tooltip>
    </TemplatePreviewDrawer>
  )
}

// A flow, broadcast or template of a message: its name, with the id in the tooltip. While the names
// load, or when they could not be loaded, the start of the id stands in.
const NamedItem: React.FC<{
  id: string
  name?: string
  /** What to call it when the names are known and this id has none. */
  whenDeleted?: string
  detail: string
}> = ({ id, name, whenDeleted, detail }) => {
  const { t } = useLingui()
  return (
    <Tooltip
      title={
        <div>
          <div>{detail}</div>
          <div className="break-all">
            {t`ID`}: {id}
          </div>
        </div>
      }
    >
      <span className={`text-xs cursor-help ${name ? '' : 'text-gray-500'}`}>
        {name || whenDeleted || (id.length > 12 ? `${id.substring(0, 8)}...` : id)}
      </span>
    </Tooltip>
  )
}

interface MessageHistoryTableProps {
  messages?: MessageHistory[]
  loading: boolean
  isLoadingMore: boolean
  nextCursor?: string
  onLoadMore: () => void
  onRefresh?: () => void
  show_email?: boolean
  bordered?: boolean
  size?: 'small' | 'middle' | 'large'
  workspace: Workspace
  /** The zone dates are shown in: the workspace's own timezone unless the page picked another. */
  timezone?: string
  integrations?: Integration[]
  visibleColumns?: Record<string, boolean>
  onColumnVisibilityChange?: (key: string, visible: boolean) => void
  /**
   * One line per row, for a card too narrow to wrap every cell: the table is as wide as its
   * columns and scrolls inside its card, the Error column has a fixed width and its whole text in
   * a tooltip, and "Created At" stays on one line. Off, cells wrap as they always did.
   */
  singleLine?: boolean
}

export function MessageHistoryTable({
  messages = [],
  loading,
  isLoadingMore,
  nextCursor,
  onLoadMore,
  onRefresh,
  show_email = true,
  bordered = false,
  size = 'small',
  workspace,
  timezone,
  integrations = [],
  visibleColumns = {},
  onColumnVisibilityChange,
  singleLine = false
}: MessageHistoryTableProps) {
  const { t } = useLingui()
  const sendReason = useSendReason()

  // Format date on the wall clock of the zone the page shows, and say which zone that is
  const zone = timezone || resolveWorkspaceTimezone(workspace.settings.timezone)
  const formatDate = (dateString: string | undefined): string => {
    if (!dateString) return '-'
    return t`${formatInTimezone(dateString, zone, 'lll')} in ${zone}`
  }

  // The names are asked for only where a row on screen shows one
  const shows = (column: string, id: (message: MessageHistory) => string | undefined) =>
    visibleColumns[column] !== false && messages.some((message) => Boolean(id(message)))
  const names = useMessageNames(workspace.id, {
    automations: shows('broadcast_id', (message) => message.automation_id),
    broadcasts: shows('broadcast_id', (message) => message.broadcast_id),
    lists:
      shows('list_id', (message) => message.list_id) ||
      shows('broadcast_id', (message) => message.broadcast_id),
    templates: shows('template_id', (message) => message.template_id)
  })

  // Sender address (lowercased) -> owning integration's name. A sender can move between
  // integrations, so this is "who owns it now", not who sent the message at the time.
  const integrationNameBySender = useMemo(() => {
    const map = new Map<string, string>()
    for (const integration of integrations) {
      for (const sender of integration.email_provider?.senders || []) {
        if (!map.has(sender.email.toLowerCase())) {
          map.set(sender.email.toLowerCase(), integration.name)
        }
      }
    }
    return map
  }, [integrations])

  // All available columns with their metadata for the selector
  const allColumns = [
    { key: 'id', title: t`Message ID` },
    { key: 'external_id', title: t`External ID` },
    { key: 'metadata', title: t`Metadata` },
    { key: 'contact_email', title: t`Contact Email` },
    { key: 'sender', title: t`Sender` },
    { key: 'integration', title: t`Integration` },
    { key: 'template_id', title: t`Template` },
    { key: 'broadcast_id', title: t`Flow or broadcast` },
    { key: 'list_id', title: t`List` },
    { key: 'events', title: t`Events` },
    { key: 'status_info', title: t`Reason` },
    { key: 'created_at', title: t`Created At` }
  ]

  // Define base columns
  const baseColumns = [
    {
      title: t`Message ID`,
      dataIndex: 'id',
      key: 'id',
      hidden: visibleColumns.id === false,
      render: (id: string) => {
        return (
          <Tooltip title={id}>
            <span className="text-xs text-gray-500">{id.substring(0, 8) + '...'}</span>
          </Tooltip>
        )
      }
    },
    {
      title: t`External ID`,
      dataIndex: 'external_id',
      key: 'external_id',
      hidden: visibleColumns.external_id === false,
      render: (externalId: string | undefined) => {
        if (!externalId) {
          return <span className="text-xs text-gray-400">-</span>
        }
        return (
          <Tooltip title={externalId}>
            <span className="text-xs text-gray-500">
              {externalId.length > 12 ? externalId.substring(0, 12) + '...' : externalId}
            </span>
          </Tooltip>
        )
      }
    },
    {
      title: t`Metadata`,
      key: 'metadata',
      hidden: visibleColumns.metadata === false,
      render: (record: MessageHistory) => {
        // Only transactional sends carry metadata — broadcasts and automations never set
        // it — and contact erasure resets message_data to {}. Absent, empty and erased all
        // read the same here.
        const entries = Object.entries(record.message_data?.metadata || {})
        if (entries.length === 0) {
          return <span className="text-xs text-gray-400">-</span>
        }

        const inline = entries.slice(0, METADATA_TAGS_SHOWN)
        const remaining = entries.length - inline.length

        const tooltipContent = (
          <div>
            {entries.map(([key, value]) => (
              <div key={key} className="break-all">
                <strong>{key}:</strong> {formatMetadataValue(value)}
              </div>
            ))}
          </div>
        )

        return (
          <Tooltip title={tooltipContent} styles={{ root: { maxWidth: 420 } }}>
            <span className="cursor-help">
              {inline.map(([key, value]) => (
                <Tag key={key} variant="filled" color="purple" className="text-xs">
                  {key}: {truncateMetadataValue(formatMetadataValue(value))}
                </Tag>
              ))}
              {remaining > 0 && (
                <Tag variant="filled" color="purple" className="text-xs">
                  +{remaining}
                </Tag>
              )}
            </span>
          </Tooltip>
        )
      }
    },
    {
      title: t`Template`,
      key: 'template_id',
      hidden: visibleColumns.template_id === false,
      render: (record: MessageHistory) => {
        if (!record.template_id) return <span className="text-xs text-gray-400">-</span>
        return (
          <NamedItem
            id={record.template_id}
            name={names.templates?.get(record.template_id)}
            whenDeleted={names.templates && t`Deleted template`}
            detail={t`Version ${record.template_version}`}
          />
        )
      }
    },
    {
      title: t`Flow or broadcast`,
      key: 'broadcast_id',
      hidden: visibleColumns.broadcast_id === false,
      render: (record: MessageHistory) => {
        if (record.automation_id) {
          return (
            <NamedItem
              id={record.automation_id}
              name={names.automations?.get(record.automation_id)}
              whenDeleted={names.automations && t`Deleted flow`}
              detail={t`Flow`}
            />
          )
        }
        if (!record.broadcast_id) return <span className="text-xs text-gray-400">-</span>

        const broadcast = names.broadcasts.get(record.broadcast_id)
        const listId = broadcast?.audience?.list
        const listName = listId ? names.lists.get(listId)?.name || listId : ''
        return (
          <NamedItem
            id={record.broadcast_id}
            name={broadcast?.name}
            detail={listName ? t`Broadcast to the list ${listName}` : t`Broadcast`}
          />
        )
      }
    },
    {
      title: t`List`,
      key: 'list_id',
      hidden: visibleColumns.list_id === false,
      render: (record: MessageHistory) => {
        if (!record.list_id) {
          return <span className="text-xs text-gray-400">-</span>
        }

        const list = names.lists.get(record.list_id)
        const listName = list?.name || record.list_id

        return (
          <Tag variant="filled" color="blue" className="text-xs">
            {listName}
          </Tag>
        )
      }
    },
    {
      title: t`Events`,
      key: 'events',
      hidden: visibleColumns.events === false,
      render: (record: MessageHistory) => {
        const events = []
        const outcome = sendOutcome(record)
        // One chip says what became of the send: "Sent" only for an email a provider took.
        if (outcome === 'sent')
          events.push(
            <Tooltip key="sent" title={formatDate(record.sent_at)}>
              <Tag variant="filled" color="blue">
                <FontAwesomeIcon icon={faPaperPlane} className="opacity-70" /> {t`Sent`}
              </Tag>
            </Tooltip>
          )
        if (record.delivered_at)
          events.push(
            <Tooltip key="delivered" title={formatDate(record.delivered_at)}>
              <Tag variant="filled" color="green">
                <FontAwesomeIcon icon={faCircleCheck} className="opacity-70" /> {t`Delivered`}
              </Tag>
            </Tooltip>
          )
        if (outcome === 'skipped')
          events.push(
            <Tooltip key="skipped" title={formatDate(record.failed_at)}>
              <Tag variant="filled" color="default">
                <FontAwesomeIcon icon={faBan} className="opacity-70" /> {t`Not sent`}
              </Tag>
            </Tooltip>
          )
        if (outcome === 'refused')
          events.push(
            <Tooltip key="refused" title={formatDate(record.failed_at)}>
              <Tag variant="filled" color="red">
                <FontAwesomeIcon icon={faCircleXmark} className="opacity-70" /> {t`Not delivered to the provider`}
              </Tag>
            </Tooltip>
          )
        if (record.opened_at)
          events.push(
            <Tooltip key="opened" title={formatDate(record.opened_at)}>
              <Tag variant="filled" color="cyan">
                <FontAwesomeIcon icon={faEye} className="opacity-70" /> {t`Opened`}
              </Tag>
            </Tooltip>
          )
        if (record.clicked_at)
          events.push(
            <Tooltip key="clicked" title={formatDate(record.clicked_at)}>
              <Tag variant="filled" color="geekblue">
                <FontAwesomeIcon icon={faArrowPointer} className="opacity-70" /> {t`Clicked`}
              </Tag>
            </Tooltip>
          )
        if (record.bounced_at)
          events.push(
            <Tooltip key="bounced" title={formatDate(record.bounced_at)}>
              <Tag variant="filled" color="volcano">
                <FontAwesomeIcon icon={faTriangleExclamation} className="opacity-70" /> {t`Bounced`}
              </Tag>
            </Tooltip>
          )
        if (record.complained_at)
          events.push(
            <Tooltip key="complained" title={formatDate(record.complained_at)}>
              <Tag variant="filled" color="red">
                <FontAwesomeIcon icon={faFaceFrown} className="opacity-70" /> {t`Complained`}
              </Tag>
            </Tooltip>
          )
        if (record.unsubscribed_at)
          events.push(
            <Tooltip key="unsubscribed" title={formatDate(record.unsubscribed_at)}>
              <Tag variant="filled" color="red">
                <FontAwesomeIcon icon={faBan} className="opacity-70" /> {t`Unsubscribed`}
              </Tag>
            </Tooltip>
          )
        return <div className="flex items-center gap-1">{events}</div>
      }
    },
    {
      title: t`Reason`,
      key: 'status_info',
      hidden: visibleColumns.status_info === false,
      width: singleLine ? ERROR_COLUMN_WIDTH : undefined,
      render: (record: MessageHistory) => {
        // Why an email was not sent or came back is said in plain words; the technical text is in the hover.
        const reason = sendReason(record)
        // A fixed width, with the whole message in the tooltip: a long provider error used to
        // wrap to five lines and make every row that tall.
        if (singleLine) {
          if (!reason) return null
          // max-w-[240px] below is ERROR_COLUMN_WIDTH: Tailwind reads class names as written.
          return (
            <Tooltip title={record.status_info} styles={{ root: { maxWidth: 420 } }}>
              <span className="block max-w-[240px] cursor-help truncate text-xs">{reason}</span>
            </Tooltip>
          )
        }
        return (
          <div className="text-xs">
            {reason && (
              <Tooltip title={record.status_info}>
                <span className="cursor-help">{reason}</span>
              </Tooltip>
            )}
          </div>
        )
      }
    },
    {
      title: t`Created At`,
      dataIndex: 'created_at',
      key: 'created_at',
      hidden: visibleColumns.created_at === false,
      render: (date: string) => {
        return (
          <Tooltip title={formatDate(date)}>
            <span className={singleLine ? 'whitespace-nowrap' : undefined}>
              {dayjs(date).fromNow()}
            </span>
          </Tooltip>
        )
      }
    }
  ]

  // Email column to conditionally add
  const emailColumn = {
    title: t`Contact Email`,
    dataIndex: 'contact_email',
    key: 'contact_email',
    hidden: visibleColumns.contact_email === false,
    render: (email: string) => <span className="text-xs">{email}</span>
  }

  const senderColumn = {
    title: t`Sender`,
    key: 'sender',
    hidden: visibleColumns.sender === false,
    render: (record: MessageHistory) => {
      const fromAddress = record.channel_options?.from_address
      if (!fromAddress) {
        return <span className="text-xs text-gray-400">-</span>
      }
      return <span className="text-xs">{fromAddress}</span>
    }
  }

  const integrationColumn = {
    title: (
      <Tooltip title={t`Integration that owns this sender now`}>
        <span>{t`Integration`}</span>
      </Tooltip>
    ),
    key: 'integration',
    hidden: visibleColumns.integration === false,
    render: (record: MessageHistory) => {
      const fromAddress = record.channel_options?.from_address
      const integrationName = fromAddress
        ? integrationNameBySender.get(fromAddress.toLowerCase())
        : undefined
      if (!integrationName) {
        return <span className="text-xs text-gray-400">-</span>
      }
      return <span className="text-xs">{integrationName}</span>
    }
  }

  // Add actions column
  const actionsColumn = {
    title: (
      <Space size="small">
        {onRefresh && (
          <Tooltip title={t`Refresh`}>
            <Button
              type="text"
              size="small"
              icon={<FontAwesomeIcon icon={faRefresh} />}
              onClick={onRefresh}
              className="opacity-70 hover:opacity-100"
            />
          </Tooltip>
        )}
        {onColumnVisibilityChange && (
          <MessageColumnsSelector
            columns={allColumns.map((col) => ({
              ...col,
              visible: visibleColumns[col.key] !== false
            }))}
            onColumnVisibilityChange={onColumnVisibilityChange}
            storageKey={STORAGE_KEY}
          />
        )}
      </Space>
    ),
    key: 'actions',
    width: 100,
    align: 'right' as const,
    render: (_: unknown, record: MessageHistory) => {
      if (!record.template_id) {
        return null
      }

      return (
        <div className="flex justify-end">
          <TemplatePreviewButton
            templateId={record.template_id}
            templateVersion={record.template_version}
            workspace={workspace}
            templateData={record.message_data.data || {}}
            messageHistory={record}
          />
        </div>
      )
    }
  }

  // Build columns array based on show_email prop and add actions column
  const allTableColumns = show_email
    ? [emailColumn, senderColumn, integrationColumn, ...baseColumns, actionsColumn]
    : [senderColumn, integrationColumn, ...baseColumns, actionsColumn]

  // Filter out hidden columns
  const columns = allTableColumns.filter((col) => !('hidden' in col && col.hidden))

  if (loading && !isLoadingMore) {
    return (
      <div className="loading-container" style={{ padding: '40px 0', textAlign: 'center' }}>
        <Spin size="large" />
        <div style={{ marginTop: 16 }}>{t`Loading message history...`}</div>
      </div>
    )
  }

  if (!messages || messages.length === 0) {
    return (
      <Empty
        image={Empty.PRESENTED_IMAGE_SIMPLE}
        description={t`No messages found`}
        style={{ margin: '40px 0' }}
      />
    )
  }

  return (
    <>
      <Table
        dataSource={messages}
        columns={columns}
        rowKey="id"
        pagination={false}
        size={size}
        // singleLine: cells keep to one line (src/index.css), so the table is as wide as its
        // columns and scrolls inside its own box instead of wrapping every cell.
        className={[
          singleLine ? 'message-history-table' : '',
          bordered ? 'border border-gray-300 rounded' : ''
        ]
          .filter(Boolean)
          .join(' ')}
      />

      {nextCursor && (
        <div className="flex justify-center mt-4 mb-8">
          <Button size="small" onClick={onLoadMore} loading={isLoadingMore}>
            {t`Load More`}
          </Button>
        </div>
      )}
    </>
  )
}
