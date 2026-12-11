import { useEffect, useMemo, useRef, useState } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import {
  Typography,
  Button,
  Table,
  Tooltip,
  Space,
  Modal,
  message,
  Segmented,
  Select,
  Tag,
  Input,
  TableColumnType
} from 'antd'
import { useParams, useSearch, useNavigate } from '@tanstack/react-router'
import { templatesApi } from '../services/api/template'
import type { Sender, Template, Workspace } from '../services/api/types'
import { findMarketingSender } from '../utils/marketingSenders'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import {
  faPenToSquare,
  faEye,
  faTrashCan,
  faPaperPlane,
  faCopy
} from '@fortawesome/free-regular-svg-icons'
import { faTerminal } from '@fortawesome/free-solid-svg-icons'
import { CreateTemplateDrawer } from '../components/templates/CreateTemplateDrawer'
import { renderCategoryTag } from '../components/templates'
import { useAuth, useWorkspacePermissions } from '../contexts/AuthContext'
import { formatInTimezone, resolveWorkspaceTimezone } from '../lib/workspaceTimezone'
import TemplatePreviewDrawer from '../components/templates/TemplatePreviewDrawer'
import SendTemplateModal from '../components/templates/SendTemplateModal'
import { useLingui } from '@lingui/react/macro'
import { FilteredEmpty } from '../components/common/FilteredEmpty'
import { ClassificationLine } from '../components/common/ClassificationLine'

const { Title, Paragraph, Text } = Typography

// Helper function to get integration icon
const getIntegrationIcon = (integrationType: string) => {
  switch (integrationType) {
    case 'supabase':
      return <img src="/console/supabase.png" alt="Supabase" className="h-3" />
    default:
      return <FontAwesomeIcon icon={faTerminal} className="text-gray-600" />
  }
}

// The sender a template sends from. A marketing template's sender may live in any email
// integration a marketing send can use — the send goes out through the one that owns it — so
// it is looked up across them; any other template's sender lives on the transactional
// provider. A template that names no sender, or one no such integration has, sends from the
// default sender.
export function TemplateSender({
  template,
  workspace
}: {
  template: Template
  workspace: Workspace | null
}) {
  const { t } = useLingui()
  const senderId = template.email?.sender_id
  let sender: Sender | undefined
  if (workspace && senderId) {
    if (template.category === 'marketing') {
      sender = findMarketingSender(workspace, senderId)?.sender
    } else {
      sender = workspace.integrations
        ?.find((integration) => integration.id === workspace.settings.transactional_email_provider_id)
        ?.email_provider?.senders?.find((candidate) => candidate.id === senderId)
    }
  }
  if (sender) {
    return <>{`${sender.name} <${sender.email}>`}</>
  }
  // An id that no integration has any more: the template still names it, and the send
  // falls back to the default sender. Say so, instead of the "default" tag hiding a stale
  // reference. An id that does exist, on an integration this template cannot send through,
  // is a different case and keeps the default tag.
  const isKnownSomewhere = workspace?.integrations?.some((integration) =>
    integration.email_provider?.senders?.some((candidate) => candidate.id === senderId)
  )
  if (workspace && senderId && !isKnownSomewhere) {
    return (
      <Space size={4}>
        <span>{senderId}</span>
        <Tooltip title={t`This sender no longer exists; sends fall back to the integration's default sender`}>
          <Tag variant="filled" color="orange" tabIndex={0}>
            {t`Unknown sender`}
          </Tag>
        </Tooltip>
      </Space>
    )
  }
  return (
    <Tag variant="filled" color="blue">
      {t`default`}
    </Tag>
  )
}

// Define search params interface
interface TemplatesSearch {
  category?: string
  q?: string
  tags?: string[]
}

export function TemplatesPage() {
  const { t } = useLingui()
  const { workspaceId } = useParams({ from: '/console/workspace/$workspaceId/templates' })
  // Use useSearch to get query params
  const search = useSearch({ from: '/console/workspace/$workspaceId/templates' }) as TemplatesSearch
  const navigate = useNavigate({ from: '/console/workspace/$workspaceId/templates' })
  const queryClient = useQueryClient()
  const { workspaces } = useAuth()
  const { permissions } = useWorkspacePermissions(workspaceId)
  const [workspace, setWorkspace] = useState<Workspace | null>(null)
  // Derive selectedCategory from search params, default to 'all'
  const selectedCategory = search.category || 'all'
  // Search term derived from the URL; the box filters the (already-loaded)
  // template list client-side, so no server round-trip is involved.
  const searchQ = search.q ?? ''
  const tagsFilter = search.tags ?? []
  // Local mirror of the search box: it is the source of truth for filtering so
  // results update instantly as the user types. The URL is only updated after a
  // short debounce, purely to make the term shareable and back/forward-friendly.
  const [searchInput, setSearchInput] = useState(searchQ)
  const debounceRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  // The last value we ourselves pushed to the URL via the debounce. Lets the
  // URL->input sync effect ignore the echo of our own writes and only react to
  // external changes (back/forward, deep links), so in-progress typing is never
  // overwritten.
  const lastNavigatedQRef = useRef<string | undefined>(undefined)
  // Add state for the test template modal
  const [testModalOpen, setTestModalOpen] = useState(false)
  const [templateToTest, setTemplateToTest] = useState<Template | null>(null)

  // Function to update search params
  const setSelectedCategory = (category: string) => {
    navigate({
      search: (prev) => ({ ...prev, category: category === 'all' ? undefined : category })
    })
  }

  const handleSearchChange = (value: string) => {
    setSearchInput(value)
    if (debounceRef.current) clearTimeout(debounceRef.current)
    debounceRef.current = setTimeout(() => {
      const trimmed = value.trim()
      // Record the value searchQ will become so the sync effect treats this as
      // our own write and leaves the (possibly untrimmed) input untouched.
      lastNavigatedQRef.current = trimmed
      // replace: each keystroke updates the URL in place instead of pushing a
      // history entry, so Back doesn't step through every intermediate term.
      navigate({ replace: true, search: (prev) => ({ ...prev, q: trimmed || undefined }) })
    }, 300)
  }

  // Mirror the URL query into the search box ONLY for external changes (browser
  // back/forward, deep links). Our own debounced writes are skipped via
  // lastNavigatedQRef so they never clobber what the user is typing.
  useEffect(() => {
    if (searchQ !== lastNavigatedQRef.current) {
      if (debounceRef.current) clearTimeout(debounceRef.current)
      setSearchInput(searchQ)
      lastNavigatedQRef.current = searchQ
    }
  }, [searchQ])

  // Clear any pending debounce on unmount
  useEffect(() => {
    return () => {
      if (debounceRef.current) clearTimeout(debounceRef.current)
    }
  }, [])

  // Puts the search and the tags filter back to nothing
  const clearFilters = () => {
    if (debounceRef.current) clearTimeout(debounceRef.current)
    lastNavigatedQRef.current = ''
    setSearchInput('')
    navigate({ replace: true, search: (prev) => ({ ...prev, q: undefined, tags: undefined }) })
  }

  // Backend categories + All
  const categories = [
    { label: t`All`, value: 'all' },
    { label: t`Marketing`, value: 'marketing' },
    { label: t`Transactional`, value: 'transactional' },
    { label: t`Welcome`, value: 'welcome' },
    { label: t`Opt-in`, value: 'opt_in' },
    { label: t`Unsubscribe`, value: 'unsubscribe' },
    { label: t`Bounce`, value: 'bounce' },
    { label: t`Blocklist`, value: 'blocklist' },
    { label: t`Other`, value: 'other' }
  ]

  // current workspace from workspaceId
  useEffect(() => {
    if (workspaces.length > 0) {
      const currentWorkspace = workspaces.find((w) => w.id === workspaceId)
      if (currentWorkspace) {
         
        setWorkspace(currentWorkspace)
      }
    }
  }, [workspaces, workspaceId])

  const { data, isLoading } = useQuery({
    // Use selectedCategory from search params in queryKey
    queryKey: ['templates', workspaceId, selectedCategory],
    queryFn: () => {
      const params: { workspace_id: string; category?: string; channel?: string } = {
        workspace_id: workspaceId,
        channel: 'email'
      }
      if (selectedCategory !== 'all') {
        params.category = selectedCategory
      }
      return templatesApi.list(params)
    }
  })

  const deleteMutation = useMutation({
    mutationFn: templatesApi.delete,
    onSuccess: () => {
      message.success(t`Template deleted successfully`)
      // Use selectedCategory from search params in invalidation
      queryClient.invalidateQueries({ queryKey: ['templates', workspaceId, selectedCategory] })
    },
    onError: (error: Error & { response?: { data?: { error?: string } } }) => {
      const errorMsg = error?.response?.data?.error || error.message
      message.error(t`Failed to delete template: ${errorMsg}`)
    }
  })

  const handleDelete = (templateId: string) => {
    deleteMutation.mutate({ workspace_id: workspaceId!, id: templateId })
  }

  // Toolbar/empty-state visibility keys off the unfiltered list so a search that
  // matches nothing doesn't hide the search box itself.
  const allTemplates = data?.templates ?? []
  const hasTemplates = !isLoading && allTemplates.length > 0
  // The tags the loaded templates carry, plus any already selected — a shared
  // link can name a tag no template carries any more.
  const tagOptions = useMemo(() => {
    const tags = new Set<string>(tagsFilter)
    for (const tpl of allTemplates) {
      for (const tag of tpl.tags || []) tags.add(tag)
    }
    return Array.from(tags).sort()
  }, [allTemplates, tagsFilter])

  // Client-side name/subject filter (case-insensitive substring) and tag filter,
  // applied on top of the server-side category filter already reflected in `data`.
  const normalizedQuery = searchInput.trim().toLowerCase()
  const filteredTemplates = allTemplates.filter((tpl) => {
    if (tagsFilter.length > 0 && !tagsFilter.some((tag) => (tpl.tags || []).includes(tag))) {
      return false
    }
    if (!normalizedQuery) return true
    return (
      tpl.name.toLowerCase().includes(normalizedQuery) ||
      (tpl.email?.subject || '').toLowerCase().includes(normalizedQuery)
    )
  })

  // Add function to handle testing a template
  const handleTestTemplate = (template: Template) => {
    setTemplateToTest(template)
    setTestModalOpen(true)
  }

  if (!workspace) {
    return <div>{t`Loading...`}</div>
  }

  const columns: TableColumnType<Template>[] = [
    {
      title: t`Template`,
      dataIndex: 'name',
      key: 'name',
      render: (text: string, record: Template) => {
        const integration = workspace?.integrations?.find((i) => i.id === record.integration_id)
        return (
          <Space size="large">
            {record.integration_id && integration && (
              <Tooltip title={`Managed by ${integration.name} (${integration.type} integration)`}>
                {getIntegrationIcon(integration.type)}
              </Tooltip>
            )}
            <Tooltip title={t`ID for API:` + ' ' + record.id}>
              <Text strong>{text}</Text>
            </Tooltip>
            {record.email?.editor_mode === 'code' && (
              <Tag variant="filled" color="geekblue">{t`Code`}</Tag>
            )}
            <ClassificationLine tags={record.tags} />
          </Space>
        )
      }
    },
    {
      title: t`Category`,
      dataIndex: 'category',
      key: 'category',
      render: (category: string) => renderCategoryTag(category)
    },
    {
      title: t`Sender`,
      key: 'sender',
      render: (_: unknown, record: Template) => (
        <TemplateSender template={record} workspace={workspace} />
      )
    },
    {
      title: t`Subject`,
      dataIndex: ['email', 'subject'],
      key: 'subject',
      render: (subject: string, record: Template) => (
        <div>
          <Text>{subject}</Text>
          {record.email?.subject_preview && (
            <div>
              <Text type="secondary" className="text-xs">
                {record.email.subject_preview}
              </Text>
            </div>
          )}
        </div>
      )
    },
    {
      title: t`Created`,
      dataIndex: 'created_at',
      key: 'created_at',
      render: (date: string) => (
        <Tooltip
          title={
            formatInTimezone(date, workspace?.settings.timezone, 'llll') +
            ' in ' +
            resolveWorkspaceTimezone(workspace?.settings.timezone)
          }
        >
          <span>{formatInTimezone(date, workspace?.settings.timezone, 'll')}</span>
        </Tooltip>
      )
    },
    {
      title: '',
      key: 'actions',
      render: (_: unknown, record: Template) => (
        <Space>
          {workspace && (
            <Tooltip
              title={
                !permissions?.templates?.write
                  ? t`You don't have write permission for templates`
                  : t`Edit Template`
              }
            >
              <div>
                <CreateTemplateDrawer
                  tagSuggestions={tagOptions}
                  template={record}
                  workspace={workspace}
                  buttonContent={<FontAwesomeIcon icon={faPenToSquare} style={{ opacity: 0.7 }} />}
                  buttonProps={{
                    type: 'text',
                    size: 'small',
                    disabled: !permissions?.templates?.write
                  }}
                />
              </div>
            </Tooltip>
          )}
          {workspace && (
            <Tooltip
              title={
                !permissions?.templates?.write
                  ? t`You don't have write permission for templates`
                  : t`Clone Template`
              }
            >
              <div>
                <CreateTemplateDrawer
                  tagSuggestions={tagOptions}
                  fromTemplate={record}
                  workspace={workspace}
                  buttonContent={<FontAwesomeIcon icon={faCopy} style={{ opacity: 0.7 }} />}
                  buttonProps={{
                    type: 'text',
                    size: 'small',
                    disabled: !permissions?.templates?.write
                  }}
                />
              </div>
            </Tooltip>
          )}
          <Tooltip
            title={
              record.integration_id
                ? t`This template is managed by an integration and cannot be deleted`
                : !permissions?.templates?.write
                  ? t`You don't have write permission for templates`
                  : t`Delete Template`
            }
          >
            <Button
              type="text"
              icon={<FontAwesomeIcon icon={faTrashCan} style={{ opacity: 0.7 }} />}
              loading={deleteMutation.isPending}
              disabled={!permissions?.templates?.write || !!record.integration_id}
              onClick={() => {
                Modal.confirm({
                  title: t`Delete template?`,
                  content: (
                    <div>
                      <p>{t`Are you sure you want to delete this template?`}</p>
                      <p className="mt-2 text-gray-600">
                        {t`Note: The template will be hidden from your workspace but preserved to maintain the ability to preview previously sent broadcasts and messages that used this template.`}
                      </p>
                    </div>
                  ),
                  okText: t`Yes, Delete`,
                  okType: 'danger',
                  cancelText: t`Cancel`,
                  onOk: () => handleDelete(record.id)
                })
              }}
            />
          </Tooltip>
          <Tooltip
            title={
              !(permissions?.templates?.read && permissions?.contacts?.write)
                ? t`You need read template and write contact permissions to send test emails`
                : t`Send Test Email`
            }
          >
            <Button
              type="text"
              icon={<FontAwesomeIcon icon={faPaperPlane} style={{ opacity: 0.7 }} />}
              onClick={() => handleTestTemplate(record)}
              disabled={!(permissions?.templates?.read && permissions?.contacts?.write)}
            />
          </Tooltip>
          <Tooltip title={t`Preview Template`}>
            <>
              <TemplatePreviewDrawer record={record} workspace={workspace}>
                <Button
                  type="text"
                  icon={<FontAwesomeIcon icon={faEye} style={{ opacity: 0.7 }} />}
                />
              </TemplatePreviewDrawer>
            </>
          </Tooltip>
        </Space>
      )
    }
  ]

  return (
    <div className="p-6">
      <div className="flex justify-between items-center mb-6">
        <div className="text-2xl font-medium">{t`Templates`}</div>
        {workspace && data?.templates && data.templates.length > 0 && (
          <Tooltip
            title={
              !permissions?.templates?.write
                ? t`You don't have write permission for templates`
                : undefined
            }
          >
            <div>
              <CreateTemplateDrawer
                tagSuggestions={tagOptions}
                workspace={workspace}
                buttonProps={{
                  disabled: !permissions?.templates?.write
                }}
              />
            </div>
          </Tooltip>
        )}
      </div>

      <div className="flex flex-wrap justify-between items-center mb-4 gap-4">
        {/* Scrolls inside its own box on a screen too narrow for every category. */}
        <div className="min-w-0 max-w-full overflow-x-auto">
          <Segmented
            options={categories}
            // Use selectedCategory from search params as value
            value={selectedCategory}
            // Update search params on change
            onChange={(value) => setSelectedCategory(value as string)}
          />
        </div>
        <div className="flex items-center gap-2">
          <Select
            mode="multiple"
            allowClear
            placeholder={t`Tags`}
            value={tagsFilter}
            onChange={(value: string[]) =>
              navigate({
                search: (prev) => ({ ...prev, tags: value.length > 0 ? value : undefined })
              })
            }
            options={tagOptions.map((tag) => ({ value: tag, label: tag }))}
            style={{ minWidth: 160 }}
            data-testid="templates-tags-filter"
          />
          <Input.Search
            allowClear
            placeholder={t`Search by name or subject`}
            value={searchInput}
            onChange={(e) => handleSearchChange(e.target.value)}
            onBlur={() => {
              const trimmed = searchInput.trim()
              if (trimmed !== searchInput) setSearchInput(trimmed)
            }}
            className="max-w-xs"
            data-testid="templates-search"
          />
        </div>
      </div>

      {isLoading ? (
        <Table columns={columns} dataSource={[]} loading={true} rowKey="id" />
      ) : hasTemplates ? (
        <Table
          columns={columns}
          dataSource={filteredTemplates}
          rowKey="id"
          pagination={{ hideOnSinglePage: true }}
          locale={{
            emptyText: (
              <FilteredEmpty title={t`No templates match these filters`} onClear={clearFilters} />
            )
          }}
          className="border border-gray-200 rounded-md"
        />
      ) : (
        <div className="text-center py-12">
          {selectedCategory === 'all' ? (
            <>
              <Title level={4} type="secondary">
                {t`No templates found`}
              </Title>
              <Paragraph type="secondary">{t`Create your first template to get started`}</Paragraph>
              <div className="mt-4">
                {workspace && (
                  <Tooltip
                    title={
                      !permissions?.templates?.write
                        ? "You don't have write permission for templates"
                        : undefined
                    }
                  >
                    <div>
                      <CreateTemplateDrawer
                        tagSuggestions={tagOptions}
                        workspace={workspace}
                        buttonProps={{
                          size: 'large',
                          disabled: !permissions?.templates?.write
                        }}
                      />
                    </div>
                  </Tooltip>
                )}
              </div>
            </>
          ) : (
            <>
              <Title level={4} type="secondary">
                {normalizedQuery || tagsFilter.length > 0
                  ? t`No templates match your search`
                  : t`No templates found for category "${selectedCategory}"`}
              </Title>
              <Paragraph type="secondary">
                {t`Try selecting a different category or`}{' '}
                <Button type="link" onClick={() => setSelectedCategory('all')} className="p-0">
                  {t`reset the filter`}
                </Button>
                .
              </Paragraph>
            </>
          )}
        </div>
      )}

      {/* Use the new SendTemplateModal component */}
      <SendTemplateModal
        isOpen={testModalOpen}
        onClose={() => setTestModalOpen(false)}
        template={templateToTest}
        workspace={workspace}
      />
    </div>
  )
}
