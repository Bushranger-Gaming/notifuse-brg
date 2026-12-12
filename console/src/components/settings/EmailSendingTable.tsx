import { useMemo, useState } from 'react'
import { Alert, App, Button, Dropdown, Input, Modal, Switch, Table, Tag, Tooltip } from 'antd'
import type { TableColumnsType } from 'antd'
import {
  EditOutlined,
  EllipsisOutlined,
  ExclamationCircleOutlined,
  InfoCircleOutlined
} from '@ant-design/icons'
import { plural } from '@lingui/core/macro'
import { useLingui } from '@lingui/react/macro'
import type { DestinationSlowdown, EmailProvider, Integration } from '../../services/api/types'
import type {
  SetIntegrationEnabledResponse,
  Workspace,
  WorkspaceMember
} from '../../services/api/workspace'
import { workspaceService } from '../../services/api/workspace'
import { emailProviders } from '../integrations/EmailProviders'
import { useSenderDomains } from '../../hooks/useSenderDomains'
import { useIsNarrow } from '../../hooks/useIsNarrow'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import { useRegisterWebhook, useWebhookStatuses } from '../../hooks/useWebhookStatus'
import {
  useActiveSlowdowns,
  useDestinationGroupLabel
} from './destinationThrottleHooks'
import { groupLimitEntries } from './destinationThrottle'
import { TRANSACTIONAL_ONLY_EMAIL_PROVIDERS } from '../../utils/marketingSenders'
import { OkDot, SenderDomainStateTag, SenderHoldSince } from './SenderDomainStateControls'
import { dayOf, isSenderDomainHeld, timeIfToday, writerName } from './senderDomainRows'
import {
  effectiveDailyCap,
  integrationDomains,
  senderDomains,
  sentLast24h,
  sharedWith,
  webhookHealth,
  worstHold,
  type EffectiveDailyCap,
  type SharedDomain
} from './emailIntegrationRows'
import { ReleaseNumbers } from './ReleaseNumbers'
import {
  GROUP_EDGE,
  MUTED,
  NotRead,
  PINNED,
  SendingChecksOrder,
  TABLE_LOOK,
  TwoLines
} from './settingsTable'

/** A dot that warns rather than reassures: the colour of the sentence beside it. */
function WarnDot({ children }: { children: React.ReactNode }) {
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
      <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-[#fa8c16]" />
      {children}
    </span>
  )
}

interface EmailSendingTableProps {
  workspace: Workspace
  /** The workspace's members, API keys included: they name who switched an integration off. */
  members: WorkspaceMember[]
  isOwner: boolean
  /** Dates read on the workspace's clock, never the browser's. */
  timezone: string
  onSave: (updatedWorkspace: Workspace) => Promise<void>
  /** The Add integration dropdown, rendered right of the summary line. */
  addButton?: React.ReactNode
  onEdit: (integration: Integration) => void
  onTest: (integrationId: string) => void
  onSetDefault: (id: string, purpose: 'marketing' | 'transactional') => Promise<void>
  onDelete: (integrationId: string) => Promise<void>
}

/**
 * Settings, Integrations, Email sending: one row per email integration (a card on a phone)
 * with its switch, the state of its senders' domains, whether bounces are reported, the
 * sends of the last 24 hours against the daily cap in force, its pace and its sender domains.
 * Nothing here edits: the pen opens the integration's drawer, the "…" menu holds the actions
 * that ask before they change anything.
 */
export function EmailSendingTable({
  workspace,
  members,
  isOwner,
  timezone,
  onSave,
  addButton,
  onEdit,
  onTest,
  onSetDefault,
  onDelete
}: EmailSendingTableProps) {
  const { t } = useLingui()
  const { modal, message } = App.useApp()
  const isNarrow = useIsNarrow()
  const { data, isLoading } = useSenderDomains(workspace.id)
  const register = useRegisterWebhook(workspace.id)
  // SMTP has no webhooks to ask about.
  const reporting = rowsOf(workspace)
    .filter((integration) => integration.email_provider?.kind !== 'smtp')
  const webhookReads = useWebhookStatuses(workspace.id, reporting)
  const webhookStatuses: Record<string, WebhookRead> = Object.fromEntries(
    reporting.map(({ id }, index) => {
      const read = webhookReads[index]
      // A failed read first: it keeps the last good answer, which is no longer known to be true.
      return [id, read.isError ? 'failed' : read.data ? webhookHealth(read.data) : 'loading']
    })
  )

  const rows = useMemo(
    () =>
      rowsOf(workspace).map((integration) =>
        buildRow(
          workspace,
          data?.sender_domains ?? [],
          integration,
          data ? 'read' : isLoading ? 'loading' : 'failed'
        )
      ),
    [workspace, data, isLoading]
  )

  const withAHeldSender = rows.filter((row) => row.heldCount > 0).length
  const switchedOff = rows.filter((row) => row.integration.enabled === false).length

  // The words every consequential action of the "…" menu asks with, kept as today's card
  // asked them, so moving the button never changed what it said.
  const confirmThen = (settings: {
    title: string
    content: string
    action: () => Promise<void>
  }) => {
    modal.confirm({
      title: settings.title,
      content: settings.content,
      okText: t`Yes`,
      cancelText: t`No`,
      onOk: () => settings.action()
    })
  }

  const registerWebhooks = async (integration: Integration) => {
    try {
      const status = await register.mutateAsync(integration.id)
      if (webhookHealth(status) === 'reports') {
        message.success(t`Webhooks registered successfully`)
      } else {
        message.warning(
          status.error || t`The provider does not report every bounce and complaint yet. Open the integration to see which.`
        )
      }
    } catch (error) {
      console.error('Failed to register webhooks:', error)
      message.error(error instanceof Error ? error.message : t`Failed to register webhooks`)
    }
  }

  const menuItems = (row: (typeof rows)[number]) => {
    const providerName = providerLabel(row.provider.kind)
    const isMarketing = row.purposes.includes('marketing')
    const isTransactional = row.purposes.includes('transactional')
    const registered = ['reports', 'incomplete'].includes(webhookStatuses[row.integration.id])
    const off = row.integration.enabled === false
    return [
      { key: 'test', label: t`Test`, onClick: () => onTest(row.integration.id) },
      ...(!isMarketing && !TRANSACTIONAL_ONLY_EMAIL_PROVIDERS.includes(row.provider.kind)
        ? [
            {
              key: 'marketing',
              // Every send through a default that is off would wait or be refused.
              disabled: off,
              label: off ? t`Use for marketing (switch it on first)` : t`Use for marketing`,
              onClick: () =>
                confirmThen({
                  title: t`Set as marketing email provider?`,
                  content: t`All marketing emails (broadcasts, campaigns) will be sent through ${providerName} from now on.`,
                  action: () => onSetDefault(row.integration.id, 'marketing')
                })
            }
          ]
        : []),
      ...(!isTransactional
        ? [
            {
              key: 'transactional',
              disabled: off,
              label: off ? t`Use for transactional (switch it on first)` : t`Use for transactional`,
              onClick: () =>
                confirmThen({
                  title: t`Set as transactional email provider?`,
                  content: t`All transactional emails (notifications, password resets, etc.) will be sent through ${providerName} from now on.`,
                  action: () => onSetDefault(row.integration.id, 'transactional')
                })
            }
          ]
        : []),
      ...(row.provider.kind !== 'smtp'
        ? [
            {
              key: 'webhooks',
              label: registered ? t`Re-register webhooks` : t`Register webhooks`,
              onClick: () =>
                confirmThen({
                  title: t`Register webhooks?`,
                  content: t`This will register or update webhook endpoints for this email provider.`,
                  action: () => registerWebhooks(row.integration)
                })
            }
          ]
        : []),
      {
        key: 'delete',
        label: t`Delete`,
        danger: true,
        onClick: () =>
          confirmThen({
            title: t`Delete this integration?`,
            content: t`This action cannot be undone.`,
            action: () => onDelete(row.integration.id)
          })
      }
    ]
  }

  const groupTitle = (title: string) => (
    <span className={`whitespace-nowrap font-medium ${MUTED}`}>{title}</span>
  )

  const columns: TableColumnsType<(typeof rows)[number]> = [
    {
      title: t`Integration`,
      key: 'integration',
      fixed: 'left',
      className: PINNED,
      width: 200,
      onHeaderCell: () => ({ style: { verticalAlign: 'bottom' } }),
      render: (_, row) => (
        <TwoLines
          first={
            <span
              className={`line-clamp-2 font-semibold ${row.integration.enabled === false ? MUTED : ''}`}
            >
              {row.integration.name}
            </span>
          }
          second={<PurposeTags purposes={row.purposes} />}
        />
      )
    },
    {
      title: t`Provider`,
      key: 'provider',
      width: 110,
      onHeaderCell: () => ({ style: { verticalAlign: 'bottom' } }),
      render: (_, row) => providerLabel(row.provider.kind)
    },
    {
      title: t`On`,
      key: 'on',
      width: 56,
      onHeaderCell: () => ({ style: { verticalAlign: 'bottom' } }),
      render: (_, row) => (
        <IntegrationSwitch
          integration={row.integration}
          purposes={row.purposes}
          workspaceId={workspace.id}
          onSave={onSave}
          disabled={!isOwner}
        />
      )
    },
    {
      title: groupTitle(t`Status`),
      key: 'status',
      align: 'left',
      children: [
        {
          title: t`Sender state`,
          key: 'senderState',
          width: 170,
          render: (_, row) => (
            <SenderStateCell row={row} workspaceId={workspace.id} members={members} timezone={timezone} />
          )
        },
        {
          title: t`Health`,
          key: 'health',
          width: 180,
          render: (_, row) => (
            <HealthCell
              kind={row.provider.kind}
              status={webhookStatuses[row.integration.id]}
            />
          )
        },
        {
          title: t`Active slowdowns`,
          key: 'slowdowns',
          width: 150,
          render: (_, row) => <SlowdownsCell slowdowns={row.provider.destination_slowdowns} timezone={timezone} />
        }
      ]
    },
    {
      title: groupTitle(t`Last 24 hours`),
      key: 'last24h',
      align: 'left',
      children: [
        {
          title: t`Sent / cap`,
          key: 'sentCap',
          width: 150,
          className: GROUP_EDGE,
          render: (_, row) => <SentCapCell row={row} />
        },
        {
          title: t`Effective cap`,
          key: 'effectiveCap',
          width: 170,
          render: (_, row) => <EffectiveCapCell row={row} />
        }
      ]
    },
    {
      title: groupTitle(t`Settings`),
      key: 'settings',
      align: 'left',
      children: [
        {
          title: t`Rate / min`,
          key: 'rate',
          width: 80,
          className: GROUP_EDGE,
          align: 'right',
          render: (_, row) => (row.provider.rate_limit_per_minute || 25).toLocaleString()
        },
        {
          title: t`Throttle`,
          key: 'throttle',
          width: 130,
          render: (_, row) => <ThrottleCell provider={row.provider} />
        },
        {
          title: t`Sender domains`,
          key: 'senderDomains',
          width: 200,
          render: (_, row) => <SenderDomainsCell senders={row.provider.senders} />
        }
      ]
    },
    {
      title: <span className="sr-only">{t`Actions`}</span>,
      key: 'actions',
      fixed: 'right',
      className: PINNED,
      width: 80,
      align: 'right',
      render: (_, row) =>
        isOwner ? (
          <div className="flex justify-end gap-1">
            <Button
              type="text"
              size="small"
              icon={<EditOutlined />}
              aria-label={t`Edit ${row.integration.name}`}
              onClick={() => onEdit(row.integration)}
            />
            <Dropdown menu={{ items: menuItems(row) }} trigger={['click']}>
              <Button
                type="text"
                size="small"
                icon={<EllipsisOutlined />}
                aria-label={t`More for ${row.integration.name}`}
              />
            </Dropdown>
          </div>
        ) : (
          // A member reads: the button opens the same drawer an owner edits in, whose fields
          // are disabled, so nothing new opens and nothing can be written.
          <Button
            type="text"
            size="small"
            icon={<InfoCircleOutlined />}
            aria-label={t`Details of ${row.integration.name}`}
            onClick={() => onEdit(row.integration)}
          />
        )
    }
  ]

  const empty = rows.length === 0

  return (
    <div>
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div
          className="flex flex-wrap gap-x-2 text-xs text-gray-600"
          data-testid="email-sending-summary"
        >
          <span>{t`${plural(rows.length, { one: '# integration', other: '# integrations' })}`}</span>
          {withAHeldSender > 0 && (
            <>
              <span aria-hidden="true">·</span>
              <span className="text-[#ad4e00]">
                {t`${withAHeldSender} with a held sender`}
              </span>
            </>
          )}
          {rows.some((row) => row.viewsRead === 'failed') && (
            <>
              <span aria-hidden="true">·</span>
              <span className="text-[#ad4e00]">{t`held senders could not be read`}</span>
            </>
          )}
          {switchedOff > 0 && (
            <>
              <span aria-hidden="true">·</span>
              <span>{t`${switchedOff} switched off`}</span>
            </>
          )}
        </div>
        {addButton}
      </div>

      {empty ? (
        <div className={`py-8 text-center text-xs ${MUTED}`} data-testid="email-sending-empty">
          {t`No sending integration yet. Add one to send emails.`}
        </div>
      ) : isNarrow ? (
        <div className="space-y-3">
          {rows.map((row) => (
            <EmailSendingCard
              key={row.integration.id}
              row={row}
              workspace={workspace}
              members={members}
              timezone={timezone}
              isOwner={isOwner}
              onSave={onSave}
              webhookStatus={webhookStatuses[row.integration.id]}
              onEdit={onEdit}
              onTest={onTest}
              menuItems={menuItems(row)}
            />
          ))}
        </div>
      ) : (
        <Table
          rowKey={(row) => row.integration.id}
          size="small"
          className={TABLE_LOOK}
          dataSource={rows}
          columns={columns}
          pagination={false}
          scroll={{ x: 'max-content' }}
          onRow={() => ({ style: { height: 64 } })}
        />
      )}

      {!empty && (
        <div className={`mt-4 flex max-w-[720px] items-start gap-2 text-xs ${MUTED}`}>
          <InfoCircleOutlined className="mt-0.5" />
          <p className="!m-0">
            <SendingChecksOrder />{' '}
            {t`A held sender is skipped and the pool uses the next one.`}
          </p>
        </div>
      )}
    </div>
  )
}

/** The email integrations of the workspace, in the order the workspace holds them. */
const rowsOf = (workspace: Workspace): Integration[] =>
  (workspace.integrations ?? []).filter(
    (integration) => integration.type === 'email' && integration.email_provider
  )
/** What an integration is for: the default of each purpose the workspace's settings name. */
type Purpose = 'marketing' | 'transactional'

const purposesOf = (workspace: Workspace, integrationId: string): Purpose[] => {
  const purposes: Purpose[] = []
  if (workspace.settings.marketing_email_provider_id === integrationId) {
    purposes.push('marketing')
  }
  if (workspace.settings.transactional_email_provider_id === integrationId) {
    purposes.push('transactional')
  }
  return purposes
}

const providerLabel = (kind: string): string =>
  emailProviders.find((provider) => provider.kind === kind)?.name ?? kind

function PurposeTags({ purposes }: { purposes: Purpose[] }) {
  const { t } = useLingui()
  if (purposes.length === 0) {
    return <span className={MUTED}>{t`Not assigned`}</span>
  }
  return (
    <span className="flex flex-wrap gap-1">
      {purposes.map((purpose) => (
        <Tag key={purpose} className="!m-0" variant="filled" color={purpose === 'marketing' ? 'blue' : 'purple'}>
          {purpose === 'marketing' ? t`Marketing` : t`Transactional`}
        </Tag>
      ))}
    </span>
  )
}

/** What the Health cell shows of an integration's webhooks. */
type WebhookRead = 'loading' | 'failed' | 'reports' | 'incomplete' | 'unregistered'

/**
 * The switch of one email integration. Clicking it changes nothing by itself: it opens the
 * question, with the reason the server requires, and the row still reads the workspace until
 * the switch has been written and the workspace refreshed.
 */
function IntegrationSwitch({
  integration,
  purposes,
  workspaceId,
  onSave,
  disabled
}: {
  integration: Integration
  /** What it is the default for: switching that off is said for what it stops. */
  purposes: Purpose[]
  workspaceId: string
  onSave: (updatedWorkspace: Workspace) => Promise<void>
  disabled: boolean
}) {
  const { t } = useLingui()
  // The success and failure of a switch are said where the switch is, through the app's own
  // message holder, so they show above the table that asked for them.
  const { message } = App.useApp()
  const [open, setOpen] = useState(false)
  // What the click asked for. Read from the click and not from the row, which a refresh may
  // change while the question is open.
  const [switchingOn, setSwitchingOn] = useState(false)
  const [counted, setCounted] = useState(false)
  const [reason, setReason] = useState('')
  const [saving, setSaving] = useState(false)
  const [refusal, setRefusal] = useState('')
  // Absent means on: a record written before the switch existed was never off.
  const on = integration.enabled !== false

  const close = () => {
    setOpen(false)
    setReason('')
    setRefusal('')
    setCounted(false)
  }

  const submit = async () => {
    setSaving(true)
    setRefusal('')
    let answer: SetIntegrationEnabledResponse
    try {
      answer = await workspaceService.setIntegrationEnabled({
        workspace_id: workspaceId,
        integration_id: integration.id,
        enabled: switchingOn,
        reason: reason.trim()
      })
    } catch (error) {
      // Kept open with the reason typed: the integration is as it was, and the person sees why.
      setRefusal(error instanceof Error ? error.message : t`Failed to switch the integration`)
      setSaving(false)
      return
    }
    const cancelled = answer.release?.cancelled ?? 0
    const lines = switchingOn
      ? [
          t`${integration.name} is on.`,
          cancelled > 0 &&
            t`${plural(cancelled, {
              one: '# waiting email was cancelled: the player excluded themselves or the account is disabled.',
              other:
                '# waiting emails were cancelled: the players excluded themselves or their accounts are disabled.'
            })}`
        ]
      : [
          t`${integration.name} is off.`,
          answer.waiting > 0 &&
            t`${plural(answer.waiting, { one: '# email is waiting.', other: '# emails are waiting.' })}`
        ]
    close()
    message.success(lines.filter(Boolean).join(' '))
    try {
      const response = await workspaceService.get(workspaceId)
      await onSave(response.workspace)
    } catch {
      // The switch was written; only the page is behind.
      message.warning(t`The switch is saved, but the page could not be refreshed. Reload it.`)
    } finally {
      setSaving(false)
    }
  }

  return (
    <>
      <Switch
        size="small"
        checked={on}
        disabled={disabled}
        aria-label={t`Switch ${integration.name}`}
        data-testid="integration-switch"
        onClick={() => {
          setSwitchingOn(!on)
          setOpen(true)
        }}
      />
      <Modal
        title={
          <span className="flex items-center gap-2">
            <ExclamationCircleOutlined className="!text-[#fa8c16]" />
            {switchingOn ? t`Switch on ${integration.name}?` : t`Switch off ${integration.name}?`}
          </span>
        }
        open={open}
        width={420}
        onOk={() => void submit()}
        onCancel={close}
        okText={switchingOn ? t`Switch on` : t`Switch off`}
        cancelText={t`Cancel`}
        okButtonProps={{
          disabled: reason.trim() === '' || (switchingOn && !counted),
          loading: saving
        }}
      >
        <p className="!mt-0">
          {switchingOn
            ? t`Waiting emails start going out at once, except those of players who excluded themselves or whose account is disabled: they are cancelled. Daily caps and the other rules still apply.`
            : t`Nothing is sent through ${integration.name} until it is switched on again. Broadcast and automation emails wait in the queue. Transactional emails, sign-up confirmations and test emails through it are refused with an error.`}
        </p>
        {!switchingOn && purposes.includes('transactional') && (
          <p className="font-medium text-[#cf1322]">
            {t`This is the integration your transactional emails use. Password resets and sign-up confirmations will fail until it is on again or another one is chosen.`}
          </p>
        )}
        {!switchingOn && purposes.includes('marketing') && (
          <p className="font-medium text-[#ad4e00]">
            {t`This is the integration your marketing emails use. Broadcasts and automations without a sender of their own will wait.`}
          </p>
        )}
        {switchingOn && open && (
          <ReleaseNumbers
            onSettled={() => setCounted(true)}
            ask={async () => {
              const { waiting, release } = await workspaceService.setIntegrationEnabled({
                workspace_id: workspaceId,
                integration_id: integration.id,
                enabled: true,
                preview: true
              })
              return { goingOut: waiting, cancelled: release.cancelled }
            }}
          />
        )}
        <label className="mb-1 block text-gray-500" htmlFor="integration-switch-reason">
          {switchingOn ? t`Reason (required)` : t`Reason (required, shown while it's off)`}
        </label>
        <Input
          id="integration-switch-reason"
          data-testid="switch-reason"
          maxLength={500}
          placeholder={
            switchingOn ? t`e.g. Provider is accepting mail again` : t`e.g. Provider is refusing mail`
          }
          value={reason}
          onChange={(event) => setReason(event.target.value)}
        />
        {refusal && <Alert type="error" showIcon className="!mt-3" title={refusal} />}
      </Modal>
    </>
  )
}

/** The state of an integration's senders' domains, held or free, and whose hold the worst is. */
function SenderStateCell({
  row,
  workspaceId,
  members,
  timezone
}: {
  row: SendingRow
  workspaceId: string
  members: WorkspaceMember[]
  timezone: string
}) {
  const { t } = useLingui()
  // An integration that is switched off holds its own senders whatever their domains say.
  if (row.integration.enabled === false) {
    const by = writerName(row.integration.disabled_by, members)
    const day = row.integration.disabled_at ? dayOf(row.integration.disabled_at, timezone) : undefined
    return (
      <Tooltip title={row.integration.disabled_reason || t`No reason given`}>
        {/* A plain element, so the tooltip's hover attaches to the cell. */}
        <span className="block">
          <TwoLines
            first={<Tag className="!m-0">{t`switched off`}</Tag>}
            second={by && day ? t`by ${by} · ${day}` : undefined}
          />
        </span>
      </Tooltip>
    )
  }
  if ((row.provider.senders?.length ?? 0) === 0) {
    return <span className={`whitespace-nowrap ${MUTED}`}>{t`No senders`}</span>
  }
  if (row.viewsRead !== 'read') {
    return <NotRead loading={row.viewsRead === 'loading'} />
  }
  if (row.views.length === 0) {
    // No domain of this integration's senders has a record: nothing holds any of them.
    return <OkDot>{t`Sending normally`}</OkDot>
  }
  if (!row.worst) {
    return <OkDot>{t`active`}</OkDot>
  }
  const by = writerName(row.worst.state_by, members)
  return (
    <TwoLines
      first={<SenderDomainStateTag view={row.worst} workspaceId={workspaceId} stateBy={by} />}
      second={
        <SenderHoldSince
          view={row.worst}
          by={by}
          timezone={timezone}
          prefix={
            row.views.length > 1
              ? t`${row.heldCount} of ${row.views.length} domains`
              : undefined
          }
        />
      }
    />
  )
}

type rowViews = ReturnType<typeof integrationDomains>

/**
 * Whether the provider reports bounces back: all the page knows of an integration's health
 * today, so it says that and never "OK".
 */
function HealthCell({ kind, status }: { kind: string; status: WebhookRead | undefined }) {
  const { t } = useLingui()
  if (kind === 'smtp') {
    return <span className={`whitespace-nowrap ${MUTED}`}>{t`Not reported by SMTP`}</span>
  }
  if (status === undefined || status === 'loading' || status === 'failed') {
    return <NotRead loading={status !== 'failed'} />
  }
  if (status === 'unregistered') {
    return (
      <TwoLines
        first={<WarnDot>{t`Webhooks not registered`}</WarnDot>}
        second={t`Bounces and complaints are not reported`}
      />
    )
  }
  if (status === 'incomplete') {
    return (
      <TwoLines
        first={<WarnDot>{t`Webhooks incomplete`}</WarnDot>}
        second={t`Not every bounce and complaint is reported`}
      />
    )
  }
  return <OkDot>{t`Reports bounces`}</OkDot>
}

/** The destination slowdowns still in force on the integration. */
function SlowdownsCell({
  slowdowns,
  timezone
}: {
  slowdowns: DestinationSlowdown[] | undefined
  timezone: string
}) {
  const { t } = useLingui()
  const groupLabel = useDestinationGroupLabel()
  const active = useActiveSlowdowns(slowdowns)
  if (active.length === 0) {
    return <span className={MUTED}>{t`None`}</span>
  }
  // The one that lasts the longest is the one the reader waits out.
  const latest = active.reduce((a, b) => (b.until > a.until ? b : a))
  const time = timeIfToday(latest.until, timezone)
  const until = time ?? `${dayOf(latest.until, timezone)} ${formatInTimezone(latest.until, timezone, 'HH:mm')}`
  return (
    <TwoLines
      first={
        <Tag color="orange" className="!m-0">
          {t`${active.length} · until ${until}`}
        </Tag>
      }
      second={active
        .map((slowdown) => `${groupLabel(slowdown.group)} ${Math.round(slowdown.factor * 100)}%`)
        .join(', ')}
    />
  )
}

/** What the integration sent over the last 24 hours, against the cap that stops it. */
function SentCapCell({ row }: { row: SendingRow }) {
  const { t } = useLingui()
  if (row.viewsRead !== 'read') {
    return <NotRead loading={row.viewsRead === 'loading'} />
  }
  const off = row.integration.enabled === false
  // A cap of 0 sends nothing: its bar is full, never a division by it.
  const used = row.cap.perDay > 0 ? Math.min(100, (row.sent / row.cap.perDay) * 100) : 100
  const others = [...new Set(row.shared.map((shared) => shared.otherName))].join(', ')
  // The count is the domains', so what an integration that is off "sent" may be another's.
  if (off && row.shared.length > 0) {
    return <span className={`whitespace-nowrap ${MUTED}`}>{t`switched off, not sending`}</span>
  }
  const body = off || row.cap.allHeld ? (
    <TwoLines
      first={<span className="font-semibold">{t`${row.sent.toLocaleString()} sent`}</span>}
      second={off ? t`switched off, not sending` : t`held, not sending`}
    />
  ) : (
    <TwoLines
      first={t`${row.sent.toLocaleString()} / ${row.cap.perDay.toLocaleString()}`}
      second={
        <div className="mt-1 h-1 w-full max-w-[120px] rounded bg-gray-200">
          <div
            className="h-1 rounded bg-gray-400"
            style={{ width: `${used}%` }}
          />
        </div>
      }
    />
  )
  if (row.shared.length === 0) return body
  return (
    <Tooltip
      title={
        <span data-testid="shared-domains-tooltip">
          {row.shared.map((shared, index) => (
            <span key={index} className="block">
              {t`${shared.domain} also sends from ${shared.otherName}; this counts both.`}
            </span>
          ))}
        </span>
      }
    >
      {/* A plain element, so the tooltip's hover attaches to the cell. */}
      <span className="block">
        {body}
        <span className={`mt-0.5 block ${MUTED}`}>{t`shared with ${others}`}</span>
      </span>
    </Tooltip>
  )
}

/** The lowest daily limit in force, and which one it is. */
function EffectiveCapCell({ row }: { row: SendingRow }) {
  const { t } = useLingui()
  const { cap } = row
  if (row.viewsRead !== 'read') {
    return <NotRead loading={row.viewsRead === 'loading'} />
  }
  const back = cap.whenReleased.toLocaleString()
  if (cap.allHeld) {
    return (
      <TwoLines
        first={<span className="font-semibold text-[#ad4e00]">{t`0 now · held`}</span>}
        second={t`When released: ${back}/day`}
      />
    )
  }
  if (row.integration.enabled === false) {
    return (
      <TwoLines
        first={<span className="font-semibold">{t`0 now · switched off`}</span>}
        second={t`When switched on: ${back}/day`}
      />
    )
  }
  const limitedBy =
    cap.limitedBy === 'domain' ? t`domain cap` : cap.limitedBy === 'throttle' ? t`throttle` : t`rate limit`
  return (
    <TwoLines
      first={<span className="font-semibold">{t`${cap.perDay.toLocaleString()}/day`}</span>}
      second={limitedBy}
    />
  )
}

/** The throttle of the integration, with its per-destination limits close by. */
function ThrottleCell({ provider }: { provider: EmailProvider }) {
  const { t } = useLingui()
  const groupLabel = useDestinationGroupLabel()
  const throttle = provider.throttle
  if (!throttle?.enabled) {
    return <span className={MUTED}>{t`Off`}</span>
  }
  const minutes = throttle.window_seconds / 60
  const limits = throttle.per_destination ? groupLimitEntries(throttle.group_limits) : []
  const detail = limits
    .map(([group, limit]) => `${groupLabel(group)} ${limit.toLocaleString()}`)
    .join(', ')
  const cell = (
    <TwoLines
      first={t`${throttle.max_per_window.toLocaleString()} / ${minutes} min`}
      second={throttle.per_destination ? t`per destination` : t`in total`}
    />
  )
  // The tooltip wraps a plain element: its events attach to a ref, which a component of
  // our own has no reason to accept.
  return detail ? (
    <Tooltip title={detail}>
      <span className="block">{cell}</span>
    </Tooltip>
  ) : (
    cell
  )
}

/** The mail domains of the integration's senders, the rest of them behind a tooltip. */
function SenderDomainsCell({ senders }: { senders: EmailProvider['senders'] }) {
  const { t } = useLingui()
  const domains = senderDomains(senders)
  if (domains.length === 0) {
    return <span className={MUTED}>{t`No senders`}</span>
  }
  const first = (
    <span className="whitespace-nowrap">
      {domains[0]}
      {domains.length > 1 && t` +${domains.length - 1} more`}
    </span>
  )
  return domains.length > 1 ? <Tooltip title={domains.join(', ')}>{first}</Tooltip> : first
}

/**
 * One email integration on a phone: the row's facts as a card, with the same words as the
 * table.
 */
function EmailSendingCard({
  row,
  workspace,
  members,
  timezone,
  isOwner,
  onSave,
  webhookStatus,
  onEdit,
  onTest,
  menuItems
}: {
  row: SendingRow
  workspace: Workspace
  members: WorkspaceMember[]
  timezone: string
  isOwner: boolean
  onSave: (updatedWorkspace: Workspace) => Promise<void>
  webhookStatus: WebhookRead | undefined
  onEdit: (integration: Integration) => void
  onTest: (integrationId: string) => void
  menuItems: { key: string; label: string; onClick?: () => void }[]
}) {
  const { t } = useLingui()
  const activeSlowdowns = useActiveSlowdowns(row.provider.destination_slowdowns)
  const fact = (label: string, value: React.ReactNode) => (
    <div className="min-w-0">
      <div className={`mb-0.5 font-medium ${MUTED}`}>{label}</div>
      <div className="break-words">{value}</div>
    </div>
  )
  return (
    <section
      aria-label={row.integration.name}
      data-testid="email-integration-card"
      className="rounded border border-gray-200 p-4 text-xs"
    >
      <div className="flex items-center justify-between gap-2">
        <span
          className={`min-w-0 break-words text-sm font-medium ${row.integration.enabled === false ? MUTED : ''}`}
        >
          {row.integration.name}
        </span>
        <IntegrationSwitch
          integration={row.integration}
          purposes={row.purposes}
          workspaceId={workspace.id}
          onSave={onSave}
          disabled={!isOwner}
        />
      </div>
      <div className="mt-1">
        {providerLabel(row.provider.kind)} · <PurposeTags purposes={row.purposes} />
      </div>
      <div className="mt-3 grid grid-cols-2 gap-3 border-t border-gray-100 pt-3">
        {fact(
          t`Sender state`,
          <SenderStateCell row={row} workspaceId={workspace.id} members={members} timezone={timezone} />
        )}
        {fact(t`Health`, <HealthCell kind={row.provider.kind} status={webhookStatus} />)}
        {fact(t`Sent / cap`, <SentCapCell row={row} />)}
        {fact(t`Effective cap`, <EffectiveCapCell row={row} />)}
        {fact(t`Rate / min`, (row.provider.rate_limit_per_minute || 25).toLocaleString())}
        {fact(t`Throttle`, <ThrottleCell provider={row.provider} />)}
        {fact(t`Sender domains`, <SenderDomainsCell senders={row.provider.senders} />)}
        {activeSlowdowns.length > 0 &&
          fact(t`Active slowdowns`, <SlowdownsCell slowdowns={row.provider.destination_slowdowns} timezone={timezone} />)}
      </div>
      <div className="mt-4 flex flex-wrap gap-2">
        <Button size="small" onClick={() => onEdit(row.integration)}>
          {isOwner ? t`Edit` : t`Details`}
        </Button>
        {isOwner && (
          <>
            <Button size="small" onClick={() => onTest(row.integration.id)}>
              {t`Test`}
            </Button>
            <Dropdown menu={{ items: menuItems }} trigger={['click']}>
              <Button size="small" aria-label={t`More for ${row.integration.name}`}>
                <EllipsisOutlined />
              </Button>
            </Dropdown>
          </>
        )}
      </div>
    </section>
  )
}

/** One row of the table: the integration with everything the cells read of it worked out. */
interface SendingRow {
  integration: Integration
  provider: EmailProvider
  views: rowViews
  /** Whether the domain records were read: without them no state, count or cap is known. */
  viewsRead: 'loading' | 'failed' | 'read'
  worst: ReturnType<typeof worstHold>
  heldCount: number
  sent: number
  cap: EffectiveDailyCap
  shared: SharedDomain[]
  purposes: Purpose[]
}

const buildRow = (
  workspace: Workspace,
  views: rowViews,
  integration: Integration,
  viewsRead: SendingRow['viewsRead']
): SendingRow => {
  const provider = integration.email_provider as EmailProvider
  const integrationViews = integrationDomains(provider.senders, views)
  return {
    integration,
    provider,
    views: integrationViews,
    viewsRead,
    worst: worstHold(integrationViews),
    heldCount: integrationViews.filter(isSenderDomainHeld).length,
    sent: sentLast24h(integrationViews),
    cap: effectiveDailyCap(provider, integrationViews),
    shared: sharedWith(integrationViews, integration.id),
    purposes: purposesOf(workspace, integration.id)
  }
}
