import { useQuery } from '@tanstack/react-query'
import {
  Card,
  Row,
  Col,
  Tag,
  Typography,
  Space,
  Tooltip,
  Descriptions,
  Button,
  Divider,
  Modal,
  Input,
  Select,
  message
} from 'antd'
import { useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { listsApi } from '../services/api/list'
import type { AutomationRef, ListInUseError } from '../services/api/list'
import { ApiError } from '../services/api/errors'
import { templatesApi } from '../services/api/template'
import type { List, TemplateReference, Workspace } from '../services/api/types'
import { CreateListDrawer } from '../components/lists/ListDrawer'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import { faPenToSquare, faTrashCan } from '@fortawesome/free-regular-svg-icons'
import { faRefresh } from '@fortawesome/free-solid-svg-icons'
import { Check, X } from 'lucide-react'
import TemplatePreviewDrawer from '../components/templates/TemplatePreviewDrawer'
import { CreateTemplateDrawer } from '../components/templates/CreateTemplateDrawer'
import { useAuth, useWorkspacePermissions } from '../contexts/AuthContext'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { ImportContactsToListButton } from '../components/lists/ImportContactsToListButton'
import { ListStats } from '../components/lists/ListStats'
import { FilteredEmpty } from '../components/common/FilteredEmpty'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'

const { Title, Paragraph, Text } = Typography

// Reads the 409 lists.delete answers while live automations use the list. Null for a body
// without the automations — from a server that does not send them — whose own sentence is
// then shown instead.
const listInUseError = (data: unknown): ListInUseError | null => {
  if (!data || typeof data !== 'object') return null
  const { error, automations, automations_count } = data as Record<string, unknown>
  if (typeof automations_count !== 'number' || !Array.isArray(automations)) return null
  const named = automations.every(
    (automation: unknown) =>
      !!automation &&
      typeof automation === 'object' &&
      typeof (automation as Partial<AutomationRef>).name === 'string'
  )
  if (!named) return null
  return {
    error: typeof error === 'string' ? error : '',
    automations: automations as AutomationRef[],
    automations_count
  }
}

// Component to fetch template data and render the preview popover
const TemplatePreviewButton = ({
  templateRef,
  workspace
}: {
  templateRef: TemplateReference
  workspace: Workspace
}) => {
  const { t } = useLingui()
  const { data, isLoading } = useQuery({
    queryKey: ['template', workspace.id, templateRef.id, templateRef.version],
    queryFn: async () => {
      const response = await templatesApi.get({
        workspace_id: workspace.id,
        id: templateRef.id,
        version: templateRef.version
      })
      return response.template
    },
    enabled: !!templateRef && !!workspace.id,
    // No need to refetch often - template won't change
    staleTime: 1000 * 60 * 5 // 5 minutes
  })

  if (isLoading || !data) {
    return (
      <Button type="link" size="small" loading={isLoading}>
        {t`preview`}
      </Button>
    )
  }

  return (
    <Space>
      <TemplatePreviewDrawer record={data} workspace={workspace}>
        <Button type="link" size="small">
          {t`preview`}
        </Button>
      </TemplatePreviewDrawer>
      {workspace && (
        <CreateTemplateDrawer
          template={data}
          workspace={workspace}
          buttonContent={t`edit`}
          buttonProps={{ type: 'link', size: 'small' }}
        />
      )}
    </Space>
  )
}

// The page's list state, so a filtered view can be shared as a link.
interface ListsSearch {
  q?: string
  category?: string
  tags?: string[]
  visibility?: 'public' | 'private'
}

const SEARCH_DEBOUNCE_MS = 300

export function ListsPage() {
  const { t } = useLingui()
  const { workspaceId } = useParams({ from: '/console/workspace/$workspaceId/lists' })
  const search = useSearch({ from: '/console/workspace/$workspaceId/lists' }) as ListsSearch
  const navigate = useNavigate({ from: '/console/workspace/$workspaceId/lists' })
  const [deleteModalVisible, setDeleteModalVisible] = useState(false)
  const [listToDelete, setListToDelete] = useState<List | null>(null)
  const [confirmationInput, setConfirmationInput] = useState('')
  const [isDeleting, setIsDeleting] = useState(false)
  const queryClient = useQueryClient()
  const { workspaces } = useAuth()
  const { permissions } = useWorkspacePermissions(workspaceId)
  const workspace = workspaces.find((w) => w.id === workspaceId)

  const { data, isLoading } = useQuery({
    queryKey: ['lists', workspaceId],
    queryFn: () => {
      return listsApi.list({ workspace_id: workspaceId })
    }
  })

  // The filters live in the URL, so a filtered view can be shared as a link and
  // survives a reload. The search box keeps its own immediate state and reaches
  // the URL after a short debounce; every other filter writes straight through.
  const q = search.q || ''
  const categoryFilter = search.category || ''
  const tagsFilter = search.tags || []
  const visibilityFilter = search.visibility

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

  // Why the list cannot be deleted: the live automations to pause, the first three by name and
  // any others counted, or only how many for a member who may not read automations. Each case
  // is one whole sentence in the catalogue, quotes and separators included, for a translation
  // to word all of it. It is a string because the static message API renders outside the
  // I18nProvider, where a <Plural> element would throw.
  const listInUseMessage = (listName: string, refusal: ListInUseError): string => {
    const names = refusal.automations.map(({ name }) => name)
    if (names.length === 0) {
      const count = refusal.automations_count
      return t`${plural(count, {
        one: `The list "${listName}" can't be deleted while a live automation uses it. Ask someone with access to automations to pause it.`,
        other: `The list "${listName}" can't be deleted while # live automations use it. Ask someone with access to automations to pause them.`
      })}`
    }
    if (names.length === 1) {
      const [automationName] = names
      return t`The list "${listName}" can't be deleted while the live automation "${automationName}" uses it. Pause it first, or change it to stop using the list.`
    }
    const [first, second, third] = names
    if (names.length === 2) {
      return t`The list "${listName}" can't be deleted while the live automations "${first}" and "${second}" use it. Pause them first, or change them to stop using the list.`
    }
    if (names.length === 3) {
      return t`The list "${listName}" can't be deleted while the live automations "${first}", "${second}" and "${third}" use it. Pause them first, or change them to stop using the list.`
    }
    const more = names.length - 3
    return t`${plural(more, {
      one: `The list "${listName}" can't be deleted while the live automations "${first}", "${second}", "${third}" and # more use it. Pause them first, or change them to stop using the list.`,
      other: `The list "${listName}" can't be deleted while the live automations "${first}", "${second}", "${third}" and # more use it. Pause them first, or change them to stop using the list.`
    })}`
  }

  const handleDelete = async () => {
    if (!listToDelete) return

    setIsDeleting(true)
    try {
      await listsApi.delete({
        workspace_id: workspaceId,
        id: listToDelete.id
      })

      message.success(t`List "${listToDelete.name}" deleted successfully`)
      queryClient.invalidateQueries({ queryKey: ['lists', workspaceId] })
      setDeleteModalVisible(false)
      setListToDelete(null)
      setConfirmationInput('')
    } catch (error) {
      if (error instanceof ApiError && error.status === 409) {
        // Live automations use the list. This is the only thing that tells the user what to
        // pause, so it stays on screen long enough to read, and a body the console cannot read
        // keeps the server's own sentence rather than the generic one.
        const refusal = listInUseError(error.data)
        message.error({
          content: refusal
            ? listInUseMessage(listToDelete.name, refusal)
            : error.message || t`Failed to delete list`,
          duration: 10
        })
      } else {
        message.error(t`Failed to delete list`)
      }
      console.error(error)
    } finally {
      setIsDeleting(false)
    }
  }

  const openDeleteModal = (list: List) => {
    setListToDelete(list)
    setDeleteModalVisible(true)
  }

  const closeDeleteModal = () => {
    setDeleteModalVisible(false)
    setListToDelete(null)
    setConfirmationInput('')
  }

  const handleRefresh = () => {
    queryClient.invalidateQueries({ queryKey: ['lists', workspaceId] })
    message.success(t`Lists refreshed`)
  }

  const hasLists = !isLoading && data?.lists && data.lists.length > 0

  // The category and tags dropdowns offer what the loaded lists carry, plus any
  // already selected — a shared link can name one nothing carries any more.
  const categoryOptions = useMemo(() => {
    const categories = new Map<string, number>()
    for (const list of data?.lists || []) {
      const key = list.category || ''
      categories.set(key, (categories.get(key) || 0) + 1)
    }
    return Array.from(categories.entries())
      .sort((a, b) => (a[0] === '' ? 1 : b[0] === '' ? -1 : a[0].localeCompare(b[0])))
      .map(([category, count]) => ({
        // The empty category is offered under the sentinel an empty value cannot
        // carry: an empty value is how "no filter at all" is spelled.
        value: category === '' ? '__none__' : category,
        label: category === '' ? t`No category (${count})` : t`${category} (${count})`
      }))
  }, [data?.lists, t])

  const tagOptions = useMemo(() => {
    const tags = new Set<string>(tagsFilter)
    for (const list of data?.lists || []) {
      for (const tag of list.tags || []) tags.add(tag)
    }
    return Array.from(tags).sort()
  }, [data?.lists, tagsFilter])

  // All filtering is client side: the list endpoint loads every list anyway.
  const hasActiveFilter = q !== '' || categoryFilter !== '' || tagsFilter.length > 0 || !!visibilityFilter
  const filteredLists = useMemo(() => {
    const normalizedQuery = q.trim().toLowerCase()
    return (data?.lists || []).filter((list) => {
      if (normalizedQuery) {
        const inName = list.name.toLowerCase().includes(normalizedQuery)
        const inId = list.id.toLowerCase().includes(normalizedQuery)
        if (!inName && !inId) return false
      }
      if (categoryFilter === '__none__' && list.category) return false
      if (categoryFilter !== '' && categoryFilter !== '__none__' && list.category !== categoryFilter) {
        return false
      }
      if (tagsFilter.length > 0 && !tagsFilter.some((tag) => (list.tags || []).includes(tag))) {
        return false
      }
      if (visibilityFilter === 'public' && !list.is_public) return false
      if (visibilityFilter === 'private' && list.is_public) return false
      return true
    })
  }, [data?.lists, q, categoryFilter, tagsFilter, visibilityFilter])

  // Each existing category once, whatever number of lists share it.
  const categorySuggestions = Array.from(
    new Set((data?.lists || []).map((list) => list.category || '').filter((category) => category !== ''))
  ).sort()

  if (!workspace) {
    return <div>{t`Loading...`}</div>
  }

  return (
    <div className="p-6">
      <div className="flex justify-between items-center mb-6">
        <div className="text-2xl font-medium">{t`Lists`}</div>
        {(isLoading || hasLists) && (
          <Space>
            <Tooltip title={t`Refresh`}>
              <Button
                type="text"
                size="small"
                icon={<FontAwesomeIcon icon={faRefresh} />}
                onClick={handleRefresh}
                className="opacity-70 hover:opacity-100"
              />
            </Tooltip>
            <Tooltip
              title={
                !permissions?.lists?.write ? t`You don't have write permission for lists` : undefined
              }
            >
              <div>
                <CreateListDrawer
                  workspaceId={workspaceId}
                  categories={categorySuggestions}
                  tagSuggestions={tagOptions}
                  buttonProps={{
                    disabled: !permissions?.lists?.write
                  }}
                />
              </div>
            </Tooltip>
          </Space>
        )}
      </div>

      {(hasLists || hasActiveFilter) && (
        <div className="mb-4 flex flex-wrap items-center gap-2">
          <Input.Search
            allowClear
            placeholder={t`Search lists`}
            value={searchInput}
            onChange={(e) => handleSearchChange(e.target.value)}
            style={{ width: '100%', maxWidth: 220 }}
            data-testid="lists-search"
          />
          <Select
            allowClear
            placeholder={t`Category`}
            value={categoryFilter || undefined}
            onChange={(value?: string) => setUrlSearch({ category: value || undefined })}
            options={categoryOptions}
            style={{ minWidth: 160 }}
            data-testid="lists-category-filter"
          />
          <Select
            mode="multiple"
            allowClear
            placeholder={t`Tags`}
            value={tagsFilter}
            onChange={(value: string[]) =>
              setUrlSearch({ tags: value.length > 0 ? value : undefined })
            }
            options={tagOptions.map((tag) => ({ value: tag, label: tag }))}
            style={{ minWidth: 140 }}
            data-testid="lists-tags-filter"
          />
          <Select
            allowClear
            placeholder={t`Visibility`}
            value={visibilityFilter}
            onChange={(value?: 'public' | 'private') =>
              setUrlSearch({ visibility: value || undefined })
            }
            options={[
              { value: 'public', label: t`Public` },
              { value: 'private', label: t`Private` }
            ]}
            style={{ minWidth: 120 }}
            data-testid="lists-visibility-filter"
          />
        </div>
      )}

      {isLoading ? (
        <Row gutter={[16, 16]}>
          {[1, 2, 3].map((key) => (
            <Col xs={24} sm={12} lg={8} key={key}>
              <Card loading variant="outlined" />
            </Col>
          ))}
        </Row>
      ) : filteredLists.length > 0 ? (
        <Space orientation="vertical" size="large">
          {filteredLists.map((list: List) => (
            <Card
              title={
                <div className="flex items-center justify-between">
                  <div>
                    <Text strong>{list.name}</Text>
                    {(list.category || (list.tags || []).length > 0) && (
                      <div className="flex flex-wrap items-center gap-1 text-xs font-normal text-gray-500">
                        {list.category && <span>{list.category}</span>}
                        {(list.tags || []).map((tag) => (
                          <Tag key={tag} className="!mr-0">
                            {tag}
                          </Tag>
                        ))}
                      </div>
                    )}
                  </div>
                </div>
              }
              extra={
                <Space>
                  <Tooltip
                    title={
                      !permissions?.lists?.write
                        ? t`You don't have write permission for lists`
                        : t`Delete List`
                    }
                  >
                    <Button
                      type="text"
                      size="small"
                      onClick={() => openDeleteModal(list)}
                      disabled={!permissions?.lists?.write}
                    >
                      <FontAwesomeIcon icon={faTrashCan} style={{ opacity: 0.7 }} />
                    </Button>
                  </Tooltip>
                  <Tooltip
                    title={
                      !permissions?.lists?.write
                        ? t`You don't have write permission for lists`
                        : t`Edit List`
                    }
                  >
                    <div>
                      <CreateListDrawer
                        workspaceId={workspaceId}
                        list={list}
                        categories={categorySuggestions}
                        tagSuggestions={tagOptions}
                        buttonProps={{
                          type: 'text',
                          size: 'small',
                          buttonContent: (
                            <FontAwesomeIcon icon={faPenToSquare} style={{ opacity: 0.7 }} />
                          ),
                          disabled: !permissions?.lists?.write
                        }}
                      />
                    </div>
                  </Tooltip>
                  <Tooltip
                    title={
                      !permissions?.lists?.write
                        ? t`You don't have write permission for lists`
                        : undefined
                    }
                  >
                    <div>
                      <ImportContactsToListButton
                        list={list}
                        workspaceId={workspaceId}
                        lists={data?.lists ?? []}
                        disabled={!permissions?.lists?.write}
                      />
                    </div>
                  </Tooltip>
                </Space>
              }
              key={list.id}
            >
              <ListStats workspaceId={workspaceId} listId={list.id} />

              <Divider />

              <Descriptions size="small" column={2}>
                <Descriptions.Item label={t`ID`}>{list.id}</Descriptions.Item>

                <Descriptions.Item label={t`Description`}>{list.description}</Descriptions.Item>
                <Descriptions.Item label={t`Visibility`}>
                  {list.is_public ? (
                    <Tag variant="filled" color="green">
                      {t`Public`}
                    </Tag>
                  ) : (
                    <Tag variant="filled" color="volcano">
                      {t`Private`}
                    </Tag>
                  )}
                </Descriptions.Item>

                {/* Double Opt-in Template */}
                <Descriptions.Item label={t`Double Opt-in Template`}>
                  {list.double_optin_template ? (
                    <Space>
                      <Check size={16} className="text-green-500 mt-1" />
                      <TemplatePreviewButton
                        templateRef={list.double_optin_template}
                        workspace={workspace}
                      />
                    </Space>
                  ) : (
                    <X size={16} className="text-slate-500 mt-1" />
                  )}
                </Descriptions.Item>
              </Descriptions>
            </Card>
          ))}
        </Space>
      ) : hasActiveFilter ? (
        <FilteredEmpty
          title={t`No lists match these filters`}
          onClear={() =>
            setUrlSearch({
              q: undefined,
              category: undefined,
              tags: undefined,
              visibility: undefined
            })
          }
        />
      ) : (
        <div className="text-center py-12">
          <Title level={4} type="secondary">
            {t`No lists found`}
          </Title>
          <Paragraph type="secondary">{t`Create your first list to get started`}</Paragraph>
          <div className="mt-4">
            <CreateListDrawer
              workspaceId={workspaceId}
              categories={categorySuggestions}
              tagSuggestions={tagOptions}
              buttonProps={{ size: 'large' }}
            />
          </div>
        </div>
      )}

      <Modal
        title={t`Delete List`}
        open={deleteModalVisible}
        onCancel={closeDeleteModal}
        footer={[
          <Button key="cancel" onClick={closeDeleteModal}>
            {t`Cancel`}
          </Button>,
          <Button
            key="delete"
            type="primary"
            danger
            loading={isDeleting}
            disabled={confirmationInput !== (listToDelete?.id || '')}
            onClick={handleDelete}
          >
            {t`Delete`}
          </Button>
        ]}
      >
        {listToDelete && (
          <>
            <p>{t`Are you sure you want to delete the list "${listToDelete.name}"?`}</p>
            <p>
              {t`This action cannot be undone. To confirm, please enter the list ID:`}{' '}
              <Text code>{listToDelete.id}</Text>
            </p>
            <Input
              placeholder={t`Enter list ID to confirm`}
              value={confirmationInput}
              onChange={(e) => setConfirmationInput(e.target.value)}
              status={confirmationInput && confirmationInput !== listToDelete.id ? 'error' : ''}
            />
            {confirmationInput && confirmationInput !== listToDelete.id && (
              <p className="text-red-500 mt-2">{t`ID doesn't match`}</p>
            )}
          </>
        )}
      </Modal>
    </div>
  )
}
