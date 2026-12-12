import React from 'react'
import { Button, Form, InputNumber, Select, Switch } from 'antd'
import { useLingui } from '@lingui/react/macro'
import TemplateSelectorInput from '../../templates/TemplateSelectorInput'
import { emailProviders } from '../../integrations/EmailProviders'
import {
  findMarketingSender,
  marketingSenderOptionGroups,
  pinnedIntegrationId,
  type SenderSelectOption
} from '../../../utils/marketingSenders'
import { evenWeights } from '../../../utils/senderPool'
import { SenderControl, type SenderSelection } from '../../senders/SenderControl'
import {
  RECENCY_PRIORITY_MAX_FIELDS,
  RECENCY_PRIORITY_MAX_TIER_DAYS,
  type EmailNodeConfig
} from '../../../services/api/automation'
import type { Workspace } from '../../../services/api/types'

const { Option } = Select

// The custom datetime fields a recency can be read from, offered for picking; a
// custom_json_N.key field can be typed in beside them.
const datetimeFieldOptions = Array.from({ length: 15 }, (_, i) => ({
  value: `custom_datetime_${i + 1}`,
  label: `custom_datetime_${i + 1}`
}))

interface EmailConfigFormProps {
  config: EmailNodeConfig
  onChange: (config: EmailNodeConfig) => void
  workspaceId: string
  workspace: Workspace
}

export const EmailConfigForm: React.FC<EmailConfigFormProps> = ({
  config,
  onChange,
  workspaceId,
  workspace
}) => {
  const { t } = useLingui()

  const handleTemplateChange = (templateId: string | null) => {
    onChange({ ...config, template_id: templateId || '' })
  }

  // The senders a node can pick from are those of the provider it sends through: the
  // integration chosen on the node, or the marketing provider the workspace default stands for.
  const getSenders = (integrationId?: string) => {
    const providerId = integrationId || workspace.settings.marketing_email_provider_id
    return (
      workspace.integrations?.find((integration) => integration.id === providerId)
        ?.email_provider?.senders ?? []
    )
  }

  const handleIntegrationChange = (value: string) => {
    // A sender belongs to one integration: when one is chosen on the node, the sender
    // only stays while that integration lists it. Back on the workspace default, the
    // send is routed to whatever integration owns the sender, so any sender the
    // workspace can use stays. The senders of a pool follow the same rule one by one;
    // a pool that loses some is split evenly again, as its weights no longer mean much.
    // The marketing integration is not a pin: a send through it routes to the owner of the
    // sender, as the workspace default does.
    const pinned = pinnedIntegrationId(workspace, value)
    const senderStays = (senderId: string) =>
      pinned === undefined
        ? findMarketingSender(workspace, senderId) !== undefined
        : getSenders(pinned).some((sender) => sender.id === senderId)
    const { integration_id, sender_id, sender_pool, ...rest } = config
    void integration_id
    const next: EmailNodeConfig = { ...rest }
    // A pool takes precedence over a sender stored behind it, which is dropped with it
    if (sender_id && !sender_pool && senderStays(sender_id)) next.sender_id = sender_id
    if (sender_pool) {
      const kept = sender_pool.senders.filter((member) => senderStays(member.sender_id))
      const weights = evenWeights(kept.length)
      next.sender_pool =
        kept.length === sender_pool.senders.length
          ? sender_pool
          : {
              ...sender_pool,
              senders: kept.map((member, index) => ({ ...member, weight: weights[index] }))
            }
    }
    if (value === '') {
      // "Use workspace default" selected — remove override
      onChange(next)
    } else {
      onChange({ ...next, integration_id: value })
    }
  }

  // "Normal" is no key at all, as for a step that never had the setting: the stored config
  // stays free of a value that means the default.
  const handlePriorityChange = (high: boolean) => {
    if (high) {
      onChange({ ...config, priority: 'high' })
    } else {
      const { priority, ...rest } = config
      void priority
      onChange(rest)
    }
  }

  // The message of a field picker that was handed an eleventh field. It belongs to the
  // setting being edited, so switching the setting off or on starts it afresh.
  const [recencyFieldsOverflow, setRecencyFieldsOverflow] = React.useState(false)

  // Off is no key at all, as for a step that never had the setting; on starts from the
  // tiers the server expects when none are spelled (180 and 730 days) and from whatever
  // the step already stored, so turning it off and on again loses nothing.
  const handleRecencyChange = (on: boolean) => {
    setRecencyFieldsOverflow(false)
    if (!on) {
      const { recency_priority, ...rest } = config
      void recency_priority
      onChange(rest)
      return
    }
    onChange({
      ...config,
      recency_priority: {
        fields: config.recency_priority?.fields ?? [],
        tiers_days: config.recency_priority?.tiers_days ?? [180, 730]
      }
    })
  }

  // The server refuses a setting with more than the ten fields it allows; the picker
  // keeps the first ten and says why, so the config stays one the flow can be saved and
  // activated with.
  const maxActivityFields = RECENCY_PRIORITY_MAX_FIELDS
  const handleRecencyFieldsChange = (fields: string[]) => {
    if (!config.recency_priority) return
    const capped = fields.slice(0, RECENCY_PRIORITY_MAX_FIELDS)
    setRecencyFieldsOverflow(fields.length > capped.length)
    onChange({ ...config, recency_priority: { ...config.recency_priority, fields: capped } })
  }

  const handleRecencyTierChange = (index: number, days: number | null) => {
    if (!config.recency_priority) return
    const tiersDays = [...config.recency_priority.tiers_days]
    tiersDays[index] = days ?? 0
    onChange({ ...config, recency_priority: { ...config.recency_priority, tiers_days: tiersDays } })
  }

  const handleRecencyTierRemove = (index: number) => {
    if (!config.recency_priority) return
    onChange({
      ...config,
      recency_priority: {
        ...config.recency_priority,
        tiers_days: config.recency_priority.tiers_days.filter((_, i) => i !== index)
      }
    })
  }

  // The tier "Add tier" appends: a year past the last one, held to the widest tier the server
  // accepts and to a strict ascent. When the last tier already stands at that widest, no
  // larger valid tier exists and nothing is offered.
  const nextRecencyTier = (): number | undefined => {
    const tiers = config.recency_priority?.tiers_days ?? []
    const last = tiers[tiers.length - 1] ?? 0
    const next = Math.min(last + 365, RECENCY_PRIORITY_MAX_TIER_DAYS)
    return next > last ? next : undefined
  }

  const handleRecencyTierAdd = () => {
    if (!config.recency_priority) return
    const next = nextRecencyTier()
    if (next === undefined) return
    onChange({
      ...config,
      recency_priority: { ...config.recency_priority, tiers_days: [...config.recency_priority.tiers_days, next] }
    })
  }

  const handleSenderChange = (next: SenderSelection) => {
    // "Template sender" (no sender and no pool) removes the override
    const { sender_id, sender_pool, ...rest } = config
    void sender_id
    void sender_pool
    onChange({
      ...rest,
      ...(next.sender_id ? { sender_id: next.sender_id } : {}),
      ...(next.sender_pool ? { sender_pool: next.sender_pool } : {})
    })
  }

  const emailIntegrations = React.useMemo(
    () =>
      workspace.integrations?.filter(
        (integration) => integration.type === 'email' && integration.email_provider?.kind
      ) || [],
    [workspace.integrations]
  )

  // A node that names no integration, or names the marketing one, sends through the marketing
  // integration, and a sender of any other marketing-usable integration routes the send there
  // — so their senders are offered too, grouped by integration. A node that pins another
  // integration sends through it: its own senders are the ones to pick from. A pool draws
  // from the same senders as the single sender does.
  const pinnedId = pinnedIntegrationId(workspace, config.integration_id)
  const poolSenderOptions: SenderSelectOption[] = pinnedId
    ? getSenders(pinnedId).map((sender) => ({
        value: sender.id,
        label: `${sender.name} <${sender.email}>`
      }))
    : marketingSenderOptionGroups(workspace, (sender) => `${sender.name} <${sender.email}>`)
  const senderOptions: SenderSelectOption[] = [
    { value: '', label: t`Template sender` },
    ...poolSenderOptions
  ]

  const renderIntegrationOption = (integration: (typeof emailIntegrations)[number]) => {
    const providerKind = integration.email_provider?.kind
    const providerInfo = emailProviders.find((p) => p.kind === providerKind)

    return (
      <Option key={integration.id} value={integration.id}>
        <span className="mr-1">
          {providerInfo ? providerInfo.getIcon('mr-1') : <span className="h-5 w-5 inline-block" />}
        </span>
        <span>{integration.name}</span>
      </Option>
    )
  }

  return (
    <Form layout="vertical" className="nodrag">
      <Form.Item
        label={t`Email Template`}
        required
        extra={t`Select the email template to send`}
      >
        <TemplateSelectorInput
          value={config.template_id || null}
          onChange={handleTemplateChange}
          workspaceId={workspaceId}
          placeholder={t`Select email template...`}
        />
      </Form.Item>

      {emailIntegrations.length > 0 && (
        <>
          <Form.Item
            label={t`Email Integration`}
            extra={t`Override the workspace default email provider for this node`}
          >
            <Select
              className="w-full"
              value={config.integration_id || ''}
              onChange={handleIntegrationChange}
            >
              <Option value="">{t`Use workspace default`}</Option>
              {emailIntegrations.map(renderIntegrationOption)}
            </Select>
          </Form.Item>

          <Form.Item
            label={t`Sender`}
            extra={t`Override the sender of the template for this node`}
          >
            {/* Keyed by the integration the node is pinned to: what the control remembers of the
                one sender or the pool is of senders that integration listed, and is dropped
                with it. The node itself is keyed by NodeConfigPanel. */}
            <SenderControl
              key={pinnedId ?? ''}
              value={{ sender_id: config.sender_id, sender_pool: config.sender_pool }}
              onChange={handleSenderChange}
              oneSenderOptions={senderOptions}
              poolSenderOptions={poolSenderOptions}
              byProvider
            />
          </Form.Item>
        </>
      )}

      <Form.Item
        label={t`High priority`}
        extra={t`Sends ahead of broadcasts and other automation emails in the queue. Use for welcome, verification and other time-sensitive emails.`}
      >
        <Switch checked={config.priority === 'high'} onChange={handlePriorityChange} />
      </Form.Item>

      <Form.Item
        label={t`Send recently active players first`}
        extra={t`Players with the most recent activity on the chosen fields are sent first, within this step's place in the queue. Players with no activity date are sent last.`}
      >
        <Switch checked={config.recency_priority != null} onChange={handleRecencyChange} />
      </Form.Item>

      {config.recency_priority && (
        <>
          <Form.Item
            label={t`Activity fields`}
            extra={t`The contact fields the last activity is read from. Pick a custom datetime field, or type one like custom_json_2.last_play_at that holds a date.`}
            validateStatus={recencyFieldsOverflow ? 'error' : undefined}
            help={recencyFieldsOverflow ? t`At most ${maxActivityFields} activity fields can be set.` : undefined}
          >
            <Select
              mode="tags"
              className="w-full"
              value={config.recency_priority.fields}
              onChange={handleRecencyFieldsChange}
              placeholder={t`Pick or type a field...`}
              tokenSeparators={[',']}
              options={datetimeFieldOptions}
            />
          </Form.Item>

          <Form.Item
            label={t`Activity tiers (days)`}
            extra={t`A player within the first tier is sent first, within the second next; older players and players with no date are sent last.`}
          >
            <div className="flex flex-col gap-2">
              {config.recency_priority.tiers_days.map((days, index) => (
                <div key={index} className="flex items-center gap-2">
                  <InputNumber
                    className="w-full"
                    min={1}
                    max={RECENCY_PRIORITY_MAX_TIER_DAYS}
                    value={days}
                    onChange={(value) => handleRecencyTierChange(index, value)}
                  />
                  {config.recency_priority!.tiers_days.length > 1 && (
                    <Button type="link" onClick={() => handleRecencyTierRemove(index)}>
                      {t`Remove`}
                    </Button>
                  )}
                </div>
              ))}
              {config.recency_priority.tiers_days.length < 3 && (
                <Button
                  type="link"
                  className="self-start"
                  disabled={nextRecencyTier() === undefined}
                  onClick={handleRecencyTierAdd}
                >
                  {t`Add tier`}
                </Button>
              )}
            </div>
          </Form.Item>
        </>
      )}
    </Form>
  )
}
