import { useState, useEffect } from 'react'
import React from 'react'
import {
  App,
  Form,
  Input,
  Switch,
  Button,
  InputNumber,
  Alert,
  Select,
  Modal,
  message,
  Space,
  Descriptions,
  Tag,
  Drawer,
  Dropdown,
  Popconfirm,
  Card,
  Tooltip,
  Row,
  Col,
  Table,
  AutoComplete,
  Tabs
} from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { formatDateInTimezone, resolveWorkspaceTimezone } from '../../lib/workspaceTimezone'

import {
  EmailProvider,
  EmailProviderKind,
  Workspace,
  Integration,
  CreateIntegrationRequest,
  UpdateIntegrationRequest,
  DeleteIntegrationRequest,
  IntegrationType,
  Sender,
  DestinationGroup
} from '../../services/api/types'
import type { WorkspaceMember } from '../../services/api/workspace'
import { workspaceService } from '../../services/api/workspace'
import { emailService } from '../../services/api/email'
import { useSESDiscovery } from './useSESDiscovery'
import { enableSESTenantIsolation, SESAccessDeniedError } from '../../services/api/ses'
import { useLicense } from '../../hooks/useLicense'
import { LicenceGateNotice } from '../license/LicenceGateNotice'
import { listsApi } from '../../services/api/list'
import {
  faCheck,
  faChevronDown,
  faExclamationTriangle,
  faPlus,
  faTimes
} from '@fortawesome/free-solid-svg-icons'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import { faCopy, faPenToSquare, faTrashCan } from '@fortawesome/free-regular-svg-icons'
import { emailProviders } from '../integrations/EmailProviders'
import { SupabaseIntegration } from '../integrations/SupabaseIntegration'
import { LLMIntegration } from '../integrations/LLMIntegration'
import { llmProviders, getLLMProviderIcon, getLLMProviderName } from '../integrations/LLMProviders'
import { FirecrawlIntegration } from '../integrations/FirecrawlIntegration'
import { firecrawlProvider } from '../integrations/FirecrawlProviders'
import { EmailValidationIntegration } from '../integrations/EmailValidationIntegration'
import { emailValidationProvider } from '../integrations/EmailValidationProviders'
import { ZapierSettings } from './ZapierSettings'
import { zapierProvider } from '../integrations/ZapierProviders'
import { LLMProviderKind } from '../../services/api/types'
import { v4 as uuidv4 } from 'uuid'
import { SettingsSectionHeader } from './SettingsSectionHeader'
import { DestinationThrottleFields } from './DestinationThrottleFields'
import { EmailSendingTable } from './EmailSendingTable'
import { EmailValidationTable } from './EmailValidationTable'
import { EmailIntegrationDrawerSections } from './EmailIntegrationDrawerSections'
import { SENDER_NOTE_MAX_LENGTH, senderNotesToSave } from './senderNotes'
import {
  isValidReplyTo,
  replyToAtOpening,
  sendersToSave,
  type ReplyToAtOpening
} from './senderReplyTo'
import {
  MAIL_SERVICES,
  mailServiceAtOpening,
  mailServiceChanged,
  mailServiceHasTracking,
  mailServiceNotes,
  mailServiceToSave,
  platformToSave,
  trackingToSave
} from './mailService'
import type { MailServiceAtOpening, MailServiceNote } from './mailService'
import { API_ERROR_FALLBACK_MESSAGE, ApiError } from '../../services/api/errors'
import {
  buildThrottle,
  DESTINATION_GROUPS,
  throttleFormValuesFrom,
  ThrottleFormValues
} from './destinationThrottle'

// Helper function to generate Supabase webhook URLs
const generateSupabaseWebhookURL = (
  hookType: 'auth-email' | 'before-user-created',
  workspaceID: string,
  integrationID: string
): string => {
  let defaultOrigin = window.location.origin
  if (defaultOrigin.includes('notifusedev.com')) {
    defaultOrigin = 'https://localapi.notifuse.com:4000'
  }
  const apiEndpoint = window.API_ENDPOINT?.trim() || defaultOrigin

  return `${apiEndpoint}/webhooks/supabase/${hookType}?workspace_id=${workspaceID}&integration_id=${integrationID}`
}

// The zapier card guards on zapier_settings because a record can be hand-written into the
// integrations column; the same record can carry no usable created_at, and `new Date(undefined)`
// stringifies to the literal "Invalid Date" rather than throwing.
const formatConnectedOn = (value: string | undefined, timezone: string): string => {
  const at = value ? new Date(value) : null
  return at && !Number.isNaN(at.getTime()) ? formatDateInTimezone(at, timezone) : '\u2014'
}

// Component Props
interface IntegrationsProps {
  workspace: Workspace | null
  onSave: (updatedWorkspace: Workspace) => Promise<void>
  loading: boolean
  isOwner: boolean
  /** The workspace's members, API keys included: they name who switched an integration off. */
  members: WorkspaceMember[]
}

// Helper functions for handling email integrations
// Include existing helper functions from EmailProviderSettings
interface EmailProviderFormValues {
  kind: EmailProviderKind
  ses?: EmailProvider['ses']
  smtp?: EmailProvider['smtp']
  sparkpost?: EmailProvider['sparkpost']
  postmark?: EmailProvider['postmark']
  mailgun?: EmailProvider['mailgun']
  mailjet?: EmailProvider['mailjet']
  sendgrid?: EmailProvider['sendgrid']
  senders: Sender[]
  rate_limit_per_minute: number
  throttle?: ThrottleFormValues
  // SMTP only: the mail service, and whether its own tracking is switched off.
  platform?: string
  provider_tracking?: string
  type?: IntegrationType
}

// The form fields the sending rules' default pace fills in: the rate limit and every throttle field.
type FieldName = string | (string | number)[]
const PACE_FIELDS: FieldName[] = [
  'rate_limit_per_minute',
  ['throttle', 'enabled'],
  ['throttle', 'per_destination'],
  ['throttle', 'max_per_window'],
  ['throttle', 'window_seconds'],
  ['throttle', 'spread_randomly'],
  ...DESTINATION_GROUPS.map((group): FieldName => ['throttle', 'group_limits', group])
]

// `hadThrottle`: the integration being edited already carries a throttle block. Destination
// slowdowns are never built here: they are server-owned, the update keeps the stored ones, and
// sending them from a form would only risk overwriting a slowdown set while the drawer was open.
//
// `mailServiceAtOpening`: what the integration had when its form was opened. Given, an SMTP provider
// names the mail service and the tracking only as far as the person changed them; left out (a new
// integration, or a test, which sends the whole provider and saves nothing) it names both.
//
// `replyToAtOpening`: the reply address each sender had when the form was opened ({} for a new
// integration). Given, a sender names its reply address only as far as the person changed it; left
// out (a test) the senders go as the form holds them. The table in the drawer shows the form, so
// the leaving-out is done here and not where a sender is edited.
const constructProviderFromForm = (
  formValues: EmailProviderFormValues,
  hadThrottle = false,
  mailServiceAtOpening?: MailServiceAtOpening,
  replyToAtOpening?: ReplyToAtOpening
): EmailProvider => {
  const formSenders = formValues.senders || []
  const provider: EmailProvider = {
    kind: formValues.kind,
    senders: replyToAtOpening ? sendersToSave(formSenders, replyToAtOpening) : formSenders,
    rate_limit_per_minute: formValues.rate_limit_per_minute || 25
  }

  const throttle = buildThrottle(formValues.throttle, hadThrottle)
  if (throttle) {
    provider.throttle = throttle
  }

  // Add provider-specific settings
  if (formValues.kind === 'ses' && formValues.ses) {
    provider.ses = formValues.ses
  } else if (formValues.kind === 'smtp' && formValues.smtp) {
    provider.smtp = formValues.smtp
  } else if (formValues.kind === 'sparkpost' && formValues.sparkpost) {
    provider.sparkpost = formValues.sparkpost
  } else if (formValues.kind === 'postmark' && formValues.postmark) {
    provider.postmark = formValues.postmark
  } else if (formValues.kind === 'mailgun' && formValues.mailgun) {
    provider.mailgun = formValues.mailgun
  } else if (formValues.kind === 'mailjet' && formValues.mailjet) {
    provider.mailjet = formValues.mailjet
  } else if (formValues.kind === 'sendgrid' && formValues.sendgrid) {
    provider.sendgrid = formValues.sendgrid
  }

  // For the server a missing field means "keep what is stored", and only "" clears it, so what the
  // person did not change is left out. The other kinds name neither, so what is stored stays.
  if (formValues.kind === 'smtp') {
    Object.assign(
      provider,
      mailServiceToSave({
        atOpening: mailServiceAtOpening,
        platform: formValues.platform,
        tracking: formValues.provider_tracking
      })
    )
  }

  return provider
}

// The server words a refused creation as "invalid provider configuration: <sentence>". The sentence
// is what the operator can act on.
const REFUSAL_PREFIX = 'invalid provider configuration: '

// Main Integrations component
export function Integrations({ workspace, onSave, loading, isOwner, members }: IntegrationsProps) {
  const { t } = useLingui()
  const { modal } = App.useApp()
  // Dates read on the workspace's clock, never the browser's (the workspace is a prop
  // here, so the pure helper does it without reaching for the auth context)
  const timezone = resolveWorkspaceTimezone(workspace?.settings?.timezone)
  // Advisory only; EnsureTenantIsolation is the gate. A tenant that already exists keeps
  // resolving with no key at all — the send path is deliberately unlicensed — so an owner
  // whose licence lapsed can still switch isolation OFF, and only switching it ON is locked.
  const { has } = useLicense()
  const tenantIsolationLocked = !has('ses_tenant')
  // State for providers
  const [emailProviderForm] = Form.useForm()
  // Which opening of the add drawer the sending rules are being read for, so a slow answer is
  // not written into a drawer that was closed or reopened since.
  const sendingRulesPrefill = React.useRef(0)
  const rateLimitPerMinute = Form.useWatch('rate_limit_per_minute', emailProviderForm)
  const [selectedProviderType, setSelectedProviderType] = useState<EmailProviderKind | null>(null)
  const [editingIntegrationId, setEditingIntegrationId] = useState<string | null>(null)
  // The mail service and tracking the integration had when its form was opened. A save is compared
  // with these, never with the workspace as it is by then.
  const [openedMailService, setOpenedMailService] = useState<{
    integrationId: string
    value: MailServiceAtOpening
  } | null>(null)
  const mailServiceAtOpeningOfForm =
    editingIntegrationId && openedMailService?.integrationId === editingIntegrationId
      ? openedMailService.value
      : undefined
  // The same for the reply address of each sender, by the sender's id.
  const [openedReplyTo, setOpenedReplyTo] = useState<{
    integrationId: string
    value: ReplyToAtOpening
  } | null>(null)
  const replyToAtOpeningOfForm =
    editingIntegrationId && openedReplyTo?.integrationId === editingIntegrationId
      ? openedReplyTo.value
      : undefined
  // True while a save of the form runs, or its question is open: the form takes no other Save then.
  const saveRunning = React.useRef(false)
  const [senders, setSenders] = useState<Sender[]>([])
  const [senderFormVisible, setSenderFormVisible] = useState(false)
  const [editingSenderIndex, setEditingSenderIndex] = useState<number | null>(null)
  const [senderForm] = Form.useForm()

  // Drawer state
  const [providerDrawerVisible, setProviderDrawerVisible] = useState(false)

  const [supabaseDrawerVisible, setSupabaseDrawerVisible] = useState(false)
  const [editingSupabaseIntegration, setEditingSupabaseIntegration] = useState<Integration | null>(
    null
  )
  const [supabaseSaving, setSupabaseSaving] = useState(false)
  const supabaseFormRef = React.useRef<{ submit: () => void } | null>(null)

  // LLM Integration state
  const [llmDrawerVisible, setLLMDrawerVisible] = useState(false)
  const [editingLLMIntegration, setEditingLLMIntegration] = useState<Integration | null>(null)
  const [selectedLLMProvider, setSelectedLLMProvider] = useState<LLMProviderKind | null>(null)
  const [llmSaving, setLLMSaving] = useState(false)
  const llmFormRef = React.useRef<{ submit: () => void } | null>(null)

  // Firecrawl Integration state
  const [firecrawlDrawerVisible, setFirecrawlDrawerVisible] = useState(false)
  const [editingFirecrawlIntegration, setEditingFirecrawlIntegration] =
    useState<Integration | null>(null)
  const [firecrawlSaving, setFirecrawlSaving] = useState(false)
  const firecrawlFormRef = React.useRef<{ submit: () => void } | null>(null)

  // Email validation Integration state
  const [emailValidationDrawerVisible, setEmailValidationDrawerVisible] = useState(false)
  const [editingEmailValidationIntegration, setEditingEmailValidationIntegration] =
    useState<Integration | null>(null)
  const [emailValidationSaving, setEmailValidationSaving] = useState(false)
  const emailValidationFormRef = React.useRef<{ submit: () => void } | null>(null)

  // Zapier Integration state. `zapierSaving` is the rename only — the connect action lives in the
  // drawer body and owns its own in-flight state, because it is the one that must not fire twice.
  const [zapierDrawerVisible, setZapierDrawerVisible] = useState(false)
  const [editingZapierIntegration, setEditingZapierIntegration] = useState<Integration | null>(null)
  const [zapierSaving, setZapierSaving] = useState(false)
  const zapierFormRef = React.useRef<{ submit: () => void } | null>(null)

  // Test email modal state
  const [testModalVisible, setTestModalVisible] = useState(false)
  const [testEmailAddress, setTestEmailAddress] = useState('')
  const [testingIntegrationId, setTestingIntegrationId] = useState<string | null>(null)
  const [testingProvider, setTestingProvider] = useState<EmailProvider | null>(null)
  const [testingEmailLoading, setTestingEmailLoading] = useState(false)

  // Lists state for Supabase integration
  const [lists, setLists] = useState<{ id: string; name: string }[]>([])

  // Fetch lists for Supabase integration display
  useEffect(() => {
    const fetchLists = async () => {
      if (!workspace) return
      try {
        const listsResponse = await listsApi.list({ workspace_id: workspace.id })
        setLists(listsResponse.lists || [])
      } catch (error) {
        console.error('Failed to fetch lists:', error)
        setLists([])
      }
    }
    fetchLists()
  // eslint-disable-next-line react-hooks/exhaustive-deps -- Only re-run on workspace change
  }, [workspace?.id])

  // Credentials typed into the create drawer arrive keystroke by keystroke, so these are watched
  // rather than read once: reading them when the drawer opens would leave the pickers
  // permanently empty for a new integration.
  const watchedSESRegion = Form.useWatch(['ses', 'region'], emailProviderForm)
  const watchedSESAccessKey = Form.useWatch(['ses', 'access_key'], emailProviderForm)
  const watchedSESSecretKey = Form.useWatch(['ses', 'secret_key'], emailProviderForm)

  // The IAM permissions isolation needs are only worth reading once it is being turned on, so the
  // list is revealed by the switch rather than sitting under it permanently.
  const sesTenantIsolationEnabled = Form.useWatch(
    ['ses', 'tenant_isolation_enabled'],
    emailProviderForm
  )

  const {
    tenantOptions: sesTenantOptions,
    configurationSetOptions: sesConfigurationSetOptions,
    denied: sesDiscoveryDenied
  } = useSESDiscovery({
    active: providerDrawerVisible && selectedProviderType === 'ses',
    workspaceId: workspace?.id,
    integrationId: editingIntegrationId,
    region: watchedSESRegion,
    accessKey: watchedSESAccessKey,
    secretKey: watchedSESSecretKey
  })

  if (!workspace) {
    return null
  }

  // Get integration by id
  const getIntegrationById = (id: string): Integration | undefined => {
    return workspace.integrations?.find((i) => i.id === id)
  }

  // Placeholder for a credential field. The server returns only the last few
  // characters of a configured credential, never the credential itself, so an
  // owner can tell which key is in place. Leaving the field blank on save keeps
  // the stored one — the server preserves it.
  const secretPlaceholder = (hintKey: string, fallback: string): string => {
    if (!editingIntegrationId) return fallback
    // A member may read the drawer; which key is in place is the owner's to know.
    if (!isOwner) return t`Only an owner sees this`
    const hint = getIntegrationById(editingIntegrationId)?.credential_hints?.[hintKey]
    return hint ? `••••••••${hint}` : t`Leave blank to keep the current value`
  }

  // Reads the workspace again after a change the server has already taken. Only the reading may
  // fail here: the caller's catch says "Failed to save", which would be false, and for a new
  // integration the form would stay open and a second Save would create it twice. So the failure
  // is a warning and the caller goes on as after a success.
  const refreshAfterChange = async (deleted = false) => {
    try {
      const response = await workspaceService.get(workspace.id)
      await onSave(response.workspace)
    } catch (error) {
      console.error('Error refreshing workspace after a change that was saved', error)
      message.warning(
        deleted
          ? t`Deleted, but the page couldn't be refreshed. Reload it to see the change.`
          : t`Saved, but the page couldn't be refreshed. Reload it to see the change.`
      )
    }
  }

  // Set integration as default for a purpose
  const setIntegrationAsDefault = async (id: string, purpose: 'marketing' | 'transactional') => {
    try {
      const updateData = {
        ...workspace,
        settings: {
          ...workspace.settings,
          ...(purpose === 'marketing'
            ? { marketing_email_provider_id: id }
            : { transactional_email_provider_id: id })
        }
      }

      await workspaceService.update(updateData)

      await refreshAfterChange()

      message.success(purpose === 'marketing' ? t`Set as default marketing email provider` : t`Set as default transactional email provider`)
    } catch (error) {
      console.error('Error setting default provider', error)
      message.error(t`Failed to set default provider`)
    }
  }

  // Start editing an existing email provider
  const startEditEmailProvider = (integration: Integration) => {
    if (integration.type !== 'email' || !integration.email_provider) return

    sendingRulesPrefill.current++
    setEditingIntegrationId(integration.id)
    setOpenedMailService({
      integrationId: integration.id,
      value: mailServiceAtOpening(integration.email_provider)
    })
    setOpenedReplyTo({
      integrationId: integration.id,
      value: replyToAtOpening(integration.email_provider.senders)
    })
    setSelectedProviderType(integration.email_provider.kind)

    // Set senders
    const integrationSenders = integration.email_provider.senders || []
    setSenders(integrationSenders)

    emailProviderForm.setFieldsValue({
      name: integration.name,
      kind: integration.email_provider.kind,
      senders: integrationSenders,
      rate_limit_per_minute: integration.email_provider.rate_limit_per_minute || 25,
      throttle: throttleFormValuesFrom(integration.email_provider.throttle),
      ses: integration.email_provider.ses,
      smtp: integration.email_provider.smtp,
      sparkpost: integration.email_provider.sparkpost,
      postmark: integration.email_provider.postmark
        ? {
            ...integration.email_provider.postmark,
            message_stream: integration.email_provider.postmark.message_stream || 'outbound'
          }
        : undefined,
      mailgun: integration.email_provider.mailgun,
      mailjet: integration.email_provider.mailjet,
      sendgrid: integration.email_provider.sendgrid,
      // Named even when empty: setFieldsValue leaves a field alone that it does not name, and an
      // integration without a mail service must not show the one of the integration before it.
      platform: platformToSave(integration.email_provider.platform),
      provider_tracking: integration.email_provider.provider_tracking ?? ''
    })
    setProviderDrawerVisible(true)
  }

  // Add a new sender
  const addSender = () => {
    senderForm.resetFields()
    setEditingSenderIndex(null)
    setSenderFormVisible(true)
  }

  // Edit an existing sender
  const editSender = (index: number) => {
    const sender = senders[index]
    // Cleared first: a sender without a route, a purpose or a reply address has no such key, and
    // setFieldsValue would leave the ones of the sender edited before it in the fields.
    senderForm.resetFields()
    senderForm.setFieldsValue(sender)
    setEditingSenderIndex(index)
    setSenderFormVisible(true)
  }

  // Delete a sender
  const deleteSender = (index: number) => {
    const newSenders = [...senders]
    newSenders.splice(index, 1)
    setSenders(newSenders)
    emailProviderForm.setFieldsValue({ senders: newSenders })
  }

  // Set a sender as default
  const setDefaultSender = (index: number) => {
    const newSenders = [...senders]
    // Remove default flag from all senders
    newSenders.forEach((sender) => {
      sender.is_default = false
    })
    // Set the selected sender as default
    newSenders[index].is_default = true
    setSenders(newSenders)
    emailProviderForm.setFieldsValue({ senders: newSenders })
  }

  // Save sender form
  const handleSaveSender = () => {
    senderForm.validateFields().then((values) => {
      const newSenders = [...senders]

      // Check if we need to set this as default (if it's the first sender or no default exists)
      const needsDefault =
        newSenders.length === 0 || !newSenders.some((sender) => sender.is_default)

      // The route and purpose are trimmed and left out when empty, as the server stores them. The
      // reply address is kept the same way; whether a save sends it is decided when the provider
      // is built, from what the sender had at opening.
      const { route, purpose, reply_to, ...required } = values
      const notes = {
        ...senderNotesToSave({ route, purpose }),
        ...((reply_to ?? '').trim() ? { reply_to: reply_to.trim() } : {})
      }

      if (editingSenderIndex !== null) {
        // Update existing sender
        newSenders[editingSenderIndex] = {
          ...required,
          ...notes,
          id: newSenders[editingSenderIndex].id || uuidv4(),
          is_default: newSenders[editingSenderIndex].is_default || needsDefault
        }
      } else {
        // Add new sender
        newSenders.push({
          ...required,
          ...notes,
          id: uuidv4(),
          is_default: needsDefault
        })
      }

      setSenders(newSenders)
      emailProviderForm.setFieldsValue({ senders: newSenders })
      setSenderFormVisible(false)
    }).catch(() => {
      // The form shows what is wrong under each field; the rejection says nothing more.
    })
  }

  // Start testing an email provider
  const startTestEmailProvider = (integrationId: string) => {
    const integration = getIntegrationById(integrationId)
    if (!integration || integration.type !== 'email' || !integration.email_provider) {
      message.error(t`Integration not found or not an email provider`)
      return
    }

    setTestingIntegrationId(integrationId)
    setTestingProvider(integration.email_provider)
    setTestEmailAddress('')
    setTestModalVisible(true)
  }

  // Cancel adding/editing email provider
  const cancelEmailProviderOperation = () => {
    closeProviderDrawer()
  }

  // Handle provider selection and open drawer
  const handleSelectProviderType = (provider: EmailProviderKind) => {
    setSelectedProviderType(provider)
    // Initialize with empty senders array
    setSenders([])
    emailProviderForm.setFieldsValue({
      kind: provider,
      type: 'email',
      name: provider.charAt(0).toUpperCase() + provider.slice(1),
      senders: [],
      platform: '',
      provider_tracking: ''
    })
    // Creation, not an edit. Nothing else clears this, and both the required
    // rules and the credential placeholders key off it — leaving a previous
    // edit's id here would make a new integration's credentials optional.
    setEditingIntegrationId(null)
    setProviderDrawerVisible(true)
    void prefillFromSendingRules()
  }

  // A new email integration starts with the rate limit and throttle the owners set under
  // Settings, Sending rules. They are put in the form, so that what is saved is what was seen.
  // The form always sends a rate limit, so the server never fills one in around it: what the form
  // shows is what the integration gets, throttle included.
  //
  // Reading them is a convenience. When they cannot be read, or the owner got to the rate limit or
  // the throttle first, the drawer keeps what it opened with. Typing a name or a credential while
  // the rules load does not count: those are other fields.
  const prefillFromSendingRules = async () => {
    const opening = ++sendingRulesPrefill.current
    try {
      const { sending_rules: rules } = await workspaceService.getSendingRules(workspace.id)
      if (opening !== sendingRulesPrefill.current || emailProviderForm.isFieldsTouched(PACE_FIELDS)) return
      const defaults = rules.default_integration_throttle
      emailProviderForm.setFieldsValue({
        rate_limit_per_minute: defaults.rate_limit_per_minute,
        throttle: throttleFormValuesFrom(defaults.throttle)
      })
    } catch {
      // Nothing to show: the drawer keeps its own starting values.
    }
  }

  // Handle Supabase selection
  const handleSelectSupabase = () => {
    setEditingSupabaseIntegration(null)
    setSupabaseDrawerVisible(true)
  }

  // Start editing a Supabase integration
  const startEditSupabaseIntegration = (integration: Integration) => {
    setEditingSupabaseIntegration(integration)
    setSupabaseDrawerVisible(true)
  }

  // Save Supabase integration
  const saveSupabaseIntegration = async (integration: Integration) => {
    setSupabaseSaving(true)
    try {
      if (editingSupabaseIntegration) {
        // Update existing integration
        await workspaceService.updateIntegration({
          workspace_id: workspace.id,
          integration_id: integration.id,
          name: integration.name,
          supabase_settings: integration.supabase_settings
        })
      } else {
        // Create new integration
        await workspaceService.createIntegration({
          workspace_id: workspace.id,
          name: integration.name,
          type: 'supabase',
          supabase_settings: integration.supabase_settings
        })
      }

      await refreshAfterChange()

      setSupabaseDrawerVisible(false)
      setEditingSupabaseIntegration(null)
      message.success(t`Supabase integration saved successfully`)
    } catch (error) {
      console.error('Error saving Supabase integration:', error)
      message.error(t`Failed to save Supabase integration`)
      throw error
    } finally {
      setSupabaseSaving(false)
    }
  }

  // Handle LLM provider selection
  const handleSelectLLMProvider = (kind: LLMProviderKind) => {
    setSelectedLLMProvider(kind)
    setEditingLLMIntegration(null)
    setLLMDrawerVisible(true)
  }

  // Start editing an LLM integration
  const startEditLLMIntegration = (integration: Integration) => {
    setEditingLLMIntegration(integration)
    setSelectedLLMProvider(integration.llm_provider?.kind || 'anthropic')
    setLLMDrawerVisible(true)
  }

  // Save LLM integration
  const saveLLMIntegration = async (integration: Integration) => {
    setLLMSaving(true)
    try {
      if (editingLLMIntegration) {
        // Update existing integration
        await workspaceService.updateIntegration({
          workspace_id: workspace.id,
          integration_id: integration.id,
          name: integration.name,
          llm_provider: integration.llm_provider
        })
      } else {
        // Create new integration
        await workspaceService.createIntegration({
          workspace_id: workspace.id,
          name: integration.name,
          type: 'llm',
          llm_provider: integration.llm_provider
        })
      }

      await refreshAfterChange()

      setLLMDrawerVisible(false)
      setEditingLLMIntegration(null)
      setSelectedLLMProvider(null)
      message.success(t`LLM integration saved successfully`)
    } catch (error) {
      console.error('Error saving LLM integration:', error)
      message.error(t`Failed to save LLM integration`)
      throw error
    } finally {
      setLLMSaving(false)
    }
  }

  // Handle Firecrawl selection
  const handleSelectFirecrawl = () => {
    setEditingFirecrawlIntegration(null)
    setFirecrawlDrawerVisible(true)
  }

  // Start editing a Firecrawl integration
  const startEditFirecrawlIntegration = (integration: Integration) => {
    setEditingFirecrawlIntegration(integration)
    setFirecrawlDrawerVisible(true)
  }

  // Save Firecrawl integration
  const saveFirecrawlIntegration = async (integration: Integration) => {
    setFirecrawlSaving(true)
    try {
      if (editingFirecrawlIntegration) {
        // Update existing integration
        await workspaceService.updateIntegration({
          workspace_id: workspace.id,
          integration_id: integration.id,
          name: integration.name,
          firecrawl_settings: integration.firecrawl_settings
        })
      } else {
        // Create new integration
        await workspaceService.createIntegration({
          workspace_id: workspace.id,
          name: integration.name,
          type: 'firecrawl',
          firecrawl_settings: integration.firecrawl_settings
        })
      }

      await refreshAfterChange()

      setFirecrawlDrawerVisible(false)
      setEditingFirecrawlIntegration(null)
      message.success(t`Firecrawl integration saved successfully`)
    } catch (error) {
      console.error('Error saving Firecrawl integration:', error)
      message.error(t`Failed to save Firecrawl integration`)
      throw error
    } finally {
      setFirecrawlSaving(false)
    }
  }

  // A workspace has one email validation integration: the pace and the daily cap are the
  // probe's, and two of them would be two paces on one probe box. The server refuses a second.
  const hasEmailValidationIntegration = (workspace.integrations ?? []).some(
    (integration) => integration.type === 'email_validation'
  )

  // Handle email validation selection
  const handleSelectEmailValidation = () => {
    setEditingEmailValidationIntegration(null)
    setEmailValidationDrawerVisible(true)
  }

  // Start editing an email validation integration
  const startEditEmailValidationIntegration = (integration: Integration) => {
    setEditingEmailValidationIntegration(integration)
    setEmailValidationDrawerVisible(true)
  }

  const closeEmailValidationDrawer = () => {
    setEmailValidationDrawerVisible(false)
    setEditingEmailValidationIntegration(null)
  }

  // Save email validation integration
  const saveEmailValidationIntegration = async (integration: Integration) => {
    setEmailValidationSaving(true)
    try {
      if (editingEmailValidationIntegration) {
        // Update existing integration. The form leaves the secret out when it was not typed, and
        // the server then keeps the stored one.
        await workspaceService.updateIntegration({
          workspace_id: workspace.id,
          integration_id: integration.id,
          name: integration.name,
          email_validation_settings: integration.email_validation_settings
        })
      } else {
        // Create new integration
        await workspaceService.createIntegration({
          workspace_id: workspace.id,
          name: integration.name,
          type: 'email_validation',
          email_validation_settings: integration.email_validation_settings
        })
      }

      await refreshAfterChange()

      closeEmailValidationDrawer()
      message.success(t`Email validation integration saved successfully`)
    } catch (error) {
      console.error('Error saving email validation integration:', error)
      // No toast of its own: the error is thrown to the form, which says a refused save in its own
      // words — under the field it was refused for — so it is not said twice over.
      throw error
    } finally {
      setEmailValidationSaving(false)
    }
  }

  // Handle Zapier selection
  const handleSelectZapier = () => {
    setEditingZapierIntegration(null)
    setZapierDrawerVisible(true)
  }

  // Start editing a Zapier integration
  const startEditZapierIntegration = (integration: Integration) => {
    setEditingZapierIntegration(integration)
    setZapierDrawerVisible(true)
  }

  const closeZapierDrawer = () => {
    setZapierDrawerVisible(false)
    setEditingZapierIntegration(null)
  }

  // Connecting writes the card server-side, so all this does is pull the new list. It must not
  // close the drawer: the token comes back in exactly one response and nothing can reissue it, so
  // the panel showing it stands until the user dismisses it. Failures are swallowed on purpose —
  // the connection succeeded whatever the refetch did, and rethrowing would reach the drawer body
  // as a failed connect.
  const refreshAfterZapierConnect = async () => {
    try {
      const response = await workspaceService.get(workspace.id)
      await onSave(response.workspace)
    } catch (error) {
      console.error('Error refreshing workspace after connecting Zapier:', error)
      message.error(t`Zapier is connected, but the integration list could not be refreshed`)
    }
  }

  // Renames only. The minted address is server-owned and the update request carries no settings
  // field, so a rename cannot disturb it — which is why a renamed card and its key address can
  // read differently, and why the card shows both.
  const saveZapierIntegration = async (integration: Integration) => {
    setZapierSaving(true)
    try {
      await workspaceService.updateIntegration({
        workspace_id: workspace.id,
        integration_id: integration.id,
        name: integration.name
      })

      await refreshAfterChange()

      closeZapierDrawer()
      message.success(t`Zapier integration saved successfully`)
    } catch (error) {
      console.error('Error saving Zapier integration:', error)
      message.error(t`Failed to save Zapier integration`)
      throw error
    } finally {
      setZapierSaving(false)
    }
  }

  // Close provider drawer
  const closeProviderDrawer = () => {
    sendingRulesPrefill.current++
    setProviderDrawerVisible(false)
    setSelectedProviderType(null)
    setEditingIntegrationId(null)
    setSenders([])
    emailProviderForm.resetFields()
  }

  // Save new or edited integration
  // Provision managed SES tenant isolation after the integration itself is saved.
  //
  // Saving records the operator's intent; the tenant is a billable AWS resource, so creating it
  // is a separate, confirmed step. Re-running it is safe and deliberate: EnsureTenantIsolation
  // converges, which is how a sender added later gets associated instead of silently failing to
  // send.
  const provisionSESTenantIsolation = async (integrationId: string, provider: EmailProvider) => {
    if (!workspace) return
    if (provider.kind !== 'ses' || !provider.ses?.tenant_isolation_enabled) return

    const alreadyProvisioned = Boolean(
      getIntegrationById(integrationId)?.email_provider?.ses?.managed_tenant_name
    )

    if (!alreadyProvisioned) {
      const confirmed = await new Promise<boolean>((resolve) => {
        Modal.confirm({
          title: t`Create an SES tenant for this integration?`,
          content: t`Notifuse will create a tenant in your AWS account, give it its own suppression list, and associate this integration's configuration set and sender identities with it. AWS bills per tenant per month, based on volume.`,
          okText: t`Create tenant`,
          cancelText: t`Not now`,
          onOk: () => resolve(true),
          onCancel: () => resolve(false)
        })
      })
      if (!confirmed) return
    }

    try {
      const result = await enableSESTenantIsolation({
        workspace_id: workspace.id,
        integration_id: integrationId
      })

      if (result.provisioned_but_unsaved) {
        message.warning(
          t`Tenant ${result.tenant_name} exists in AWS but could not be saved here. Save again to finish — you are already being billed for it.`
        )
      } else if (!result.configuration_set_associated) {
        // Recording the tenant now would make SES reject every send, so the server did not.
        message.warning(
          t`Tenant ${result.tenant_name} was created but its configuration set is not associated, so it is not in use yet. Missing permissions: ${(result.missing_permissions ?? []).join(', ') || 'none reported'}`
        )
      } else if (result.unverified_senders?.length) {
        message.warning(
          t`Reputation isolation is on. These senders have no verified identity and will fail to send: ${result.unverified_senders.join(', ')}`
        )
      } else {
        message.success(t`Reputation isolation is active for this integration`)
      }
    } catch (error) {
      if (error instanceof SESAccessDeniedError) {
        message.warning(
          t`Your AWS credentials cannot create SES tenants. Grant ses:CreateTenant and ses:CreateTenantResourceAssociation, then save again.`
        )
        return
      }
      message.error(
        error instanceof Error ? error.message : t`Failed to enable reputation isolation`
      )
    }
  }

  // The sentence the operator is shown for a refused save: the server's own, without its
  // "invalid provider configuration: " lead-in. An error without an answer of the server's keeps
  // the old words.
  const saveFailureText = (error: unknown): string => {
    if (error instanceof ApiError && error.message && error.message !== API_ERROR_FALLBACK_MESSAGE) {
      return error.message.startsWith(REFUSAL_PREFIX)
        ? error.message.slice(REFUSAL_PREFIX.length)
        : error.message
    }
    return t`Failed to save integration`
  }

  // Sends the integration. Failures are told here and never thrown, so the question's button can
  // wait for this and the form stays open with what was typed.
  const persistEmailProvider = async (values: EmailProviderFormValues & { name?: string }) => {
    if (!workspace) return

    try {
      const provider = constructProviderFromForm(
        values,
        Boolean(
          editingIntegrationId &&
            getIntegrationById(editingIntegrationId)?.email_provider?.throttle
        ),
        mailServiceAtOpeningOfForm,
        // A new integration has no opening: all its senders are new.
        editingIntegrationId ? replyToAtOpeningOfForm : {}
      )
      const name = values.name || provider.kind
      const type: IntegrationType = 'email'

      // If editing an existing integration
      if (editingIntegrationId) {
        const integration = getIntegrationById(editingIntegrationId)
        if (!integration) {
          throw new Error('Integration not found')
        }

        const updateRequest: UpdateIntegrationRequest = {
          workspace_id: workspace.id,
          integration_id: editingIntegrationId,
          name: name,
          provider
        }

        await workspaceService.updateIntegration(updateRequest)
        message.success(t`Integration updated successfully`)

        await provisionSESTenantIsolation(editingIntegrationId, provider)
      }
      // Creating a new integration
      else {
        const createRequest: CreateIntegrationRequest = {
          workspace_id: workspace.id,
          name,
          type,
          provider
        }

        const created = await workspaceService.createIntegration(createRequest)
        message.success(t`Integration created successfully`)

        if (created?.integration_id) {
          await provisionSESTenantIsolation(created.integration_id, provider)
        }
      }

      await refreshAfterChange()

      // Reset state
      cancelEmailProviderOperation()
    } catch (error) {
      console.error('Error saving integration', error)
      message.error(saveFailureText(error))
    }
  }

  // The name an operator knows a mail service by; None for no word, a word the form does not know
  // as it is stored.
  const mailServiceName = (platform: string | undefined): string => {
    switch (platform) {
      case undefined:
      case '':
        return t`None`
      case 'unione':
        return 'UniOne'
      case 'maileroo':
        return 'Maileroo'
      case 'postal':
        return 'Postal'
      default:
        return platform
    }
  }

  // One short sentence for each thing the change does. Built here, where `t` is.
  const mailServiceNoteText = (note: MailServiceNote): string => {
    switch (note) {
      case 'to_unione':
        return t`Emails sent from now on, the ones already waiting included, carry our message id in a header, so UniOne's results can be matched to the exact email.`
      case 'unione_told_not_to_track':
        return t`UniOne is told with every email not to track links and opens, once its support has allowed that for our account.`
      case 'from_unione':
        return t`UniOne no longer gets our message id, so its results can't be matched to the exact email any more. This also counts for emails already waiting.`
      case 'to_maileroo':
        return t`Nothing starts by itself. You can now switch off Maileroo's own tracking of links and opens in this form.`
      case 'maileroo_told_not_to_track':
        return t`Maileroo is told with every email not to track links and opens.`
      case 'tracking_ends':
        return t`The mail service's own tracking of links and opens is no longer switched off.`
      case 'to_postal':
        return t`This only matters if your sending rules leave Postal's mail out of the 5% stop: then the emails of this integration no longer count for it.`
      case 'from_postal':
        return t`This only matters if your sending rules leave Postal's mail out of the 5% stop: then the emails of this integration count for it again.`
    }
  }

  // The question for a switched-on integration that gets another mail service. The button waits
  // for the save, so a second click cannot send a second request, and nothing else closes the
  // question while the request runs: a closed question would show a form that is being saved.
  const askToChangeMailService = (
    values: EmailProviderFormValues & { name?: string },
    atOpening: MailServiceAtOpening,
    integration: Integration,
    notes: MailServiceNote[]
  ) => {
    const integrationName = values.name || integration.name
    // From what the form was opened with, as the notes are.
    const from = mailServiceName(atOpening.platform)
    const to = mailServiceName(values.platform)
    let cancelled = false
    const question = modal.confirm({
      title: t`Change the mail service?`,
      content: (
        <div className="flex flex-col gap-2">
          <p className="m-0">
            {t`The mail service of ${integrationName} changes from ${from} to ${to}.`}
          </p>
          {notes.map((note) => (
            <p key={note} className="m-0">
              {mailServiceNoteText(note)}
            </p>
          ))}
        </div>
      ),
      okText: t`Change and save`,
      cancelText: t`Cancel`,
      // The cross and Escape are Cancel as well.
      closable: true,
      // The form is where the operator was. The focus goes there once the question is gone: given
      // while it closes, it is lost to the page (a browser shows it, jsdom does not).
      onOk: async () => {
        question.update({
          cancelButtonProps: { disabled: true },
          closable: { disabled: true },
          keyboard: false,
          maskClosable: false
        })
        try {
          await persistEmailProvider(values)
        } finally {
          saveRunning.current = false
        }
      },
      onCancel: () => {
        cancelled = true
        saveRunning.current = false
      },
      afterClose: () => {
        if (cancelled) emailProviderForm.focusField('platform')
      }
    })
  }

  const saveEmailProvider = async (values: EmailProviderFormValues & { name?: string }) => {
    if (!workspace) return
    // A save is running, or its question is open: the form takes no other one.
    if (saveRunning.current) return

    // Make sure we have at least one sender
    if (!values.senders || values.senders.length === 0) {
      message.error(t`Please add at least one sender before saving`)
      return
    }

    // Another mail service changes what an integration that is sending right now does with its
    // emails, the waiting ones too, so it is asked once. A new integration, one that is switched
    // off, and a change of anything else are not.
    // "Another" is than the one the form was opened with: what somebody else set meanwhile is not
    // what the person looked at.
    const integration = editingIntegrationId ? getIntegrationById(editingIntegrationId) : undefined
    const atOpening = mailServiceAtOpeningOfForm
    if (
      atOpening &&
      integration?.email_provider &&
      integration.enabled !== false &&
      values.kind === 'smtp' &&
      mailServiceChanged(atOpening, values.platform)
    ) {
      const to = platformToSave(values.platform)
      const notes = mailServiceNotes({
        from: atOpening.platform,
        to,
        storedTracking: atOpening.tracking,
        newTracking: trackingToSave(to, values.provider_tracking)
      })
      saveRunning.current = true
      askToChangeMailService(values, atOpening, integration, notes)
      return
    }

    saveRunning.current = true
    try {
      await persistEmailProvider(values)
    } finally {
      saveRunning.current = false
    }
  }

  // Delete an integration
  // Answers whether it was deleted, for the drawer that closes only then.
  const deleteIntegration = async (integrationId: string): Promise<boolean> => {
    if (!workspace) return false

    try {
      const deleteRequest: DeleteIntegrationRequest = {
        workspace_id: workspace.id,
        integration_id: integrationId
      }

      await workspaceService.deleteIntegration(deleteRequest)

      await refreshAfterChange(true)

      message.success(t`Integration deleted successfully`)
      return true
    } catch (error) {
      console.error('Error deleting integration', error)
      message.error(t`Failed to delete integration`)
      return false
    }
  }

  // Clear one destination slowdown, then pull the workspace so the card shows what the server
  // now holds. The clear and the refresh fail separately: a refresh that fails after a clear that
  // worked must not read as a failed clear. Failures are reported here, never thrown, so the
  // list's Clear button only has to wait for this to settle.
  const clearDestinationSlowdown = async (integrationId: string, group: DestinationGroup) => {
    if (!workspace) return

    try {
      await workspaceService.clearDestinationSlowdown({
        workspace_id: workspace.id,
        integration_id: integrationId,
        group
      })
    } catch (error) {
      console.error('Error clearing destination slowdown', error)
      message.error(error instanceof Error ? error.message : t`Failed to clear the slowdown`)
      return
    }

    try {
      const response = await workspaceService.get(workspace.id)
      await onSave(response.workspace)
      message.success(t`Slowdown cleared`)
    } catch (error) {
      console.error('Error refreshing workspace after clearing a slowdown', error)
      message.warning(t`Slowdown cleared, but the integration list could not be refreshed`)
    }
  }

  // Handler for testing the email provider
  const handleTestProvider = async () => {
    if (!workspace || !testingProvider || !testEmailAddress) return

    try {
      setTestingEmailLoading(true)

      let providerToTest: EmailProvider

      // If testing an existing integration
      if (testingIntegrationId) {
        const integration = getIntegrationById(testingIntegrationId)
        if (!integration || integration.type !== 'email' || !integration.email_provider) {
          message.error(t`Integration not found or not an email provider`)
          return
        }
        providerToTest = integration.email_provider
      } else {
        // Testing a provider that hasn't been saved yet
        if (!testingProvider) {
          message.error(t`No provider configured for testing`)
          return
        }
        providerToTest = testingProvider
      }

      const response = await emailService.testProvider(
        workspace.id,
        providerToTest,
        testEmailAddress,
        testingIntegrationId ?? undefined
      )

      if (response.success) {
        message.success(t`Test email sent successfully`)
        setTestModalVisible(false)
      } else {
        message.error(t`Failed to send test email: ${response.error}`)
      }
    } catch (error) {
      console.error('Error testing email provider', error)
      message.error(t`Failed to test email provider`)
    } finally {
      setTestingEmailLoading(false)
    }
  }

  // Render the list of available integrations
  const renderAvailableIntegrations = () => {
    return (
      <>
        {emailProviders.map((provider) => (
          <div
            key={`${provider.type}-${provider.kind}`}
            onClick={() => handleSelectProviderType(provider.kind)}
            className="flex justify-between items-center p-4 border border-gray-200 rounded-lg hover:border-gray-300 transition-all cursor-pointer mb-4 relative"
          >
            <div className="flex items-center">
              {provider.getIcon('', 'large')}
              <span className="ml-3 font-medium">{provider.name}</span>
            </div>
            <Button
              type="primary"
              ghost
              size="small"
              onClick={(e) => {
                e.stopPropagation()
                handleSelectProviderType(provider.kind)
              }}
            >
              {t`Configure`}
            </Button>
          </div>
        ))}

        {/* Supabase Integration */}
        <div
          key="supabase"
          onClick={() => handleSelectSupabase()}
          className="flex justify-between items-center p-4 border border-gray-200 rounded-lg hover:border-gray-300 transition-all cursor-pointer mb-4 relative"
        >
          <div className="flex items-center">
            <img src="/console/supabase.png" alt="Supabase" style={{ height: 13 }} />
            <span className="ml-3 font-medium">Supabase</span>
          </div>
          <Button
            type="primary"
            ghost
            size="small"
            onClick={(e) => {
              e.stopPropagation()
              handleSelectSupabase()
            }}
          >
            Configure
          </Button>
        </div>

        {/* LLM Providers */}
        {llmProviders.map((provider) => (
          <div
            key={`${provider.type}-${provider.kind}`}
            onClick={() => handleSelectLLMProvider(provider.kind)}
            className="flex justify-between items-center p-4 border border-gray-200 rounded-lg hover:border-gray-300 transition-all cursor-pointer mb-4 relative"
          >
            <div className="flex items-center">
              {provider.getIcon('', 'large')}
              <span className="ml-3 font-medium">{provider.name}</span>
            </div>
            <Button
              type="primary"
              ghost
              size="small"
              onClick={(e) => {
                e.stopPropagation()
                handleSelectLLMProvider(provider.kind)
              }}
            >
              {t`Configure`}
            </Button>
          </div>
        ))}

        {/* Firecrawl */}
        <div
          onClick={() => handleSelectFirecrawl()}
          className="flex justify-between items-center p-4 border border-gray-200 rounded-lg hover:border-gray-300 transition-all cursor-pointer mb-4 relative"
        >
          <div className="flex items-center">
            {firecrawlProvider.getIcon('', 'large')}
            <span className="ml-3 font-medium">{firecrawlProvider.name}</span>
          </div>
          <Button
            type="primary"
            ghost
            size="small"
            onClick={(e) => {
              e.stopPropagation()
              handleSelectFirecrawl()
            }}
          >
            Configure
          </Button>
        </div>

        {/* Email validation. This catalogue only shows while the workspace has no integration at
            all, so there is never one of these already; the Add Integration menu is where the
            one-per-workspace limit is applied. */}
        <div
          onClick={() => handleSelectEmailValidation()}
          className="flex justify-between items-center p-4 border border-gray-200 rounded-lg hover:border-gray-300 transition-all cursor-pointer mb-4 relative"
        >
          <div className="flex items-center">
            {emailValidationProvider.getIcon('', 'large')}
            <span className="ml-3 font-medium">{t`Email validation`}</span>
          </div>
          <Button
            type="primary"
            ghost
            size="small"
            onClick={(e) => {
              e.stopPropagation()
              handleSelectEmailValidation()
            }}
          >
            {t`Configure`}
          </Button>
        </div>

        {/* Zapier */}
        <div
          onClick={() => handleSelectZapier()}
          className="flex justify-between items-center p-4 border border-gray-200 rounded-lg hover:border-gray-300 transition-all cursor-pointer mb-4 relative"
        >
          <div className="flex items-center">
            {zapierProvider.getIcon('', 'large')}
            <span className="ml-3 font-medium">{zapierProvider.name}</span>
          </div>
          <Button
            type="primary"
            ghost
            size="small"
            onClick={(e) => {
              e.stopPropagation()
              handleSelectZapier()
            }}
          >
            {t`Connect`}
          </Button>
        </div>
      </>
    )
  }

  // The Other tab: today's cards for everything that is neither an email sending
  // integration nor the validation probe, unchanged. The email and validation listings are
  // the tables of their own tabs; an unknown type still falls through to the generic card.
  const renderOtherIntegrations = () => {
    if (!workspace?.integrations) {
      return null
    }

    return (
      <>
        {workspace?.integrations.map((integration) => {
          if (integration.type === 'supabase') {
            // The encrypted form, not the plaintext: credentials are no longer
            // served to clients, so keying off signature_key would show every
            // configured hook as unconfigured.
            const hasAuthEmailHook =
              !!integration.supabase_settings?.auth_email_hook?.encrypted_signature_key ||
              !!integration.supabase_settings?.auth_email_hook?.signature_key
            const hasBeforeUserCreatedHook =
              !!integration.supabase_settings?.before_user_created_hook?.encrypted_signature_key ||
              !!integration.supabase_settings?.before_user_created_hook?.signature_key
            const addToLists =
              integration.supabase_settings?.before_user_created_hook?.add_user_to_lists || []
            const customJsonField =
              integration.supabase_settings?.before_user_created_hook?.custom_json_field
            const rejectDisposableEmail =
              integration.supabase_settings?.before_user_created_hook?.reject_disposable_email

            // Generate webhook URLs dynamically
            const authEmailWebhookURL = generateSupabaseWebhookURL(
              'auth-email',
              workspace.id,
              integration.id
            )
            const beforeUserCreatedWebhookURL = generateSupabaseWebhookURL(
              'before-user-created',
              workspace.id,
              integration.id
            )

            return (
              <div key={integration.id} className="mb-4">
                <Card
                  title={
                    <>
                      <div className="float-right">
                        {isOwner && (
                          <Space>
                            <Tooltip title={t`Edit`}>
                              <Button
                                type="text"
                                onClick={() => startEditSupabaseIntegration(integration)}
                                size="small"
                              >
                                <FontAwesomeIcon icon={faPenToSquare} />
                              </Button>
                            </Tooltip>
                            <Popconfirm
                              title={t`Delete this integration?`}
                              description={t`This action cannot be undone.`}
                              onConfirm={() => deleteIntegration(integration.id)}
                              okText={t`Yes`}
                              cancelText={t`No`}
                            >
                              <Tooltip title={t`Delete`}>
                                <Button size="small" type="text">
                                  <FontAwesomeIcon icon={faTrashCan} />
                                </Button>
                              </Tooltip>
                            </Popconfirm>
                          </Space>
                        )}
                      </div>
                      <Tooltip title={integration.id}>
                        <img src="/console/supabase.png" alt="Supabase" style={{ height: 24 }} />
                      </Tooltip>
                    </>
                  }
                >
                  <Descriptions bordered size="small" column={1} className="mt-2">
                    <Descriptions.Item label={t`Name`}>{integration.name}</Descriptions.Item>
                    <Descriptions.Item label={t`Auth Email Hook`}>
                      {hasAuthEmailHook ? (
                        <Space orientation="vertical">
                          <Tag variant="filled" color="green" className="mb-2">
                            <FontAwesomeIcon icon={faCheck} className="mr-1" /> {t`Configured`}
                          </Tag>
                          <div className="mt-2 text-xs text-gray-500">{t`Webhook endpoint:`}</div>

                          <Input
                            value={authEmailWebhookURL}
                            readOnly
                            size="small"
                            variant="filled"
                            suffix={
                              <Tooltip title={t`Copy Webhook endpoint`}>
                                <Button
                                  type="link"
                                  size="small"
                                  onClick={() => {
                                    navigator.clipboard.writeText(authEmailWebhookURL)
                                    message.success(t`Webhook endpoint copied to clipboard`)
                                  }}
                                  icon={<FontAwesomeIcon icon={faCopy} />}
                                  className="mt-1"
                                >
                                  {t`Copy`}
                                </Button>
                              </Tooltip>
                            }
                          />
                        </Space>
                      ) : (
                        <Tag variant="filled" color="default">
                          {t`Not configured`}
                        </Tag>
                      )}
                    </Descriptions.Item>
                    <Descriptions.Item label={t`Before User Created Hook`}>
                      {hasBeforeUserCreatedHook ? (
                        <Space orientation="vertical">
                          <Tag variant="filled" color="green" className="mb-2">
                            <FontAwesomeIcon icon={faCheck} className="mr-1" /> {t`Configured`}
                          </Tag>
                          <div className="mt-2 text-xs text-gray-500">{t`Webhook endpoint:`}</div>

                          <Input
                            value={beforeUserCreatedWebhookURL}
                            readOnly
                            size="small"
                            variant="filled"
                            suffix={
                              <Tooltip title={t`Copy Webhook endpoint`}>
                                <Button
                                  type="link"
                                  size="small"
                                  onClick={() => {
                                    navigator.clipboard.writeText(beforeUserCreatedWebhookURL)
                                    message.success(t`Webhook endpoint copied to clipboard`)
                                  }}
                                  icon={<FontAwesomeIcon icon={faCopy} />}
                                  className="mt-1"
                                >
                                  {t`Copy`}
                                </Button>
                              </Tooltip>
                            }
                          />
                        </Space>
                      ) : (
                        <Tag variant="filled" color="default">
                          {t`Not configured`}
                        </Tag>
                      )}
                    </Descriptions.Item>
                    {hasBeforeUserCreatedHook && addToLists.length > 0 && (
                      <Descriptions.Item label={t`Auto-subscribe to Lists`}>
                        {addToLists.map((listId) => {
                          const list = lists.find((l) => l.id === listId)
                          return (
                            <Tag key={listId} variant="filled" color="blue" className="mb-1">
                              {list?.name || listId}
                            </Tag>
                          )
                        })}
                      </Descriptions.Item>
                    )}
                    {hasBeforeUserCreatedHook && customJsonField && (
                      <Descriptions.Item label={t`User Metadata Field`}>
                        <Tag variant="filled" color="purple">
                          {workspace.settings?.custom_field_labels?.[customJsonField] ||
                            customJsonField}
                        </Tag>
                      </Descriptions.Item>
                    )}
                    {hasBeforeUserCreatedHook && (
                      <Descriptions.Item label={t`Reject Disposable Email`}>
                        <Tag variant="filled" color={rejectDisposableEmail ? 'green' : 'default'}>
                          {rejectDisposableEmail ? (
                            <>
                              <FontAwesomeIcon icon={faCheck} className="mr-1" /> {t`Enabled`}
                            </>
                          ) : (
                            <>
                              <FontAwesomeIcon icon={faTimes} className="mr-1" /> {t`Disabled`}
                            </>
                          )}
                        </Tag>
                      </Descriptions.Item>
                    )}
                  </Descriptions>
                </Card>
              </div>
            )
          }

          if (integration.type === 'llm' && integration.llm_provider) {
            const provider = integration.llm_provider

            return (
              <div key={integration.id} className="mb-4">
                <Card
                  title={
                    <>
                      <div className="float-right">
                        {isOwner && (
                          <Space>
                            <Tooltip title={t`Edit`}>
                              <Button
                                type="text"
                                onClick={() => startEditLLMIntegration(integration)}
                                size="small"
                              >
                                <FontAwesomeIcon icon={faPenToSquare} />
                              </Button>
                            </Tooltip>
                            <Popconfirm
                              title={t`Delete this integration?`}
                              description={t`This action cannot be undone.`}
                              onConfirm={() => deleteIntegration(integration.id)}
                              okText={t`Yes`}
                              cancelText={t`No`}
                            >
                              <Tooltip title={t`Delete`}>
                                <Button size="small" type="text">
                                  <FontAwesomeIcon icon={faTrashCan} />
                                </Button>
                              </Tooltip>
                            </Popconfirm>
                          </Space>
                        )}
                      </div>
                      <Tooltip title={integration.id}>
                        {getLLMProviderIcon(provider.kind, 14)}
                      </Tooltip>
                    </>
                  }
                >
                  <Descriptions bordered size="small" column={1} className="mt-2">
                    <Descriptions.Item label={t`Name`}>{integration.name}</Descriptions.Item>
                    <Descriptions.Item label={t`Model`}>
                      <Tag variant="filled" color="purple">
                        {provider.kind === 'openai'
                          ? provider.openai?.model || 'Not configured'
                          : provider.kind === 'gemini'
                            ? provider.gemini?.model || 'Not configured'
                            : provider.anthropic?.model || 'Not configured'}
                      </Tag>
                    </Descriptions.Item>
                    {provider.kind === 'openai' && provider.openai?.base_url && (
                      <Descriptions.Item label={t`Base URL`}>
                        <Tag variant="filled" color="blue">
                          {provider.openai.base_url}
                        </Tag>
                      </Descriptions.Item>
                    )}
                    <Descriptions.Item label={t`API Key`}>
                      <Tag variant="filled" color="green">
                        <FontAwesomeIcon icon={faCheck} className="mr-1" /> {t`Configured`}
                      </Tag>
                    </Descriptions.Item>
                  </Descriptions>
                </Card>
              </div>
            )
          }

          if (integration.type === 'firecrawl' && integration.firecrawl_settings) {
            return (
              <div key={integration.id} className="mb-4">
                <Card
                  title={
                    <>
                      <div className="float-right">
                        {isOwner && (
                          <Space>
                            <Tooltip title={t`Edit`}>
                              <Button
                                type="text"
                                onClick={() => startEditFirecrawlIntegration(integration)}
                                size="small"
                              >
                                <FontAwesomeIcon icon={faPenToSquare} />
                              </Button>
                            </Tooltip>
                            <Popconfirm
                              title={t`Delete this integration?`}
                              description={t`This action cannot be undone.`}
                              onConfirm={() => deleteIntegration(integration.id)}
                              okText={t`Yes`}
                              cancelText={t`No`}
                            >
                              <Tooltip title={t`Delete`}>
                                <Button size="small" type="text">
                                  <FontAwesomeIcon icon={faTrashCan} />
                                </Button>
                              </Tooltip>
                            </Popconfirm>
                          </Space>
                        )}
                      </div>
                      <Tooltip title={integration.id}>{firecrawlProvider.getIcon('', 14)}</Tooltip>
                    </>
                  }
                >
                  <Descriptions bordered size="small" column={1} className="mt-2">
                    <Descriptions.Item label={t`Name`}>{integration.name}</Descriptions.Item>
                    <Descriptions.Item label={t`API Key`}>
                      <Tag variant="filled" color="green">
                        <FontAwesomeIcon icon={faCheck} className="mr-1" /> {t`Configured`}
                      </Tag>
                    </Descriptions.Item>
                    <Descriptions.Item label={t`Tools`}>
                      <Space>
                        <Tag variant="filled" color="blue">
                          scrape_url
                        </Tag>
                        <Tag variant="filled" color="blue">
                          search_web
                        </Tag>
                      </Space>
                    </Descriptions.Item>
                  </Descriptions>
                </Card>
              </div>
            )
          }

          if (integration.type === 'zapier' && integration.zapier_settings) {
            return (
              <div key={integration.id} className="mb-4">
                <Card
                  title={
                    <>
                      <div className="float-right">
                        {isOwner && (
                          <Space>
                            <Tooltip title={t`Edit`}>
                              <Button
                                type="text"
                                onClick={() => startEditZapierIntegration(integration)}
                                size="small"
                              >
                                <FontAwesomeIcon icon={faPenToSquare} />
                              </Button>
                            </Tooltip>
                            <Popconfirm
                              title={t`Delete this connection?`}
                              description={t`Deleting revokes the API key this connection minted, so any Zap still using it stops working. This action cannot be undone.`}
                              onConfirm={() => deleteIntegration(integration.id)}
                              okText={t`Yes`}
                              cancelText={t`No`}
                            >
                              <Tooltip title={t`Delete`}>
                                <Button size="small" type="text">
                                  <FontAwesomeIcon icon={faTrashCan} />
                                </Button>
                              </Tooltip>
                            </Popconfirm>
                          </Space>
                        )}
                      </div>
                      <Tooltip title={integration.id}>{zapierProvider.getIcon('', 14)}</Tooltip>
                    </>
                  }
                >
                  <Descriptions bordered size="small" column={1} className="mt-2">
                    <Descriptions.Item label={t`Name`}>{integration.name}</Descriptions.Item>
                    {/* Shown alongside the name because the two can disagree: renaming the card
                        never re-mints the key, so the address keeps the label it was created
                        under, and this is where an owner matches it to Settings → Team. */}
                    <Descriptions.Item label={t`API key address`}>
                      <Tag variant="filled" color="blue">
                        {integration.zapier_settings.api_key_email}
                      </Tag>
                    </Descriptions.Item>
                    <Descriptions.Item label={t`Connected`}>
                      {formatConnectedOn(integration.created_at, timezone)}
                    </Descriptions.Item>
                  </Descriptions>
                </Card>
              </div>
            )
          }

          // Handle other types of integrations here in the future
          return (
            <Card key={integration.id} className="mb-4">
              <Card.Meta title={integration.name} description={`Type: ${integration.type}`} />
            </Card>
          )
        })}
      </>
    )
  }

  // Render provider-specific form fields
  const renderEmailProviderForm = (providerType: EmailProviderKind) => {
    const storedPlatform = mailServiceAtOpeningOfForm?.platform
    return (
      <>
        <Form.Item name="name" label={t`Integration Name`} rules={[{ required: true }]}>
          <Input placeholder={t`Enter a name for this integration`} disabled={!isOwner} />
        </Form.Item>

        {providerType === 'ses' && (
          <>
            <Form.Item name={['ses', 'region']} label={t`AWS Region`} rules={[{ required: true }]}>
              <Select placeholder={t`Select AWS Region`} disabled={!isOwner}>
                <Select.Option value="us-east-2">US East (Ohio) - us-east-2</Select.Option>
                <Select.Option value="us-east-1">US East (N. Virginia) - us-east-1</Select.Option>
                <Select.Option value="us-west-1">US West (N. California) - us-west-1</Select.Option>
                <Select.Option value="us-west-2">US West (Oregon) - us-west-2</Select.Option>
                <Select.Option value="af-south-1">Africa (Cape Town) - af-south-1</Select.Option>
                <Select.Option value="ap-south-2">
                  Asia Pacific (Hyderabad) - ap-south-2
                </Select.Option>
                <Select.Option value="ap-southeast-3">
                  Asia Pacific (Jakarta) - ap-southeast-3
                </Select.Option>
                <Select.Option value="ap-southeast-5">
                  Asia Pacific (Malaysia) - ap-southeast-5
                </Select.Option>
                <Select.Option value="ap-south-1">Asia Pacific (Mumbai) - ap-south-1</Select.Option>
                <Select.Option value="ap-northeast-3">
                  Asia Pacific (Osaka) - ap-northeast-3
                </Select.Option>
                <Select.Option value="ap-northeast-2">
                  Asia Pacific (Seoul) - ap-northeast-2
                </Select.Option>
                <Select.Option value="ap-southeast-1">
                  Asia Pacific (Singapore) - ap-southeast-1
                </Select.Option>
                <Select.Option value="ap-southeast-2">
                  Asia Pacific (Sydney) - ap-southeast-2
                </Select.Option>
                <Select.Option value="ap-northeast-1">
                  Asia Pacific (Tokyo) - ap-northeast-1
                </Select.Option>
                <Select.Option value="ca-central-1">Canada (Central) - ca-central-1</Select.Option>
                <Select.Option value="ca-west-1">Canada West (Calgary) - ca-west-1</Select.Option>
                <Select.Option value="eu-central-1">
                  Europe (Frankfurt) - eu-central-1
                </Select.Option>
                <Select.Option value="eu-central-2">Europe (Zurich) - eu-central-2</Select.Option>
                <Select.Option value="eu-west-1">Europe (Ireland) - eu-west-1</Select.Option>
                <Select.Option value="eu-west-2">Europe (London) - eu-west-2</Select.Option>
                <Select.Option value="eu-south-1">Europe (Milan) - eu-south-1</Select.Option>
                <Select.Option value="eu-west-3">Europe (Paris) - eu-west-3</Select.Option>
                <Select.Option value="eu-north-1">Europe (Stockholm) - eu-north-1</Select.Option>
                <Select.Option value="il-central-1">Israel (Tel Aviv) - il-central-1</Select.Option>
                <Select.Option value="me-south-1">Middle East (Bahrain) - me-south-1</Select.Option>
                <Select.Option value="me-central-1">Middle East (UAE) - me-central-1</Select.Option>
                <Select.Option value="sa-east-1">
                  South America (São Paulo) - sa-east-1
                </Select.Option>
                <Select.Option value="us-gov-east-1">
                  AWS GovCloud (US-East) - us-gov-east-1
                </Select.Option>
                <Select.Option value="us-gov-west-1">
                  AWS GovCloud (US-West) - us-gov-west-1
                </Select.Option>
              </Select>
            </Form.Item>
            <Form.Item
              name={['ses', 'access_key']}
              label={t`AWS Access Key`}
              rules={[{ required: true }]}
            >
              <Input placeholder={t`Access Key`} disabled={!isOwner} />
            </Form.Item>
            <Form.Item name={['ses', 'secret_key']} label={t`AWS Secret Key`}>
              <Input.Password placeholder={secretPlaceholder('ses.secret_key', t`Secret Key`)} disabled={!isOwner} />
            </Form.Item>
          </>
        )}

        {providerType === 'smtp' && (
          <>
            <Row gutter={16}>
              <Col span={12}>
                <Form.Item name={['smtp', 'host']} label={t`SMTP Host`} rules={[{ required: true }]}>
                  <Input placeholder="smtp.yourdomain.com" disabled={!isOwner} />
                </Form.Item>
              </Col>
              <Col span={6}>
                <Form.Item
                  name={['smtp', 'port']}
                  label={t`SMTP Port`}
                  rules={[{ required: true }]}
                  tooltip={t`Common ports: 587 (TLS), 465 (SSL), 25 (unencrypted)`}
                >
                  <InputNumber min={1} max={65535} placeholder="587" disabled={!isOwner} />
                </Form.Item>
              </Col>
              <Col span={6}>
                <Form.Item
                  name={['smtp', 'use_tls']}
                  valuePropName="checked"
                  label={t`Use TLS`}
                  initialValue={true}
                >
                  <Switch defaultChecked disabled={!isOwner} />
                </Form.Item>
              </Col>
            </Row>

            <Form.Item
              name={['smtp', 'auth_type']}
              label={t`Authentication Type`}
              initialValue="basic"
            >
              <Select disabled={!isOwner}>
                <Select.Option value="basic">
                  {t`Basic Authentication (Username/Password)`}
                </Select.Option>
                <Select.Option value="oauth2">{t`OAuth2 (Microsoft 365 / Google)`}</Select.Option>
              </Select>
            </Form.Item>

            <Form.Item
              noStyle
              shouldUpdate={(prev, curr) => prev?.smtp?.auth_type !== curr?.smtp?.auth_type}
            >
              {({ getFieldValue }) => {
                const authType = getFieldValue(['smtp', 'auth_type']) || 'basic'

                if (authType === 'oauth2') {
                  return (
                    <>
                      <Form.Item
                        name={['smtp', 'oauth2_provider']}
                        label={t`OAuth2 Provider`}
                        rules={[{ required: true, message: t`Please select an OAuth2 provider` }]}
                      >
                        <Select placeholder={t`Select OAuth2 Provider`} disabled={!isOwner}>
                          <Select.Option value="microsoft">
                            {t`Microsoft 365 / Office 365`}
                          </Select.Option>
                          <Select.Option value="google">{t`Google Workspace / Gmail`}</Select.Option>
                        </Select>
                      </Form.Item>

                      <Form.Item
                        name={['smtp', 'username']}
                        label={t`Email Address`}
                        rules={[
                          { required: true, message: t`Email address is required for OAuth2` }
                        ]}
                        tooltip={t`The email address that will be used as the SMTP user for authentication`}
                      >
                        <Input placeholder="user@yourdomain.com" disabled={!isOwner} />
                      </Form.Item>

                      <Form.Item
                        noStyle
                        shouldUpdate={(prev, curr) =>
                          prev?.smtp?.oauth2_provider !== curr?.smtp?.oauth2_provider
                        }
                      >
                        {({ getFieldValue: getInnerValue }) => {
                          const provider = getInnerValue(['smtp', 'oauth2_provider'])

                          if (provider === 'microsoft') {
                            return (
                              <>
                                <Form.Item
                                  name={['smtp', 'oauth2_tenant_id']}
                                  label="Azure AD Tenant ID"
                                  rules={[
                                    {
                                      required: true,
                                      message: 'Tenant ID is required for Microsoft'
                                    }
                                  ]}
                                  tooltip={t`Find this in Azure Portal > Azure Active Directory > Overview`}
                                >
                                  <Input
                                    placeholder="00000000-0000-0000-0000-000000000000"
                                    disabled={!isOwner}
                                  />
                                </Form.Item>
                                <Form.Item
                                  name={['smtp', 'oauth2_client_id']}
                                  label="Application (Client) ID"
                                  rules={[{ required: true, message: 'Client ID is required' }]}
                                  tooltip={t`Find this in Azure Portal > App registrations > Your App > Overview`}
                                >
                                  <Input
                                    placeholder="Application (Client) ID"
                                    disabled={!isOwner}
                                  />
                                </Form.Item>
                                <Form.Item
                                  name={['smtp', 'oauth2_client_secret']}
                                  label="Client Secret"
                                  rules={[
                                    {
                                      required: !editingIntegrationId,
                                      message: 'Client Secret is required'
                                    }
                                  ]}
                                  tooltip={t`Create this in Azure Portal > App registrations > Your App > Certificates & secrets`}
                                >
                                  <Input.Password
                                    placeholder={secretPlaceholder(
                                      'smtp.oauth2_client_secret',
                                      t`Client Secret Value`
                                    )}
                                    disabled={!isOwner}
                                  />
                                </Form.Item>
                              </>
                            )
                          }

                          if (provider === 'google') {
                            return (
                              <>
                                <Form.Item
                                  name={['smtp', 'oauth2_client_id']}
                                  label="Client ID"
                                  rules={[{ required: true, message: 'Client ID is required' }]}
                                  tooltip={t`Find this in Google Cloud Console > APIs & Services > Credentials`}
                                >
                                  <Input placeholder="Client ID" disabled={!isOwner} />
                                </Form.Item>
                                <Form.Item
                                  name={['smtp', 'oauth2_client_secret']}
                                  label="Client Secret"
                                  rules={[
                                    {
                                      required: !editingIntegrationId,
                                      message: 'Client Secret is required'
                                    }
                                  ]}
                                  tooltip={t`Find this in Google Cloud Console > APIs & Services > Credentials`}
                                >
                                  <Input.Password
                                    placeholder={secretPlaceholder(
                                      'smtp.oauth2_client_secret',
                                      t`Client Secret`
                                    )}
                                    disabled={!isOwner}
                                  />
                                </Form.Item>
                                <Form.Item
                                  name={['smtp', 'oauth2_refresh_token']}
                                  label="Refresh Token"
                                  rules={[
                                    {
                                      required: !editingIntegrationId,
                                      message: 'Refresh Token is required for Google'
                                    }
                                  ]}
                                  tooltip={t`Obtain this using the OAuth2 playground or your own OAuth flow`}
                                >
                                  <Input.Password placeholder="Refresh Token" disabled={!isOwner} />
                                </Form.Item>
                              </>
                            )
                          }

                          return null
                        }}
                      </Form.Item>
                    </>
                  )
                }

                // Basic authentication fields
                return (
                  <Row gutter={16}>
                    <Col span={12}>
                      <Form.Item name={['smtp', 'username']} label={t`SMTP Username`}>
                        <Input placeholder="Username (optional)" disabled={!isOwner} />
                      </Form.Item>
                    </Col>
                    <Col span={12}>
                      <Form.Item name={['smtp', 'password']} label={t`SMTP Password`}>
                        <Input.Password placeholder={secretPlaceholder('smtp.password', t`Password (optional)`)} disabled={!isOwner} />
                      </Form.Item>
                    </Col>
                  </Row>
                )
              }}
            </Form.Item>
            <Form.Item
              name={['smtp', 'ehlo_hostname']}
              label={t`EHLO Hostname`}
              tooltip={t`The hostname your server identifies itself as when connecting to the SMTP server. Defaults to the SMTP host value if empty.`}
            >
              <Input placeholder={t`Defaults to SMTP host`} disabled={!isOwner} />
            </Form.Item>
            <Form.Item
              name="platform"
              label={t`Mail service`}
              extra={t`The company or server that delivers the emails of this integration.`}
            >
              <Select
                disabled={!isOwner}
                onChange={() => {
                  // The tracking choice belongs to the mail service it was made for. It starts
                  // over, so the field shows what will be saved and "Off" is never carried from
                  // UniOne to Maileroo unseen.
                  emailProviderForm.setFieldValue('provider_tracking', '')
                }}
                options={[
                  { value: '', label: t`None` },
                  ...MAIL_SERVICES.map((service) => ({
                    value: service,
                    label: mailServiceName(service)
                  })),
                  // A word stored by something else stays visible as it is and is saved unchanged.
                  ...(storedPlatform && !(MAIL_SERVICES as readonly string[]).includes(storedPlatform)
                    ? [{ value: storedPlatform, label: storedPlatform }]
                    : [])
                ]}
              />
            </Form.Item>
            <Form.Item
              noStyle
              shouldUpdate={(prev, next) => prev.platform !== next.platform}
            >
              {({ getFieldValue }) => {
                const platform = getFieldValue('platform') as string | undefined
                if (!mailServiceHasTracking(platform)) return null
                return (
                  <Form.Item
                    name="provider_tracking"
                    label={t`Links and opens tracked by the mail service`}
                    extra={
                      platform === 'unione'
                        ? t`This only works after UniOne's support has allowed it for our account.`
                        : undefined
                    }
                  >
                    <Select
                      disabled={!isOwner}
                      options={[
                        { value: '', label: t`As set in its account` },
                        { value: 'off', label: t`Off` }
                      ]}
                    />
                  </Form.Item>
                )
              }}
            </Form.Item>
          </>
        )}

        {providerType === 'sparkpost' && (
          <>
            <Form.Item
              name={['sparkpost', 'endpoint']}
              label={t`API Endpoint`}
              rules={[{ required: true }]}
            >
              <Select
                placeholder="Select SparkPost endpoint"
                disabled={!isOwner}
                options={[
                  { label: 'SparkPost US', value: 'https://api.sparkpost.com' },
                  { label: 'SparkPost EU', value: 'https://api.eu.sparkpost.com' }
                ]}
              />
            </Form.Item>
            <Form.Item name={['sparkpost', 'api_key']} label={t`SparkPost API Key`}>
              <Input.Password placeholder={secretPlaceholder('sparkpost.api_key', t`API Key`)} disabled={!isOwner} />
            </Form.Item>
            <Form.Item
              name={['sparkpost', 'sandbox_mode']}
              valuePropName="checked"
              label={t`Sandbox Mode`}
              initialValue={false}
            >
              <Switch disabled={!isOwner} />
            </Form.Item>
          </>
        )}

        {providerType === 'postmark' && (
          <>
            <Form.Item
              name={['postmark', 'server_token']}
              label={t`Server Token`}
              rules={[{ required: !editingIntegrationId }]}
            >
              <Input.Password placeholder={secretPlaceholder('postmark.server_token', t`Server Token`)} disabled={!isOwner} />
            </Form.Item>
            <Form.Item
              name={['postmark', 'message_stream']}
              label={t`Message Stream`}
              initialValue="outbound"
              extra={t`Postmark Message Stream ID (e.g. "outbound" for transactional, "broadcast" for marketing)`}
            >
              <Input placeholder="outbound" disabled={!isOwner} />
            </Form.Item>
          </>
        )}

        {providerType === 'mailgun' && (
          <>
            <Form.Item name={['mailgun', 'domain']} label={t`Domain`} rules={[{ required: true }]}>
              <Input placeholder="mail.yourdomain.com" disabled={!isOwner} />
            </Form.Item>
            <Form.Item name={['mailgun', 'api_key']} label={t`API Key`} rules={[{ required: !editingIntegrationId }]}>
              <Input.Password placeholder={secretPlaceholder('mailgun.api_key', t`API Key`)} disabled={!isOwner} />
            </Form.Item>
            <Form.Item name={['mailgun', 'region']} label={t`Region`} initialValue="US">
              <Select
                placeholder="Select Mailgun Region"
                disabled={!isOwner}
                options={[
                  { label: 'US', value: 'US' },
                  { label: 'EU', value: 'EU' }
                ]}
              />
            </Form.Item>
          </>
        )}

        {providerType === 'mailjet' && (
          <>
            <Form.Item name={['mailjet', 'api_key']} label={t`API Key`} rules={[{ required: !editingIntegrationId }]}>
              <Input.Password placeholder={secretPlaceholder('mailjet.api_key', t`API Key`)} disabled={!isOwner} />
            </Form.Item>
            <Form.Item
              name={['mailjet', 'secret_key']}
              label={t`Secret Key`}
              rules={[{ required: !editingIntegrationId }]}
            >
              <Input.Password placeholder={secretPlaceholder('mailjet.secret_key', t`Secret Key`)} disabled={!isOwner} />
            </Form.Item>
            <Form.Item
              name={['mailjet', 'sandbox_mode']}
              valuePropName="checked"
              label={t`Sandbox Mode`}
              initialValue={false}
            >
              <Switch disabled={!isOwner} />
            </Form.Item>
          </>
        )}

        {providerType === 'sendgrid' && (
          <>
            <Form.Item name={['sendgrid', 'api_key']} label={t`API Key`} rules={[{ required: !editingIntegrationId }]}>
              <Input.Password placeholder={secretPlaceholder('sendgrid.api_key', t`API Key (starts with SG.)`)} disabled={!isOwner} />
            </Form.Item>
            <Form.Item
              name={['sendgrid', 'api_domain']}
              label={t`API Domain`}
              extra={t`Domain of a SendGrid-compatible API, e.g. sg.example.com. Leave empty to use api.sendgrid.com.`}
            >
              <Input placeholder="sg.example.com" disabled={!isOwner} />
            </Form.Item>
          </>
        )}

        <Form.Item
          name="rate_limit_per_minute"
          label={t`Rate limit for marketing emails (emails per minute)`}
          extra={t`Broadcasts and automation emails sent from this integration's senders go at up to this rate. Each integration has its own limit. Keep it at or below your provider's sending limit, minus your transactional traffic.`}
          rules={[
            { required: true, message: 'Please enter a rate limit' },
            { type: 'number', min: 1, message: 'Rate limit must be at least 1' }
          ]}
          initialValue={25}
        >
          <InputNumber min={1} placeholder="25" disabled={!isOwner} style={{ width: '100%' }} />
        </Form.Item>

        {(rateLimitPerMinute || 25) > 0 && (
          <div className="text-xs text-gray-600 -mt-4 mb-4">
            <div>≈ {((rateLimitPerMinute || 25) * 60).toLocaleString()} {t`emails per hour`}</div>
            <div>≈ {((rateLimitPerMinute || 25) * 60 * 24).toLocaleString()} {t`emails per day`}</div>
            <div>{t`Throttling, below, applies on top of this limit.`}</div>
          </div>
        )}

        <DestinationThrottleFields form={emailProviderForm} isOwner={isOwner} />

        {renderSendersField()}

        {providerType === 'ses' && (
          <>
            <LicenceGateNotice feature="ses_tenant" workspaceId={workspace?.id} />
            <Form.Item
              name={['ses', 'tenant_isolation_enabled']}
              label={t`SES tenant isolation`}
              valuePropName="checked"
              tooltip={t`Gives this integration its own SES reputation profile and its own suppression list, so another workspace's bounces can't pause or suppress this one. AWS bills per tenant per month, based on volume.`}
              extra={
                sesTenantIsolationEnabled
                  ? t`Needs these extra IAM permissions: ses:CreateTenant, ses:CreateTenantResourceAssociation, ses:GetTenant, ses:PutTenantSuppressionAttributes, ses:ListEmailIdentities. Add ses:ListTenants and ses:ListTenantResources for the pickers below, and ses:DeleteTenant plus ses:DeleteTenantResourceAssociation so the tenant is removed with the integration instead of billing forever.`
                  : undefined
              }
            >
              <Switch
                disabled={!isOwner || (tenantIsolationLocked && !sesTenantIsolationEnabled)}
              />
            </Form.Item>

            <Form.Item
              name={['ses', 'configuration_set_name']}
              label={t`Configuration set`}
              // extra, not help: help replaces the whole explain area, which would hide the
              // pattern rule's message below and leave an invalid name rejected without a reason.
              extra={t`Leave empty to use the one Notifuse manages for this integration.`}
              rules={[
                {
                  pattern: /^[A-Za-z0-9_-]{1,64}$/,
                  message: t`Up to 64 letters, numbers, hyphens or underscores.`
                }
              ]}
            >
              <AutoComplete
                allowClear
                disabled={!isOwner}
                options={sesConfigurationSetOptions}
                placeholder={t`notifuse-…`}
                filterOption={(input, option) =>
                  String(option?.value ?? '')
                    .toLowerCase()
                    .includes(input.toLowerCase())
                }
              />
            </Form.Item>

            <Form.Item
              name={['ses', 'tenant_name']}
              label={t`SES tenant`}
              // Re-validate when the switch moves, so turning isolation on with a tenant already
              // typed names the conflict straight away instead of at save time.
              dependencies={[['ses', 'tenant_isolation_enabled']]}
              extra={t`Use a tenant you manage yourself. Requires a configuration set associated with it in AWS.`}
              rules={[
                {
                  pattern: /^[A-Za-z0-9_-]{1,64}$/,
                  message: t`Up to 64 letters, numbers, hyphens or underscores.`
                },
                // The server refuses both at once (AmazonSESSettings.Validate): a Notifuse-managed
                // tenant and a hand-managed one are two sources of truth for the same value. The
                // field is left editable rather than disabled, because the value may be the one
                // worth keeping — the operator chooses which side to clear.
                ({ getFieldValue }) => ({
                  validator: (_, value) =>
                    value && getFieldValue(['ses', 'tenant_isolation_enabled'])
                      ? Promise.reject(
                          new Error(
                            t`Turn off SES tenant isolation to use your own tenant, or clear this field.`
                          )
                        )
                      : Promise.resolve()
                })
              ]}
            >
              <AutoComplete
                allowClear
                disabled={!isOwner}
                options={sesTenantOptions}
                placeholder={t`my-tenant`}
                filterOption={(input, option) =>
                  String(option?.value ?? '')
                    .toLowerCase()
                    .includes(input.toLowerCase())
                }
              />
            </Form.Item>

            {sesDiscoveryDenied && (
              <div className="text-xs text-gray-400 -mt-2 mb-2">
                {t`These AWS credentials can't list tenants or configuration sets (needs ses:ListTenants). Type the names instead.`}
              </div>
            )}
          </>
        )}
      </>
    )
  }

  // Render sender list in the provider form
  const renderSendersField = () => {
    const columns = [
      {
        title: 'Name',
        dataIndex: 'name',
        key: 'name',
        render: (text: string, record: { is_default: boolean }) => (
          <span>
            {text}
            {record.is_default && (
              <Tag variant="filled" color="blue" className="!ml-2">
                Default
              </Tag>
            )}
          </span>
        )
      },
      {
        title: 'Email',
        dataIndex: 'email',
        key: 'email',
        render: (email: string, record: Sender) => {
          const { route, purpose } = senderNotesToSave(record)
          const replyTo = (record.reply_to ?? '').trim()
          return (
            <>
              <div className="break-all">{email}</div>
              {route && <div className="text-xs text-gray-500">{t`Leaves through`}: {route}</div>}
              {purpose && <div className="text-xs text-gray-500">{t`Used for`}: {purpose}</div>}
              {replyTo && (
                <div className="text-xs text-gray-500 break-all">{t`Replies go to`}: {replyTo}</div>
              )}
            </>
          )
        }
      },
      {
        title: (
          <div className="flex justify-end">
            <Button type="primary" ghost size="small" onClick={addSender} disabled={!isOwner}>
              {t`Add Sender`}
            </Button>
          </div>
        ),
        key: 'actions',
        render: (_: unknown, record: { is_default: boolean }, index: number) => isOwner && (
          <div className="flex justify-end">
            <Space>
              {!record.is_default && (
                <Tooltip title={t`Set as default sender`}>
                  <Button size="small" type="text" onClick={() => setDefaultSender(index)}>
                    <span className="text-blue-500">Default</span>
                  </Button>
                </Tooltip>
              )}
              <Button size="small" type="text" onClick={() => editSender(index)}>
                <FontAwesomeIcon icon={faPenToSquare} />
              </Button>
              {senders.length > 1 && (
                <Popconfirm
                  title={t`Delete this sender?`}
                  description={t`Templates using this sender will need to be updated to use a different sender.`}
                  onConfirm={() => deleteSender(index)}
                  okText="Yes"
                  cancelText="No"
                >
                  <Button size="small" type="text">
                    <FontAwesomeIcon icon={faTrashCan} />
                  </Button>
                </Popconfirm>
              )}
            </Space>
          </div>
        )
      }
    ]

    return (
      <Form.Item
        label={t`Senders`}
        required
        tooltip={t`Add one or more email senders. The first sender will be used as the default.`}
      >
        {senders.length > 0 ? (
          <div className="border border-gray-200 rounded-md p-4 mb-4">
            <Table
              dataSource={senders}
              columns={columns}
              size="small"
              pagination={false}
              rowKey={(record) => record.id || Math.random().toString()}
            />
          </div>
        ) : (
          <div className="flex justify-center py-6">
            <Button type="primary" onClick={addSender} disabled={!isOwner}>
              <FontAwesomeIcon icon={faPlus} className="mr-1" /> {t`Add Sender`}
            </Button>
          </div>
        )}
        <Form.Item name="senders" hidden>
          <Input />
        </Form.Item>
      </Form.Item>
    )
  }

  // Render provider specific details for the given provider
  const renderProviderSpecificDetails = (provider: EmailProvider) => {
    const items = []

    if (provider.kind === 'smtp' && provider.smtp) {
      items.push(
        <Descriptions.Item key="host" label={t`SMTP Host`}>
          {provider.smtp.host}:{provider.smtp.port}
        </Descriptions.Item>,
        <Descriptions.Item key="username" label={t`SMTP User`}>
          {provider.smtp.username || t`None`}
        </Descriptions.Item>,
        <Descriptions.Item key="tls" label={t`TLS Enabled`}>
          {provider.smtp.use_tls ? 'Yes' : 'No'}
        </Descriptions.Item>,
        <Descriptions.Item key="auth" label={t`Authentication`}>
          {provider.smtp.auth_type === 'oauth2' ? (
            <span>
              OAuth2 ({provider.smtp.oauth2_provider === 'microsoft' ? 'Microsoft 365' : 'Google'})
            </span>
          ) : (
            'Basic (Username/Password)'
          )}
        </Descriptions.Item>
      )
      if (provider.smtp.ehlo_hostname) {
        items.push(
          <Descriptions.Item key="ehlo" label={t`EHLO Hostname`}>
            {provider.smtp.ehlo_hostname}
          </Descriptions.Item>
        )
      }
      if (provider.platform) {
        items.push(
          <Descriptions.Item key="platform" label={t`Mail service`}>
            {mailServiceName(provider.platform)}
          </Descriptions.Item>
        )
      }
      if (provider.provider_tracking === 'off') {
        items.push(
          <Descriptions.Item key="provider_tracking" label={t`Links and opens tracked by the mail service`}>
            {t`Off`}
          </Descriptions.Item>
        )
      }
    } else if (provider.kind === 'ses' && provider.ses) {
      const ses = provider.ses
      const configurationSet = ses.configuration_set_name || ses.managed_configuration_set
      const tenant = ses.tenant_name || ses.managed_tenant_name

      items.push(
        <Descriptions.Item key="region" label={t`AWS Region`}>
          {ses.region}
        </Descriptions.Item>,
        <Descriptions.Item key="configuration_set" label={t`Configuration set`}>
          {configurationSet ? (
            <>
              <span className="font-mono text-xs">{configurationSet}</span>
              <Tag variant="filled" color={ses.configuration_set_name ? 'purple' : 'blue'} className="!ml-2">
                {ses.configuration_set_name ? t`custom` : t`managed`}
              </Tag>
            </>
          ) : (
            <Tag variant="filled" color="orange">
              <FontAwesomeIcon icon={faExclamationTriangle} className="text-yellow-500 mr-1" />
              {t`not created yet — register webhooks`}
            </Tag>
          )}
        </Descriptions.Item>,
        <Descriptions.Item key="reputation" label={t`Reputation`}>
          {tenant ? (
            <>
              <Tag variant="filled" color="green">
                {t`isolated`}
              </Tag>
              <span className="font-mono text-xs">{tenant}</span>
            </>
          ) : ses.tenant_isolation_enabled ? (
            // Intent recorded but nothing provisioned: the state that must never look fine.
            <Tag variant="filled" color="orange">
              <FontAwesomeIcon icon={faExclamationTriangle} className="text-yellow-500 mr-1" />
              {t`isolation requested but not provisioned`}
            </Tag>
          ) : (
            <span className="text-gray-500">{t`shared with the rest of this AWS account`}</span>
          )}
        </Descriptions.Item>
      )
    } else if (provider.kind === 'sparkpost' && provider.sparkpost) {
      items.push(
        <Descriptions.Item key="endpoint" label={t`API Endpoint`}>
          {provider.sparkpost.endpoint}
        </Descriptions.Item>,
        <Descriptions.Item key="sandbox" label={t`Sandbox Mode`}>
          {provider.sparkpost.sandbox_mode ? 'Enabled' : 'Disabled'}
        </Descriptions.Item>
      )
    } else if (provider.kind === 'mailgun' && provider.mailgun) {
      items.push(
        <Descriptions.Item key="domain" label={t`Domain`}>
          {provider.mailgun.domain}
        </Descriptions.Item>,
        <Descriptions.Item key="region" label={t`Region`}>
          {provider.mailgun.region || 'US'}
        </Descriptions.Item>
      )
    } else if (provider.kind === 'postmark' && provider.postmark) {
      items.push(
        <Descriptions.Item key="message_stream" label={t`Message Stream`}>
          {provider.postmark.message_stream || 'outbound'}
        </Descriptions.Item>
      )
    } else if (provider.kind === 'mailjet' && provider.mailjet) {
      items.push(
        <Descriptions.Item key="sandbox" label={t`Sandbox Mode`}>
          {provider.mailjet.sandbox_mode ? 'Enabled' : 'Disabled'}
        </Descriptions.Item>
      )
    }

    // No rate limit here: the form's own Rate / min field is the one place it is said, with
    // the throttle that applies on top of it.
    return items
  }

  // Render the drawer for configuring email providers
  const renderProviderDrawer = () => {
    // Test provider from the drawer
    const handleTestFromDrawer = () => {
      // Validate form fields before proceeding
      emailProviderForm
        .validateFields()
        .then((values) => {
          // Create a temporary provider object from form values
          const tempProvider = constructProviderFromForm(values)

          // Open test modal with the temporary provider
          setTestEmailAddress('')
          setTestingIntegrationId(null) // No integration ID as this is a new provider
          setTestingProvider(tempProvider)
          setTestModalVisible(true)
        })
        .catch((error) => {
          // Form validation failed
          console.error('Validation failed:', error)
          message.error('Please fill in all required fields before testing')
        })
    }

    // The integration the drawer is editing, if any; the sections under the form are only
    // an existing integration's.
    const editing = editingIntegrationId ? getIntegrationById(editingIntegrationId) : undefined

    // Delete asks with today's words; it sits on the left so it is never the button a
    // save reaches for.
    const confirmDelete = () => {
      if (!editing) return
      modal.confirm({
        title: t`Delete this integration?`,
        content: t`This action cannot be undone.`,
        okText: t`Yes`,
        cancelText: t`No`,
        onOk: async () => {
          // An open drawer would offer to save an integration that is gone.
          if (await deleteIntegration(editing.id)) closeProviderDrawer()
        }
      })
    }

    return (
      <Drawer
        title={
          editingIntegrationId
            ? `Edit ${selectedProviderType?.toUpperCase() || ''} Integration`
            : `Add New ${selectedProviderType?.toUpperCase() || ''} Integration`
        }
        size={600}
        open={providerDrawerVisible}
        onClose={closeProviderDrawer}
        footer={
          <div className="flex items-center justify-between">
            {editing && isOwner ? (
              <Button danger type="text" onClick={confirmDelete}>
                {t`Delete`}
              </Button>
            ) : (
              <span />
            )}
            <Space>
              <Button onClick={closeProviderDrawer}>{t`Cancel`}</Button>
              {isOwner && (
                <Button onClick={handleTestFromDrawer}>{t`Test Integration`}</Button>
              )}
              {isOwner && (
                <Button type="primary" onClick={() => emailProviderForm.submit()} loading={loading}>
                  {t`Save`}
                </Button>
              )}
            </Space>
          </div>
        }
      >
        {selectedProviderType && (
          <Form
            form={emailProviderForm}
            layout="vertical"
            onFinish={saveEmailProvider}
            initialValues={{ kind: selectedProviderType }}
          >
            <Form.Item name="kind" hidden>
              <Input />
            </Form.Item>

            {renderEmailProviderForm(selectedProviderType)}
          </Form>
        )}
        {editing && editing.type === 'email' && editing.email_provider && (
          <EmailIntegrationDrawerSections
            key={editing.id}
            integration={editing}
            workspace={workspace}
            isOwner={isOwner}
            onClearSlowdown={clearDestinationSlowdown}
            onSetDefault={setIntegrationAsDefault}
            renderDetails={renderProviderSpecificDetails}
          />
        )}
      </Drawer>
    )
  }

  // The three tabs' listings: the email sending table, the validation probe, and everything
  // else in today's cards.
  const emailIntegrations = (workspace.integrations ?? []).filter(
    (integration) => integration.type === 'email' && integration.email_provider
  )
  const validationIntegrations = (workspace.integrations ?? []).filter(
    (integration) => integration.type === 'email_validation'
  )
  const otherIntegrations = (workspace.integrations ?? []).filter(
    (integration) =>
      !emailIntegrations.includes(integration) && !validationIntegrations.includes(integration)
  )

  // Add integration dropdown menu items
  const integrationMenuItems = [
    ...emailProviders.map((provider) => ({
      key: provider.kind,
      label: provider.name,
      icon: React.cloneElement(
        provider.getIcon('h-6 w-12 object-contain mr-1') as React.ReactElement
      ),
      onClick: () => handleSelectProviderType(provider.kind)
    })),
    {
      key: 'supabase',
      label: 'Supabase',
      icon: (
        <img src="/console/supabase.png" alt="Supabase" style={{ height: 10, marginRight: 8 }} />
      ),
      onClick: () => handleSelectSupabase()
    },
    ...llmProviders.map((provider) => ({
      key: `llm-${provider.kind}`,
      label: provider.name,
      icon: React.cloneElement(
        provider.getIcon('h-6 w-12 object-contain mr-1') as React.ReactElement
      ),
      onClick: () => handleSelectLLMProvider(provider.kind)
    })),
    {
      key: 'firecrawl',
      label: 'Firecrawl',
      icon: React.cloneElement(
        firecrawlProvider.getIcon('h-6 w-12 object-contain mr-1') as React.ReactElement
      ),
      onClick: () => handleSelectFirecrawl()
    },
    // Left out once the workspace has one: there is only ever one probe to configure.
    ...(hasEmailValidationIntegration
      ? []
      : [
          {
            key: 'email_validation',
            label: t`Email validation`,
            icon: emailValidationProvider.getIcon('mr-2'),
            onClick: () => handleSelectEmailValidation()
          }
        ]),
    {
      key: 'zapier',
      label: zapierProvider.name,
      icon: React.cloneElement(
        zapierProvider.getIcon('h-6 w-12 object-contain mr-1') as React.ReactElement
      ),
      onClick: () => handleSelectZapier()
    }
  ]

  // Sits right of each tab's summary line; the items are today's, wherever the workspace
  // still has room for one more.
  const addIntegrationButton = isOwner ? (
    <Dropdown menu={{ items: integrationMenuItems }} trigger={['click']}>
      <Button type="primary" size="small" ghost>
        {t`Add Integration`} <FontAwesomeIcon icon={faChevronDown} />
      </Button>
    </Dropdown>
  ) : null

  return (
    <>
      <SettingsSectionHeader
        title={t`Integrations`}
        description={t`Connect and manage external services`}
      />

      {/* Check and display alert for missing email provider configuration. It stays above
          the tabs, where it names what the Email sending tab is the place to fix. */}
      {workspace && (
        <>
          {(!workspace.settings.transactional_email_provider_id ||
            !workspace.settings.marketing_email_provider_id) && (
            <Alert
              title={t`Email Provider Configuration Needed`}
              description={
                <div>
                  {!workspace.settings.transactional_email_provider_id && (
                    <p>
                      {t`Consider connecting a transactional email provider to be able to use transactional emails for account notifications, password resets, and other important system messages.`}
                    </p>
                  )}
                  {!workspace.settings.marketing_email_provider_id && (
                    <p>
                      {t`Consider connecting a marketing email provider to send newsletters, promotional campaigns, and announcements to engage with your audience.`}
                    </p>
                  )}
                </div>
              }
              type="info"
              showIcon
              style={{ marginBottom: 16 }}
            />
          )}
        </>
      )}

      {(workspace?.integrations?.length ?? 0) === 0 ? (
        renderAvailableIntegrations()
      ) : (
        <Tabs
          // Opens on the first tab that holds something, not on an empty one.
          defaultActiveKey={
            emailIntegrations.length > 0
              ? 'sending'
              : validationIntegrations.length > 0
                ? 'validation'
                : 'other'
          }
          items={[
            {
              key: 'sending',
              label: t`Email sending (${emailIntegrations.length})`,
              children: (
                <EmailSendingTable
                  workspace={workspace}
                  members={members}
                  isOwner={isOwner}
                  timezone={timezone}
                  onSave={onSave}
                  addButton={addIntegrationButton}
                  onEdit={startEditEmailProvider}
                  onTest={startTestEmailProvider}
                  onSetDefault={setIntegrationAsDefault}
                  onDelete={async (id) => {
                    await deleteIntegration(id)
                  }}
                />
              )
            },
            {
              key: 'validation',
              label: t`Email validation (${validationIntegrations.length})`,
              children: (
                <EmailValidationTable
                  workspace={workspace}
                  isOwner={isOwner}
                  timezone={timezone}
                  onSave={onSave}
                  addButton={addIntegrationButton}
                  onAdd={handleSelectEmailValidation}
                  onEdit={startEditEmailValidationIntegration}
                />
              )
            },
            {
              key: 'other',
              label: t`Other (${otherIntegrations.length})`,
              children: (
                <div className="max-w-[700px]">
                  <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                    <div className="text-xs text-gray-600">
                      {t`${plural(otherIntegrations.length, { one: '# integration', other: '# integrations' })}`}
                    </div>
                    {addIntegrationButton}
                  </div>
                  {renderOtherIntegrations()}
                </div>
              )
            }
          ]}
        />
      )}

      {/* Provider Configuration Drawer */}
      {renderProviderDrawer()}

      {/* Sender Form Modal */}
      <Modal
        title={editingSenderIndex !== null ? t`Edit Sender` : t`Add Sender`}
        open={senderFormVisible}
        onCancel={() => setSenderFormVisible(false)}
        footer={[
          <Button key="cancel" onClick={() => setSenderFormVisible(false)}>
            {t`Cancel`}
          </Button>,
          <Button key="save" type="primary" onClick={handleSaveSender}>
            {t`Save`}
          </Button>
        ]}
      >
        <Form form={senderForm} layout="vertical">
          <Form.Item
            name="email"
            label={t`Email`}
            rules={[
              { required: true, message: 'Email is required' },
              { type: 'email', message: 'Please enter a valid email' }
            ]}
          >
            <Input placeholder="sender@example.com" disabled={!isOwner} />
          </Form.Item>
          <Form.Item
            name="name"
            label={t`Name`}
            rules={[{ required: true, message: 'Name is required' }]}
          >
            <Input placeholder="Sender Name" disabled={!isOwner} />
          </Form.Item>
          <Form.Item
            name="reply_to"
            label={t`Replies go to`}
            // Checked here so the server's refusal is never the first answer.
            rules={[
              {
                validator: (_, value) =>
                  isValidReplyTo(value)
                    ? Promise.resolve()
                    : Promise.reject(new Error(t`Enter one email address, like name@example.com`))
              }
            ]}
            extra={
              <>
                <div>
                  {t`Replies to flows and broadcasts go to this address, also for emails already waiting. Somebody has to read that mailbox.`}
                </div>
                <div>
                  {t`Empty means the reply address of the template. Transactional emails and flows that stop when someone replies always use that one.`}
                </div>
              </>
            }
          >
            <Input placeholder="name@example.com" disabled={!isOwner} />
          </Form.Item>
          <Form.Item
            name="route"
            label={t`Leaves through`}
            extra={t`Free text, e.g. Postal, mail-dispatch.org`}
          >
            <Input maxLength={SENDER_NOTE_MAX_LENGTH} disabled={!isOwner} />
          </Form.Item>
          <Form.Item name="purpose" label={t`Used for`} extra={t`What this sender is for`}>
            <Input maxLength={SENDER_NOTE_MAX_LENGTH} disabled={!isOwner} />
          </Form.Item>
        </Form>
      </Modal>

      {/* Test email modal */}
      <Modal
        title={t`Test Email Provider`}
        open={testModalVisible}
        onCancel={() => setTestModalVisible(false)}
        footer={[
          <Button key="cancel" onClick={() => setTestModalVisible(false)}>
            {t`Cancel`}
          </Button>,
          <Button
            key="submit"
            type="primary"
            loading={testingEmailLoading}
            onClick={handleTestProvider}
            disabled={!testEmailAddress}
          >
            {t`Send Test Email`}
          </Button>
        ]}
      >
        <p>{t`Enter an email address to receive a test email:`}</p>
        <Input
          placeholder="recipient@example.com"
          value={testEmailAddress}
          onChange={(e) => setTestEmailAddress(e.target.value)}
          style={{ marginBottom: 16 }}
        />
        <Alert
          title={t`This will send a real test email to the address provided.`}
          type="info"
          showIcon
        />
      </Modal>

      {/* Supabase Integration Drawer */}
      <Drawer
        title={
          editingSupabaseIntegration ? 'Edit SUPABASE Integration' : 'Add New SUPABASE Integration'
        }
        size={600}
        open={supabaseDrawerVisible}
        onClose={() => {
          setSupabaseDrawerVisible(false)
          setEditingSupabaseIntegration(null)
        }}
        footer={
          <div style={{ textAlign: 'right' }}>
            <Space>
              <Button
                onClick={() => {
                  setSupabaseDrawerVisible(false)
                  setEditingSupabaseIntegration(null)
                }}
              >
                {t`Cancel`}
              </Button>
              <Button
                type="primary"
                onClick={() => supabaseFormRef.current?.submit()}
                loading={supabaseSaving}
                disabled={!isOwner}
              >
                {t`Save`}
              </Button>
            </Space>
          </div>
        }
        destroyOnHidden
      >
        <SupabaseIntegration
          integration={editingSupabaseIntegration || undefined}
          workspace={workspace}
          onSave={saveSupabaseIntegration}
          isOwner={isOwner}
          formRef={supabaseFormRef}
        />
      </Drawer>

      {/* LLM Integration Drawer */}
      <Drawer
        title={
          editingLLMIntegration
            ? `Edit ${getLLMProviderName(selectedLLMProvider || 'anthropic').toUpperCase()} Integration`
            : `Add New ${getLLMProviderName(selectedLLMProvider || 'anthropic').toUpperCase()} Integration`
        }
        size={600}
        open={llmDrawerVisible}
        onClose={() => {
          setLLMDrawerVisible(false)
          setEditingLLMIntegration(null)
          setSelectedLLMProvider(null)
        }}
        footer={
          <div style={{ textAlign: 'right' }}>
            <Space>
              <Button
                onClick={() => {
                  setLLMDrawerVisible(false)
                  setEditingLLMIntegration(null)
                  setSelectedLLMProvider(null)
                }}
              >
                {t`Cancel`}
              </Button>
              <Button
                type="primary"
                onClick={() => llmFormRef.current?.submit()}
                loading={llmSaving}
                disabled={!isOwner}
              >
                {t`Save`}
              </Button>
            </Space>
          </div>
        }
        destroyOnHidden
      >
        {selectedLLMProvider && (
          <LLMIntegration
            integration={editingLLMIntegration || undefined}
            workspace={workspace}
            providerKind={selectedLLMProvider}
            onSave={saveLLMIntegration}
            isOwner={isOwner}
            formRef={llmFormRef}
          />
        )}
      </Drawer>

      {/* Firecrawl Integration Drawer */}
      <Drawer
        title={
          editingFirecrawlIntegration ? 'Edit Firecrawl Integration' : 'Add Firecrawl Integration'
        }
        size={600}
        open={firecrawlDrawerVisible}
        onClose={() => {
          setFirecrawlDrawerVisible(false)
          setEditingFirecrawlIntegration(null)
        }}
        footer={
          <div style={{ textAlign: 'right' }}>
            <Space>
              <Button
                onClick={() => {
                  setFirecrawlDrawerVisible(false)
                  setEditingFirecrawlIntegration(null)
                }}
              >
                {t`Cancel`}
              </Button>
              <Button
                type="primary"
                onClick={() => firecrawlFormRef.current?.submit()}
                loading={firecrawlSaving}
                disabled={!isOwner}
              >
                {t`Save`}
              </Button>
            </Space>
          </div>
        }
        destroyOnHidden
      >
        <FirecrawlIntegration
          integration={editingFirecrawlIntegration || undefined}
          workspace={workspace}
          onSave={saveFirecrawlIntegration}
          isOwner={isOwner}
          formRef={firecrawlFormRef}
        />
      </Drawer>

      {/* Email validation Integration Drawer */}
      <Drawer
        title={
          editingEmailValidationIntegration
            ? t`Edit email validation integration`
            : t`Add email validation integration`
        }
        size={600}
        open={emailValidationDrawerVisible}
        onClose={closeEmailValidationDrawer}
        footer={
          <div className="flex items-center justify-between">
            {editingEmailValidationIntegration && isOwner ? (
              <Button
                danger
                type="text"
                onClick={() =>
                  modal.confirm({
                    title: t`Delete this integration?`,
                    content: t`This action cannot be undone.`,
                    okText: t`Yes`,
                    cancelText: t`No`,
                    onOk: async () => {
                      if (await deleteIntegration(editingEmailValidationIntegration.id)) {
                        closeEmailValidationDrawer()
                      }
                    }
                  })
                }
              >
                {t`Delete`}
              </Button>
            ) : (
              <span />
            )}
            <Space>
              <Button onClick={closeEmailValidationDrawer}>{t`Cancel`}</Button>
              <Button
                type="primary"
                onClick={() => emailValidationFormRef.current?.submit()}
                loading={emailValidationSaving}
                disabled={!isOwner}
              >
                {t`Save`}
              </Button>
            </Space>
          </div>
        }
        destroyOnHidden
      >
        <EmailValidationIntegration
          integration={editingEmailValidationIntegration || undefined}
          workspace={workspace}
          onSave={saveEmailValidationIntegration}
          isOwner={isOwner}
          formRef={emailValidationFormRef}
        />
      </Drawer>

      {/* Zapier Integration Drawer */}
      <Drawer
        title={editingZapierIntegration ? t`Edit Zapier connection` : t`Connect Zapier`}
        size={600}
        open={zapierDrawerVisible}
        onClose={closeZapierDrawer}
        footer={
          // Edit mode only. The connect action stays in the body, where it can disable itself
          // while in flight; a footer Save submitting the same form would be a second, always
          // enabled way to mint a key, and nothing server-side refuses the second one.
          editingZapierIntegration ? (
            <div style={{ textAlign: 'right' }}>
              <Space>
                <Button onClick={closeZapierDrawer}>{t`Cancel`}</Button>
                <Button
                  type="primary"
                  onClick={() => zapierFormRef.current?.submit()}
                  loading={zapierSaving}
                  disabled={!isOwner}
                >
                  {t`Save`}
                </Button>
              </Space>
            </div>
          ) : null
        }
        destroyOnHidden
      >
        <ZapierSettings
          workspaceId={workspace.id}
          integration={editingZapierIntegration || undefined}
          onSave={saveZapierIntegration}
          onConnected={refreshAfterZapierConnect}
          onDone={closeZapierDrawer}
          isOwner={isOwner}
          formRef={zapierFormRef}
        />
      </Drawer>
    </>
  )
}
