import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Alert, App, Button, Card, Form, InputNumber, Popconfirm, Select, Spin, Switch } from 'antd'
import type { FormInstance } from 'antd'
import { useQueryClient } from '@tanstack/react-query'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { SettingsSectionHeader } from './SettingsSectionHeader'
import { DESTINATION_GROUPS, THROTTLE_WINDOW_SECONDS } from './destinationThrottle'
import { useDestinationGroupLabel, useThrottleWindowLabel } from './destinationThrottleHooks'
import {
  SENDING_RULES_LIMITS as LIMITS,
  formValuesFromSendingRules,
  isOfferedWindow,
  sendingRulesFromFormValues,
  type SendingRulesFormValues
} from './sendingRules'
import { sendingRulesQueryKey, useSendingRules } from '../../hooks/useSendingRules'
import { workspaceService } from '../../services/api/workspace'
import type { GetSendingRulesResponse, SendTimeEligibilityCheck, SendTimeEligibilityRule, Workspace } from '../../services/api/types'

interface SendingRulesSettingsProps {
  workspace: Workspace | null
  /** Only owners change the rules; everyone else sees what is in force. */
  isOwner: boolean
  /** Called with the workspace read again after the default throttle was applied to its integrations. */
  onWorkspaceUpdate: (workspace: Workspace) => void
}

type NumberPath = (string | number)[]

/** How many configured email integrations "apply to all" would reach. */
const countEmailIntegrations = (workspace: Workspace): number =>
  (workspace.integrations ?? []).filter(
    (integration) => integration.type === 'email' && Boolean(integration.email_provider?.kind)
  ).length

const numberInput = (value: unknown): value is number => typeof value === 'number' && !Number.isNaN(value)

/**
 * Settings, Sending rules: everything the owners can tune about how the workspace sends and what
 * watches its mail, in one page, saved as one document under the workspace's `sending_rules`.
 */
export function SendingRulesSettings({
  workspace,
  isOwner,
  onWorkspaceUpdate
}: SendingRulesSettingsProps) {
  const { t } = useLingui()
  const { message } = App.useApp()
  const queryClient = useQueryClient()
  const [form] = Form.useForm<SendingRulesFormValues>()
  const { data, isLoading, isError, refetch } = useSendingRules(workspace?.id)
  const workspaceId = workspace?.id
  // Unsaved edits belong to the workspace they were made in. Held as that workspace's id rather
  // than as a flag, so that moving to another workspace leaves it with none: the form shows the
  // new workspace's rules and a Save can never write one workspace's edits onto another.
  const [dirtyIn, setDirtyIn] = useState<string | null>(null)
  const dirty = dirtyIn !== null && dirtyIn === workspaceId
  const [saving, setSaving] = useState(false)
  const [applying, setApplying] = useState(false)
  // The workspace on screen now, for answers that arrive after the owner has moved on.
  const onScreen = useRef(workspaceId)
  onScreen.current = workspaceId

  // Another workspace starts from an empty form, so the previous one's numbers are never shown
  // under it while its own rules load.
  useEffect(() => {
    form.resetFields()
  }, [workspaceId, form])

  // Load what the server holds into the form, once it arrives and for as long as the owner has
  // not started editing it: a refetch must not wipe what is being typed.
  useEffect(() => {
    if (data && !dirty) form.setFieldsValue(formValuesFromSendingRules(data.sending_rules))
  }, [data, dirty, form])

  // The eligibility checks the page shows as read-only text. They are not form fields (the
  // switch is), so they are kept here and follow what loads, what a reset puts back, and what
  // a save answers — the same moments the form is filled.
  const [eligibility, setEligibility] = useState<SendTimeEligibilityRule>({ enabled: false })
  useEffect(() => {
    if (data) setEligibility(data.sending_rules.send_time_eligibility)
  }, [data])

  if (!workspace) return null

  const locked = !isOwner
  const emailIntegrations = countEmailIntegrations(workspace)

  const markDirty = () => setDirtyIn(workspace.id)

  const rememberSaved = (saved: GetSendingRulesResponse['sending_rules']) => {
    queryClient.setQueryData<GetSendingRulesResponse>(sendingRulesQueryKey(workspace.id), (old) =>
      old ? { ...old, sending_rules: saved } : old
    )
  }

  const save = async () => {
    if (!data) return
    let values: SendingRulesFormValues
    try {
      values = await form.validateFields()
    } catch {
      message.error(t`Fix the highlighted fields before saving`)
      return
    }

    const savingFor = workspace.id
    setSaving(true)
    try {
      const response = await workspaceService.updateSendingRules({
        workspace_id: savingFor,
        // The eligibility checks live in the form store (loaded, or reset to the defaults)
        // but hold no fields of their own, so they are read from the store and not from
        // what validateFields answers.
        sending_rules: sendingRulesFromFormValues(values, data.defaults, eligibility)
      })
      rememberSaved(response.sending_rules)
      // The owner may have moved to another workspace while this was saved: its form is not ours.
      if (onScreen.current === savingFor) {
        form.setFieldsValue(formValuesFromSendingRules(response.sending_rules))
        setDirtyIn(null)
      }
      message.success(t`Sending rules saved`)
    } catch (error) {
      message.error(error instanceof Error ? error.message : t`Failed to save the sending rules`)
    } finally {
      setSaving(false)
    }
  }

  // The defaults the server holds go into the form and wait for Save, like any other edit.
  const resetToDefaults = () => {
    if (!data) return
    form.setFieldsValue(formValuesFromSendingRules(data.defaults))
    setEligibility(data.defaults.send_time_eligibility)
    form.validateFields().catch(() => undefined)
    setDirtyIn(workspace.id)
  }

  const applyToAll = async () => {
    const applyingFor = workspace.id
    setApplying(true)
    try {
      const result = await workspaceService.applyDefaultThrottle(applyingFor)
      const { email_integrations: total, updated } = result
      message.success(t`Updated ${updated} of ${total} email integrations`)
      const refreshed = await workspaceService.get(applyingFor)
      // Only the workspace on screen is handed back: the page would show another's as its own.
      if (onScreen.current === applyingFor) onWorkspaceUpdate(refreshed.workspace)
    } catch (error) {
      message.error(
        error instanceof Error ? error.message : t`Failed to apply the default throttle`
      )
    } finally {
      setApplying(false)
    }
  }

  // One whole sentence per number, for a translation to word all of it.
  const applyDescription = t`${plural(emailIntegrations, {
    one: 'This sets the rate limit and throttle of # email integration to the values saved above. Its senders, credentials and active slowdowns are not changed.',
    other:
      'This sets the rate limit and throttle of # email integrations to the values saved above. Their senders, credentials and active slowdowns are not changed.'
  })}`

  return (
    <div>
      <SettingsSectionHeader
        title={t`Sending rules`}
        description={t`Everything about how this workspace sends and watches its mail that can be tuned, in one place. Changes take effect as soon as they are saved.`}
      />

      {!isOwner && (
        <Alert
          type="info"
          showIcon
          className="mb-6"
          title={t`Only workspace owners can change the sending rules. You can see what is in force.`}
        />
      )}

      {isError && (
        <Alert
          type="error"
          showIcon
          className="mb-6"
          title={t`The sending rules could not be loaded.`}
          action={
            <Button size="small" onClick={() => refetch()}>
              {t`Try again`}
            </Button>
          }
        />
      )}

      <Spin spinning={isLoading}>
        <Form<SendingRulesFormValues>
          form={form}
          layout="vertical"
          onValuesChange={markDirty}
          requiredMark={false}
          // The page's own styles hang off this class (src/index.css). The cards stack with 16px
          // between them: the margin utility the cards used to carry never applied to an antd card.
          className="sending-rules flex flex-col gap-4"
        >
          <DeliverabilityCard locked={locked} />
          <BounceHandlingCard form={form} locked={locked} />
          <AlertsCard form={form} locked={locked} />
          <AutoSlowdownCard form={form} locked={locked} />
          <SendTimeEligibilityCard locked={locked} eligibility={eligibility} />
          <DefaultIntegrationCard
            form={form}
            locked={locked}
            applyAction={
              isOwner ? (
                <div className="mt-6" data-testid="apply-default-throttle">
                  <div className="font-medium">{t`Existing email integrations`}</div>
                  <div className="sr-help mb-3">
                    {t`Writes the rate limit and throttle saved above to every email integration this workspace already has. Their senders, credentials and active slowdowns are kept.`}
                  </div>
                  <Popconfirm
                    title={t`Apply to all email integrations?`}
                    description={applyDescription}
                    okText={t`Apply`}
                    cancelText={t`Cancel`}
                    onConfirm={applyToAll}
                    disabled={dirty || emailIntegrations === 0}
                  >
                    <Button loading={applying} disabled={dirty || emailIntegrations === 0}>
                      {t`Apply to all email integrations`}
                    </Button>
                  </Popconfirm>
                  {dirty && (
                    <span className="sr-help ml-3">
                      {t`Save your changes first: this applies what is saved.`}
                    </span>
                  )}
                  {!dirty && emailIntegrations === 0 && (
                    <span className="sr-help ml-3">
                      {t`This workspace has no email integrations yet.`}
                    </span>
                  )}
                </div>
              ) : null
            }
          />
        </Form>
      </Spin>

      {isOwner && (
        // Sticky, so Save is in reach from the first card to the last one: this page is as tall as
        // three screens, and the button used to sit at the very bottom of it.
        <div
          className="sticky bottom-4 z-10 mt-4 flex items-center gap-4 rounded-lg border border-gray-200 bg-white/95 px-4 py-3 shadow-md backdrop-blur"
          data-testid="sending-rules-save-bar"
        >
          <Button type="primary" onClick={save} loading={saving} disabled={!data}>
            {t`Save`}
          </Button>
          <Button type="link" className="!px-0" onClick={resetToDefaults} disabled={!data || saving}>
            {t`Reset to defaults`}
          </Button>
        </div>
      )}
    </div>
  )
}

interface CardProps {
  locked: boolean
}

interface FormCardProps extends CardProps {
  form: FormInstance<SendingRulesFormValues>
}

/**
 * A percentage input. A function returning the element, not a component: the form item hands its
 * value and change handler to its direct child, and a wrapper component would have to forward them.
 */
const pctInput = (disabled: boolean) => (
  <InputNumber min={0} max={LIMITS.maxPct} controls={false} suffix="%" disabled={disabled} style={{ width: '100%' }} />
)

function DeliverabilityCard({ locked }: CardProps) {
  const { t } = useLingui()

  const positive = (message: string) => ({
    validator: (_: unknown, value: unknown) =>
      numberInput(value) && value > 0 ? Promise.resolve() : Promise.reject(new Error(message))
  })
  // The red number has to clear the amber one and stay within 100.
  const redAbove = (amberPath: NumberPath) =>
    ({ getFieldValue }: { getFieldValue: (path: NumberPath) => unknown }) => ({
      validator: (_: unknown, value: unknown) => {
        const amber = getFieldValue(amberPath)
        if (numberInput(value) && value <= LIMITS.maxPct && (!numberInput(amber) || value > amber)) {
          return Promise.resolve()
        }
        return Promise.reject(new Error(t`Enter a number above the amber one, at most 100`))
      }
    })

  const amberMessage = t`Enter a number above 0`
  const complaintAmber: NumberPath = ['deliverability_thresholds', 'complaint_amber_pct']
  const hardBounceAmber: NumberPath = ['deliverability_thresholds', 'hard_bounce_amber_pct']

  return (
    <Card title={t`Deliverability page colours`} data-testid="card-deliverability">
      <div className="sr-help mb-4">
        {t`Read by the Deliverability page. A day's rate, in percent of the emails sent, turns amber at the first number and red at the second.`}
      </div>
      <div className="grid grid-cols-2 gap-x-4">
        <Form.Item
          name={complaintAmber}
          label={t`Complaint rate: amber from`}
          rules={[positive(amberMessage)]}
          dependencies={[['deliverability_thresholds', 'complaint_red_pct']]}
        >
          {pctInput(locked)}
        </Form.Item>
        <Form.Item
          name={['deliverability_thresholds', 'complaint_red_pct']}
          label={t`Complaint rate: red from`}
          dependencies={[complaintAmber]}
          rules={[redAbove(complaintAmber)]}
        >
          {pctInput(locked)}
        </Form.Item>
        <Form.Item
          name={hardBounceAmber}
          label={t`Hard bounce rate: amber from`}
          rules={[positive(amberMessage)]}
          dependencies={[['deliverability_thresholds', 'hard_bounce_red_pct']]}
        >
          {pctInput(locked)}
        </Form.Item>
        <Form.Item
          name={['deliverability_thresholds', 'hard_bounce_red_pct']}
          label={t`Hard bounce rate: red from`}
          dependencies={[hardBounceAmber]}
          rules={[redAbove(hardBounceAmber)]}
        >
          {pctInput(locked)}
        </Form.Item>
      </div>
    </Card>
  )
}

/** A whole number between two bounds, with the message to show when it is not. */
const wholeNumberBetween = (min: number, max: number, message: string) => ({
  validator: (_: unknown, value: unknown) =>
    numberInput(value) && Number.isInteger(value) && value >= min && value <= max
      ? Promise.resolve()
      : Promise.reject(new Error(message))
})

/** A percentage above 0 and at most 100. */
const pctRule = (message: string) => ({
  validator: (_: unknown, value: unknown) =>
    numberInput(value) && value > 0 && value <= LIMITS.maxPct
      ? Promise.resolve()
      : Promise.reject(new Error(message))
})

function BounceHandlingCard({ form, locked }: FormCardProps) {
  const { t } = useLingui()
  const enabled = Form.useWatch(['soft_bounce_rule', 'enabled'], form) === true

  return (
    <Card title={t`Bounce handling`} data-testid="card-bounce-handling">
      <Form.Item
        name={['soft_bounce_rule', 'enabled']}
        label={t`Treat repeated soft bounces as a bounce`}
        valuePropName="checked"
        className="sr-switch-row"
        extra={t`A contact who soft bounces too often is treated as bounced. Read by the CRM sync every run.`}
      >
        <Switch disabled={locked} />
      </Form.Item>
      <div className="grid grid-cols-2 gap-x-4">
        <Form.Item
          name={['soft_bounce_rule', 'count']}
          label={t`Soft bounces`}
          extra={t`How many soft bounces within the window make a contact count as bounced.`}
          rules={[
            wholeNumberBetween(
              LIMITS.softBounceCount.min,
              LIMITS.softBounceCount.max,
              t`Enter a whole number from 1 to 100`
            )
          ]}
        >
          <InputNumber min={1} max={LIMITS.softBounceCount.max} precision={0} disabled={locked || !enabled} style={{ width: '100%' }} />
        </Form.Item>
        <Form.Item
          name={['soft_bounce_rule', 'window_days']}
          label={t`Window (days)`}
          extra={t`The soft bounces are counted over this many days.`}
          rules={[
            wholeNumberBetween(
              LIMITS.softBounceWindowDays.min,
              LIMITS.softBounceWindowDays.max,
              t`Enter a whole number from 1 to 365`
            )
          ]}
        >
          <InputNumber min={1} max={LIMITS.softBounceWindowDays.max} precision={0} disabled={locked || !enabled} style={{ width: '100%' }} />
        </Form.Item>
      </div>
    </Card>
  )
}

function AlertsCard({ form, locked }: FormCardProps) {
  const { t } = useLingui()
  const bounceAlertOn = Form.useWatch(['bounce_alert', 'enabled'], form) === true

  return (
    <Card title={t`Alerts`} data-testid="card-alerts">
      <Form.Item
        name={['bounce_alert', 'enabled']}
        label={t`Daily bounce rate alert`}
        valuePropName="checked"
        className="sr-switch-row"
        extra={t`Raises an alert when a day's bounce rate reaches the rate below. Read by the CRM sync every run, which sends the alert to Telegram.`}
      >
        <Switch disabled={locked} />
      </Form.Item>
      <div className="grid grid-cols-2 gap-x-4">
        <Form.Item
          name={['bounce_alert', 'rate_pct']}
          label={t`Alert at a bounce rate of`}
          extra={t`Percent of the day's emails that bounced.`}
          rules={[pctRule(t`Enter a number above 0, at most 100`)]}
        >
          {pctInput(locked || !bounceAlertOn)}
        </Form.Item>
        <Form.Item
          name={['bounce_alert', 'min_sent']}
          label={t`Only after this many emails sent`}
          extra={t`Keeps a handful of sends from raising the alert.`}
          rules={[
            wholeNumberBetween(
              LIMITS.minSent.min,
              LIMITS.minSent.max,
              t`Enter a whole number from 1 to 10,000,000`
            )
          ]}
        >
          <InputNumber min={1} max={LIMITS.minSent.max} precision={0} disabled={locked || !bounceAlertOn} style={{ width: '100%' }} />
        </Form.Item>
      </div>
      <Form.Item
        name={['signup_alert', 'enabled']}
        label={t`Sign-up alert`}
        valuePropName="checked"
        extra={t`Turns the sign-up alert on or off. Read by the CRM sync every run.`}
        className="sr-switch-row mb-0"
      >
        <Switch disabled={locked} />
      </Form.Item>
    </Card>
  )
}

function AutoSlowdownCard({ form, locked }: FormCardProps) {
  const { t } = useLingui()
  const enabled = Form.useWatch(['auto_slowdown', 'enabled'], form) === true

  return (
    <Card title={t`Automatic slowdown`} data-testid="card-auto-slowdown">
      <Form.Item
        name={['auto_slowdown', 'enabled']}
        label={t`Slow a provider down automatically`}
        valuePropName="checked"
        className="sr-switch-row"
        extra={t`When a receiving provider (Gmail, Microsoft, Yahoo, Apple or other) starts refusing mail, its sends are slowed through the slowdown API. Read by the CRM sync every run.`}
      >
        <Switch disabled={locked} />
      </Form.Item>
      <div className="grid grid-cols-2 gap-x-4">
        <Form.Item
          name={['auto_slowdown', 'trigger_421_pct']}
          label={t`Slow down at a refusal rate of`}
          extra={t`Share of a provider's sends in the last 15 minutes that were refused with a 421 or another rate-limit soft bounce.`}
          rules={[pctRule(t`Enter a number above 0, at most 100`)]}
        >
          {pctInput(locked || !enabled)}
        </Form.Item>
        <Form.Item
          name={['auto_slowdown', 'factor']}
          label={t`Keep this share of the limit`}
          extra={t`0.25 keeps a quarter of the provider's normal limit while the slowdown lasts. From 0.05 to 1.`}
          rules={[
            {
              validator: (_: unknown, value: unknown) =>
                numberInput(value) &&
                value >= LIMITS.slowdownFactor.min &&
                value <= LIMITS.slowdownFactor.max
                  ? Promise.resolve()
                  : Promise.reject(new Error(t`Enter a number from 0.05 to 1`))
            }
          ]}
        >
          <InputNumber
            min={LIMITS.slowdownFactor.min}
            max={LIMITS.slowdownFactor.max}
            controls={false}
            disabled={locked || !enabled}
            style={{ width: '100%' }}
          />
        </Form.Item>
        <Form.Item
          name={['auto_slowdown', 'duration_minutes']}
          label={t`Slowdown lasts (minutes)`}
          extra={t`At most 1440, which is 24 hours.`}
          rules={[
            wholeNumberBetween(
              LIMITS.slowdownMinutes.min,
              LIMITS.slowdownMinutes.max,
              t`Enter a whole number from 1 to 1440`
            )
          ]}
        >
          <InputNumber min={1} max={LIMITS.slowdownMinutes.max} precision={0} disabled={locked || !enabled} style={{ width: '100%' }} />
        </Form.Item>
      </div>
    </Card>
  )
}

/**
 * Send-time eligibility: the switch is the page's, the checks are the API's. They are the CRM's
 * responsible-gambling flags, written by the external sync setup, and what the manager needs day
 * to day is to see what is in force and turn it off in an emergency.
 */
function SendTimeEligibilityCard({ locked, eligibility }: { locked: boolean; eligibility: SendTimeEligibilityRule }) {
  const { t } = useLingui()
  const checks = eligibility.rules ?? []
  const sources = eligibility.sources ?? []

  // One check as a sentence: which field, and what its value must or must not be.
  const checkText = (check: SendTimeEligibilityCheck): string => {
    const values = (check.block_if_equals ?? check.require_equals ?? []).join(', ')
    if (check.block_if_equals) return t`Blocked when ${check.field} is ${values}`
    return t`Sent only when ${check.field} is ${values}`
  }
  // The queue's source names as the page words them.
  const sourceText = (source: string): string => {
    if (source === 'broadcast') return t`broadcasts`
    if (source === 'automation') return t`automations`
    return source
  }

  return (
    <Card title={t`Send-time eligibility`} data-testid="card-send-time-eligibility">
      <Form.Item
        name={['send_time_eligibility', 'enabled']}
        label={t`Re-check eligibility when a queued email is sent`}
        valuePropName="checked"
        className="sr-switch-row"
        extra={t`Reads the contact's current fields at the moment of sending, and blocks the email when a check fails — so a player who self-excludes after the mail was queued is not mailed anyway. The checks themselves are configured through the API.`}
      >
        <Switch disabled={locked} />
      </Form.Item>
      {checks.length > 0 ? (
        <ul className="sr-help mb-0">
          {checks.map((check) => (
            <li key={check.field}>{checkText(check)}</li>
          ))}
          {sources.length > 0 && (
            <li>
              {t`Applies to ${sources.map(sourceText).join(', ')}`}
            </li>
          )}
          <li>{t`A field that is empty fails a "sent only when" check, so the email is blocked.`}</li>
        </ul>
      ) : (
        <div className="sr-help">
          {t`No checks are configured. They are written through the workspaces.updateSendingRules API.`}
        </div>
      )}
    </Card>
  )
}

interface DefaultIntegrationCardProps extends FormCardProps {
  /** The "apply to all" action; owners only, so a read-only page passes nothing. */
  applyAction: ReactNode
}

/** The pace a new email integration starts with, in the shape of an integration's own throttle form. */
function DefaultIntegrationCard({ form, locked, applyAction }: DefaultIntegrationCardProps) {
  const { t } = useLingui()
  const windowLabel = useThrottleWindowLabel()
  const groupLabel = useDestinationGroupLabel()
  const throttle = ['default_integration_throttle', 'throttle'] as const
  const enabled = Form.useWatch([...throttle, 'enabled'], form) === true
  const perDestination = Form.useWatch([...throttle, 'per_destination'], form) === true
  const maxPerWindow = Form.useWatch([...throttle, 'max_per_window'], form) as number | null | undefined
  // An empty group uses the maximum, so the maximum is what the empty inputs show.
  const groupPlaceholder =
    typeof maxPerWindow === 'number' && Number.isInteger(maxPerWindow) && maxPerWindow >= 1
      ? String(maxPerWindow)
      : undefined
  // Off, the numbers mean nothing, so they are locked rather than hidden: what is saved can still
  // be read before switching it back on.
  const throttleLocked = locked || !enabled

  return (
    <Card title={t`Default for new integrations`} data-testid="card-default-integration">
      <div className="sr-help mb-4">
        {t`A new email integration starts with these values when its request does not set its own. Read by Notifuse when the integration is created.`}
      </div>

      <Form.Item
        name={['default_integration_throttle', 'rate_limit_per_minute']}
        label={t`Rate limit (emails per minute)`}
        extra={t`The per-minute rate limit a new email integration starts with. The throttle below applies on top of it.`}
        rules={[
          wholeNumberBetween(1, Number.MAX_SAFE_INTEGER, t`Enter a whole number of at least 1`)
        ]}
      >
        <InputNumber min={1} precision={0} disabled={locked} style={{ width: '100%' }} />
      </Form.Item>

      <Form.Item
        name={[...throttle, 'enabled']}
        label={t`Enable throttling`}
        valuePropName="checked"
        className="sr-switch-row"
      >
        <Switch disabled={locked} />
      </Form.Item>

      <Form.Item
        name={[...throttle, 'per_destination']}
        label={t`Per destination`}
        valuePropName="checked"
        className="sr-switch-row"
        extra={t`Each receiving provider (Gmail, Microsoft, Yahoo, Apple, other) gets a limit of its own inside the maximum above, which caps every destination combined. Recommended for deliverability.`}
      >
        <Switch disabled={throttleLocked} />
      </Form.Item>

      <Form.Item
        name={[...throttle, 'max_per_window']}
        label={t`Maximum emails per window`}
        dependencies={[[...throttle, 'enabled']]}
        rules={[
          ({ getFieldValue }) => ({
            validator: (_, value: number | null | undefined) => {
              if (getFieldValue([...throttle, 'enabled']) !== true) return Promise.resolve()
              if (typeof value === 'number' && Number.isInteger(value) && value >= 1) {
                return Promise.resolve()
              }
              return Promise.reject(new Error(t`Enter a whole number of at least 1`))
            }
          })
        ]}
      >
        <InputNumber min={1} precision={0} style={{ width: '100%' }} disabled={throttleLocked} />
      </Form.Item>

      {/* Hidden, not unmounted, while per destination is off: a field that is not mounted is left
          out of what the form submits, and the server keeps the limits for when it is switched
          back on. */}
      <div
        className="mb-4"
        data-testid="default-throttle-group-limits"
        style={perDestination ? undefined : { display: 'none' }}
      >
        <div className="font-medium text-sm">{t`Limit per destination`}</div>
        <div className="sr-help mb-2">
          {t`Optional. A destination left empty uses the maximum above.`}
        </div>
        <div className="grid grid-cols-2 gap-x-4">
          {DESTINATION_GROUPS.map((group) => (
            <Form.Item
              key={group}
              name={[...throttle, 'group_limits', group]}
              label={groupLabel(group)}
              className="mb-2"
              dependencies={[[...throttle, 'per_destination']]}
              rules={[
                // The limits are hidden while per destination is off: a number nobody can see
                // does not stop the save. The save leaves out the ones the server would refuse.
                ({ getFieldValue }) => ({
                  validator: (_: unknown, value: unknown) =>
                    getFieldValue([...throttle, 'per_destination']) !== true ||
                    value === null ||
                    value === undefined ||
                    (numberInput(value) && Number.isInteger(value) && value >= 1)
                      ? Promise.resolve()
                      : Promise.reject(new Error(t`Enter a whole number of at least 1`))
                })
              ]}
            >
              <InputNumber
                min={1}
                precision={0}
                style={{ width: '100%' }}
                placeholder={groupPlaceholder}
                disabled={throttleLocked}
              />
            </Form.Item>
          ))}
        </div>
      </div>

      <Form.Item
        name={[...throttle, 'window_seconds']}
        label={t`Window size`}
        dependencies={[[...throttle, 'enabled']]}
        rules={[
          // Asked for while the throttle is on, like the maximum. While it is off the select is
          // locked, and a window it does not offer goes as the default's when the rules are saved.
          ({ getFieldValue }) => ({
            validator: (_: unknown, value: unknown) =>
              getFieldValue([...throttle, 'enabled']) !== true || isOfferedWindow(value)
                ? Promise.resolve()
                : Promise.reject(new Error(t`Choose a window size`))
          })
        ]}
      >
        <Select
          disabled={throttleLocked}
          options={THROTTLE_WINDOW_SECONDS.map((seconds) => ({
            value: seconds,
            label: windowLabel(seconds)
          }))}
        />
      </Form.Item>

      <Form.Item
        name={[...throttle, 'spread_randomly']}
        label={t`Spread randomly`}
        valuePropName="checked"
        extra={t`Spaces sends out with random gaps instead of sending a window's quota at once.`}
        className="sr-switch-row mb-0"
      >
        <Switch disabled={throttleLocked} />
      </Form.Item>

      {applyAction}
    </Card>
  )
}
