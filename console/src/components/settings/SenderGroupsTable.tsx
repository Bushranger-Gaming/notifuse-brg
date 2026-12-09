import { useMemo } from 'react'
import { Table, Tag } from 'antd'
import { useLingui } from '@lingui/react/macro'
import type { Sender } from '../../services/api/types'
import { groupSenders, SenderGroup } from './senderGroups'

/** Shown in the two text columns where a group has no text for them. */
const EM_DASH = '\u2014'

interface SenderGroupsTableProps {
  senders: Sender[]
}

/**
 * The read view of an email integration's senders: one row for each set of senders that leave
 * through the same route and are used for the same thing, with the addresses as wrapping chips,
 * so that a long list of senders stays a handful of rows. Adding, editing, deleting and choosing
 * the default sender stay in the integration's edit drawer.
 */
export function SenderGroupsTable({ senders }: SenderGroupsTableProps) {
  const { t } = useLingui()
  const groups = useMemo(() => groupSenders(senders), [senders])

  // Memoized with the groups: the integrations page re-renders for unrelated state, and a new
  // columns array every time makes antd reconcile every cell again.
  const columns = useMemo(
    () => [
      {
        title: t`Sender`,
        key: 'senders',
        width: '50%',
        render: (_: unknown, group: SenderGroup) => (
          <div className="flex flex-wrap gap-1" data-testid="sender-group-addresses">
            {group.senders.map((sender, index) => {
              const label = `${sender.name} <${sender.email}>`
              return (
                <Tag
                  key={sender.id || index}
                  variant="filled"
                  title={label}
                  className="!m-0"
                  style={{ whiteSpace: 'normal', overflowWrap: 'anywhere', maxWidth: '100%' }}
                >
                  {label}
                  {sender.is_default && (
                    <span className="ml-1 font-semibold text-blue-600">{t`Default`}</span>
                  )}
                </Tag>
              )
            })}
          </div>
        )
      },
      {
        title: t`Leaves through`,
        key: 'route',
        width: '25%',
        render: (_: unknown, group: SenderGroup) => (
          <span className="break-words">{group.route || EM_DASH}</span>
        )
      },
      {
        title: t`Used for`,
        key: 'purpose',
        width: '25%',
        render: (_: unknown, group: SenderGroup) => (
          <span className="break-words">{group.purpose || EM_DASH}</span>
        )
      }
    ],
    [t]
  )

  return (
    <div data-testid="sender-groups">
      <Table
        dataSource={groups}
        columns={columns}
        size="small"
        pagination={false}
        tableLayout="fixed"
        rowKey={(group) => JSON.stringify([group.route, group.purpose])}
      />
    </div>
  )
}
