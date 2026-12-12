import { Alert, Button, Descriptions, Popconfirm, Space, Spin, Tag, Tooltip, message } from 'antd'
import { faCheck, faExclamationTriangle, faPaperPlane, faTerminal } from '@fortawesome/free-solid-svg-icons'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import { useLingui } from '@lingui/react/macro'
import type { DestinationGroup, EmailProvider, Integration, Workspace } from '../../services/api/types'
import { INBOUND_REPLY_PROVIDER_KINDS } from '../../services/api/automation'
import { useRegisterWebhook, useWebhookStatus } from '../../hooks/useWebhookStatus'
import { useIntegrationHealth } from '../../hooks/useIntegrationHealth'
import { useSenderDomains } from '../../hooks/useSenderDomains'
import { resolveWorkspaceTimezone } from '../../lib/workspaceTimezone'
import { TRANSACTIONAL_ONLY_EMAIL_PROVIDERS } from '../../utils/marketingSenders'
import { OkDot, SenderDomainStateTag, SenderHoldButton } from './SenderDomainStateControls'
import { integrationDomains, webhookHealth } from './emailIntegrationRows'
import { SendingFacts } from './SendingHealth'
import { MUTED, NotRead } from './settingsTable'
import { DestinationSlowdownsList } from './DestinationSlowdowns'
import { useActiveSlowdowns } from './destinationThrottleHooks'

interface EmailIntegrationDrawerSectionsProps {
  /** The integration the drawer is editing, with its provider. */
  integration: Integration
  workspace: Workspace
  isOwner: boolean
  onClearSlowdown: (integrationId: string, group: DestinationGroup) => Promise<void>
  onSetDefault: (id: string, purpose: 'marketing' | 'transactional') => Promise<void>
  /** Today's provider-specific details, without the rate limit. */
  renderDetails: (provider: EmailProvider) => React.ReactNode
}

/** One titled block of the read-only sections below the integration's form. */
function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section className="mt-6" data-testid={`drawer-section-${title.toLowerCase().replace(/\s+/g, '-')}`}>
      <div className={`mb-2 font-medium ${MUTED}`}>{title}</div>
      {children}
    </section>
  )
}

/**
 * What the email integration's card used to show, under the drawer's form: the slowdowns
 * still in force, what it sent and what failed, the state of each sender's domain, whether the provider reports bounces
 * (and the register button when it does not), what the integration is used for, and the
 * provider's own details. Nothing here is written by the form: the state is the domain's,
 * the webhooks the provider's, the purposes the workspace's.
 */
export function EmailIntegrationDrawerSections({
  integration,
  workspace,
  isOwner,
  onClearSlowdown,
  onSetDefault,
  renderDetails
}: EmailIntegrationDrawerSectionsProps) {
  const { t } = useLingui()
  const provider = integration.email_provider as EmailProvider
  const activeSlowdowns = useActiveSlowdowns(provider.destination_slowdowns)
  const off = integration.enabled === false
  const sends = useIntegrationHealth(workspace.id)(integration.id)
  const timezone = resolveWorkspaceTimezone(workspace.settings.timezone)

  // What the integration is for, and the two buttons that change it.
  const purposes: ('marketing' | 'transactional')[] = []
  if (workspace.settings.marketing_email_provider_id === integration.id) {
    purposes.push('marketing')
  }
  if (workspace.settings.transactional_email_provider_id === integration.id) {
    purposes.push('transactional')
  }

  return (
    <>
      {off && (
        <Alert
          type="warning"
          showIcon
          className="!mt-6"
          title={t`This integration is switched off`}
          description={`${t`Reason`}: ${integration.disabled_reason || t`No reason given`}`}
        />
      )}

      {activeSlowdowns.length > 0 && (
        <Section title={t`Active slowdowns`}>
          <DestinationSlowdownsList
            slowdowns={activeSlowdowns}
            canClear={isOwner}
            onClear={(group) => onClearSlowdown(integration.id, group)}
          />
        </Section>
      )}

      {sends.state !== 'unsupported' && (
        <Section title={t`Sending`}>
          <SendingFacts kind={provider.kind} sends={sends} timezone={timezone} />
        </Section>
      )}

      <Section title={t`Sender state`}>
        <SenderStateLines senders={provider.senders} workspace={workspace} isOwner={isOwner} />
      </Section>

      {provider.kind !== 'smtp' && (
        <Section title={t`Webhooks`}>
          <WebhookSection integration={integration} workspace={workspace} isOwner={isOwner} />
        </Section>
      )}

      <Section title={t`Used for`}>
        <Space wrap>
          {purposes.includes('marketing') && (
            <Tag variant="filled" color="blue">
              <FontAwesomeIcon icon={faPaperPlane} className="mr-1" /> {t`Marketing Emails`}
            </Tag>
          )}
          {purposes.includes('transactional') && (
            <Tag variant="filled" color="purple">
              <FontAwesomeIcon icon={faTerminal} className="mr-1" /> {t`Transactional Emails`}
            </Tag>
          )}
          {purposes.length === 0 && (
            <Tag variant="filled" color="red">
              {t`Not assigned`}
            </Tag>
          )}
          {isOwner && (
            <>
              {!purposes.includes('marketing') &&
                !TRANSACTIONAL_ONLY_EMAIL_PROVIDERS.includes(provider.kind) && (
                  <Popconfirm
                    title={t`Set as marketing email provider?`}
                    description={t`All marketing emails (broadcasts, campaigns) will be sent through this provider from now on.`}
                    onConfirm={() => onSetDefault(integration.id, 'marketing')}
                    okText={t`Yes`}
                    cancelText={t`No`}
                  >
                    <Button
                      size="small"
                      disabled={off}
                      type={!workspace.settings.marketing_email_provider_id ? 'primary' : undefined}
                    >
                      {t`Use for marketing`}
                    </Button>
                  </Popconfirm>
                )}
              {!purposes.includes('transactional') && (
                <Popconfirm
                  title={t`Set as transactional email provider?`}
                  description={t`All transactional emails (notifications, password resets, etc.) will be sent through this provider from now on.`}
                  onConfirm={() => onSetDefault(integration.id, 'transactional')}
                  okText={t`Yes`}
                  cancelText={t`No`}
                >
                  <Button
                    size="small"
                    disabled={off}
                    type={!workspace.settings.transactional_email_provider_id ? 'primary' : undefined}
                  >
                    {t`Use for transactional`}
                  </Button>
                </Popconfirm>
              )}
            </>
          )}
        </Space>
      </Section>

      <Section title={t`Details`}>
        <Descriptions bordered size="small" column={1}>
          {renderDetails(provider)}
        </Descriptions>
      </Section>
    </>
  )
}

/**
 * One line per domain of the integration's senders: its state, its cap, what it sent over
 * the last 24 hours, and the Hold/Release button that writes the state. The state is the
 * domain's, so two senders on one domain hold and release together.
 */
function SenderStateLines({
  senders,
  workspace,
  isOwner
}: {
  senders: EmailProvider['senders']
  workspace: Workspace
  isOwner: boolean
}) {
  const { t } = useLingui()
  const { data, isLoading } = useSenderDomains(workspace.id)
  const views = integrationDomains(senders, data?.sender_domains ?? [])

  if ((senders?.length ?? 0) === 0) {
    return <span className={MUTED}>{t`No senders configured`}</span>
  }
  if (!data) {
    return <NotRead loading={isLoading} />
  }
  if (views.length === 0) {
    // No domain of any sender has a record: nothing holds any of them.
    return <OkDot>{t`Sending normally`}</OkDot>
  }
  return (
    <div>
      {views.map((view) => (
        <div
          key={view.domain}
          className="flex flex-wrap items-center gap-2 text-xs border-b border-gray-100 py-1.5 last:border-0 last:pb-0"
        >
          <span className="break-all font-medium">{view.domain}</span>
          <SenderDomainStateTag view={view} workspaceId={workspace.id} />
          <span className="text-xs">
            {view.has_record ? t`${view.daily_cap.toLocaleString()}/day` : t`No cap set`}
          </span>
          <span className="text-xs">{t`${view.last_24h.sent.toLocaleString()} sent in 24 hours`}</span>
          <SenderHoldButton view={view} workspaceId={workspace.id} canManage={isOwner} />
        </div>
      ))}
    </div>
  )
}

/** Today's webhook status and register button, replies included. */
function WebhookSection({
  integration,
  workspace,
  isOwner
}: {
  integration: Integration
  workspace: Workspace
  isOwner: boolean
}) {
  const { t } = useLingui()
  const provider = integration.email_provider as EmailProvider
  const { data: webhookStatus, isLoading, isError } = useWebhookStatus(workspace.id, integration)
  const register = useRegisterWebhook(workspace.id)

  const handleRegisterWebhooks = async () => {
    try {
      const status = await register.mutateAsync(integration.id)
      if (webhookHealth(status) === 'reports') {
        message.success(t`Webhooks registered successfully`)
      } else {
        message.warning(status.error || t`Not every bounce and complaint is reported`)
      }
    } catch (error) {
      console.error('Failed to register webhooks:', error)
      message.error(error instanceof Error ? error.message : t`Failed to register webhooks`)
    }
  }

  // Inbound (reply) forwarding status — for providers that support stop-on-reply. The
  // "Register Webhooks" action also creates the provider-side route (a Mailgun Route, or an
  // SES receipt rule + SNS topic) that forwards replies to Notifuse (for automation
  // Exit-on-reply); surface whether that route exists, plus the manual MX-records prerequisite.
  const renderInboundReplyStatus = () => {
    if (!INBOUND_REPLY_PROVIDER_KINDS.includes(provider.kind) || !webhookStatus) return null
    const inboundRegistered = webhookStatus.provider_details?.inbound_registered === true

    // Provider-specific MX target the operator must point their domain at.
    const mxTarget =
      provider.kind === 'ses'
        ? t`Amazon SES (inbound-smtp.<region>.amazonaws.com, in a region that supports email receiving)`
        : t`Mailgun (mxa.mailgun.org / mxb.mailgun.org)`

    return (
      <div className="mb-2">
        <Tooltip
          title={t`Forwards inbound replies to Notifuse so automations can stop when a contact replies (Exit on reply). Registering webhooks creates the provider-side route; you must also point your domain's MX records at your email provider.`}
        >
          <Tag variant="filled" color={inboundRegistered ? 'green' : 'orange'}>
            {inboundRegistered ? (
              <FontAwesomeIcon icon={faCheck} className="mr-1 text-green-500" />
            ) : (
              <FontAwesomeIcon icon={faExclamationTriangle} className="mr-1 text-yellow-500" />
            )}
            {t`inbound replies`}
          </Tag>
        </Tooltip>
        <div className="mt-1 text-xs text-gray-400">
          {inboundRegistered
            ? t`Reply forwarding is set up. Inbound replies also require your domain's MX records to point at ${mxTarget}.`
            : t`Click Register Webhooks to set up reply forwarding, then point your domain's MX records at ${mxTarget}.`}
        </div>
      </div>
    )
  }

  if (isLoading) {
    return (
      <span className={`inline-flex items-center gap-2 ${MUTED}`}>
        <Spin size="small" /> {t`Reading the webhook status...`}
      </span>
    )
  }

  // "Not registered" is an answer; a read that failed is none.
  if (isError) {
    return <NotRead loading={false} />
  }

  if (!webhookStatus || !webhookStatus.is_registered) {
    return (
      <div>
        <div className="mb-2">
          <Tag variant="filled" color="orange">
            <FontAwesomeIcon icon={faExclamationTriangle} className="mr-1 text-yellow-500" />{' '}
            {t`delivered`}
          </Tag>
          <Tag variant="filled" color="orange">
            <FontAwesomeIcon icon={faExclamationTriangle} className="mr-1 text-yellow-500" />{' '}
            {t`bounce`}
          </Tag>
          <Tag variant="filled" color="orange">
            <FontAwesomeIcon icon={faExclamationTriangle} className="mr-1 text-yellow-500" />{' '}
            {t`complaint`}
          </Tag>
        </div>
        {renderInboundReplyStatus()}
        {isOwner && (
          <Button
            size="small"
            type="primary"
            onClick={handleRegisterWebhooks}
            loading={register.isPending}
          >
            {t`Register Webhooks`}
          </Button>
        )}
      </div>
    )
  }

  const missing = (['delivered', 'bounce', 'complaint'] as const).filter(
    (event) => !webhookStatus.endpoints?.some((endpoint) => endpoint.event_type === event)
  )

  return (
    <div>
      {webhookStatus.endpoints && webhookStatus.endpoints.length > 0 && (
        <div className="mb-2">
          {webhookStatus.endpoints.map((endpoint, index) => (
            <span key={index}>
              <Tooltip title={endpoint.webhook_id + ' - ' + endpoint.url}>
                <Tag variant="filled" color={endpoint.active ? 'green' : 'orange'}>
                  {endpoint.active ? (
                    <FontAwesomeIcon icon={faCheck} className="mr-1 text-green-500" />
                  ) : (
                    <FontAwesomeIcon icon={faExclamationTriangle} className="mr-1 text-yellow-500" />
                  )}
                  {endpoint.event_type}
                </Tag>
              </Tooltip>
            </span>
          ))}
        </div>
      )}

      {/* What the provider did not list is what nobody would otherwise miss. */}
      {missing.length > 0 && (
        <div className="mb-2" data-testid="webhooks-missing">
          {missing.map((event) => (
            <Tag key={event} variant="filled" color="orange">
              <FontAwesomeIcon icon={faExclamationTriangle} className="mr-1 text-yellow-500" />{' '}
              {event === 'delivered' ? t`delivered` : event === 'bounce' ? t`bounce` : t`complaint`}
            </Tag>
          ))}
          <div className="mt-1 text-xs text-[#ad4e00]">{t`Not reported by the provider. Register again to ask for it.`}</div>
        </div>
      )}

      {renderInboundReplyStatus()}

      <div className="mb-2">
        {isOwner && (
          <Popconfirm
            title={t`Register webhooks?`}
            description={t`This will register or update webhook endpoints for this email provider.`}
            onConfirm={handleRegisterWebhooks}
            okText={t`Yes`}
            cancelText={t`No`}
          >
            <Button
              size="small"
              type={webhookStatus.is_registered ? undefined : 'primary'}
              loading={register.isPending}
            >
              {t`Re-register`}
            </Button>
          </Popconfirm>
        )}
      </div>
      {webhookStatus.error && (
        <Alert title={webhookStatus.error} type="error" showIcon className="mt-2" />
      )}
    </div>
  )
}
