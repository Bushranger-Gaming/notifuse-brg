import { useMemo, useState } from 'react'
import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query'
import { App, Button, Input, Popconfirm, Space, Table, Tag, Tooltip } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { ColumnsType } from 'antd/es/table'
import { useWorkspacePermissions } from '../../contexts/AuthContext'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import {
  listSuppressedByAddress,
  reenableSuppressed,
  type SuppressedAddress,
  type SuppressedContact
} from '../../services/api/deliverability'
import { ErrorAlert } from '../common/ErrorAlert'
import { ReenableListsModal } from './ReenableListsModal'
import { bouncedLists, restorableLists } from './bouncedLists'
import { NO_DATA } from '../../lib/format'

// The tabs the backend's status filter selects: the suppressed rows are the
// bounces and the complaints together, the unsubscribed ones their own tab.
// A page is a number of addresses, each with all its lists.
const PAGE_SIZE = 20

interface SuppressedTableProps {
  workspaceId: string
  /** "suppressed" lists bounced and complained rows; "unsubscribed" its own. */
  status: 'suppressed' | 'unsubscribed'
}

// The dash of an action that is not offered, with the reason it is not: reachable from the
// keyboard, and named by the reason, so the information is not behind a mouse hover alone.
function NoReEnable({ reason, testId }: { reason: string; testId: string }) {
  return (
    <Tooltip title={reason}>
      <span tabIndex={0} aria-label={reason} className="text-gray-500" data-testid={testId}>
        {NO_DATA}
      </span>
    </Tooltip>
  )
}

/**
 * The addresses a delivery outcome took out of the sending audience, one row each
 * with the lists that did it (a hard bounce marks every list the address is on, so
 * listing each pair would show one player eight times), the most recent reason, and
 * a search over addresses. A row expands to its lists, each with its own status.
 */
export function SuppressedTable({ workspaceId, status }: SuppressedTableProps) {
  const { t } = useLingui()
  const timezone = useWorkspaceTimezone(workspaceId)
  const { message } = App.useApp()
  const queryClient = useQueryClient()
  const { permissions } = useWorkspacePermissions(workspaceId)
  const [enteredSearch, setEnteredSearch] = useState('')
  // The address whose lists are being picked, and the request in flight (an address
  // for the row-level action, address:list for one list of an expanded row)
  const [picking, setPicking] = useState<SuppressedAddress | null>(null)
  const [reEnabling, setReEnabling] = useState<string | null>(null)

  // Re-enabling changes a contact's subscription on a list, which the endpoint
  // gates on lists write and contacts write together. Until the permissions have
  // loaded (null) nobody has them, so the button never flashes up for a 403.
  const canReEnable = Boolean(permissions?.lists?.write && permissions?.contacts?.write)

  // The cursor lives inside the infinite query, whose key holds the tab and the
  // search: a new tab or search is a different query that starts at its first
  // page, so no request can go out carrying the cursor of the one before it.
  const {
    data,
    isLoading,
    isError,
    error,
    refetch,
    isRefetching,
    hasNextPage,
    fetchNextPage,
    isFetchingNextPage
  } = useInfiniteQuery({
    queryKey: ['suppressed-contacts', workspaceId, status, enteredSearch],
    queryFn: ({ pageParam }) =>
      listSuppressedByAddress(workspaceId, {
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

  const allAddresses = useMemo(
    () => data?.pages.flatMap((page) => page.addresses ?? []) ?? [],
    [data]
  )

  // Re-enables the address on the lists it was given and says what happened to them:
  // each list is judged on its own, so some can go through while another has changed
  // since this page loaded (a complaint, an unsubscribe) and is left as it is.
  const reenable = async (email: string, listIds: string[], busyKey: string) => {
    setReEnabling(busyKey)
    try {
      const outcome = await reenableSuppressed(workspaceId, email, listIds)
      const results = outcome?.results ?? []
      const reenabled = results.filter((result) => result.outcome === 'reenabled')
      const done = reenabled.length
      // A double opt-in that never confirmed comes back as pending, not as subscribed
      const pending = reenabled.filter((result) => result.status === 'pending').length
      if (done === listIds.length) {
        message.success(
          t`${plural(done, {
            one: 'Contact re-enabled on # list',
            other: 'Contact re-enabled on # lists'
          })}`
        )
      } else if (done > 0) {
        message.warning(
          t`Re-enabled on ${done} of ${listIds.length} lists. The others had changed in the meantime and were left as they are.`
        )
      } else {
        // Every list was declined. The server says why (no longer bounced, or no sign the
        // contact was subscribed before the bounce): show its words rather than a guess.
        const reason = results.find((result) => result.outcome === 'refused' && result.reason)?.reason
        message.error(
          reason ||
            t`Nothing was re-enabled. The lists may have changed in the meantime, and the table now shows their current state.`
        )
      }
      if (pending > 0) {
        message.info(
          t`${plural(pending, {
            one: '# list is back as pending: the contact still has to confirm their subscription',
            other: '# lists are back as pending: the contact still has to confirm their subscription'
          })}`
        )
      }
    } catch {
      // A server error (the request is answered 500), or no answer at all: nothing is claimed
      // about the lists, and the table below is reloaded to show where they stand
      message.error(t`Failed to re-enable the contact`)
    } finally {
      setPicking(null)
      setReEnabling(null)
      queryClient.invalidateQueries({ queryKey: ['suppressed-contacts', workspaceId] })
    }
  }

  const statusTag = (rowStatus: string) => {
    const label =
      rowStatus === 'bounced'
        ? t`Bounced`
        : rowStatus === 'complained'
          ? t`Complained`
          : rowStatus === 'unsubscribed'
            ? t`Unsubscribed`
            : rowStatus === 'mixed'
              ? t`Mixed`
              : rowStatus
    return (
      // A complaint is the worse news, so it takes the red; red and volcano were nearly one hue
      <Tag color={rowStatus === 'bounced' ? 'orange' : rowStatus === 'complained' ? 'red' : 'default'}>
        {label}
      </Tag>
    )
  }

  // One list of an address, in the expanded row. Only a hard bounce can be re-enabled
  // by hand: a complaint is the recipient's own verdict and an unsubscribe their own
  // choice, so those rows get no button at all rather than a disabled one. Neither
  // does a user who may not change list subscriptions.
  const listActions = (email: string, list: SuppressedContact) =>
    list.status === 'bounced' && canReEnable && list.restore_status ? (
      <Popconfirm
        title={t`Re-enable this contact?`}
        description={
          list.restore_status === 'pending'
            ? t`They go back to pending on this list until they confirm their subscription.`
            : t`They will receive emails on this list again.`
        }
        okText={t`Re-enable`}
        cancelText={t`Cancel`}
        onConfirm={() => reenable(email, [list.list_id], email + ':' + list.list_id)}
      >
        <Button
          size="small"
          loading={reEnabling === email + ':' + list.list_id}
          data-testid={`re-enable-list-${email}-${list.list_id}`}
        >
          {t`Re-enable`}
        </Button>
      </Popconfirm>
    ) : (
      <NoReEnable
        reason={
          list.status !== 'bounced'
            ? t`Only hard bounces can be re-enabled`
            : !canReEnable
              ? t`Re-enabling needs write access to lists and contacts`
              : t`Not re-enabled automatically: nothing shows this contact was subscribed before the bounce, so they may have unsubscribed.`
        }
        testId={`no-re-enable-list-${email}-${list.list_id}`}
      />
    )

  const listColumns = (email: string): ColumnsType<SuppressedContact> => [
    {
      title: t`List`,
      dataIndex: 'list_name',
      key: 'list',
      render: (name: string | undefined, record) => name || record.list_id
    },
    {
      title: t`Status`,
      dataIndex: 'status',
      key: 'status',
      width: 130,
      render: (rowStatus: string) => statusTag(rowStatus)
    },
    {
      title: t`Reason`,
      dataIndex: 'reason',
      key: 'reason',
      render: (reason: string | undefined) => reason || NO_DATA
    },
    {
      title: t`Date`,
      dataIndex: 'date',
      key: 'date',
      width: 180,
      render: (date: string | undefined) => (date ? formatInTimezone(date, timezone, 'YYYY-MM-DD HH:mm') : NO_DATA)
    },
    ...(status === 'suppressed'
      ? [
          {
            title: t`Actions`,
            key: 'actions',
            width: 120,
            render: (_: unknown, record: SuppressedContact) => listActions(email, record)
          }
        ]
      : [])
  ]

  const columns: ColumnsType<SuppressedAddress> = [
    {
      title: t`Email`,
      dataIndex: 'email',
      key: 'email',
      ellipsis: true
    },
    {
      title: t`Status`,
      dataIndex: 'status',
      key: 'status',
      width: 130,
      render: (rowStatus: string) => statusTag(rowStatus)
    },
    {
      title: t`Lists`,
      dataIndex: 'list_count',
      key: 'lists',
      width: 90,
      render: (count: number) => t`${plural(count, { one: '# list', other: '# lists' })}`
    },
    {
      title: t`Reason`,
      dataIndex: 'reason',
      key: 'reason',
      ellipsis: true,
      render: (reason: string | undefined) => reason || NO_DATA
    },
    {
      title: t`Date`,
      dataIndex: 'date',
      key: 'date',
      width: 180,
      render: (date: string | undefined) => (date ? formatInTimezone(date, timezone, 'YYYY-MM-DD HH:mm') : NO_DATA)
    },
    {
      title: t`Actions`,
      key: 'actions',
      width: 120,
      render: (_, record) => {
        const bounced = bouncedLists(record)
        // Re-enable acts on the address's bounced lists the server can bring back, so an
        // address with none (only complaints, or an unsubscribe, or bounces with no sign the
        // contact was ever subscribed) gets no button, nor a user who may not change list
        // subscriptions.
        return restorableLists(record).length > 0 && canReEnable ? (
          <Button
            size="small"
            loading={reEnabling === record.email}
            onClick={() => setPicking(record)}
            data-testid={`re-enable-${record.email}`}
          >
            {t`Re-enable`}
          </Button>
        ) : (
          <NoReEnable
            reason={
              bounced.length === 0
                ? t`Only hard bounces can be re-enabled`
                : !canReEnable
                  ? t`Re-enabling needs write access to lists and contacts`
                  : t`Not re-enabled automatically: nothing shows this contact was subscribed before the bounce, so they may have unsubscribed.`
            }
            testId={`no-re-enable-${record.email}`}
          />
        )
      }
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
      {/* A failed load is not "no one is suppressed": say so, and let the rows that
          did load stay (a later page can fail after the first one arrived). */}
      {isError && (
        <ErrorAlert
          className="mb-3"
          title={t`Could not load the contacts`}
          error={error}
          onRetry={() => void refetch()}
          retrying={isRefetching}
        />
      )}
      {(!isError || allAddresses.length > 0) && (
        <Table<SuppressedAddress>
          rowKey="email"
          columns={columns}
          dataSource={allAddresses}
          loading={isLoading}
          pagination={false}
          size="small"
          // On this page an empty table is the good outcome, and it says which one
          locale={{
            emptyText: enteredSearch
              ? t`No contacts match this search`
              : status === 'unsubscribed'
                ? t`No contacts have unsubscribed`
                : t`No contacts have bounced or complained`
          }}
          expandable={{
            expandedRowRender: (record) => (
              <Table<SuppressedContact>
                rowKey="list_id"
                columns={listColumns(record.email)}
                dataSource={record.lists ?? []}
                pagination={false}
                size="small"
              />
            ),
            rowExpandable: (record) => (record.lists ?? []).length > 0
          }}
        />
      )}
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
      {picking && (
        <ReenableListsModal
          key={picking.email}
          address={picking}
          confirming={reEnabling === picking.email}
          onCancel={() => setPicking(null)}
          onConfirm={(listIds) => reenable(picking.email, listIds, picking.email)}
        />
      )}
    </div>
  )
}
