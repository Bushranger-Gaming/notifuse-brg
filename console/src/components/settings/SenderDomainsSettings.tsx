import { useMemo, useState } from 'react'
import { Alert, App, Button, Drawer, Empty, Form, InputNumber, Select, Skeleton, Table, Tag } from 'antd'
import type { TableColumnsType } from 'antd'
import { EditOutlined, InfoCircleOutlined } from '@ant-design/icons'
import { plural } from '@lingui/core/macro'
import { useLingui } from '@lingui/react/macro'
import { SettingsSectionHeader } from './SettingsSectionHeader'
import { useIsNarrow } from '../../hooks/useIsNarrow'
import { useSenderDomains, useUpdateSenderDomain } from '../../hooks/useSenderDomains'
import { useSendingRules } from '../../hooks/useSendingRules'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import type {
  SenderDomainPool,
  SenderDomainView,
  UpdateSenderDomainRequest
} from '../../services/api/senderDomains'
import type { WorkspaceMember } from '../../services/api/workspace'
import { OkDot, SenderDomainStateTag, SenderHoldButton, SenderHoldSince } from './SenderDomainStateControls'
import {
  BOUNCE_GATE_MIN_SENDS,
  BOUNCE_GATE_PERCENT,
  bouncePercent,
  dayOf,
  isAtBounceGate,
  isSenderDomainHeld,
  writerName
} from './senderDomainRows'
import {
  GROUP_EDGE,
  MUTED,
  PINNED,
  SendingChecksOrder,
  TABLE_LOOK,
  TwoLines
} from './settingsTable'
import { WarmupPanel } from './WarmupPanel'
import { sameSteps, sendingDayOf, stopApplies, warmupColumn, withNullEnd } from './warmupRules'
import type { StepDraft } from './warmupRules'
import { useSetNightPause } from '../../hooks/useNightPauses'
import { NightPausePanel } from '../night_pause/NightPausePanel'
import { cleanSetting, isValidPause, samePause } from '../night_pause/nightPause'
import type { NightPauseSetting } from '../../services/api/nightPause'

interface SenderDomainsSettingsProps {
  workspaceId: string
  /** The workspace's members: they name who held a domain. */
  members: WorkspaceMember[]
  /** Owners and members with broadcasts:write change the records; everyone else reads. */
  canManage: boolean
}

interface SenderDomainFormValues {
  daily_cap: number | null
  // The old warm-up fields, shown only by a server that does not answer warmup_enabled.
  warmup_day: number | null
  warmup_status?: string
  warmup_gates_enabled?: boolean
  warmup_hold?: boolean
  // The warm-up scale and the daily bounce stop.
  warmup_enabled?: boolean
  warmup_start_cap?: number | null
  warmup_steps?: StepDraft[]
  warmup_bad_day_cut_pct?: number | null
  warmup_min_use_pct?: number | null
  bounce_stop_enabled?: boolean
  bounce_stop_threshold_pct?: number | null
  /** Why the stop was switched off: asked by the dialog, and sent only with the switch. */
  bounce_stop_reason?: string
}

/** What a save sends of the form: the request without the workspace and the domain it names. */
type ChangedFields = Omit<UpdateSenderDomainRequest, 'workspace_id' | 'domain'>

const formValuesOf = (view: SenderDomainView): SenderDomainFormValues => ({
  daily_cap: view.daily_cap,
  warmup_day: view.warmup_day ?? null,
  warmup_status: view.warmup_status,
  warmup_gates_enabled: view.warmup_gates_enabled,
  warmup_hold: view.warmup_hold,
  warmup_enabled: view.warmup_enabled,
  warmup_start_cap: view.warmup_start_cap ?? null,
  warmup_steps: view.warmup_steps?.map((step) => ({
    until_day: step.until_day ?? null,
    growth_pct: step.growth_pct
  })),
  warmup_bad_day_cut_pct: view.warmup_bad_day_cut_pct ?? null,
  warmup_min_use_pct: view.warmup_min_use_pct ?? null,
  bounce_stop_enabled: stopApplies(view),
  bounce_stop_threshold_pct: view.bounce_stop_threshold_pct ?? null
})

/**
 * The fields a person changed since the drawer opened, and no other: the warm-up controller
 * writes the same record each morning, and a save that repeated what the drawer was opened
 * with would put its day back. An emptied field is left as it is on the server. A domain
 * with no record sends its cap too, because the one shown is only a suggestion until saved.
 * The scale is compared by what it holds: the form hands back a new array each time.
 */
const changedFields = (
  opened: SenderDomainFormValues,
  values: SenderDomainFormValues,
  hasRecord: boolean
): ChangedFields =>
  Object.fromEntries(
    Object.entries(values)
      // The last step has no input for its last day, so the form leaves it out: it is null.
      .map(([field, value]): [string, unknown] => [
        field,
        field === 'warmup_steps' ? withNullEnd(value as StepDraft[]) : value
      ])
      .filter(([field, value]) => {
        if (value === undefined || value === null) return false
        const before = opened[field as keyof SenderDomainFormValues]
        if (field === 'warmup_steps') {
          return !sameSteps(withNullEnd(before as StepDraft[] | undefined), value as StepDraft[])
        }
        return value !== before || (field === 'daily_cap' && !hasRecord)
      })
  ) as ChangedFields

interface FactsProps {
  view: SenderDomainView
  workspaceId: string
  members: WorkspaceMember[]
  timezone: string
}

function StateCell({
  view,
  workspaceId,
  members,
  timezone,
  inline
}: FactsProps & { inline?: boolean }) {
  const by = writerName(view.state_by, members)
  return (
    <TwoLines
      first={<SenderDomainStateTag view={view} workspaceId={workspaceId} stateBy={by} />}
      second={<SenderHoldSince view={view} by={by} timezone={timezone} />}
      inline={inline}
    />
  )
}

function CapCell({ view }: { view: SenderDomainView }) {
  const { t } = useLingui()
  return view.has_record ? (
    <span className="font-semibold">
      {/* A domain in warm-up sends by the warm-up's limit; its own cap waits. */}
      {((view.warmup_enabled && view.todays_cap) || view.daily_cap).toLocaleString()}
    </span>
  ) : (
    <span className={`whitespace-nowrap ${MUTED}`}>{t`No cap set`}</span>
  )
}

function BounceCell({ view }: { view: SenderDomainView }) {
  const { t } = useLingui()
  const percent = bouncePercent(view)
  if (percent === undefined) {
    return <span className={`whitespace-nowrap ${MUTED}`}>{t`No sends`}</span>
  }
  const text = `${percent.toFixed(1)}%`
  return isAtBounceGate(view) ? (
    <Tag color="red" className="!m-0">
      {text}
    </Tag>
  ) : (
    <>{text}</>
  )
}

function WarmupCell({ view }: { view: SenderDomainView }) {
  const { t } = useLingui()
  const column = warmupColumn(view)
  if (column?.kind === 'off') {
    return <span className={MUTED}>{t`Off`}</span>
  }
  if (column?.kind === 'on') {
    const { day, outcome, growthPct } = column
    const second =
      outcome === 'stayed'
        ? t`limit stayed`
        : outcome === 'cut'
          ? t`limit cut`
          : growthPct === undefined
            ? t`growing`
            : t`growing ${growthPct}% a day`
    return day === undefined ? (
      <span>{second}</span>
    ) : (
      <TwoLines first={<span className="font-semibold">{t`Day ${day}`}</span>} second={second} />
    )
  }
  if (!view.warmup_status || view.warmup_status === 'off') {
    return <span className={MUTED}>{t`Off`}</span>
  }
  if (view.warmup_status === 'warm') {
    return <TwoLines first={<span className="font-semibold">{t`Warm`}</span>} second={t`ramp done`} />
  }
  const words: Record<string, string> = {
    warming: t`warming`,
    held: t`cap held`,
    stepped_back: t`stepped back`
  }
  const status = words[view.warmup_status] ?? view.warmup_status
  return view.warmup_day === undefined || view.warmup_day === null ? (
    <span>{status}</span>
  ) : (
    <TwoLines
      first={<span className="font-semibold">{t`Day ${view.warmup_day}`}</span>}
      second={status}
    />
  )
}

function BlocklistCell({ view, timezone }: { view: SenderDomainView; timezone: string }) {
  const { t } = useLingui()
  if (view.blocklist_status === 'listed') {
    const day = view.blocklist_since && dayOf(view.blocklist_since, timezone)
    return (
      <TwoLines
        first={
          <Tag color="red" className="!m-0">
            {t`Listed`}
          </Tag>
        }
        second={day && t`since ${day}`}
      />
    )
  }
  if (view.blocklist_status === 'clear') {
    const day = view.blocklist_checked_at && dayOf(view.blocklist_checked_at, timezone)
    return <TwoLines first={<OkDot>{t`Clean`}</OkDot>} second={day && t`checked ${day}`} />
  }
  return <span className={MUTED}>{t`Not checked`}</span>
}

function SentFromCell({ view }: { view: SenderDomainView }) {
  const { t } = useLingui()
  if (view.integrations.length === 0) {
    return <span className={MUTED}>{t`Nothing sends from it`}</span>
  }
  return (
    <>
      {view.integrations
        .map((use) => `${use.integration_name} (${use.sender_addresses.length})`)
        .join(', ')}
    </>
  )
}

function PoolsCell({ view }: { view: SenderDomainView }) {
  const { t } = useLingui()
  return view.pools.length === 0 ? (
    <span className={MUTED}>{t`In no pool`}</span>
  ) : (
    <>{view.pools.map((pool) => pool.name).join(', ')}</>
  )
}

/** One domain on a phone: the row's facts as a card, with the same words as the table. */
function SenderDomainCard({
  view,
  workspaceId,
  members,
  timezone,
  canManage,
  onOpen
}: FactsProps & { canManage: boolean; onOpen: () => void }) {
  const { t } = useLingui()
  const fact = (label: string, value: React.ReactNode) => (
    <div className="min-w-0">
      <div className={`mb-0.5 font-medium ${MUTED}`}>{label}</div>
      <div className="break-words">{value}</div>
    </div>
  )
  const stats: [string, number][] = [
    [t`Sent`, view.last_24h.sent],
    [t`Delivered`, view.last_24h.delivered],
    [t`Deferred`, view.last_24h.deferred],
    [t`Bounced`, view.last_24h.bounced]
  ]
  return (
    <section
      aria-label={view.domain}
      data-testid="sender-domain-card"
      className="rounded border border-gray-200 p-4 text-xs"
    >
      <div className="mb-1 text-sm font-medium">{view.domain}</div>
      <StateCell
        view={view}
        workspaceId={workspaceId}
        members={members}
        timezone={timezone}
        inline
      />
      <div className="mt-3 grid grid-cols-2 gap-3 border-t border-gray-100 pt-3">
        {fact(t`Cap per day`, <CapCell view={view} />)}
        {fact(t`Warm-up`, <WarmupCell view={view} />)}
        <div className="col-span-2">
          <div className={`mb-1 font-medium ${MUTED}`}>{t`Last 24 hours`}</div>
          <div className="grid grid-cols-5 gap-1">
            {stats.map(([label, value]) => (
              <div key={label}>
                <div className={MUTED}>{label}</div>
                <div className="font-semibold">{value.toLocaleString()}</div>
              </div>
            ))}
            <div>
              <div className={`whitespace-nowrap ${MUTED}`}>{t`Bounce %`}</div>
              <BounceCell view={view} />
            </div>
          </div>
        </div>
        <div className="col-span-2">
          {fact(t`Blocklist`, <BlocklistCell view={view} timezone={timezone} />)}
        </div>
        {fact(t`Sent from`, <SentFromCell view={view} />)}
        {fact(t`Sender pools`, <PoolsCell view={view} />)}
      </div>
      <Button className="!mt-4" onClick={onOpen}>
        {canManage ? t`Edit` : t`Details`}
      </Button>
    </section>
  )
}

/**
 * Settings, Sender domains: one row per sending domain of the workspace (a card on a phone)
 * with its state, its daily cap, its last 24 hours, its warm-up and its blocklist verdict,
 * and a drawer to hold or release it and to edit the cap and the warm-up fields. The
 * blocklist verdicts and the vendor's own view of a domain are read here and written by the
 * domain checkers, never from the console.
 */
export function SenderDomainsSettings({
  workspaceId,
  members,
  canManage
}: SenderDomainsSettingsProps) {
  const { t } = useLingui()
  const { message } = App.useApp()
  const isNarrow = useIsNarrow()
  // Dates read on the workspace's clock, never the browser's
  const timezone = useWorkspaceTimezone(workspaceId)
  const { data, isLoading, isError, refetch } = useSenderDomains(workspaceId)
  const { data: rules } = useSendingRules(workspaceId)
  const update = useUpdateSenderDomain(workspaceId)
  const writePause = useSetNightPause(workspaceId)
  const [form] = Form.useForm<SenderDomainFormValues>()
  // The name only: the drawer reads the record from the list, so a hold or a release made in
  // it shows there as soon as the list is read again.
  const [editingDomain, setEditingDomain] = useState<string | null>(null)
  const [openedWith, setOpenedWith] = useState<SenderDomainFormValues | null>(null)
  // The night pause of the open domain as it stands on the page; undefined for a server without one.
  const [nightPause, setNightPause] = useState<NightPauseSetting | undefined>(undefined)
  const typedCap = Form.useWatch('daily_cap', form)

  const domains = useMemo(() => data?.sender_domains ?? [], [data])
  const editing = domains.find((view) => view.domain === editingDomain) ?? null
  const heldCount = domains.filter(isSenderDomainHeld).length
  const atGateCount = domains.filter(isAtBounceGate).length

  // The warm-up statuses the server accepts, with the words the warm-up controller uses.
  const warmupStatusOptions = [
    { value: 'warming', label: t`Warming up` },
    { value: 'held', label: t`Held` },
    { value: 'stepped_back', label: t`Stepped back` },
    { value: 'warm', label: t`Warm (ramp finished)` },
    { value: 'off', label: t`Off` }
  ]

  const openDrawer = (view: SenderDomainView) => {
    const values = formValuesOf(view)
    setEditingDomain(view.domain)
    setNightPause(view.night_pause)
    setOpenedWith(values)
    form.setFieldsValue(values)
  }

  const closeDrawer = () => {
    setEditingDomain(null)
    form.resetFields()
  }

  const groupTitle = (title: string) => (
    <span className={`whitespace-nowrap font-medium ${MUTED}`}>{title}</span>
  )

  const columns: TableColumnsType<SenderDomainView> = [
    {
      title: t`Domain`,
      key: 'domain',
      fixed: 'left',
      className: PINNED,
      width: 172,
      onHeaderCell: () => ({ style: { verticalAlign: 'bottom' } }),
      render: (_, view) => <span className="whitespace-nowrap font-semibold">{view.domain}</span>
    },
    {
      title: groupTitle(t`Status`),
      key: 'status',
      align: 'left',
      children: [
        {
          title: t`State`,
          key: 'state',
          width: 136,
          render: (_, view) => (
            <StateCell view={view} workspaceId={workspaceId} members={members} timezone={timezone} />
          )
        },
        {
          title: t`Cap per day`,
          key: 'cap',
          width: 92,
          align: 'right',
          render: (_, view) => <CapCell view={view} />
        }
      ]
    },
    {
      title: groupTitle(t`Last 24 hours`),
      key: 'last24h',
      align: 'left',
      children: [
        {
          title: t`Sent`,
          key: 'sent',
          width: 64,
          align: 'right',
          className: GROUP_EDGE,
          render: (_, view) => view.last_24h.sent.toLocaleString()
        },
        {
          title: t`Delivered`,
          key: 'delivered',
          width: 76,
          align: 'right',
          render: (_, view) => view.last_24h.delivered.toLocaleString()
        },
        {
          title: t`Deferred`,
          key: 'deferred',
          width: 72,
          align: 'right',
          render: (_, view) => view.last_24h.deferred.toLocaleString()
        },
        {
          title: t`Bounced`,
          key: 'bounced',
          width: 72,
          align: 'right',
          render: (_, view) => view.last_24h.bounced.toLocaleString()
        },
        {
          title: t`Bounce %`,
          key: 'bouncePercent',
          width: 80,
          align: 'right',
          render: (_, view) => <BounceCell view={view} />
        }
      ]
    },
    {
      title: groupTitle(t`Warm-up and checks`),
      key: 'checks',
      align: 'left',
      children: [
        {
          title: t`Warm-up`,
          key: 'warmup',
          width: 96,
          className: GROUP_EDGE,
          render: (_, view) => <WarmupCell view={view} />
        },
        {
          title: t`Blocklist`,
          key: 'blocklist',
          width: 116,
          render: (_, view) => <BlocklistCell view={view} timezone={timezone} />
        }
      ]
    },
    {
      title: groupTitle(t`Used by`),
      key: 'usedBy',
      align: 'left',
      children: [
        {
          title: t`Sent from`,
          key: 'integrations',
          width: 170,
          className: GROUP_EDGE,
          render: (_, view) => <SentFromCell view={view} />
        },
        {
          title: t`Sender pools`,
          key: 'pools',
          width: 170,
          render: (_, view) => <PoolsCell view={view} />
        }
      ]
    },
    {
      title: <span className="sr-only">{t`Actions`}</span>,
      key: 'actions',
      fixed: 'right',
      className: PINNED,
      width: 48,
      align: 'right',
      render: (_, view) => {
        const domain = view.domain
        return (
          <Button
            type="text"
            size="small"
            icon={canManage ? <EditOutlined /> : <InfoCircleOutlined />}
            aria-label={canManage ? t`Edit ${domain}` : t`Details of ${domain}`}
            onClick={(event) => {
              event.stopPropagation()
              openDrawer(view)
            }}
          />
        )
      }
    }
  ]

  // What saving does to the cap, said before it is saved: a wrong digit here stops or floods a
  // domain.
  const capChange = () => {
    if (!editing || typeof typedCap !== 'number') return null
    const after = typedCap.toLocaleString()
    if (!editing.has_record) {
      return t`Now no cap. After saving: ${after} emails a day.`
    }
    if (typedCap === openedWith?.daily_cap) return null
    const before = editing.daily_cap.toLocaleString()
    // The server treats a cap raised from 0 as a release of the mail that waited behind it.
    return editing.daily_cap === 0
      ? t`Now 0 emails a day. After saving: ${after}. Waiting emails start going out, except those of players who excluded themselves or whose account is disabled: they are cancelled.`
      : t`Now ${before} emails a day. After saving: ${after}.`
  }

  const poolKindLabel = (pool: SenderDomainPool) =>
    pool.kind === 'automation' ? t`Automation` : t`Broadcast`

  const save = async () => {
    if (!editing || !openedWith) return
    let values: SenderDomainFormValues
    try {
      values = await form.validateFields()
    } catch {
      // The refusal is already shown beside the field it names.
      return
    }
    const { bounce_stop_reason: stopOffReason, ...fields } = values
    const changed = changedFields(openedWith, fields, editing.has_record)
    if (changed.bounce_stop_enabled === false && stopOffReason) {
      changed.bounce_stop_reason = stopOffReason
    }
    const pauseChanged =
      nightPause !== undefined && editing.night_pause !== undefined && !samePause(nightPause, editing.night_pause)
    // The control already says beside the hours what is wrong with them.
    if (pauseChanged && !isValidPause(nightPause)) return
    const fieldsChanged = Object.keys(changed).length > 0
    if (!fieldsChanged && !pauseChanged) {
      closeDrawer()
      return
    }
    try {
      if (fieldsChanged) await update.mutateAsync({ domain: editing.domain, ...changed })
      if (pauseChanged) {
        await writePause.mutateAsync({ kind: 'sender', id: editing.domain, ...cleanSetting(nightPause) })
      }
      message.success(t`Sender domain updated`)
      closeDrawer()
    } catch (error) {
      // validateFields' own refusal never reaches here; this is the server's answer.
      message.error(error instanceof Error ? error.message : t`Failed to update the sender domain`)
    }
  }

  const listing = () => {
    if (isLoading) return <Skeleton active />
    // A failed first load has its own alert above; an empty table under it would say
    // "no domains", which nobody knows.
    if (!data) return null
    if (domains.length === 0) {
      return (
        <Empty
          image={Empty.PRESENTED_IMAGE_SIMPLE}
          description={t`No sending domain yet. A domain appears here once an email integration has a sender on it.`}
        />
      )
    }
    return (
      <>
        <div
          className="mb-3 flex flex-wrap gap-x-2 text-xs text-gray-600"
          data-testid="sender-domains-summary"
        >
          <span>{t`${plural(domains.length, { one: '# domain', other: '# domains' })}`}</span>
          {heldCount > 0 && (
            <>
              <span aria-hidden="true">·</span>
              <span className="text-[#ad4e00]">{t`${heldCount} held`}</span>
            </>
          )}
          {atGateCount > 0 && (
            <>
              <span aria-hidden="true">·</span>
              <span className="text-[#cf1322]">
                {t`${atGateCount} at the ${BOUNCE_GATE_PERCENT}% bounce gate`}
              </span>
            </>
          )}
        </div>
        {isNarrow ? (
          <div className="space-y-3">
            {/* Held domains first: on a phone the list is long and they are what needs a look. */}
            {[...domains]
              .sort((a, b) => Number(isSenderDomainHeld(b)) - Number(isSenderDomainHeld(a)))
              .map((view) => (
                <SenderDomainCard
                  key={view.domain}
                  view={view}
                  workspaceId={workspaceId}
                  members={members}
                  timezone={timezone}
                  canManage={canManage}
                  onOpen={() => openDrawer(view)}
                />
              ))}
          </div>
        ) : (
          <Table
            rowKey="domain"
            size="small"
            className={TABLE_LOOK}
            dataSource={domains}
            columns={columns}
            pagination={false}
            scroll={{ x: 'max-content' }}
            onRow={(view) => ({
              onClick: () => openDrawer(view),
              style: { cursor: 'pointer', height: 56 }
            })}
          />
        )}
        <div className={`mt-4 flex max-w-[720px] items-start gap-2 text-xs ${MUTED}`}>
          <InfoCircleOutlined className="mt-0.5" />
          <div className="space-y-1">
            <p className="!m-0">
              {t`Bounce % turns red at ${BOUNCE_GATE_PERCENT}% or more, once a domain has sent ${BOUNCE_GATE_MIN_SENDS} emails. "No cap set" means the domain sends without a daily limit of its own.`}
            </p>
            <p className="!m-0">
              {t`A held domain sends no broadcasts or automations. Another sender of the pool takes over; if every sender is held, the emails wait until one is released. A release first cancels the waiting emails of players who excluded themselves or whose account is disabled. Transactional emails are not held.`}
            </p>
            <p className="!m-0">
              <SendingChecksOrder />
            </p>
          </div>
        </div>
      </>
    )
  }

  // The cap field: the whole of the drawer's form for a server without the warm-up scale, and
  // the field of a domain whose warm-up is off for one with it.
  const capItem = (
    <>
      <Form.Item
        name="daily_cap"
        label={t`Cap per day`}
        validateFirst
        rules={[
          { required: true, message: t`The cap is required` },
          {
            validator: (_rule, value: number | null) =>
              value !== null && value < 0
                ? Promise.reject(new Error(t`The cap cannot be negative`))
                : Promise.resolve()
          }
        ]}
        extra={t`The most emails this domain may send in any 24 hours, across every integration its senders sit on.`}
      >
        <InputNumber min={0} precision={0} className="!w-full" />
      </Form.Item>
      {capChange() && (
        <p className="!-mt-4 mb-6 font-medium text-[#ad4e00]" data-testid="cap-change">
          {capChange()}
        </p>
      )}
    </>
  )

  const factRow = (label: string, value: React.ReactNode) => (
    <div className="grid grid-cols-[120px_1fr] gap-2">
      <dt className={MUTED}>{label}</dt>
      <dd className="m-0 min-w-0 break-words">{value}</dd>
    </div>
  )

  return (
    <div>
      <SettingsSectionHeader
        title={t`Sender domains`}
        description={t`One row per sending domain: whether it may send, the most it may send per day, its last 24 hours, its warm-up and whether it is on a blocklist. The blocklist results come from the domain checks and cannot be edited here.`}
        className="!mb-4"
      />

      {isError && (
        <Alert
          type="error"
          showIcon
          className="!mb-4"
          title={t`Failed to load the sender domains`}
          action={
            <Button size="small" onClick={() => refetch()}>
              {t`Try again`}
            </Button>
          }
        />
      )}

      {listing()}

      <Drawer
        title={editing ? editing.domain : ''}
        open={editing !== null}
        onClose={closeDrawer}
        size={isNarrow ? '100%' : 600}
        footer={
          canManage ? (
            <div className="flex justify-end gap-2">
              <Button onClick={closeDrawer}>{t`Cancel`}</Button>
              <Button type="primary" loading={update.isPending || writePause.isPending} onClick={save}>
                {t`Save`}
              </Button>
            </div>
          ) : undefined
        }
      >
        {editing && (
          <>
            <div
              className={`${editing.warmup_enabled === undefined ? 'mb-6' : 'mb-4'} rounded border border-gray-200 bg-white p-4 text-xs`}
              data-testid="sender-domain-hold-block"
            >
              <div className="flex items-start justify-between gap-2">
                <StateCell
                  view={editing}
                  workspaceId={workspaceId}
                  members={members}
                  timezone={timezone}
                />
                <SenderHoldButton view={editing} workspaceId={workspaceId} canManage={canManage} />
              </div>
              {!isSenderDomainHeld(editing) && (
                <div className="mt-1 text-gray-500">{t`Sending normally.`}</div>
              )}
              {isSenderDomainHeld(editing) && (
                <div className="mt-2 break-words">
                  {t`Reason`}: {editing.state_reason || t`No reason given`}
                </div>
              )}
            </div>

            <Form form={form} layout="vertical" disabled={!canManage}>
              {editing.warmup_enabled === undefined ? (
                <>
                  {capItem}
                  <Form.Item
                    name="warmup_day"
                    label={t`Warm-up day`}
                    rules={[
                      {
                        validator: (_rule, value: number | null) =>
                          value !== null && value < 0
                            ? Promise.reject(new Error(t`The warm-up day cannot be negative`))
                            : Promise.resolve()
                      }
                    ]}
                    extra={t`Which day of the ramp the domain is on. A field left empty is kept as it is.`}
                  >
                    <InputNumber min={0} precision={0} className="!w-full" />
                  </Form.Item>
                  <Form.Item
                    name="warmup_status"
                    label={t`Warm-up status`}
                    extra={t`The warm-up controller writes this each morning; set it by hand only to take a domain in or out of the ramp.`}
                  >
                    <Select allowClear options={warmupStatusOptions} />
                  </Form.Item>
                  <Form.Item
                    name="warmup_gates_enabled"
                    label={t`Health gates`}
                    extra={t`On, the cap grows only on a healthy day. Kept as it is when left empty.`}
                  >
                    <Select
                      allowClear
                      options={[
                        { value: true, label: t`On` },
                        { value: false, label: t`Off` }
                      ]}
                    />
                  </Form.Item>
                  <Form.Item
                    name="warmup_hold"
                    label={t`Hold the cap`}
                    extra={t`On, the warm-up controller keeps the cap where it is. Kept as it is when left empty.`}
                  >
                    <Select
                      allowClear
                      options={[
                        { value: true, label: t`On` },
                        { value: false, label: t`Off` }
                      ]}
                    />
                  </Form.Item>
                </>
              ) : (
                <WarmupPanel
                  view={editing}
                  timezone={timezone}
                  canManage={canManage}
                  members={members}
                  capField={capItem}
                  sendingDay={rules && sendingDayOf(rules.sending_rules)}
                />
              )}
            </Form>

            {editing.night_pause && nightPause && (
              <NightPausePanel
                key={workspaceId}
                workspaceId={workspaceId}
                saved={editing.night_pause}
                inForce={editing.night_pause_in_force}
                value={nightPause}
                onChange={setNightPause}
                canManage={canManage}
              />
            )}

            <div className="mt-6 text-xs" data-testid="sender-domain-facts">
              <div className="mb-2 flex items-center gap-2">
                <Tag className="!m-0">{t`Read only`}</Tag>
                <span className={MUTED}>{t`Filled in by the checks and the provider, not from here.`}</span>
              </div>
              <dl className="m-0 space-y-2">
                {factRow(t`Sent from`, <SentFromCell view={editing} />)}
                {factRow(
                  t`Sender pools`,
                  editing.pools.length === 0
                    ? t`In no pool`
                    : editing.pools.map((pool) => `${poolKindLabel(pool)} ${pool.name}`).join(', ')
                )}
                {factRow(t`Blocklist`, <BlocklistCell view={editing} timezone={timezone} />)}
                {factRow(t`Warm-up reason`, editing.last_reason || t`None recorded`)}
                {factRow(
                  t`Provider details`,
                  editing.vendor_info === undefined || editing.vendor_info === null ? (
                    t`None recorded`
                  ) : (
                    <details>
                      <summary className="cursor-pointer">{t`Show`}</summary>
                      <pre className="m-0 whitespace-pre-wrap break-all">
                        {JSON.stringify(editing.vendor_info, null, 2)}
                      </pre>
                    </details>
                  )
                )}
                {editing.has_record &&
                  factRow(
                    t`Last changed`,
                    [dayOf(editing.updated_at, timezone), writerName(editing.updated_by, members)]
                      .filter(Boolean)
                      .join(' · ')
                  )}
              </dl>
            </div>
          </>
        )}
      </Drawer>
    </div>
  )
}
