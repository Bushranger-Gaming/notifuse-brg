import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Typography,
  Space,
  Tooltip,
  Button,
  message,
  Popconfirm,
  Card,
  Statistic,
  Row,
  Col,
  Spin,
  Segmented,
  Descriptions,
  Divider,
  Input,
  Select,
  Tag
} from 'antd'
import { useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { useLingui } from '@lingui/react/macro'
import {
  transactionalNotificationsApi,
  TransactionalNotification
} from '../services/api/transactional_notifications'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import {
  faPenToSquare,
  faTrashCan,
  faPaperPlane,
  faEye,
  faCircleCheck,
  faCircleXmark
} from '@fortawesome/free-regular-svg-icons'
import { faTerminal, faTriangleExclamation } from '@fortawesome/free-solid-svg-icons'
import UpsertTransactionalNotificationDrawer from '../components/transactional/UpsertTransactionalNotificationDrawer'
import { FilteredEmpty } from '../components/common/FilteredEmpty'
import { useEffect, useRef, useState } from 'react'
import dayjs from '../lib/dayjs'
import { useAuth, useWorkspacePermissions } from '../contexts/AuthContext'
import SendTemplateModal from '../components/templates/SendTemplateModal'
import TemplatePreviewDrawer from '../components/templates/TemplatePreviewDrawer'
import { templatesApi } from '../services/api/template'
import { Workspace, UserPermissions } from '../services/api/types'
import { ApiCommandModal } from '../components/transactional/ApiCommandModal'
import { analyticsService } from '../services/api/analytics'

const { Title, Paragraph } = Typography

// Helper function to get integration icon
const getIntegrationIcon = (integrationType: string) => {
  switch (integrationType) {
    case 'supabase':
      return <img src="/console/supabase.png" alt="Supabase" className="h-3" />
    default:
      return <FontAwesomeIcon icon={faTerminal} className="text-gray-600" />
  }
}

// Helper for rate calculation
const getRate = (numerator: number, denominator: number) => {
  if (denominator === 0) return '-'
  const percentage = (numerator / denominator) * 100
  if (percentage === 0 || percentage >= 10) return `${Math.round(percentage)}%`
  return `${percentage.toFixed(1)}%`
}

// Template preview component
const TemplatePreview: React.FC<{ templateId: string; workspace: Workspace }> = ({
  templateId,
  workspace
}) => {
  const { t } = useLingui()
  const { data: templateData } = useQuery({
    queryKey: ['template', workspace.id, templateId],
    queryFn: () => templatesApi.get({ workspace_id: workspace.id, id: templateId }),
    enabled: !!workspace.id && !!templateId
  })

  if (!templateData?.template) {
    return null
  }

  return (
    <TemplatePreviewDrawer record={templateData.template} workspace={workspace}>
      <Tooltip title={t`Preview template`}>
        <Button type="text" size="small" className="ml-2">
          <FontAwesomeIcon icon={faEye} style={{ opacity: 0.7 }} />
        </Button>
      </Tooltip>
    </TemplatePreviewDrawer>
  )
}


// Stats type
interface NotificationStats {
  sent: number
  delivered: number
  failed: number
  bounced: number
}

// Card component for each transactional notification
const TransactionalNotificationCard: React.FC<{
  notification: TransactionalNotification
  workspace: Workspace
  // null, not undefined: useWorkspacePermissions reports "not loaded / no permissions" as null,
  // and this card is the only consumer of that value, so the boundary keeps the hook's shape.
  permissions: UserPermissions | null
  stats: NotificationStats
  isLoadingStats: boolean
  onDelete: (n: TransactionalNotification) => void
  onTest: (n: TransactionalNotification) => void
  onShowApi: (n: TransactionalNotification) => void
  // The workspace's existing tags, offered as suggestions in the editor.
  tagSuggestions?: string[]
}> = ({
  notification,
  workspace,
  permissions,
  stats,
  isLoadingStats,
  onDelete,
  onTest,
  onShowApi,
  tagSuggestions = []
}) => {
  const { t } = useLingui()
  const integration = workspace.integrations?.find((i) => i.id === notification.integration_id)
  const canDelete = permissions?.transactional?.write && !notification.integration_id
  const canWrite = permissions?.transactional?.write

  return (
    <Card
      className="!mb-6"
      title={
        <Space size="large">
          {integration && (
            <Tooltip title={t`Managed by ${integration.name} (${integration.type} integration)`}>
              {getIntegrationIcon(integration.type)}
            </Tooltip>
          )}
          <div>
            <div>{notification.name}</div>
            {(notification.tags || []).length > 0 && (
              <div className="flex flex-wrap items-center gap-1 text-xs font-normal text-gray-500">
                {(notification.tags || []).map((tag) => (
                  <Tag key={tag} className="!mr-0">
                    {tag}
                  </Tag>
                ))}
              </div>
            )}
          </div>
        </Space>
      }
      extra={
        <Space>
          {canDelete && (
            <Popconfirm
              title={t`Delete the notification?`}
              description={t`This cannot be undone.`}
              onConfirm={() => onDelete(notification)}
              okText={t`Yes, Delete`}
              cancelText={t`Cancel`}
            >
              <Button type="text" size="small">
                <FontAwesomeIcon icon={faTrashCan} style={{ opacity: 0.7 }} />
              </Button>
            </Popconfirm>
          )}
          {canWrite && (
            <Tooltip title={t`Edit`}>
              <span>
                <UpsertTransactionalNotificationDrawer
                  workspace={workspace}
                  notification={notification}
                  tagSuggestions={tagSuggestions}
                  buttonContent={<FontAwesomeIcon icon={faPenToSquare} style={{ opacity: 0.7 }} />}
                  buttonProps={{ type: 'text', size: 'small' }}
                />
              </span>
            </Tooltip>
          )}
          {notification.channels?.email?.template_id && (
            <TemplatePreview
              templateId={notification.channels.email.template_id}
              workspace={workspace}
            />
          )}
          {canWrite && (
            <Tooltip title={t`Test`}>
              <Button type="text" size="small" onClick={() => onTest(notification)}>
                <FontAwesomeIcon icon={faPaperPlane} style={{ opacity: 0.7 }} />
              </Button>
            </Tooltip>
          )}
          <Tooltip title={t`API Command`}>
            <Button type="text" size="small" onClick={() => onShowApi(notification)}>
              <FontAwesomeIcon icon={faTerminal} style={{ opacity: 0.7 }} />
            </Button>
          </Tooltip>
        </Space>
      }
    >
      {/* Stats Row - Delivery-focused metrics */}
      <Row gutter={[16, 16]}>
        <Col span={6}>
          <Statistic
            title={
              <Space className="font-medium">
                <FontAwesomeIcon
                  icon={faPaperPlane}
                  style={{ opacity: 0.7 }}
                  className="text-blue-500"
                />{' '}
                {t`Sent`}
              </Space>
            }
            value={isLoadingStats ? '-' : stats.sent}
            styles={{ content: { fontSize: '16px' } }}
            prefix={isLoadingStats ? <Spin size="small" /> : undefined}
          />
        </Col>
        <Col span={6}>
          <Statistic
            title={
              <Space className="font-medium">
                <FontAwesomeIcon
                  icon={faCircleCheck}
                  style={{ opacity: 0.7 }}
                  className="text-green-500"
                />{' '}
                {t`Delivered`}
              </Space>
            }
            value={isLoadingStats ? '-' : getRate(stats.delivered, stats.sent)}
            styles={{ content: { fontSize: '16px' } }}
            prefix={isLoadingStats ? <Spin size="small" /> : undefined}
          />
        </Col>
        <Col span={6}>
          <Statistic
            title={
              <Space className="font-medium">
                <FontAwesomeIcon
                  icon={faCircleXmark}
                  style={{ opacity: 0.7 }}
                  className="text-red-500"
                />{' '}
                {t`Failed`}
              </Space>
            }
            value={isLoadingStats ? '-' : stats.failed}
            styles={{ content: { fontSize: '16px' } }}
            prefix={isLoadingStats ? <Spin size="small" /> : undefined}
          />
        </Col>
        <Col span={6}>
          <Statistic
            title={
              <Space className="font-medium">
                <FontAwesomeIcon
                  icon={faTriangleExclamation}
                  style={{ opacity: 0.7 }}
                  className="text-orange-500"
                />{' '}
                {t`Bounced`}
              </Space>
            }
            value={isLoadingStats ? '-' : stats.bounced}
            styles={{ content: { fontSize: '16px' } }}
            prefix={isLoadingStats ? <Spin size="small" /> : undefined}
          />
        </Col>
      </Row>

      <Divider />

      <Descriptions size="small" column={2}>
        <Descriptions.Item label={t`ID`}>{notification.id}</Descriptions.Item>
        {notification.description && (
          <Descriptions.Item label={t`Description`}>{notification.description}</Descriptions.Item>
        )}
      </Descriptions>
    </Card>
  )
}

// The page's list state, so a filtered view can be shared as a link.
interface TransactionalSearch {
  q?: string
  tags?: string[]
}

const SEARCH_DEBOUNCE_MS = 300

const TRANSACTIONAL_ROUTE = '/console/workspace/$workspaceId/transactional-notifications'

export function TransactionalNotificationsPage() {
  const { t } = useLingui()
  const { workspaceId } = useParams({ from: TRANSACTIONAL_ROUTE })
  const search = useSearch({ from: TRANSACTIONAL_ROUTE }) as TransactionalSearch
  const navigate = useNavigate({ from: TRANSACTIONAL_ROUTE })
  const { workspaces } = useAuth()
  const { permissions } = useWorkspacePermissions(workspaceId as string)
  const queryClient = useQueryClient()

  // The filters live in the URL and are applied server side (the endpoint reads
  // search and tags). The search box keeps its own immediate state and reaches
  // the URL after a short debounce; the tags filter writes straight through.
  const q = search.q || ''
  const tagsFilter = search.tags || []

  const setUrlSearch = (patch: Record<string, unknown>) => {
    navigate({ replace: true, search: (prev: Record<string, unknown>) => ({ ...prev, ...patch }) })
  }

  const [searchInput, setSearchInput] = useState(q)
  const debounceRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const lastNavigatedQRef = useRef<string | undefined>(undefined)
  useEffect(() => {
    if (q !== lastNavigatedQRef.current) {
      if (debounceRef.current) clearTimeout(debounceRef.current)
      setSearchInput(q)
      lastNavigatedQRef.current = q
    }
  }, [q])
  useEffect(() => {
    return () => {
      if (debounceRef.current) clearTimeout(debounceRef.current)
    }
  }, [])

  const handleSearchChange = (value: string) => {
    setSearchInput(value)
    if (debounceRef.current) clearTimeout(debounceRef.current)
    debounceRef.current = setTimeout(() => {
      const trimmed = value.trim()
      lastNavigatedQRef.current = trimmed
      navigate({ replace: true, search: (prev) => ({ ...prev, q: trimmed || undefined }) })
    }, SEARCH_DEBOUNCE_MS)
  }

  // Find the current workspace from the workspaces array
  const currentWorkspace = workspaces.find((workspace) => workspace.id === workspaceId)

  const [testModalOpen, setTestModalOpen] = useState(false)
  const [apiModalOpen, setApiModalOpen] = useState(false)
  const [currentApiNotification, setCurrentApiNotification] =
    useState<TransactionalNotification | null>(null)
  const [notificationToTest, setNotificationToTest] = useState<TransactionalNotification | null>(
    null
  )
  const [statsPeriod, setStatsPeriod] = useState<'7D' | '30D' | '60D'>('30D')

  const filtersActive = q !== '' || tagsFilter.length > 0

  // Fetch notifications. The previous answer stays on screen while a changed filter
  // loads, so the filter bar and the rows do not blink out under the operator's hands.
  const {
    data: notificationsData,
    isLoading: isLoadingNotifications,
    isPlaceholderData: isShowingPreviousFilter,
    error: notificationsError
  } = useQuery({
    queryKey: ['transactional-notifications', workspaceId, q, tagsFilter],
    queryFn: () =>
      transactionalNotificationsApi.list({
        workspace_id: workspaceId as string,
        search: q || undefined,
        tags: tagsFilter.length > 0 ? tagsFilter : undefined
      }),
    enabled: !!workspaceId,
    placeholderData: keepPreviousData
  })

  // The tags dropdown offers every tag of the workspace, which the filtered answer above
  // cannot say: with one tag picked it holds only the notifications carrying it. With no
  // filter applied this is the very same query as above (same key, one request); with
  // one applied it is the workspace's whole list, fetched once more.
  const { data: allNotificationsData } = useQuery({
    queryKey: ['transactional-notifications', workspaceId, '', []],
    queryFn: () => transactionalNotificationsApi.list({ workspace_id: workspaceId as string }),
    enabled: !!workspaceId
  })

  // Every tag the workspace's notifications carry, which the editor's tags field offers
  const tagSuggestions = Array.from(
    new Set((allNotificationsData?.notifications || []).flatMap((n) => n.tags || []))
  ).sort()

  // Get days from period
  const periodDays = statsPeriod === '7D' ? 7 : statsPeriod === '30D' ? 30 : 60

  // Fetch delivery-focused stats grouped by external_id
  const { data: statsData, isLoading: isLoadingStats } = useQuery({
    queryKey: ['transactional-stats', workspaceId, statsPeriod],
    queryFn: () =>
      analyticsService.query(
        {
          schema: 'message_history',
          measures: ['count_sent', 'count_delivered', 'count_failed', 'count_bounced'],
          dimensions: ['transactional_notification_id'],
          filters: [
            { member: 'broadcast_id', operator: 'notSet', values: [] },
            {
              member: 'sent_at',
              operator: 'gte',
              values: [dayjs().subtract(periodDays, 'days').toISOString()]
            }
          ]
        },
        workspaceId as string
      ),
    enabled: !!workspaceId
  })

  // Helper to get stats for a notification
  const getStatsForNotification = (notificationId: string): NotificationStats => {
    const row = statsData?.data?.find((d) => d.transactional_notification_id === notificationId)
    return {
      sent: Number(row?.count_sent || 0),
      delivered: Number(row?.count_delivered || 0),
      failed: Number(row?.count_failed || 0),
      bounced: Number(row?.count_bounced || 0)
    }
  }

  const handleDeleteNotification = async (notification: TransactionalNotification) => {
    try {
      await transactionalNotificationsApi.delete({
        workspace_id: workspaceId as string,
        id: notification.id
      })

      message.success(t`Transactional notification deleted successfully`)

      // Refresh the list
      queryClient.invalidateQueries({ queryKey: ['transactional-notifications', workspaceId] })
    } catch (error) {
      console.error('Failed to delete notification:', error)
      message.error(t`Failed to delete notification`)
    }
  }

  const handleTestNotification = (notification: TransactionalNotification) => {
    setNotificationToTest(notification)
    setTestModalOpen(true)
  }

  const handleShowApiModal = (notification: TransactionalNotification) => {
    setCurrentApiNotification(notification)
    setApiModalOpen(true)
  }

  if (notificationsError) {
    return (
      <div>
        <Title level={4}>{t`Error loading data`}</Title>
        <Paragraph type="danger">{(notificationsError as Error)?.message}</Paragraph>
      </div>
    )
  }

  const notifications = notificationsData?.notifications || []
  const hasNotifications = notifications.length > 0

  if (!currentWorkspace) {
    return <div>{t`Loading...`}</div>
  }

  return (
    <div className="p-6">
      <div className="flex justify-between items-center mb-6">
        <div className="text-2xl font-medium">{t`Transactional Notifications`}</div>
        {currentWorkspace && (hasNotifications || filtersActive) && (
          <Space size="middle">
            <Segmented
              options={['7D', '30D', '60D']}
              value={statsPeriod}
              onChange={(value) => setStatsPeriod(value as '7D' | '30D' | '60D')}
            />
            <Tooltip
              title={
                !permissions?.transactional?.write
                  ? t`You don't have write permission for transactional notifications`
                  : undefined
              }
            >
              <div>
                <UpsertTransactionalNotificationDrawer
                  workspace={currentWorkspace}
                  tagSuggestions={tagSuggestions}
                  buttonContent={t`Create Notification`}
                  buttonProps={{
                    type: 'primary',
                    disabled: !permissions?.transactional?.write
                  }}
                />
              </div>
            </Tooltip>
          </Space>
        )}
      </div>

      {(hasNotifications || filtersActive || isShowingPreviousFilter) && (
        <div className="mb-4 flex flex-wrap items-center gap-2">
          <Input.Search
            allowClear
            placeholder={t`Search notifications`}
            value={searchInput}
            onChange={(e) => handleSearchChange(e.target.value)}
            style={{ width: '100%', maxWidth: 220 }}
            data-testid="transactional-search"
          />
          <Select
            mode="multiple"
            allowClear
            placeholder={t`Tags`}
            value={tagsFilter}
            onChange={(value: string[]) =>
              setUrlSearch({ tags: value.length > 0 ? value : undefined })
            }
            options={Array.from(
              new Set([
                ...(allNotificationsData?.notifications || []).flatMap((n) => n.tags || []),
                ...tagsFilter
              ])
            )
              .sort()
              .map((tag) => ({ value: tag, label: tag }))}
            style={{ minWidth: 140 }}
            data-testid="transactional-tags-filter"
          />
        </div>
      )}

      {isLoadingNotifications ? (
        <div>
          {[1, 2, 3].map((key) => (
            <Card key={key} loading className="!mb-6" />
          ))}
        </div>
      ) : hasNotifications ? (
        <div>
          {notifications.map((notification) => (
            <TransactionalNotificationCard
              key={notification.id}
              notification={notification}
              workspace={currentWorkspace}
              permissions={permissions}
              stats={getStatsForNotification(notification.id)}
              isLoadingStats={isLoadingStats}
              onDelete={handleDeleteNotification}
              onTest={handleTestNotification}
              tagSuggestions={tagSuggestions}
              onShowApi={handleShowApiModal}
            />
          ))}
        </div>
      ) : filtersActive ? (
        <FilteredEmpty
          title={t`No notifications match these filters`}
          onClear={() => setUrlSearch({ q: undefined, tags: undefined })}
        />
      ) : (
        <div className="text-center py-12">
          <Title level={4} type="secondary">
            {t`No transactional notifications found`}
          </Title>
          <Paragraph type="secondary">{t`Create your first notification to get started`}</Paragraph>
          <div className="mt-4">
            {currentWorkspace && (
              <Tooltip
                title={
                  !permissions?.transactional?.write
                    ? t`You don't have write permission for transactional notifications`
                    : undefined
                }
              >
                <div>
                  <UpsertTransactionalNotificationDrawer
                    workspace={currentWorkspace}
                    tagSuggestions={tagSuggestions}
                    buttonContent={t`Create Notification`}
                    buttonProps={{
                      type: 'primary',
                      disabled: !permissions?.transactional?.write
                    }}
                  />
                </div>
              </Tooltip>
            )}
          </div>
        </div>
      )}

      {/* API Command Modal */}
      <ApiCommandModal
        open={apiModalOpen}
        onClose={() => setApiModalOpen(false)}
        notification={currentApiNotification}
        workspaceId={workspaceId as string}
      />

      {/* Use SendTemplateModal for testing */}
      {notificationToTest?.channels?.email?.template_id && (
        <SendTemplateModal
          isOpen={testModalOpen}
          onClose={() => setTestModalOpen(false)}
          template={{
            id: notificationToTest.channels.email.template_id,
            name: notificationToTest.name,
            version: 0,
            category: 'transactional',
            channel: 'email',
            created_at: '',
            updated_at: ''
          }}
          workspace={currentWorkspace || null}
          withCCAndBCC={true}
        />
      )}
    </div>
  )
}
