import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Typography,
  Space,
  App,
  Empty,
  Pagination,
  Input,
  Select,
  Switch,
  Segmented,
  Collapse,
  Skeleton,
  Tooltip
} from 'antd'
import { useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { useEffect, useMemo, useState } from 'react'
import { PlusOutlined, TableOutlined, AppstoreOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'
import { ApiError } from '../services/api/errors'
import {
  automationApi,
  Automation,
  AutomationStatus,
  NO_CATEGORY_FILTER
} from '../services/api/automation'
import { listsApi } from '../services/api/list'
import { listSegments } from '../services/api/segment'
import { templatesApi } from '../services/api/template'
import { useWorkspacePermissions, useAuth } from '../contexts/AuthContext'
import { workspaceAutomationsRoute } from '../router'
import { AutomationCard } from '../components/automations/AutomationCard'
import { AutomationsTable } from '../components/automations/AutomationsTable'
import { AutomationStatsDrawer } from '../components/automations/AutomationStatsDrawer'
import { ErrorAlert } from '../components/common/ErrorAlert'
import { FilteredEmpty } from '../components/common/FilteredEmpty'
import { UpsertAutomationDrawer } from '../components/automations/UpsertAutomationDrawer'
import { NightPauseDrawer } from '../components/night_pause/NightPauseDrawer'

const { Text } = Typography

// The card/table choice is remembered per browser. The URL can still override it, so a
// link someone shares opens the view they meant to share.
const VIEW_STORAGE_KEY = 'notifuse.automations.view'
const SEARCH_DEBOUNCE_MS = 300
const DEFAULT_PAGE_SIZE = 50
const PAGE_SIZE_OPTIONS = [25, 50, 100]

// The sort dropdown's options, on the API's whitelist. The empty value is the default
// order (created_at DESC) the list has always had.
const SORT_OPTIONS: { value: string; labelKey: 'newest' | 'nameAsc' | 'nameDesc' | 'updatedDesc' | 'updatedAsc' | 'status' }[] = [
  { value: '', labelKey: 'newest' },
  { value: 'name:asc', labelKey: 'nameAsc' },
  { value: 'name:desc', labelKey: 'nameDesc' },
  { value: 'updated_at:desc', labelKey: 'updatedDesc' },
  { value: 'updated_at:asc', labelKey: 'updatedAsc' },
  { value: 'status:asc', labelKey: 'status' }
]

export function AutomationsPage() {
  const { t } = useLingui()
  const { workspaceId } = useParams({ from: '/console/workspace/$workspaceId' })
  const search = useSearch({ from: workspaceAutomationsRoute.id })
  const navigate = useNavigate()
  const { permissions } = useWorkspacePermissions(workspaceId)
  const { workspaces } = useAuth()
  const queryClient = useQueryClient()
  const { message } = App.useApp()

  // Get current workspace
  const currentWorkspace = workspaces.find((w) => w.id === workspaceId)

  // The filters, sort and pagination live in the URL, so a filtered view can be shared
  // as a link and survives a reload.
  const q = search.q || ''
  // The URL is user-editable: keep only real statuses, so a hand-typed value never reaches the API.
  const statusFilter: AutomationStatus[] = (search.status || []).filter(
    (s): s is AutomationStatus => s === 'draft' || s === 'live' || s === 'paused'
  )
  const categoryFilter = search.category || ''
  const tagsFilter = search.tags || []
  const sort = search.sort || ''
  const currentPage = search.page || 1
  const pageSize = search.pageSize || DEFAULT_PAGE_SIZE
  const groupByCategory = search.group === true

  // The search box keeps its own immediate state and reaches the URL (and so the query)
  // after a short debounce; every other filter writes straight through.
  const [searchInput, setSearchInput] = useState(q)
  useEffect(() => {
    setSearchInput(q)
  }, [q])
  useEffect(() => {
    if (searchInput === q) return
    const timer = setTimeout(() => {
      navigate({
        to: '.',
        search: (prev: Record<string, unknown>) => ({ ...prev, q: searchInput || undefined, page: undefined }),
        replace: true
      })
    }, SEARCH_DEBOUNCE_MS)
    return () => clearTimeout(timer)
  }, [searchInput, q, navigate])

  // The view toggle: the URL wins whenever it names a view, and only a URL with no
  // view falls back to what this browser chose last time, or the table.
  const [view, setView] = useState<'table' | 'cards'>(() =>
    search.view === 'cards' ? 'cards' : 'table'
  )
  useEffect(() => {
    setView(
      search.view ?? (window.localStorage.getItem(VIEW_STORAGE_KEY) === 'cards' ? 'cards' : 'table')
    )
  }, [search.view])

  const setUrlSearch = (patch: Record<string, unknown>) => {
    navigate({
      to: '.',
      search: (prev: Record<string, unknown>) => ({ ...prev, ...patch }),
      replace: true
    })
  }

  const changeView = (next: 'table' | 'cards') => {
    setView(next)
    window.localStorage.setItem(VIEW_STORAGE_KEY, next)
    // The choice goes to the URL explicitly, table included: a link shared from the
    // table view opens the table even for a browser that remembers cards.
    setUrlSearch({ view: next })
  }

  // State for editing automation
  const [editingAutomation, setEditingAutomation] = useState<Automation | undefined>(undefined)

  // State for the flow whose message statistics are open
  const [statsAutomation, setStatsAutomation] = useState<Automation | undefined>(undefined)

  // State for the flow whose night pause is open
  const [nightPauseAutomation, setNightPauseAutomation] = useState<Automation | undefined>(undefined)

  // Fetch automations
  const {
    data: automationsData,
    isLoading: isLoadingAutomations,
    isFetching: isFetchingAutomations,
    error: automationsError,
    refetch: refetchAutomations
  } = useQuery({
    queryKey: ['automations', workspaceId, q, statusFilter, categoryFilter, tagsFilter, sort, currentPage, pageSize],
    queryFn: () =>
      automationApi.list({
        workspace_id: workspaceId,
        limit: pageSize,
        offset: (currentPage - 1) * pageSize,
        ...(q ? { q } : {}),
        ...(statusFilter.length > 0 ? { status: statusFilter } : {}),
        ...(categoryFilter ? { category: categoryFilter } : {}),
        ...(tagsFilter.length > 0 ? { tags: tagsFilter } : {}),
        ...(sort ? { sort } : {})
      }),
    enabled: !!workspaceId,
    // The key changes on every filter, sort, page and debounced keystroke. Keeping the
    // previous rows on screen until the answer lands avoids the table blinking out
    // and back for each change; only the very first load has nothing to show.
    placeholderData: keepPreviousData
  })

  // Fetch lists for reference
  const { data: listsData } = useQuery({
    queryKey: ['lists', workspaceId],
    queryFn: () => listsApi.list({ workspace_id: workspaceId }),
    enabled: !!workspaceId
  })

  // Fetch segments for reference
  const { data: segmentsData } = useQuery({
    queryKey: ['segments', workspaceId],
    queryFn: () => listSegments({ workspace_id: workspaceId }),
    enabled: !!workspaceId
  })

  // Fetch templates for reference (name display on canvas email nodes).
  // Must include every email template the node picker allows selecting — the
  // picker (EmailConfigForm → TemplateSelectorInput) is category-agnostic, so a
  // category filter here would leave non-marketing templates (e.g. welcome)
  // unresolved and the node would fall back to the generic "Template set" label.
  const { data: templatesData } = useQuery({
    queryKey: ['templates', workspaceId, 'email'],
    queryFn: () => templatesApi.list({ workspace_id: workspaceId, channel: 'email' }),
    enabled: !!workspaceId
  })

  const automations = automationsData?.automations || []
  const totalAutomations = automationsData?.total || 0
  const categories = automationsData?.categories || []
  const tagCounts = automationsData?.tags || []
  const lists = listsData?.lists || []
  const segments = segmentsData?.segments || []
  const templates = templatesData?.templates || []

  // The sender column resolves sender ids against the workspace's email providers.
  const senders = useMemo(() => {
    const all = (currentWorkspace?.integrations || []).flatMap((i) => i.email_provider?.senders || [])
    return all
  }, [currentWorkspace])

  // The tags filter offers the workspace's distinct tags (a server-side aggregate over
  // every non-deleted automation, not just the loaded page) plus any already selected —
  // a shared link can name a tag no automation carries any more.
  const tagOptions = useMemo(() => {
    const tags = new Set<string>(tagsFilter)
    for (const entry of tagCounts) tags.add(entry.tag)
    return Array.from(tags).sort()
  }, [tagCounts, tagsFilter])

  // Handle activate automation
  const handleActivate = async (automation: Automation) => {
    try {
      await automationApi.activate({
        workspace_id: workspaceId,
        automation_id: automation.id
      })
      message.success(t`Automation activated successfully`)
      queryClient.invalidateQueries({ queryKey: ['automations', workspaceId] })
    } catch (error) {
      console.error('Failed to activate automation:', error)
      // A rejected trigger configuration comes back as a 400 carrying the database's own
      // explanation. It is the only thing that tells the user which condition to change,
      // so it is shown as sent rather than replaced by the generic message.
      const reason = error instanceof ApiError && error.status === 400 ? error.message : ''
      message.error(reason || t`Failed to activate automation`)
    }
  }

  // Handle pause automation
  const handlePause = async (automation: Automation) => {
    try {
      await automationApi.pause({
        workspace_id: workspaceId,
        automation_id: automation.id
      })
      message.success(t`Automation paused successfully`)
      queryClient.invalidateQueries({ queryKey: ['automations', workspaceId] })
    } catch (error) {
      console.error('Failed to pause automation:', error)
      message.error(t`Failed to pause automation`)
    }
  }

  // Handle delete automation
  const handleDelete = async (automation: Automation) => {
    try {
      await automationApi.delete({
        workspace_id: workspaceId,
        automation_id: automation.id
      })
      message.success(t`Automation deleted successfully`)
      queryClient.invalidateQueries({ queryKey: ['automations', workspaceId] })
    } catch (error) {
      console.error('Failed to delete automation:', error)
      message.error(t`Failed to delete automation`)
    }
  }

  // Handle edit automation
  const handleEdit = (automation: Automation) => {
    setEditingAutomation(automation)
  }

  // Handle opening a flow's message statistics
  const handleStats = (automation: Automation) => {
    setStatsAutomation(automation)
  }

  // Handle edit drawer close
  const handleEditClose = () => {
    setEditingAutomation(undefined)
  }

  // Handle page change
  const handlePageChange = (page: number, size: number) => {
    setUrlSearch({ page: page > 1 ? page : undefined, pageSize: size !== DEFAULT_PAGE_SIZE ? size : undefined })
    // Scroll to top smoothly
    window.scrollTo({ top: 0, behavior: 'smooth' })
  }

  const categoryOptions = categories.map((c) => ({
    value: c.category === '' ? NO_CATEGORY_FILTER : c.category,
    label:
      c.category === ''
        ? t`No category (${c.count})`
        : t`${c.category} (${c.count})`
  }))

  const sortLabels: Record<string, string> = {
    newest: t`Newest first`,
    nameAsc: t`Name (A to Z)`,
    nameDesc: t`Name (Z to A)`,
    updatedDesc: t`Recently updated`,
    updatedAsc: t`Least recently updated`,
    status: t`Status`
  }

  // Grouping by category happens over the loaded page's rows: the sections carry their
  // counts from what is visible, and automations without a category go last.
  const groupedSections = useMemo(() => {
    if (!groupByCategory) return []
    const groups = new Map<string, Automation[]>()
    for (const automation of automations) {
      const key = automation.category || ''
      const bucket = groups.get(key) || []
      bucket.push(automation)
      groups.set(key, bucket)
    }
    return Array.from(groups.entries()).sort((a, b) => {
      if (a[0] === '') return 1
      if (b[0] === '') return -1
      return a[0].localeCompare(b[0])
    })
  }, [automations, groupByCategory])

  const tableProps = {
    automations,
    lists,
    segments,
    templates,
    senders,
    permissions,
    workspaceId,
    // The first load shows a skeleton instead; a refetch keeps the rows and spins over them
    loading: isFetchingAutomations,
    onActivate: handleActivate,
    onPause: handlePause,
    onDelete: handleDelete,
    onEdit: handleEdit,
    onStats: handleStats,
    onNightPause: setNightPauseAutomation
  }

  // Puts every filter and the page back to their defaults
  const clearFilters = () =>
    setUrlSearch({
      q: undefined,
      status: undefined,
      category: undefined,
      tags: undefined,
      page: undefined
    })

  const categorySuggestions = categories.map((c) => c.category).filter((c) => c !== '')

  return (
    <div className="p-6">
      {/* The same header as Lists, Broadcasts, Templates, Transactional, Deliverability and Logs:
          a 24px title in the page's own padding, the action on the right. */}
      <div className="flex justify-between items-center mb-6 gap-2">
        <div className="text-2xl font-medium whitespace-nowrap">{t`Automations`}</div>
        <div>
          <Space>
            {currentWorkspace && (
              <UpsertAutomationDrawer
                workspace={currentWorkspace}
                lists={lists}
                segments={segments}
                templates={templates}
                categories={categorySuggestions}
                tagSuggestions={tagOptions}
                buttonProps={{
                  type: 'primary',
                  icon: <PlusOutlined />,
                  disabled: !permissions?.automations?.write
                }}
                buttonContent={t`Create Automation`}
              />
            )}
          </Space>
        </div>
      </div>

      {/* Toolbar: search, filters, sort, grouping and the view toggle. Every change is
          a URL change, so the state is shareable and survives a reload. */}
      <div className="mb-4 flex flex-wrap items-center gap-2">
        <Input.Search
          allowClear
          placeholder={t`Search automations`}
          value={searchInput}
          onChange={(e) => setSearchInput(e.target.value)}
          style={{ width: '100%', maxWidth: 240 }}
          data-testid="automations-search"
        />
        <Select
          mode="multiple"
          allowClear
          placeholder={t`Status`}
          value={statusFilter}
          onChange={(value: string[]) =>
            setUrlSearch({ status: value.length > 0 ? value : undefined, page: undefined })
          }
          options={[
            { value: 'live', label: t`Live` },
            { value: 'paused', label: t`Paused` },
            { value: 'draft', label: t`Draft` }
          ]}
          style={{ minWidth: 140 }}
          data-testid="automations-status-filter"
        />
        <Select
          allowClear
          placeholder={t`Category`}
          value={categoryFilter || undefined}
          onChange={(value?: string) =>
            setUrlSearch({ category: value || undefined, page: undefined })
          }
          options={categoryOptions}
          style={{ minWidth: 160 }}
          data-testid="automations-category-filter"
        />
        <Select
          mode="multiple"
          allowClear
          placeholder={t`Tags`}
          value={tagsFilter}
          onChange={(value: string[]) =>
            setUrlSearch({ tags: value.length > 0 ? value : undefined, page: undefined })
          }
          options={tagOptions.map((tag) => ({ value: tag, label: tag }))}
          style={{ minWidth: 140 }}
          data-testid="automations-tags-filter"
        />
        <Select
          value={sort}
          onChange={(value: string) => setUrlSearch({ sort: value || undefined })}
          options={SORT_OPTIONS.map((option) => ({
            value: option.value,
            label: sortLabels[option.labelKey]
          }))}
          style={{ width: 190 }}
          data-testid="automations-sort"
        />
        <Tooltip title={t`Group by category`}>
          <span className="flex items-center gap-2 whitespace-nowrap">
            <Text type="secondary">{t`Group by category`}</Text>
            <Switch
              checked={groupByCategory}
              onChange={(checked: boolean) => setUrlSearch({ group: checked || undefined })}
              data-testid="automations-group"
            />
          </span>
        </Tooltip>
        <Segmented
          value={view}
          onChange={(value) => changeView(value as 'table' | 'cards')}
          options={[
            { value: 'table', icon: <TableOutlined />, label: t`Table` },
            { value: 'cards', icon: <AppstoreOutlined />, label: t`Cards` }
          ]}
          data-testid="automations-view-toggle"
        />
      </div>

      {automationsError ? (
        <ErrorAlert
          title={t`Could not load automations`}
          error={automationsError}
          onRetry={() => void refetchAutomations()}
          retrying={isFetchingAutomations}
        />
      ) : isLoadingAutomations ? (
        <div role="status" aria-label={t`Loading automations...`} className="py-4">
          <Skeleton active title={false} paragraph={{ rows: 6 }} />
        </div>
      ) : automations.length === 0 ? (
        totalAutomations === 0 && !q && statusFilter.length === 0 && !categoryFilter && tagsFilter.length === 0 ? (
          <Empty description={t`No automations yet`} className="py-12">
            {currentWorkspace && (
              <UpsertAutomationDrawer
                workspace={currentWorkspace}
                lists={lists}
                segments={segments}
                templates={templates}
                categories={categorySuggestions}
                tagSuggestions={tagOptions}
                buttonProps={{
                  type: 'primary',
                  icon: <PlusOutlined />,
                  disabled: !permissions?.automations?.write
                }}
                buttonContent={t`Create your first automation`}
              />
            )}
          </Empty>
        ) : (
          <FilteredEmpty title={t`No automations match these filters`} onClear={clearFilters} />
        )
      ) : view === 'cards' ? (
        <>
          {automations.map((automation) => (
            <AutomationCard
              key={automation.id}
              automation={automation}
              lists={lists}
              segments={segments}
              permissions={permissions}
              workspaceId={workspaceId}
              onActivate={handleActivate}
              onPause={handlePause}
              onDelete={handleDelete}
              onEdit={handleEdit}
              onNightPause={setNightPauseAutomation}
            />
          ))}
        </>
      ) : groupByCategory ? (
        <Collapse
          defaultActiveKey={groupedSections.map(([category]) => category)}
          items={groupedSections.map(([category, rows]) => ({
            key: category,
            label:
              category === ''
                ? t`No category (${rows.length})`
                : t`${category} (${rows.length})`,
            children: <AutomationsTable {...tableProps} automations={rows} />
          }))}
        />
      ) : (
        <AutomationsTable {...tableProps} />
      )}

      {totalAutomations > 0 && (
        <div className="flex justify-center mt-6">
          <Pagination
            current={currentPage}
            total={totalAutomations}
            pageSize={pageSize}
            onChange={handlePageChange}
            showSizeChanger
            pageSizeOptions={PAGE_SIZE_OPTIONS.map((size) => String(size))}
            showTotal={(total, range) => t`${range[0]}-${range[1]} of ${total} automations`}
          />
        </div>
      )}

      {/* Flow message statistics Drawer (controlled) */}
      <AutomationStatsDrawer
        open={!!statsAutomation}
        onClose={() => setStatsAutomation(undefined)}
        workspaceId={workspaceId}
        automation={statsAutomation}
      />

      {nightPauseAutomation && (
        <NightPauseDrawer
          workspaceId={workspaceId}
          automation={nightPauseAutomation}
          canWrite={!!permissions?.automations?.write}
          onClose={() => setNightPauseAutomation(undefined)}
        />
      )}

      {/* Edit Automation Drawer (controlled) */}
      {currentWorkspace && editingAutomation && (
        <UpsertAutomationDrawer
          workspace={currentWorkspace}
          automation={editingAutomation}
          lists={lists}
          segments={segments}
          templates={templates}
          categories={categorySuggestions}
          tagSuggestions={tagOptions}
          open={!!editingAutomation}
          onOpenChange={(open) => {
            if (!open) handleEditClose()
          }}
          onClose={handleEditClose}
        />
      )}
    </div>
  )
}
