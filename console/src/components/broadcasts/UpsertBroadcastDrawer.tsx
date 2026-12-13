import { useState, useEffect, useMemo, useRef } from 'react'
import {
  Button,
  Collapse,
  Drawer,
  Form,
  Input,
  Select,
  Space,
  App,
  Row,
  Col,
  Switch,
  InputNumber,
  Popconfirm,
  Alert,
  Tag,
  Tooltip,
  Checkbox
} from 'antd'
import { useLingui } from '@lingui/react/macro'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import {
  broadcastApi,
  Broadcast,
  CreateBroadcastRequest,
  UpdateBroadcastRequest
} from '../../services/api/broadcast'
import type { Workspace } from '../../services/api/types'
import TemplateSelectorInput from '../templates/TemplateSelectorInput'
import { DeleteOutlined, InfoCircleOutlined } from '@ant-design/icons'
import React from 'react'
import extractTLD from '../../lib/tld'
import type { List } from '../../services/api/list'
import { DataFeedSettings } from './DataFeedSettings'
import type { GlobalFeedSettings, RecipientFeedSettings } from '../../services/api/broadcast'
import { getEmailTrackingPolicy, TRACKING_DOCS_URL } from '../../lib/emailTracking'
import { nightPausesQueryKey } from '../../hooks/useNightPauses'
import { BroadcastNightPause } from '../night_pause/BroadcastNightPause'
import { cleanSetting, samePause } from '../night_pause/nightPause'
import type { NightPauseSetting } from '../../services/api/nightPause'
import { marketingSenderOptionGroups, type SenderSelectOption } from '../../utils/marketingSenders'
import type { SenderPool } from '../../services/api/senderPool'
import { SenderControl } from '../senders/SenderControl'
import { useSenderPoolValidationMessage } from '../../hooks/useSenderPool'
import { CategoryInput, TagsSelect } from '../common/ClassificationFields'
import { OptionGroup, PageSection } from './OptionGroup'
import { isInMoreOptions, moreOptionsLine, moreOptionsSummary, utmCampaignFromName } from './moreOptions'

// Whether the A/B test was switched on or off: the parts of the page that depend on it follow
type WithTestSettings = { test_settings?: { enabled?: boolean } }
const testEnabledChanged = (prev: WithTestSettings, next: WithTestSettings) =>
  prev.test_settings?.enabled !== next.test_settings?.enabled

// Custom component to handle A/B testing configuration
const ABTestingConfig = ({ form }: { form: ReturnType<typeof Form.useForm>[0] }) => {
  const { t } = useLingui()
  const autoSendWinner = Form.useWatch(['test_settings', 'auto_send_winner'], form)

  if (!autoSendWinner) return null

  return (
    <Row gutter={24}>
      <Col span={12}>
        <Form.Item
          name={['test_settings', 'auto_send_winner_metric']}
          label={t`Winning metric`}
          rules={[{ required: true }]}
        >
          <Select
            options={[
              { value: 'open_rate', label: t`Open Rate` },
              { value: 'click_rate', label: t`Click Rate` }
            ]}
          />
        </Form.Item>
      </Col>
      <Col span={12}>
        <Form.Item
          name={['test_settings', 'test_duration_hours']}
          label={t`Test duration (hours)`}
          rules={[{ required: true }]}
        >
          <InputNumber min={1} />
        </Form.Item>
      </Col>
    </Row>
  )
}

// A form control that shows nothing: it registers a value with the form, so that
// validateFields hands it to onFinish, while a control elsewhere edits it.
const FieldRegistration = (_props: { value?: unknown; onChange?: unknown }) => null

interface VariationSenderFieldProps {
  // Where the variation's fields are, as the Form.Items around it name them (relative to a
  // Form.List when inside one) and as the form as a whole does
  namePrefix: (string | number)[]
  valuePrefix: (string | number)[]
  label: string
  oneSenderOptions: SenderSelectOption[]
  poolSenderOptions: SenderSelectOption[]
  onEdit: () => void
}

// The sender of a variation: one sender or a pool of senders, both held by the form as the
// variation's `sender_id` and `sender_pool` (never both: a pool takes precedence on the
// server). The control edits the two together, so they are written to the form directly,
// and registered through fields of their own. The pool field carries the rule that blocks
// the save while the pool is not one the server accepts.
function VariationSenderField({
  namePrefix,
  valuePrefix,
  label,
  oneSenderOptions,
  poolSenderOptions,
  onEdit
}: VariationSenderFieldProps) {
  const form = Form.useFormInstance()
  const senderId = Form.useWatch([...valuePrefix, 'sender_id'], form) as string | undefined
  const senderPool = Form.useWatch([...valuePrefix, 'sender_pool'], form) as SenderPool | undefined
  const poolMessage = useSenderPoolValidationMessage()

  return (
    <>
      <Form.Item name={[...namePrefix, 'sender_id']} noStyle>
        <FieldRegistration />
      </Form.Item>
      <Form.Item
        name={[...namePrefix, 'sender_pool']}
        noStyle
        rules={[
          {
            validator: (_, pool?: SenderPool) => {
              const message = poolMessage(pool)
              return message ? Promise.reject(new Error(message)) : Promise.resolve()
            }
          }
        ]}
      >
        <FieldRegistration />
      </Form.Item>
      <Form.Item label={label}>
        <SenderControl
          value={{ sender_id: senderId, sender_pool: senderPool }}
          onChange={(next) => {
            form.setFieldValue([...valuePrefix, 'sender_id'], next.sender_id)
            form.setFieldValue([...valuePrefix, 'sender_pool'], next.sender_pool)
            onEdit()
          }}
          oneSenderOptions={oneSenderOptions}
          poolSenderOptions={poolSenderOptions}
        />
      </Form.Item>
    </>
  )
}

interface UpsertBroadcastDrawerProps {
  workspace: Workspace
  broadcast?: Broadcast
  buttonProps?: Record<string, unknown>
  buttonContent?: React.ReactNode
  onClose?: () => void
  lists?: List[]
  segments?: { id: string; name: string; color: string; users_count?: number }[]
  // The workspace's existing categories and tags, offered as suggestions.
  categories?: string[]
  tagSuggestions?: string[]
}

export function UpsertBroadcastDrawer({
  workspace,
  broadcast,
  buttonProps = {},
  buttonContent,
  onClose,
  lists = [],
  segments = [],
  categories = [],
  tagSuggestions = []
}: UpsertBroadcastDrawerProps) {
  const { t } = useLingui()
  const [isOpen, setIsOpen] = useState(false)
  const [form] = Form.useForm()
  const queryClient = useQueryClient()
  const [loading, setLoading] = useState(false)
  const { message, modal } = App.useApp()
  const [formTouched, setFormTouched] = useState(false)
  // "More options" is closed on a new broadcast, and on an existing one that has nothing set in it
  const [moreOpen, setMoreOpen] = useState(false)
  // Something to do once "More options" is open and on screen: a field to scroll to
  const [afterOpen, setAfterOpen] = useState<{ run: () => void } | null>(null)
  const abTestRef = useRef<HTMLDivElement>(null)
  const dataFeedsRef = useRef<HTMLDivElement>(null)
  const [globalFeed, setGlobalFeed] = useState<GlobalFeedSettings>({
    enabled: false,
    url: '',
    headers: []
  })
  const [recipientFeed, setRecipientFeed] = useState<RecipientFeedSettings>({
    enabled: false,
    url: '',
    headers: []
  })

  // Watch campaign name changes using Form.useWatch
  const campaignName = Form.useWatch('name', form)
  const trackingPolicy = getEmailTrackingPolicy(workspace.settings)
  const workspaceTracks = trackingPolicy.opens_enabled || trackingPolicy.clicks_enabled
  const broadcastUntracked = Form.useWatch('tracking_mode', form) === 'no_tracking'

  // A variation may send from one of the senders a marketing send can use — any
  // email integration whose kind may serve marketing, grouped by integration — in
  // place of the sender its template names, or spread its recipients over several of
  // them in a pool. The empty value of the single picker is "no override": the
  // template's sender is used.
  const poolSenderOptions = useMemo(
    () => marketingSenderOptionGroups(workspace, (sender) => `${sender.name} <${sender.email}>`),
    [workspace]
  )
  const senderOptions = useMemo(
    () => [{ value: '', label: t`Template sender` }, ...poolSenderOptions],
    [poolSenderOptions, t]
  )

  // Update utm_campaign when campaign name changes
  useEffect(() => {
    if (campaignName && isOpen) {
      // Set the utm_campaign value
      form.setFieldValue(['utm_parameters', 'campaign'], utmCampaignFromName(campaignName))
    }
  }, [campaignName, form, isOpen])

  // The section opens, and only then is there somewhere to scroll to: a hidden field cannot
  // be scrolled to or focused. The timer lets the opening render first.
  useEffect(() => {
    if (!afterOpen) return
    const timer = window.setTimeout(() => {
      afterOpen.run()
      setAfterOpen(null)
    }, 0)
    return () => window.clearTimeout(timer)
  }, [afterOpen])

  const revealInMoreOptions = (run: () => void) => {
    setMoreOpen(true)
    setAfterOpen({ run })
  }

  const scrollToGroup = (group: React.RefObject<HTMLDivElement>) => () =>
    group.current?.scrollIntoView?.({ behavior: 'smooth', block: 'start' })

  // What the closed header says: what is set in the section and differs from a new broadcast.
  // The watches keep the values the form holds for fields that are not on screen too.
  const watched = { form, preserve: true }
  const watchedTestEnabled = Form.useWatch(['test_settings', 'enabled'], watched)
  const watchedCategory = Form.useWatch('category', watched)
  const watchedTags = Form.useWatch('tags', watched)
  const watchedUtm = Form.useWatch('utm_parameters', watched)
  const watchedTracking = Form.useWatch('tracking_mode', watched)
  const watchedPause = Form.useWatch('night_pause', watched)
  const watchedExclude = Form.useWatch(['audience', 'exclude_unsubscribed'], watched)
  const moreOptionsHeadline = moreOptionsLine({
    name: campaignName,
    testEnabled: watchedTestEnabled,
    category: watchedCategory,
    tags: watchedTags,
    trackingMode: watchedTracking,
    utm: watchedUtm,
    defaultUtmSource: extractTLD(workspace.settings.website_url || '') || undefined,
    feedsOn: Number(globalFeed.enabled) + Number(recipientFeed.enabled),
    nightPause: watchedPause,
    excludeUnsubscribed: watchedExclude
  })

  const upsertBroadcastMutation = useMutation({
    // The payload arrives fully built from onFinish. Stamping a schedule here as well
    // overwrote the one the caller chose to send — or not to send — on every save, which
    // put an empty schedule on an already-booked broadcast whose owner only fixed a typo.
    // Both casts narrow the union to the branch `broadcast` has already chosen; neither
    // papers over a field the payload is missing. Nothing about the request types makes
    // them removable — schedule being optional on an update does not help — so deleting
    // one means giving the union a discriminant, which buys no safety here.
    mutationFn: (values: CreateBroadcastRequest | UpdateBroadcastRequest) => {
      if (broadcast) {
        return broadcastApi.update(values as UpdateBroadcastRequest)
      }
      return broadcastApi.create(values as CreateBroadcastRequest)
    },
    onSuccess: () => {
      message.success(broadcast ? t`Broadcast updated successfully` : t`Broadcast created successfully`)
      handleClose()
      queryClient.invalidateQueries({ queryKey: ['broadcasts', workspace.id] })
      // A pause saved with the broadcast shows on Sending rules and in the sender drawers too.
      queryClient.invalidateQueries({ queryKey: nightPausesQueryKey(workspace.id) })
      setLoading(false)
    },
    onError: (error) => {
      message.error(broadcast ? t`Failed to update broadcast: ${error.message}` : t`Failed to create broadcast: ${error.message}`)
      setLoading(false)
    }
  })

  const showDrawer = () => {
    if (broadcast) {
      // For existing broadcasts, we need to ensure the schedule settings
      // match our form structure with the new fields
      form.setFieldsValue({
        id: broadcast.id,
        name: broadcast.name,
        category: broadcast.category || undefined,
        tags: broadcast.tags || [],
        audience: {
          ...broadcast.audience
        },
        test_settings: broadcast.test_settings,
        utm_parameters: broadcast.utm_parameters || undefined,
        tracking_mode: broadcast.tracking_mode || 'inherit',
        night_pause: broadcast.night_pause ?? { mode: 'follow' }
        // metadata is deliberately not seeded: no field registers it, so the form
        // would hold a value nothing can edit and nothing reads back. The server
        // keeps the stored metadata when the key is absent from the payload.
      })
      // Set data feed settings from broadcast
      const storedGlobalFeed = broadcast.data_feed?.global_feed || {
        enabled: false,
        url: '',
        headers: []
      }
      const storedRecipientFeed = broadcast.data_feed?.recipient_feed || {
        enabled: false,
        url: '',
        headers: []
      }
      setGlobalFeed(storedGlobalFeed)
      setRecipientFeed(storedRecipientFeed)
      // The section starts open when anything in it is set. The utm_campaign is made from the
      // name as the drawer opens (the effect above), so that is the one compared here.
      setMoreOpen(
        moreOptionsSummary({
          name: broadcast.name,
          testEnabled: broadcast.test_settings?.enabled,
          category: broadcast.category,
          tags: broadcast.tags,
          trackingMode: broadcast.tracking_mode,
          utm: {
            ...broadcast.utm_parameters,
            campaign: broadcast.name
              ? utmCampaignFromName(broadcast.name)
              : broadcast.utm_parameters?.campaign
          },
          defaultUtmSource: extractTLD(workspace.settings.website_url || '') || undefined,
          feedsOn: Number(storedGlobalFeed.enabled) + Number(storedRecipientFeed.enabled),
          nightPause: broadcast.night_pause,
          excludeUnsubscribed: broadcast.audience?.exclude_unsubscribed
        }).length > 0
      )
    } else {
      // Extract TLD from website URL
      const websiteTLD = extractTLD(workspace.settings.website_url || '')

      // Set default values for a new broadcast
      form.setFieldsValue({
        name: '',
        category: undefined,
        tags: [],
        audience: {
          list: undefined,
          segments: [],
          exclude_unsubscribed: true
        },
        test_settings: {
          enabled: false,
          sample_percentage: 50,
          auto_send_winner: false,
          variations: [
            {
              id: 'default',
              name: 'Default',
              template_id: ''
            }
          ]
        },
        utm_parameters: {
          source: websiteTLD || undefined,
          medium: 'email'
        },
        tracking_mode: 'inherit',
        night_pause: { mode: 'follow' }
      })
      // Reset data feed settings to defaults
      setGlobalFeed({
        enabled: false,
        url: '',
        headers: []
      })
      setRecipientFeed({
        enabled: false,
        url: '',
        headers: []
      })
      setMoreOpen(false)
    }
    setFormTouched(false)
    setAfterOpen(null)
    setIsOpen(true)
  }

  const handleClose = () => {
    if (formTouched && !loading && !upsertBroadcastMutation.isPending) {
      modal.confirm({
        title: t`Unsaved changes`,
        content: t`You have unsaved changes. Are you sure you want to close this drawer?`,
        okText: t`Yes`,
        cancelText: t`No`,
        onOk: () => {
          setIsOpen(false)
          form.resetFields()
          setFormTouched(false)
          setMoreOpen(false)
          if (onClose) {
            onClose()
          }
        }
      })
    } else {
      setIsOpen(false)
      form.resetFields()
      setFormTouched(false)
      setMoreOpen(false)
      if (onClose) {
        onClose()
      }
    }
  }

  const renderDrawerFooter = () => {
    return (
      <div className="text-right">
        <Space>
          <Button type="link" loading={loading} onClick={handleClose}>
            {t`Cancel`}
          </Button>
          <Button
            loading={loading || upsertBroadcastMutation.isPending}
            onClick={() => {
              form.submit()
            }}
            type="primary"
          >
            {t`Save`}
          </Button>
        </Space>
      </div>
    )
  }

  return (
    <>
      <Button type="primary" onClick={showDrawer} {...buttonProps}>
        {buttonContent || (broadcast ? t`Edit Broadcast` : t`Create Broadcast`)}
      </Button>
      {isOpen && (
        <Drawer
          title={<>{broadcast ? t`Edit broadcast` : t`Create a broadcast`}</>}
          closable={true}
          keyboard={false}
          mask={{ closable: false }}
          size="700px"
          open={isOpen}
          onClose={handleClose}
          className="drawer-no-transition drawer-body-no-padding"
          extra={renderDrawerFooter()}
        >
          <Form
            form={form}
            layout="vertical"
            onFinish={(values) => {
              // Validate feed URLs if enabled. The feeds are in "More options": it opens, and
              // the page goes to them.
              if (globalFeed.enabled && !globalFeed.url) {
                message.error(t`Global feed URL is required when enabled`)
                revealInMoreOptions(scrollToGroup(dataFeedsRef))
                return
              }
              if (recipientFeed.enabled && !recipientFeed.url) {
                message.error(t`Per-recipient feed URL is required when enabled`)
                revealInMoreOptions(scrollToGroup(dataFeedsRef))
                return
              }

              setLoading(true)

              // Ensure workspace_id is included
              const payload = {
                ...values,
                workspace_id: workspace.id,
                // Include data feed settings (consolidated). Both sub-feeds are always
                // sent, disabled ones included: the server reads an absent data_feed -
                // and an absent sub-feed inside it - as "keep what is stored", so
                // omitting a feed the user just switched off would leave the broadcast
                // calling its URL on every send.
                data_feed: {
                  global_feed: globalFeed,
                  recipient_feed: recipientFeed
                }
              }

              // A sender pool takes precedence over a variation's sender_id, so a variation
              // with a pool never goes out with a sender_id next to it, whatever it was
              // loaded with
              if (Array.isArray(payload.test_settings?.variations)) {
                payload.test_settings.variations = payload.test_settings.variations.map(
                  (variation: { sender_id?: string; sender_pool?: SenderPool }) => {
                    if (!variation?.sender_pool) return variation
                    const { sender_id, ...rest } = variation
                    void sender_id
                    return rest
                  }
                )
              }

              // Only a pause somebody changed is sent: left out, the stored one stays, and a new
              // broadcast follows its sender. A server without the pause has no field for it.
              const pause: NightPauseSetting | undefined = payload.night_pause
              delete payload.night_pause
              if (pause && !samePause(pause, broadcast?.night_pause ?? { mode: 'follow' })) {
                payload.night_pause = cleanSetting(pause)
              }

              if (broadcast) {
                payload.id = broadcast.id
                // No schedule key on an edit. The drawer has no date control — sending is
                // arranged from the send-or-schedule modal — so anything it put here would
                // be a guess, and the empty default is the worst one: it unbooks a
                // scheduled broadcast, and resuming an unbooked broadcast sends it at once.
                // Absent is the server's "leave the stored schedule alone".
              } else {
                // A new broadcast is always created unscheduled; broadcasts.schedule is
                // what books one afterwards.
                payload.schedule = {
                  is_scheduled: false,
                  use_recipient_timezone: false
                }
              }

              // Normalize list to always be a string (single select)
              if (payload.audience?.list && Array.isArray(payload.audience.list)) {
                payload.audience.list = payload.audience.list[0]
              }

              upsertBroadcastMutation.mutate(payload)
            }}
            onFinishFailed={(info) => {
              const [firstError] = info.errorFields
              if (firstError) {
                // A wrong field inside "More options" opens it. The page goes to the first
                // wrong field, and puts the cursor in it.
                const testEnabled = Boolean(form.getFieldValue(['test_settings', 'enabled']))
                const goToFirstError = () => form.scrollToField(firstError.name, { focus: true })
                if (
                  info.errorFields.some((field) =>
                    isInMoreOptions(field.name as (string | number)[], testEnabled)
                  )
                ) {
                  revealInMoreOptions(goToFirstError)
                } else {
                  goToFirstError()
                }

                message.error(t`Please check the form for errors.`)
              }
              setLoading(false)
            }}
            onValuesChange={() => {
              setFormTouched(true)
            }}
          >
            <div className="p-8">
              <Form.Item
                name="name"
                label={t`Broadcast name`}
                rules={[{ required: true, message: t`Please enter a broadcast name` }]}
              >
                <Input placeholder={t`E.g. Weekly Newsletter - May 2023`} />
              </Form.Item>

              <PageSection title={t`To`}>
                <Form.Item
                  name={['audience', 'list']}
                  label={t`List`}
                  rules={[
                    {
                      required: true,
                      type: 'string',
                      message: t`Please select a list`
                    }
                  ]}
                >
                  <Select
                    placeholder={t`Select a list`}
                    options={lists.map((list) => ({
                      value: list.id,
                      label: list.name
                    }))}
                  />
                </Form.Item>

                <Form.Item
                  name={['audience', 'segments']}
                  label={
                    <span>
                      {t`Belonging to at least one of the following segments`}{' '}
                      <Tooltip
                        title={t`Optionally filter contacts by segments within the selected lists`}
                        className="ml-1"
                      >
                        <InfoCircleOutlined style={{ color: '#999' }} />
                      </Tooltip>
                    </span>
                  }
                >
                  <Select
                    mode="multiple"
                    placeholder={t`Select segments (optional)`}
                    options={segments.map((segment) => ({
                      value: segment.id,
                      label: segment.name
                    }))}
                    optionRender={(option) => {
                      const segment = segments.find((s) => s.id === option.value)
                      if (!segment) return option.label

                      return (
                        <Tag color={segment.color} variant="filled">
                          {segment.name}
                          {segment.users_count !== undefined && (
                            <span className="ml-1">({segment.users_count.toLocaleString()})</span>
                          )}
                        </Tag>
                      )
                    }}
                    tagRender={(props) => {
                      const segment = segments.find((s) => s.id === props.value)
                      if (!segment) return <Tag {...props}>{props.label}</Tag>

                      return (
                        <Tag
                          color={segment.color}
                          variant="filled"
                          closable={props.closable}
                          onClose={props.onClose}
                          style={{ marginRight: 3 }}
                        >
                          {segment.name}
                          {segment.users_count !== undefined && (
                            <span className="ml-1">({segment.users_count.toLocaleString()})</span>
                          )}
                        </Tag>
                      )
                    }}
                  />
                </Form.Item>
              </PageSection>

              <PageSection title={t`Email`}>
                <Form.Item noStyle shouldUpdate={testEnabledChanged}>
                  {({ getFieldValue }) => {
                    // With the A/B test on, its variations hold the templates and senders
                    if (getFieldValue(['test_settings', 'enabled'])) {
                      return (
                        <Alert
                          type="info"
                          showIcon
                          title={t`The A/B test below chooses the emails.`}
                          action={
                            <Button size="small" onClick={() => revealInMoreOptions(scrollToGroup(abTestRef))}>
                              {t`Show the A/B test`}
                            </Button>
                          }
                        />
                      )
                    }

                    // If A/B testing is disabled, show single template config
                    return (
                      <div>
                        <Row gutter={24}>
                          <Col span={24}>
                            <Form.Item
                              name={['test_settings', 'variations', 0, 'template_id']}
                              label={t`Template`}
                              rules={[{ required: true }]}
                            >
                              <TemplateSelectorInput
                                workspaceId={workspace.id}
                                placeholder={t`Select template`}
                                category="marketing"
                              />
                            </Form.Item>
                          </Col>
                          <Col span={24}>
                            <VariationSenderField
                              namePrefix={['test_settings', 'variations', 0]}
                              valuePrefix={['test_settings', 'variations', 0]}
                              label={t`Sender`}
                              oneSenderOptions={senderOptions}
                              poolSenderOptions={poolSenderOptions}
                              onEdit={() => setFormTouched(true)}
                            />
                          </Col>
                        </Row>
                      </div>
                    )
                  }}
                </Form.Item>
              </PageSection>

              <div className="mt-8">
                <Collapse
                  activeKey={moreOpen ? ['more'] : []}
                  onChange={(keys) => setMoreOpen(([] as string[]).concat(keys).length > 0)}
                  items={[
                    {
                      key: 'more',
                      // The fields have to exist in the form while the section is closed: the
                      // save checks them, and the payload takes their values
                      forceRender: true,
                      label: (
                        <span>
                          {t`More options`}
                          {!moreOpen && moreOptionsHeadline && (
                            <>
                              {' '}
                              <span className="ml-2 text-xs font-normal text-gray-500">
                                {moreOptionsHeadline}
                              </span>
                            </>
                          )}
                        </span>
                      ),
                      children: (
                        <>
                          <OptionGroup title={t`A/B Test`} groupRef={abTestRef}>
                            {!workspaceTracks && (
                              <Alert
                                description={t`Tracking (opens & clicks) must be enabled in workspace settings to use A/B testing features.`}
                                type="info"
                                showIcon
                                className="!mb-4"
                              />
                            )}

                            <Form.Item
                              name={['test_settings', 'enabled']}
                              label={t`Enable A/B Testing`}
                              valuePropName="checked"
                            >
                              <Switch disabled={!workspaceTracks} />
                            </Form.Item>

                            <Form.Item noStyle shouldUpdate={testEnabledChanged}>
                              {({ getFieldValue }) => {
                                if (!getFieldValue(['test_settings', 'enabled'])) return null

                                return (
                                  <>
                                    <Row gutter={24}>
                                      <Col span={12}>
                                        <Form.Item
                                          name={['test_settings', 'sample_percentage']}
                                          label={t`Test sample size (%)`}
                                          rules={[{ required: true }]}
                                        >
                                          <InputNumber min={1} max={100} />
                                        </Form.Item>
                                      </Col>
                                      <Col span={12}>
                                        <Form.Item
                                          name={['test_settings', 'auto_send_winner']}
                                          label={t`Automatically send winner`}
                                          valuePropName="checked"
                                          tooltip={
                                            <Tooltip
                                              title={t`Tracking (opens & clicks) should be enabled in your workspace settings to use this feature`}
                                              className="ml-1"
                                            >
                                              <InfoCircleOutlined style={{ color: '#999' }} />
                                            </Tooltip>
                                          }
                                        >
                                          <Switch disabled={!workspaceTracks || broadcastUntracked} />
                                        </Form.Item>
                                      </Col>
                                    </Row>

                                    {broadcastUntracked && (
                                      <Alert
                                        description={t`Opens and clicks are not tracked for this broadcast: pick the winning variation yourself.`}
                                        type="info"
                                        className="!mb-4"
                                      />
                                    )}
                                    {!broadcastUntracked &&
                                      workspaceTracks &&
                                      trackingPolicy.unknown_consent === 'no_track' && (
                                        <Alert
                                          description={t`This workspace does not track contacts whose consent is unknown, so only recipients who agreed to tracking count in the test results.`}
                                          type="warning"
                                          className="!mb-4"
                                        />
                                      )}

                                    <ABTestingConfig form={form} />

                                    {/* Variations management will be added here */}
                                    <div className="text-xs mt-4 mb-4 font-bold border-b border-solid pb-2 border-gray-400 text-gray-900">
                                      {t`Variations`}
                                    </div>

                                    <Form.List name={['test_settings', 'variations']}>
                                      {(fields, { add, remove }) => (
                                        <>
                                          {fields.map((field, index) => (
                                            <div key={field.key} className="">
                                              <Row gutter={24}>
                                                <Col span={fields.length > 1 ? 22 : 24}>
                                                  <Form.Item
                                                    key={`template-${field.key}`}
                                                    name={[field.name, 'template_id']}
                                                    label={t`Template ${index + 1}`}
                                                    rules={[
                                                      { required: true },
                                                      ({ getFieldsValue }) => ({
                                                        validator(_, value) {
                                                          if (!value) return Promise.resolve()

                                                          // Get all variations
                                                          const allVariations =
                                                            getFieldsValue()?.test_settings
                                                              ?.variations || []

                                                          // Check if this template is already used in another variation
                                                          const duplicates = allVariations.filter(
                                                            (
                                                              v: { template_id?: string },
                                                              i: number
                                                            ) =>
                                                              v?.template_id === value &&
                                                              i !== field.name
                                                          )

                                                          if (duplicates.length > 0) {
                                                            return Promise.reject(
                                                              new Error(
                                                                t`This template is already used in another variation`
                                                              )
                                                            )
                                                          }

                                                          return Promise.resolve()
                                                        }
                                                      })
                                                    ]}
                                                  >
                                                    <TemplateSelectorInput
                                                      workspaceId={workspace.id}
                                                      placeholder={t`Select template`}
                                                      category="marketing"
                                                    />
                                                  </Form.Item>
                                                </Col>
                                                {fields.length > 1 && (
                                                  <Col
                                                    span={2}
                                                    className="flex items-end justify-end pb-2"
                                                  >
                                                    <Form.Item label=" ">
                                                      <Popconfirm
                                                        title={t`Remove variation`}
                                                        description={t`Are you sure you want to remove this variation?`}
                                                        onConfirm={() => remove(field.name)}
                                                        okText={t`Yes`}
                                                        cancelText={t`No`}
                                                      >
                                                        <Button
                                                          type="text"
                                                          danger
                                                          icon={<DeleteOutlined />}
                                                        />
                                                      </Popconfirm>
                                                    </Form.Item>
                                                  </Col>
                                                )}
                                              </Row>
                                              {/* The sender has a row to itself: a pool of senders needs the width */}
                                              <VariationSenderField
                                                key={`sender-${field.key}`}
                                                namePrefix={[field.name]}
                                                valuePrefix={[
                                                  'test_settings',
                                                  'variations',
                                                  field.name
                                                ]}
                                                label={t`Sender ${index + 1}`}
                                                oneSenderOptions={senderOptions}
                                                poolSenderOptions={poolSenderOptions}
                                                onEdit={() => setFormTouched(true)}
                                              />
                                            </div>
                                          ))}

                                          {fields.length < 5 && (
                                            <Button
                                              type="primary"
                                              ghost
                                              onClick={() =>
                                                add({
                                                  id: `variation-${fields.length + 1}`,
                                                  template_id: ''
                                                })
                                              }
                                              block
                                            >
                                              {t`+ Add variation`}
                                            </Button>
                                          )}
                                        </>
                                      )}
                                    </Form.List>
                                  </>
                                )
                              }}
                            </Form.Item>
                          </OptionGroup>

                          <OptionGroup title={t`Category and tags`}>
                            <div className="flex gap-4">
                              <Form.Item name="category" label={t`Category`} className="flex-1">
                                <CategoryInput suggestions={categories} />
                              </Form.Item>
                              <Form.Item name="tags" label={t`Tags`} className="flex-1">
                                <TagsSelect suggestions={tagSuggestions} />
                              </Form.Item>
                            </div>
                          </OptionGroup>

                          <OptionGroup title={t`Tracking`}>
                            <Form.Item
                              name="tracking_mode"
                              label={t`Open and click tracking`}
                              valuePropName="checked"
                              getValueProps={(mode?: string) => ({ checked: mode === 'no_tracking' })}
                              getValueFromEvent={(e: { target: { checked: boolean } }) =>
                                e.target.checked ? 'no_tracking' : 'inherit'
                              }
                              extra={
                                <>
                                  {t`No recipient gets the open pixel or tracked links; UTM parameters are kept. Otherwise each contact's tracking consent applies.`}{' '}
                                  <a href={TRACKING_DOCS_URL} target="_blank" rel="noopener noreferrer">
                                    {t`Learn more`}
                                  </a>
                                </>
                              }
                            >
                              <Checkbox
                                onChange={(e) => {
                                  // The server refuses an untracked broadcast with an automatic
                                  // winner: the winner is chosen on opens or clicks.
                                  if (e.target.checked) {
                                    form.setFieldValue(['test_settings', 'auto_send_winner'], false)
                                  }
                                }}
                              >
                                {t`Don't track opens and clicks for this broadcast`}
                              </Checkbox>
                            </Form.Item>

                            <Alert
                              description={t`These parameters are automatically added to the URL of the broadcast. They are used by web analytics tools to analyze the performance of your campaign.`}
                              type="info"
                              className="!mb-4"
                            />
                            <Form.Item name={['utm_parameters', 'source']} label="utm_source">
                              <Input placeholder={t`Your website or company name`} />
                            </Form.Item>
                            <Form.Item
                              name={['utm_parameters', 'medium']}
                              label="utm_medium"
                              initialValue="email"
                            >
                              <Input placeholder={t`email`} />
                            </Form.Item>
                            <Form.Item name={['utm_parameters', 'campaign']} label="utm_campaign">
                              <Input />
                            </Form.Item>
                          </OptionGroup>

                          <OptionGroup title={t`Data Feeds`} groupRef={dataFeedsRef}>
                            <DataFeedSettings
                              workspaceId={workspace.id}
                              broadcastId={broadcast?.id}
                              globalFeed={globalFeed}
                              onGlobalFeedChange={(settings) => {
                                setGlobalFeed(settings)
                                setFormTouched(true)
                              }}
                              globalFeedData={broadcast?.data_feed?.global_feed_data}
                              globalFeedFetchedAt={broadcast?.data_feed?.global_feed_fetched_at}
                              recipientFeed={recipientFeed}
                              onRecipientFeedChange={(settings) => {
                                setRecipientFeed(settings)
                                setFormTouched(true)
                              }}
                            />
                          </OptionGroup>

                          {/* Its own label, "Night pause", names the group; nothing shows for a server without one */}
                          <BroadcastNightPause workspaceId={workspace.id} broadcast={broadcast} />

                          <OptionGroup title={t`Unsubscribed people`}>
                            <Form.Item
                              name={['audience', 'exclude_unsubscribed']}
                              label={t`Exclude unsubscribed recipients`}
                              extra={t`Turn off for notices every member must receive, such as security or legal notices: the list's unsubscribed contacts receive it too, and its emails carry no List-Unsubscribe header, so mail clients show no Unsubscribe button. The unsubscribe link in your template is not affected.`}
                              valuePropName="checked"
                              initialValue={true}
                            >
                              <Switch />
                            </Form.Item>
                          </OptionGroup>
                        </>
                      )
                    }
                  ]}
                />
              </div>
            </div>
          </Form>
        </Drawer>
      )}
    </>
  )
}
