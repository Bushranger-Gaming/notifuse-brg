import { useEffect, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { App, Button, Input, Popconfirm, Space, Table, Tag, Tooltip } from 'antd'
import { useLingui } from '@lingui/react/macro'
import type { ColumnsType } from 'antd/es/table'
import {
  listSuppressed,
  type SuppressedContact
} from '../../services/api/deliverability'
import { contactListApi } from '../../services/api/contact_list'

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
  const [enteredSearch, setEnteredSearch] = useState('')
  const [cursor, setCursor] = useState<string | undefined>(undefined)
  const [allContacts, setAllContacts] = useState<SuppressedContact[]>([])
  const [reEnabling, setReEnabling] = useState<string | null>(null)

  const { data, isLoading } = useQuery({
    queryKey: ['suppressed-contacts', workspaceId, status, enteredSearch, cursor],
    queryFn: () =>
      listSuppressed(workspaceId, { status, search: enteredSearch, cursor, limit: PAGE_SIZE }),
    staleTime: 5000,
    refetchOnWindowFocus: false
  })

  // A new search or tab starts from the first page again.
  useEffect(() => {
    setAllContacts([])
    setCursor(undefined)
  }, [workspaceId, status, enteredSearch])

  useEffect(() => {
    if (!data?.contacts) return
    if (!cursor) {
      setAllContacts(data.contacts)
    } else if (data.contacts.length > 0) {
      setAllContacts((prev) => [...prev, ...data.contacts])
    }
  }, [data, cursor])

  const handleReEnable = async (contact: SuppressedContact) => {
    setReEnabling(contact.email + ':' + contact.list_id)
    try {
      const response = await contactListApi.updateStatus({
        workspace_id: workspaceId,
        email: contact.email,
        list_id: contact.list_id,
        status: 'active'
      })
      if (response.found === false) {
        message.warning(t`The contact is no longer on this list`)
      } else {
        message.success(t`Contact re-enabled`)
      }
      setAllContacts([])
      setCursor(undefined)
      queryClient.invalidateQueries({ queryKey: ['suppressed-contacts', workspaceId] })
    } catch {
      message.error(t`Failed to re-enable the contact`)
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
      render: (status: string) => (
        <Tag color={status === 'bounced' ? 'red' : status === 'complained' ? 'volcano' : 'default'}>
          {status}
        </Tag>
      )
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
        // rows get no button at all rather than a disabled one.
        record.status === 'bounced' ? (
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
          <Tooltip title={t`Only hard bounces can be re-enabled`}>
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
      {data?.has_more && data.next_cursor && (
        <Button
          style={{ marginTop: 12 }}
          onClick={() => setCursor(data.next_cursor)}
          block
        >
          {t`Load more`}
        </Button>
      )}
    </div>
  )
}
