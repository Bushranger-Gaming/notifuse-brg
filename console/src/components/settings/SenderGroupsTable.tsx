import { useMemo } from 'react'
import { Table, Tag } from 'antd'
import { useLingui } from '@lingui/react/macro'
import type { Sender } from '../../services/api/types'
import { groupSenders, SenderGroup } from './senderGroups'
import { useSenderDomains } from '../../hooks/useSenderDomains'
import { SenderDomainOfEmail } from '../../utils/senderDomain'
import { SenderDomainStateTag, SenderHoldButton } from './SenderDomainStateControls'
import type { SenderDomainView } from '../../services/api/senderDomains'

/** Shown in the two text columns where a group has no text for them. */
const EM_DASH = '\u2014'

interface SenderGroupsTableProps {
  senders: Sender[]
  /**
   * The workspace of the integration. When given (with the right to hold), each sender's
   * domain state is shown beside it, with a Hold/Release button of its own; when not,
   * the table is the read view it always was.
   */
  workspaceId?: string
  /** Owners and members with broadcasts:write may hold; everyone else only reads. */
  canManage?: boolean
}

/**
 * The read view of an email integration's senders: one row for each set of senders that leave
 * through the same route and are used for the same thing, with the addresses as wrapping chips,
 * so that a long list of senders stays a handful of rows. Adding, editing, deleting and choosing
 * the default sender stay in the integration's edit drawer.
 *
 * Each sender also carries the state of its domain — held domains do not send, whoever holds
 * them — with a Hold/Release button beside it when the caller may hold: the state is the
 * domain's, so two senders on one domain hold and release together.
 */
export function SenderGroupsTable({ senders, workspaceId, canManage }: SenderGroupsTableProps) {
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
      },
      // The state column last, so the three the table always had keep their widths.
      // It is there only when the caller named the workspace: the integration card asks for
      // it, other callers get the read view they had.
      ...(workspaceId
        ? [
            {
              title: t`State`,
              key: 'state',
              width: 180,
              render: (_: unknown, group: SenderGroup) => (
                <SenderDomainStateCell
                  senders={group.senders}
                  workspaceId={workspaceId}
                  canManage={canManage ?? false}
                />
              )
            }
          ]
        : [])
    ],
    [t, workspaceId, canManage]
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

/**
 * One group's senders with the state of each one's domain. A component of its own so
 * the domain records are asked only where the state is shown: a table without the
 * workspace names asks nothing, and renders exactly as it did before the state.
 */
function SenderDomainStateCell({
  senders,
  workspaceId,
  canManage
}: {
  senders: Sender[]
  workspaceId: string
  canManage: boolean
}) {
  const { t } = useLingui()
  const { data } = useSenderDomains(workspaceId)
  const viewsByDomain = useMemo(() => {
    const views = new Map<string, SenderDomainView>()
    for (const view of data?.sender_domains ?? []) {
      views.set(view.domain, view)
    }
    return views
  }, [data])

  return (
    <div className="flex flex-col gap-1">
      {senders.map((sender, index) => {
        const view = viewsByDomain.get(SenderDomainOfEmail(sender.email))
        return (
          <div
            key={sender.id || index}
            className="flex items-center gap-2"
            data-testid={`sender-state-${sender.email}`}
          >
            <span className="break-all text-xs text-gray-500">{sender.email}</span>
            {view ? (
              <>
                <SenderDomainStateTag view={view} workspaceId={workspaceId} />
                <SenderHoldButton view={view} workspaceId={workspaceId} canManage={canManage} />
              </>
            ) : (
              <span className="text-xs text-gray-400">{t`Sends as it always did`}</span>
            )}
          </div>
        )
      })}
    </div>
  )
}
