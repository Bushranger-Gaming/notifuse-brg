import { useMemo, useState } from 'react'
import { Alert, App, Button, Drawer, Form, InputNumber, Select, Table, Tag, Tooltip } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { formatDateInTimezone } from '../../lib/workspaceTimezone'
import { SettingsSectionHeader } from './SettingsSectionHeader'
import { useSenderDomains, useUpdateSenderDomain } from '../../hooks/useSenderDomains'
import type { SenderDomainPool, SenderDomainView } from '../../services/api/senderDomains'
import { SenderDomainStateTag, SenderHoldButton } from './SenderDomainStateControls'

interface SenderDomainsSettingsProps {
  workspaceId: string
  /** Owners and members with broadcasts:write change the records; everyone else reads. */
  canManage: boolean
}

interface SenderDomainFormValues {
  daily_cap: number | null
  warmup_day: number | null
  warmup_status?: string
  warmup_gates_enabled?: boolean
  warmup_hold?: boolean
}

const formValuesOf = (view: SenderDomainView): SenderDomainFormValues => ({
  daily_cap: view.daily_cap,
  warmup_day: view.warmup_day ?? null,
  warmup_status: view.warmup_status,
  warmup_gates_enabled: view.warmup_gates_enabled,
  warmup_hold: view.warmup_hold
})

const dateOf = (raw: string | undefined, timezone: string): string =>
  raw ? formatDateInTimezone(raw, timezone) : '—'

/**
 * Settings, Sender domains: one row per sending domain of the workspace — its daily cap, its
 * warm-up state, its blocklist verdicts, what sends from it and its last 24 hours — and a
 * drawer to edit the cap and the warm-up fields. The blocklist verdicts and the vendor's own
 * view of a domain are read here and written by the domain checkers, never from the console.
 */
export function SenderDomainsSettings({ workspaceId, canManage }: SenderDomainsSettingsProps) {
  const { t } = useLingui()
  // Dates read on the workspace's clock, never the browser's
  const timezone = useWorkspaceTimezone(workspaceId)
  const { message } = App.useApp()
  const { data, isLoading, isError, refetch } = useSenderDomains(workspaceId)
  const update = useUpdateSenderDomain(workspaceId)
  const [form] = Form.useForm<SenderDomainFormValues>()
  const [editing, setEditing] = useState<SenderDomainView | null>(null)

  const domains = data?.sender_domains ?? []

  // The warm-up statuses the server accepts, with the words the warm-up controller uses.
  const warmupStatusOptions = [
    { value: 'warming', label: t`Warming up` },
    { value: 'held', label: t`Held` },
    { value: 'stepped_back', label: t`Stepped back` },
    { value: 'warm', label: t`Warm (ramp finished)` },
    { value: 'off', label: t`Off` }
  ]

  const columns = useMemo(
    () => [
      {
        title: t`Domain`,
        key: 'domain',
        render: (_: unknown, view: SenderDomainView) => (
          <span className="break-all font-medium">{view.domain}</span>
        )
      },
      {
        title: t`Cap per day`,
        key: 'cap',
        width: 110,
        render: (_: unknown, view: SenderDomainView) =>
          view.has_record ? (
            view.daily_cap
          ) : (
            <Tooltip title={t`No record yet: this domain sends as it always did`}>
              <Tag>{t`Not held`}</Tag>
            </Tooltip>
          )
      },
      {
        title: t`Warm-up`,
        key: 'warmup',
        width: 150,
        render: (_: unknown, view: SenderDomainView) =>
          view.warmup_status ? (
            <>
              {view.warmup_day !== undefined && view.warmup_day !== null && <span>{t`Day ${view.warmup_day}`}</span>}
              {view.warmup_status === 'warming' ? (
                <Tag color="green">{t`Warming`}</Tag>
              ) : view.warmup_status === 'held' ? (
                <Tag color="gold">{t`Held`}</Tag>
              ) : view.warmup_status === 'stepped_back' ? (
                <Tag color="orange">{t`Stepped back`}</Tag>
              ) : (
                <Tag>{view.warmup_status === 'off' ? t`Off` : t`Warm`}</Tag>
              )}
            </>
          ) : (
            '—'
          )
      },
      {
        title: t`Gates`,
        key: 'gates',
        width: 90,
        render: (_: unknown, view: SenderDomainView) =>
          view.warmup_gates_enabled === undefined ? '—' : view.warmup_gates_enabled ? t`On` : t`Off`
      },
      {
        title: t`State`,
        key: 'state',
        width: 170,
        render: (_: unknown, view: SenderDomainView) => (
          <div className="flex items-center gap-2" onClick={(event) => event.stopPropagation()}>
            <SenderDomainStateTag view={view} workspaceId={workspaceId} />
            <SenderHoldButton view={view} workspaceId={workspaceId} canManage={canManage} />
          </div>
        )
      },
      {
        title: t`Blocklist`,
        key: 'blocklist',
        width: 100,
        render: (_: unknown, view: SenderDomainView) =>
          view.blocklist_status === 'listed' ? (
            <Tag color="red">{t`Listed`}</Tag>
          ) : view.blocklist_status === 'clear' ? (
            <Tag color="green">{t`Clear`}</Tag>
          ) : (
            '—'
          )
      },
      {
        title: t`Sent from`,
        key: 'integrations',
        render: (_: unknown, view: SenderDomainView) =>
          view.integrations.length === 0
            ? t`Nothing sends from it`
            : view.integrations
                .map((use) => `${use.integration_name} (${use.sender_addresses.length})`)
                .join(', ')
      },
      {
        title: t`Sender pools`,
        key: 'pools',
        render: (_: unknown, view: SenderDomainView) =>
          view.pools.length === 0 ? '—' : view.pools.map((pool) => pool.name).join(', ')
      },
      {
        title: t`Last 24 hours`,
        key: 'last24h',
        width: 220,
        render: (_: unknown, view: SenderDomainView) =>
          t`${view.last_24h.sent} sent, ${view.last_24h.delivered} delivered, ${view.last_24h.deferred} deferred, ${view.last_24h.bounced} bounced`
      }
    ],
    [t]
  )

  const poolKindLabel = (pool: SenderDomainPool) =>
    pool.kind === 'automation' ? t`Automation` : t`Broadcast`

  const openDrawer = (view: SenderDomainView) => {
    setEditing(view)
    form.setFieldsValue(formValuesOf(view))
  }

  const closeDrawer = () => {
    setEditing(null)
    form.resetFields()
  }

  const save = async () => {
    if (!editing) return
    let values: SenderDomainFormValues
    try {
      values = await form.validateFields()
    } catch {
      // The refusal is already shown beside the field it names.
      return
    }
    try {
      await update.mutateAsync({
        domain: editing.domain,
        // An undefined field is left as it is on the server; only what the form holds is sent.
        daily_cap: values.daily_cap ?? undefined,
        warmup_day: values.warmup_day ?? undefined,
        warmup_status: values.warmup_status,
        warmup_gates_enabled: values.warmup_gates_enabled,
        warmup_hold: values.warmup_hold
      })
      message.success(t`Sender domain updated`)
      closeDrawer()
    } catch (error) {
      // validateFields' own refusal never reaches here; this is the server's answer.
      message.error(error instanceof Error ? error.message : t`Failed to update the sender domain`)
    }
  }

  return (
    <div>
      <SettingsSectionHeader
        title={t`Sender domains`}
        description={t`One row per sending domain: the cap its sends are held to per day, its warm-up state, the blocklist verdicts of the domain checkers, and its last 24 hours. The blocklist verdicts and the provider's own view of a domain are written by the checks that read them, not from here.`}
      />

      <p className="mb-2 text-sm text-gray-500">
        {t`A held domain's senders send nothing: the pool picks another sender, and a journey whose senders are all held waits until one is released. Queued mail waits in the queue, and is sent the moment the domain is released. Transactional mail is not held.`}
      </p>
      <p className="mb-2 text-sm text-gray-500">
        {t`What stops a send is judged in this order: suppression, list status, sender state, pool pick among eligible senders, effective daily cap, provider rate.`}
      </p>

      {isError && (
        <Alert
          type="error"
          showIcon
          className="!mb-4"
          message={t`Failed to load the sender domains`}
          action={
            <Button size="small" onClick={() => refetch()}>
              {t`Try again`}
            </Button>
          }
        />
      )}

      <Table
        rowKey="domain"
        size="small"
        loading={isLoading}
        dataSource={domains}
        columns={columns}
        pagination={false}
        onRow={(view) => ({
          onClick: () => openDrawer(view),
          style: canManage ? { cursor: 'pointer' } : undefined
        })}
      />

      <Drawer
        title={editing ? editing.domain : ''}
        open={editing !== null}
        onClose={closeDrawer}
        width={480}
        footer={
          canManage ? (
            <div className="flex justify-end gap-2">
              <Button onClick={closeDrawer}>{t`Cancel`}</Button>
              <Button type="primary" loading={update.isPending} onClick={save}>
                {t`Save`}
              </Button>
            </div>
          ) : undefined
        }
      >
        {editing && (
          <>
            <Form form={form} layout="vertical" disabled={!canManage}>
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
            </Form>

            <div className="mt-6 space-y-2 text-sm text-gray-500">
              <div className="flex items-center gap-2">
                <Tag>{t`Read only`}</Tag>
                <span>{t`Written by the checks and the sync that read them, never from here.`}</span>
              </div>
              <div>
                {t`Sender pools`}:{' '}
                {editing.pools.length === 0
                  ? '—'
                  : editing.pools.map((pool) => `${poolKindLabel(pool)} ${pool.name}`).join(', ')}
              </div>
              <div>
                {t`Blocklist`}:{' '}
                {editing.blocklist_status === 'listed'
                  ? t`Listed since ${dateOf(editing.blocklist_since, timezone)}`
                  : editing.blocklist_status === 'clear'
                    ? t`Clear (checked ${dateOf(editing.blocklist_checked_at, timezone)})`
                    : t`Not checked yet`}
              </div>
              <div className="flex items-center gap-2">
                {t`State`}:
                <SenderDomainStateTag view={editing} workspaceId={workspaceId} />
                <SenderHoldButton view={editing} workspaceId={workspaceId} canManage={canManage} />
              </div>
              <div>
                {t`Warm-up reason`}: {editing.last_reason ?? '—'}
              </div>
              <div>
                {t`Vendor info`}:{' '}
                {editing.vendor_info === undefined
                  ? '—'
                  : JSON.stringify(editing.vendor_info, null, 2)}
              </div>
              <div>
                {t`Last written`}: {dateOf(editing.updated_at, timezone)} ({editing.updated_by || t`migration`})
              </div>
            </div>
          </>
        )}
      </Drawer>
    </div>
  )
}
