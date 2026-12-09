import { useMemo, useState } from 'react'
import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import { App, Button, Input, Popconfirm, Space, Table, Tag, Tooltip } from 'antd'
import { useLingui } from '@lingui/react/macro'
import type { ColumnsType } from 'antd/es/table'
import { useWorkspacePermissions } from '../../contexts/AuthContext'
import { ApiError } from '../../services/api/errors'
import {
  listSuppressed,
  reenableSuppressed,
  type SuppressedContact
} from '../../services/api/deliverability'

// The tabs the backend's status filter selects: the suppressed rows are the
// bounces and the complaints together, the unsubscribed ones their own tab.
const PAGE_SIZE = 20

interface SuppressedTableProps {
  workspaceId: string
  /** "suppressed" lists bounced and complained rows; "unsubscribed" its own. */
  status: 'suppressed' | 'unsubscribed'
}

/**
 * The page of contact-list rows a delivery outcome took out of the sending
 * audience, with the reason the message recorded and a search over addresses.
 */
export function SuppressedTable({ workspaceId, status }: SuppressedTableProps) {
  const { t } = useLingui()
  const { message } = App.useApp()
  const queryClient = useQueryClient()
  const { permissions } = useWorkspacePermissions(workspaceId)
  const [enteredSearch, setEnteredSearch] = useState('')
  const [reEnabling, setReEnabling] = useState<string | null>(null)

  // Re-enabling changes a contact's subscription on a list, which the endpoint
  // gates on lists write and contacts write together. Until the permissions have
  // loaded (null) nobody has them, so the button never flashes up for a 403.
  const canReEnable = Boolean(permissions?.lists?.write && permissions?.contacts?.write)

  // The cursor lives inside the infinite query, whose key holds the tab and the
  // search: a new tab or search is a different query that starts at its first
  // page, so no request can go out carrying the cursor of the one before it.
  const { data, isLoading, hasNextPage, fetchNextPage, isFetchingNextPage } = useInfiniteQuery({
    queryKey: ['suppressed-contacts', workspaceId, status, enteredSearch],
    queryFn: ({ pageParam }) =>
      listSuppressed(workspaceId, {
        status,
        search: enteredSearch,
        cursor: pageParam,
        limit: PAGE_SIZE
      }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (lastPage) =>
      lastPage.has_more && lastPage.next_cursor ? lastPage.next_cursor : undefined,
    staleTime: 5000,
    refetchOnWindowFocus: false
  })

  const allContacts = useMemo(
    () => data?.pages.flatMap((page) => page.contacts ?? []) ?? [],
    [data]
  )

  const handleReEnable = async (contact: SuppressedContact) => {
    setReEnabling(contact.email + ':' + contact.list_id)
    try {
      const result = await reenableSuppressed(workspaceId, contact.email, contact.list_id)
      // A double opt-in that never confirmed goes back to pending, not to subscribed
      message.success(
        result?.status === 'pending'
          ? t`Contact re-enabled as pending: they still have to confirm their subscription`
          : t`Contact re-enabled`
      )
      queryClient.invalidateQueries({ queryKey: ['suppressed-contacts', workspaceId] })
    } catch (error) {
      // A 409 is the server declining on purpose (the contact is no longer bounced, or
      // may have unsubscribed before the bounce); its message says which, so show it.
      if (error instanceof ApiError && error.status === 409 && error.message) {
        message.error(error.message)
      } else {
        message.error(t`Failed to re-enable the contact`)
      }
    } finally {
      setReEnabling(null)
    }
  }

  const columns: ColumnsType<SuppressedContact> = [
    {
      title: t`Email`,
      dataIndex: 'email',
      key: 'email',
      ellipsis: true
    },
    {
      title: t`List`,
      dataIndex: 'list_name',
      key: 'list',
      ellipsis: true,
      render: (name: string | undefined, record) => name || record.list_id
    },
    {
      title: t`Status`,
      dataIndex: 'status',
      key: 'status',
      width: 130,
      render: (status: string) => {
        const label =
          status === 'bounced'
            ? t`Bounced`
            : status === 'complained'
              ? t`Complained`
              : status === 'unsubscribed'
                ? t`Unsubscribed`
                : status
        return (
          <Tag color={status === 'bounced' ? 'red' : status === 'complained' ? 'volcano' : 'default'}>
            {label}
          </Tag>
        )
      }
    },
    {
      title: t`Reason`,
      dataIndex: 'reason',
      key: 'reason',
      ellipsis: true,
      render: (reason: string | undefined) => reason || '—'
    },
    {
      title: t`Date`,
      dataIndex: 'date',
      key: 'date',
      width: 180,
      render: (date: string | undefined) =>
        date ? new Date(date).toLocaleString() : '—'
    },
    {
      title: t`Actions`,
      key: 'actions',
      width: 120,
      render: (_, record) =>
        // Only a hard bounce can be re-enabled by hand: a complaint is the
        // recipient's own verdict and an unsubscribe their own choice, so those
        // rows get no button at all rather than a disabled one. Neither does a
        // user who may not change list subscriptions.
        record.status === 'bounced' && canReEnable ? (
          <Popconfirm
            title={t`Re-enable this contact?`}
            description={t`They will receive emails on this list again.`}
            okText={t`Re-enable`}
            cancelText={t`Cancel`}
            onConfirm={() => handleReEnable(record)}
          >
            <Button
              size="small"
              loading={reEnabling === record.email + ':' + record.list_id}
              data-testid={`re-enable-${record.email}`}
            >
              {t`Re-enable`}
            </Button>
          </Popconfirm>
        ) : (
          <Tooltip
            title={
              record.status === 'bounced'
                ? t`Re-enabling needs write access to lists and contacts`
                : t`Only hard bounces can be re-enabled`
            }
          >
            <span data-testid={`no-re-enable-${record.email}`}>—</span>
          </Tooltip>
        )
    }
  ]

  return (
    <div>
      <Space style={{ marginBottom: 16 }}>
        <Input.Search
          placeholder={t`Search by email`}
          allowClear
          onSearch={(value) => setEnteredSearch(value.trim())}
          style={{ width: 300 }}
        />
      </Space>
      <Table<SuppressedContact>
        rowKey={(record) => record.email + ':' + record.list_id}
        columns={columns}
        dataSource={allContacts}
        loading={isLoading}
        pagination={false}
        size="small"
      />
      {hasNextPage && (
        <Button
          style={{ marginTop: 12 }}
          onClick={() => fetchNextPage()}
          loading={isFetchingNextPage}
          block
        >
          {t`Load more`}
        </Button>
      )}
    </div>
  )
}
