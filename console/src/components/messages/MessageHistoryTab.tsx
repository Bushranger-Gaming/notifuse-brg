import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useLingui } from '@lingui/react/macro'
import { Typography, Space, Button, Select, Input, Popover, Tooltip, Radio } from 'antd'
import { listMessages, MessageHistory } from '../../services/api/messages_history'
import { useAuth } from '../../contexts/AuthContext'
import React, { useState, useMemo, useEffect } from 'react'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import {
  faCircleCheck,
  faCircleXmark,
  faEye,
  faHandPointer,
  faPaperPlane
} from '@fortawesome/free-regular-svg-icons'
import {
  faTriangleExclamation,
  faBan,
  faArrowRightFromBracket
} from '@fortawesome/free-solid-svg-icons'
import { MessageHistoryTable } from './MessageHistoryTable'
import { useMessageNames } from './useMessageNames'

const { Title, Text } = Typography

// _v2: the defaults changed (id/metadata now hidden, sender added), and a stored map from
// the old defaults would mask that for every existing user. The old key is simply not read.
const STORAGE_KEY = 'message_columns_visibility_v2'

const DEFAULT_VISIBLE_COLUMNS = {
  id: false,
  external_id: false,
  contact_email: true,
  sender: true,
  integration: false,
  template_id: true,
  broadcast_id: true,
  list_id: true,
  events: true,
  metadata: false,
  created_at: true
}

// Simple filter field type
interface FilterOption {
  key: string
  label: React.ReactNode
  options?: { value: string; label: string }[]
  /** A long list of names: the choice is searched by typing. */
  searchable?: boolean
  /** The names could not be loaded. */
  failed?: boolean
  placeholder?: string
}

// Filter keys for URL parsing (defined outside component)
const filterKeys = [
  'is_sent',
  'is_delivered',
  'is_skipped',
  'is_refused',
  'is_opened',
  'is_clicked',
  'is_bounced',
  'is_complained',
  'is_unsubscribed',
  'channel',
  'contact_email',
  'id',
  'external_id',
  'list_id',
  'template_id',
  'broadcast_id',
  'automation_id'
]

// Simple filter interface
interface Filter {
  field: string
  value: string
  label: string
}

interface MessageHistoryTabProps {
  workspaceId: string
}

export const MessageHistoryTab: React.FC<MessageHistoryTabProps> = ({ workspaceId }) => {
  const { t } = useLingui()
  const { workspaces } = useAuth()
  const [currentCursor, setCurrentCursor] = useState<string | undefined>(undefined)
  const [allMessages, setAllMessages] = useState<MessageHistory[]>([])
  const [isLoadingMore, setIsLoadingMore] = useState(false)
  const queryClient = useQueryClient()

  // State for filters
  const [activeFilters, setActiveFilters] = useState<Filter[]>([])
  const [openPopovers, setOpenPopovers] = useState<Record<string, boolean>>({})
  const [tempFilterValues, setTempFilterValues] = useState<Record<string, string>>({})

  // State for column visibility
  const [visibleColumns, setVisibleColumns] =
    useState<Record<string, boolean>>(DEFAULT_VISIBLE_COLUMNS)

  // Define status filter fields (first line)
  const statusFilterOptions: FilterOption[] = useMemo(
    () => [
      {
        key: 'is_sent',
        label: (
          <Tooltip title={t`Sent`}>
            <FontAwesomeIcon className="!mr-1 opacity-70 text-blue-500" icon={faPaperPlane} />{' '}
            {t`Sent`}
          </Tooltip>
        ),
        options: [
          { value: 'true', label: t`Yes` },
          { value: 'false', label: t`No` }
        ]
      },
      {
        key: 'is_delivered',
        label: (
          <Tooltip title={t`Delivered`}>
            <FontAwesomeIcon className="!mr-1 opacity-70 text-green-500" icon={faCircleCheck} />{' '}
            {t`Delivered`}
          </Tooltip>
        ),
        options: [
          { value: 'true', label: t`Yes` },
          { value: 'false', label: t`No` }
        ]
      },
      {
        key: 'is_skipped',
        label: (
          <Tooltip title={t`We stopped it before sending`}>
            <FontAwesomeIcon className="!mr-1 opacity-70 text-gray-500" icon={faBan} /> {t`Not sent`}
          </Tooltip>
        ),
        options: [
          { value: 'true', label: t`Yes` },
          { value: 'false', label: t`No` }
        ]
      },
      {
        key: 'is_refused',
        label: (
          <Tooltip title={t`The provider didn't take it`}>
            <FontAwesomeIcon className="!mr-1 opacity-70 text-red-500" icon={faCircleXmark} />{' '}
            {t`Not delivered to the provider`}
          </Tooltip>
        ),
        options: [
          { value: 'true', label: t`Yes` },
          { value: 'false', label: t`No` }
        ]
      },
      {
        key: 'is_opened',
        label: (
          <Tooltip title={t`Opened`}>
            <FontAwesomeIcon className="!mr-1 opacity-70 text-purple-500" icon={faEye} />{' '}
            {t`Opened`}
          </Tooltip>
        ),
        options: [
          { value: 'true', label: t`Yes` },
          { value: 'false', label: t`No` }
        ]
      },
      {
        key: 'is_clicked',
        label: (
          <Tooltip title={t`Clicked`}>
            <FontAwesomeIcon className="!mr-1 opacity-70 text-blue-500" icon={faHandPointer} />{' '}
            {t`Clicked`}
          </Tooltip>
        ),
        options: [
          { value: 'true', label: t`Yes` },
          { value: 'false', label: t`No` }
        ]
      },
      {
        key: 'is_bounced',
        label: (
          <Tooltip title={t`Bounced`}>
            <FontAwesomeIcon
              className="!mr-1 opacity-70 text-orange-500"
              icon={faTriangleExclamation}
            />{' '}
            {t`Bounced`}
          </Tooltip>
        ),
        options: [
          { value: 'true', label: t`Yes` },
          { value: 'false', label: t`No` }
        ]
      },
      {
        key: 'is_complained',
        label: (
          <Tooltip title={t`Complained`}>
            <FontAwesomeIcon className="!mr-1 opacity-70 text-red-500" icon={faBan} />{' '}
            {t`Complained`}
          </Tooltip>
        ),
        options: [
          { value: 'true', label: t`Yes` },
          { value: 'false', label: t`No` }
        ]
      },
      {
        key: 'is_unsubscribed',
        label: (
          <Tooltip title={t`Unsubscribed`}>
            <FontAwesomeIcon
              className="!mr-1 opacity-70 text-red-500"
              icon={faArrowRightFromBracket}
            />{' '}
            {t`Unsubscribed`}
          </Tooltip>
        ),
        options: [
          { value: 'true', label: t`Yes` },
          { value: 'false', label: t`No` }
        ]
      }
    ],
    [t]
  )

  // A message holds ids; a person looks for names
  const names = useMessageNames(workspaceId, {
    automations: true,
    broadcasts: true,
    lists: true,
    templates: true
  })
  const choicesOf = (items: Iterable<[string, string]> | undefined) =>
    [...(items ?? [])]
      .map(([value, label]) => ({ value, label }))
      .sort((a, b) => a.label.localeCompare(b.label))

  // Define other filter fields (second line)
  const otherFilterOptions: FilterOption[] = useMemo(
    () => [
      {
        key: 'channel',
        label: t`Channel`,
        options: [
          { value: 'email', label: t`Email` },
          { value: 'sms', label: t`SMS` },
          { value: 'push', label: t`Push` }
        ]
      },
      { key: 'contact_email', label: t`Contact Email` },
      { key: 'id', label: t`Message ID` },
      { key: 'external_id', label: t`External ID` },
      {
        key: 'list_id',
        label: t`List`,
        placeholder: t`Search by name`,
        searchable: true,
        failed: names.failed.lists,
        options: choicesOf([...names.lists].map(([id, list]) => [id, list.name]))
      },
      {
        key: 'template_id',
        label: t`Template`,
        placeholder: t`Search by name`,
        searchable: true,
        failed: names.failed.templates,
        options: choicesOf(names.templates)
      },
      {
        key: 'automation_id',
        label: t`Flow`,
        placeholder: t`Search by name`,
        searchable: true,
        failed: names.failed.automations,
        options: choicesOf(names.automations)
      },
      {
        key: 'broadcast_id',
        label: t`Broadcast`,
        placeholder: t`Search by name`,
        searchable: true,
        failed: names.failed.broadcasts,
        options: choicesOf([...names.broadcasts].map(([id, broadcast]) => [id, broadcast.name]))
      }
    ],
    [t, names]
  )

  // Combined filter options for lookups
  const filterOptions: FilterOption[] = useMemo(
    () => [...statusFilterOptions, ...otherFilterOptions],
    [statusFilterOptions, otherFilterOptions]
  )

  // Create API filters from active filters
  const apiFilters = useMemo(() => {
    return activeFilters.reduce(
      (filters, filter) => {
        const { field, value } = filter

        if (field === 'is_sent') {
          // The server writes sent_at on every message; "Sent" is said of those a provider took.
          filters['is_failed'] = value !== 'true'
        } else if (field === 'is_delivered') {
          filters[field] = value === 'true'
        } else if (field === 'is_skipped') {
          filters[field] = value === 'true'
        } else if (field === 'is_refused') {
          filters[field] = value === 'true'
        } else if (field === 'is_opened') {
          filters[field] = value === 'true'
        } else if (field === 'is_clicked') {
          filters[field] = value === 'true'
        } else if (field === 'is_bounced') {
          filters[field] = value === 'true'
        } else if (field === 'is_complained') {
          filters[field] = value === 'true'
        } else if (field === 'is_unsubscribed') {
          filters[field] = value === 'true'
        } else {
          filters[field] = value
        }

        return filters
      },
      {} as Record<string, string | boolean>
    )
  }, [activeFilters])

  // Find the current workspace from the workspaces array
  const currentWorkspace = workspaces.find((workspace) => workspace.id === workspaceId)

  // Load saved column visibility from localStorage on mount
  useEffect(() => {
    const savedState = localStorage.getItem(STORAGE_KEY)
    if (savedState) {
      const parsedState = JSON.parse(savedState)
      // Merge with defaults to ensure all fields exist
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setVisibleColumns({
        ...DEFAULT_VISIBLE_COLUMNS,
        ...parsedState
      })
    }
  }, [])

  // Handle column visibility change
  const handleColumnVisibilityChange = (key: string, visible: boolean) => {
    setVisibleColumns((prev) => {
      const newState = { ...prev, [key]: visible }
      // Save to localStorage
      localStorage.setItem(STORAGE_KEY, JSON.stringify(newState))
      return newState
    })
  }

  // Load initial filters from URL on mount
  useEffect(() => {
    const searchParams = new URLSearchParams(window.location.search)
    const initialFilters: Filter[] = []

    filterKeys.forEach((key) => {
      const value = searchParams.get(key)
      if (value) {
        initialFilters.push({
          field: key,
          value,
          label: '' // Convert ReactNode to string
        })
      }
    })

    // The dashboard's link, and one saved before the two kinds were told apart: every email not sent.
    const failed = searchParams.get('is_failed')
    if (failed && !searchParams.get('is_sent')) {
      initialFilters.push({ field: 'is_sent', value: failed === 'true' ? 'false' : 'true', label: '' })
    }

    if (initialFilters.length > 0) {
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setActiveFilters(initialFilters)
    }
  }, [])

  // Update URL when filters change
  React.useEffect(() => {
    const searchParams = new URLSearchParams()

    activeFilters.forEach((filter) => {
      searchParams.set(filter.field, filter.value)
    })

    const newUrl =
      window.location.pathname + (searchParams.toString() ? `?${searchParams.toString()}` : '')

    window.history.pushState({ path: newUrl }, '', newUrl)
  }, [activeFilters])

  // Fetch message history
  const {
    data: messagesData,
    isLoading,
    error
  } = useQuery({
    queryKey: ['messages-history', workspaceId, apiFilters, currentCursor],
    queryFn: async () => {
      return listMessages(workspaceId, {
        ...apiFilters,
        limit: 20,
        cursor: currentCursor
      })
    },
    staleTime: 5000,
    refetchOnWindowFocus: false
  })

  // Reset the cursor and accumulated messages when filters change
  React.useEffect(() => {
    setAllMessages([])
    setCurrentCursor(undefined)
    queryClient.resetQueries({ queryKey: ['messages-history', workspaceId] })
  }, [apiFilters, workspaceId, queryClient])

  // Update allMessages when data changes
  React.useEffect(() => {
    // If data is still loading or not available, don't update
    if (isLoading || !messagesData) return

    if (messagesData.messages) {
      if (!currentCursor) {
        // Initial load or filter change - replace all messages
        setAllMessages(messagesData.messages)
      } else if (messagesData.messages.length > 0) {
        // If we have a cursor and new messages, append them
        setAllMessages((prev) => [...prev, ...messagesData.messages])
      }
    }

    // Reset loading more flag
    setIsLoadingMore(false)
  }, [messagesData, currentCursor, isLoading])

  // Load more messages
  const handleLoadMore = () => {
    if (messagesData?.next_cursor) {
      setIsLoadingMore(true)
      setCurrentCursor(messagesData.next_cursor)
    }
  }

  // Handle applying a filter
  const applyFilter = (field: string, value: string) => {
    // Remove any existing filter for this field
    const updatedFilters = activeFilters.filter((f) => f.field !== field)

    // Add the new filter if it has a value
    if (value) {
      const filterOption = filterOptions.find((option) => option.key === field)
      if (filterOption) {
        updatedFilters.push({
          field,
          value,
          label: ''
        })
      }
    }

    setActiveFilters(updatedFilters)
    setOpenPopovers({ ...openPopovers, [field]: false })
  }

  // Handle clearing a filter
  const clearFilter = (field: string) => {
    setActiveFilters(activeFilters.filter((f) => f.field !== field))
    setTempFilterValues({ ...tempFilterValues, [field]: '' })
    setOpenPopovers({ ...openPopovers, [field]: false })
  }

  // Clear all filters
  const clearAllFilters = () => {
    setActiveFilters([])
    setTempFilterValues({})
    // Clear URL params
    window.history.pushState({ path: window.location.pathname }, '', window.location.pathname)
  }

  // Render filter buttons for a specific filter group
  const renderFilterGroup = (options: FilterOption[]) => {
    return options.map((option) => {
      const isActive = activeFilters.some((f) => f.field === option.key)
      const activeFilter = activeFilters.find((f) => f.field === option.key)

      return (
        <Popover
          key={option.key}
          trigger="click"
          placement="bottom"
          open={openPopovers[option.key]}
          onOpenChange={(visible) => {
            // Initialize temp value when opening
            if (visible && activeFilter) {
              setTempFilterValues({
                ...tempFilterValues,
                [option.key]: activeFilter.value
              })
            }
            setOpenPopovers({ ...openPopovers, [option.key]: visible })
          }}
          content={
            <div style={{ width: option.searchable ? 280 : 200 }}>
              {option.options ? (
                // Check if this is a boolean field (has only Yes/No options)
                option.options.length === 2 &&
                option.options.every((opt) => opt.value === 'true' || opt.value === 'false') ? (
                  <Radio.Group
                    style={{ width: '100%', marginBottom: 8 }}
                    value={tempFilterValues[option.key] || undefined}
                    onChange={(e) =>
                      setTempFilterValues({
                        ...tempFilterValues,
                        [option.key]: e.target.value
                      })
                    }
                  >
                    <div className="flex flex-col gap-1">
                      {option.options.map((opt) => (
                        <Radio key={opt.value} value={opt.value}>
                          {opt.label}
                        </Radio>
                      ))}
                    </div>
                  </Radio.Group>
                ) : (
                  <Select
                    style={{ width: '100%', marginBottom: 8 }}
                    aria-label={typeof option.label === 'string' ? option.label : undefined}
                    placeholder={option.placeholder ?? t`Select ${option.label}`}
                    showSearch={option.searchable ? { optionFilterProp: 'label' } : false}
                    notFoundContent={option.failed ? t`The names could not be loaded. Try again later.` : t`Nothing found`}
                    value={tempFilterValues[option.key] || undefined}
                    onChange={(value) =>
                      setTempFilterValues({
                        ...tempFilterValues,
                        [option.key]: value
                      })
                    }
                    options={option.options}
                    allowClear
                  />
                )
              ) : (
                <Input
                  placeholder={t`Enter ${option.label}`}
                  value={tempFilterValues[option.key] || ''}
                  onChange={(e) =>
                    setTempFilterValues({
                      ...tempFilterValues,
                      [option.key]: e.target.value
                    })
                  }
                  style={{ marginBottom: 8 }}
                />
              )}

              <div className="flex gap-2">
                <Button
                  type="primary"
                  size="small"
                  style={{ flex: 1 }}
                  onClick={() => applyFilter(option.key, tempFilterValues[option.key] || '')}
                >
                  {t`Apply`}
                </Button>

                {isActive && (
                  <Button danger size="small" onClick={() => clearFilter(option.key)}>
                    {t`Clear`}
                  </Button>
                )}
              </div>
            </div>
          }
        >
          <Button type={isActive ? 'primary' : 'default'} size="small">
            {isActive ? (
              <span>
                {option.label}:{' '}
                {option.options?.find((choice) => choice.value === activeFilter!.value)?.label ?? activeFilter!.value}
              </span>
            ) : (
              option.label
            )}
          </Button>
        </Popover>
      )
    })
  }

  // Render filter buttons
  const renderFilterButtons = () => {
    return (
      <div className="flex flex-col gap-2">
        {/* First line: Status filters */}
        <div className="flex items-center gap-2">
          <span className="text-sm font-medium text-gray-600">{t`Status`}:</span>
          <Space wrap>{renderFilterGroup(statusFilterOptions)}</Space>
        </div>

        {/* Second line: Other filters */}
        <div className="flex items-center gap-2">
          <span className="text-sm font-medium text-gray-600">{t`Filters`}:</span>
          <Space wrap>
            {renderFilterGroup(otherFilterOptions)}
            {activeFilters.length > 0 && (
              <Button size="small" onClick={clearAllFilters}>
                {t`Clear All`}
              </Button>
            )}
          </Space>
        </div>
      </div>
    )
  }

  if (error) {
    return (
      <div>
        <Title level={4}>{t`Error loading data`}</Title>
        <Text type="danger">{(error as Error)?.message}</Text>
      </div>
    )
  }

  if (!currentWorkspace) {
    return <div>{t`Loading...`}</div>
  }

  return (
    <div>
      <div className="my-6">{renderFilterButtons()}</div>

      <MessageHistoryTable
        messages={allMessages}
        loading={isLoading}
        isLoadingMore={isLoadingMore}
        workspace={currentWorkspace}
        nextCursor={messagesData?.next_cursor}
        onLoadMore={handleLoadMore}
        show_email={true}
        onRefresh={() => {
          queryClient.resetQueries({ queryKey: ['messages-history', workspaceId, apiFilters] })
        }}
        bordered={true}
        size="middle"
        integrations={currentWorkspace.integrations}
        visibleColumns={visibleColumns}
        onColumnVisibilityChange={handleColumnVisibilityChange}
      />
    </div>
  )
}
