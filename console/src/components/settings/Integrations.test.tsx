import type React from 'react'
import dayjs from '../../lib/dayjs'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App, message } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Integrations } from './Integrations'
import { LicenseContext, UNKNOWN_LICENSE } from '../../contexts/licenseState'
import type { Entitlements } from '../../types/license'
import type {
  DestinationSlowdown,
  EmailProvider,
  GetSendingRulesResponse,
  Integration,
  ThrottleSettings,
  Workspace
} from '../../services/api/types'
import { workspaceService } from '../../services/api/workspace'
import { senderDomainService } from '../../services/api/senderDomains'
import { getWebhookStatus, registerWebhook } from '../../services/api/webhook_registration'

i18n.loadAndActivate({ locale: 'en', messages: {} })

// The component reaches for lists and for AWS on mount; neither is what these tests are about.
vi.mock('../../services/api/list', () => ({
  listsApi: { list: vi.fn().mockResolvedValue({ lists: [] }) }
}))
vi.mock('./useSESDiscovery', () => ({
  useSESDiscovery: () => ({
    tenantOptions: [],
    configurationSetOptions: [],
    denied: false,
    loading: false
  })
}))
// These are the names Integrations.tsx actually imports. An earlier version of this mock stubbed
// getEmailProviderWebhookStatus/registerEmailProviderWebhooks, which the module has not exported
// for some time: the stub was inert and the real functions would have run on the first test that
// opened a provider drawer.
vi.mock('../../services/api/webhook_registration', () => ({
  getWebhookStatus: vi.fn().mockResolvedValue({ status: { endpoints: [] } }),
  registerWebhook: vi.fn(),
  WebhookRegistrationStatus: {}
}))
vi.mock('../../services/api/workspace', () => ({
  workspaceService: {
    // A server without the route, as it was before: the tests of the route name an answer.
    integrationHealth: vi.fn(async () => {
      const { ApiError } = await import('../../services/api/errors')
      throw new ApiError('Not found', 404)
    }),
    get: vi.fn(),
    connectZapier: vi.fn(),
    createIntegration: vi.fn(),
    updateIntegration: vi.fn(),
    deleteIntegration: vi.fn(),
    clearDestinationSlowdown: vi.fn(),
    getSendingRules: vi.fn(),
    update: vi.fn()
  }
}))

const ZAPIER_KEY_EMAIL = 'zapier-marketing-3f9a1c02@api.notifuse.com'

const zapierIntegration = {
  id: 'int_zapier_1',
  name: 'Marketing',
  type: 'zapier',
  zapier_settings: { api_key_email: ZAPIER_KEY_EMAIL },
  created_at: '2026-08-01T10:00:00Z',
  updated_at: '2026-08-01T10:00:00Z'
} as unknown as Integration

const makeWorkspace = (integrations: Integration[]) =>
  ({
    id: 'ws1',
    name: 'Acme',
    settings: { integrations: [] },
    integrations
  }) as unknown as Workspace

interface RenderOptions {
  integrations?: Integration[]
  isOwner?: boolean
  // What the deployment is licensed for. Omitted, the console has not been told and every
  // advisory read answers "licensed", which is the state every other test here runs in.
  licensedFor?: Entitlements['features']
}

const entitlementsFor = (features: Entitlements['features']): Entitlements => ({
  tier: 'Studio',
  org: 'ACME SAS',
  sub: 'billing@acme.com',
  max_workspaces: 5,
  features,
  state: 'active',
  expires_at: '2027-01-01T00:00:00Z'
})

// The <App> wrapper is load-bearing, not decoration. ZapierSettings reads `message` from
// App.useApp(), whose default context is an empty object, and calls it from an async handler
// invoked as a floating promise — so without a provider the TypeError surfaces as an
// unattributed unhandled rejection and the test still reports green.
// The sender domain records the integration card's sender block asks for (the state of
// each sender's domain): answered empty, which says every one of them sends as it
// always did.
vi.mock('../../services/api/senderDomains', () => ({
  senderDomainService: {
    list: vi.fn(),
    update: vi.fn()
  }
}))

const renderIntegrations = ({
  integrations = [],
  isOwner = true,
  licensedFor
}: RenderOptions = {}) => {
  let rerender: (ui: React.ReactElement) => void = () => {}
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } }
  })
  const tree = (workspace: Workspace) => (
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <App>
          <LicenseContext.Provider
            value={{
              ...UNKNOWN_LICENSE,
              entitlements: licensedFor ? entitlementsFor(licensedFor) : null
            }}
          >
            <Integrations
              workspace={workspace}
              onSave={onSave}
              loading={false}
              isOwner={isOwner}
              members={[]}
            />
          </LicenseContext.Provider>
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
  // Mirrors WorkspaceSettingsPage: onSave swaps the workspace prop, which re-renders Integrations.
  // A bare vi.fn() here would mean the refresh never re-enters the component, so any test claiming
  // to survive one would assert nothing about the render it is named after.
  const onSave = vi.fn(async (workspace: Workspace) => {
    rerender(tree(workspace))
  })
  const utils = render(tree(makeWorkspace(integrations)))
  rerender = utils.rerender
  return { ...utils, onSave }
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(workspaceService.get).mockResolvedValue({
    workspace: makeWorkspace([zapierIntegration])
  } as unknown as Awaited<ReturnType<typeof workspaceService.get>>)
  vi.mocked(workspaceService.connectZapier).mockResolvedValue({
    status: 'success',
    token: 'tok_secret_value',
    email: ZAPIER_KEY_EMAIL,
    integration_id: 'int_zapier_1'
  })
  // The sending table asks for the sender domains on mount; answered empty, every domain
  // reads as sending normally.
  vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [] })
})

// The tab of the three the listing now is. Cards for Zapier and its kin live in Other.
const openTab = async (
  user: ReturnType<typeof userEvent.setup>,
  name: string | RegExp
): Promise<void> => {
  await user.click(await screen.findByRole('tab', { name }))
}

// openSESDrawer walks the path an operator takes: pick Amazon SES from the available providers.
// The tenant fields only exist once that drawer is open, so every test starts here.
const openSESDrawer = async (options: RenderOptions = {}) => {
  const user = userEvent.setup()
  renderIntegrations(options)
  await user.click(await screen.findByText('Amazon SES'))
  await waitFor(() => expect(screen.getByText('SES tenant isolation')).toBeInTheDocument())
  return user
}

const sesTenantField = () => screen.getByLabelText('SES tenant')
const isolationSwitch = () =>
  within(screen.getByText('SES tenant isolation').closest('.ant-form-item') as HTMLElement).getByRole(
    'switch'
  )

describe('Integrations — marketing rate limit', () => {
  // The queue now sends at this rate, so the field has to say what it governs and what it
  // must stay under: a limit above the provider's leads to throttling, which slows sending down.
  it('says what the rate applies to and what it must stay under', async () => {
    await openSESDrawer()

    const field = screen.getByLabelText('Rate limit for marketing emails (emails per minute)')
    const item = field.closest('.ant-form-item') as HTMLElement
    expect(
      within(item).getByText(
        "Broadcasts and automation emails sent from this integration's senders go at up to this rate. Each integration has its own limit. Keep it at or below your provider's sending limit, minus your transactional traffic."
      )
    ).toBeInTheDocument()
  })
})

describe('Integrations — SES tenant isolation', () => {
  // The gate is EnsureTenantIsolation's, and it still answers 402. What this pins is the order
  // of events: an owner on an unlicensed deployment meets a locked switch that names the plan,
  // not a live one that refuses on Save.
  it('locks switching isolation on when the deployment is not licensed for it', async () => {
    await openSESDrawer({ licensedFor: ['rbac'] })

    expect(
      screen.getByText('SES tenant isolation requires a Notifuse Studio licence.')
    ).toBeInTheDocument()
    expect(isolationSwitch()).toBeDisabled()
  })

  it('leaves the switch live when the licence covers tenant isolation', async () => {
    await openSESDrawer({ licensedFor: ['ses_tenant'] })

    expect(screen.queryByText(/requires? a Notifuse/i)).not.toBeInTheDocument()
    expect(isolationSwitch()).toBeEnabled()
  })

  it('shows the tenant fields without expanding anything', async () => {
    // They used to live behind an "Advanced" collapse; the collapse is gone, so both must be on
    // screen as soon as the SES form is.
    await openSESDrawer()

    expect(screen.getByLabelText('Configuration set')).toBeVisible()
    expect(sesTenantField()).toBeVisible()
    expect(screen.queryByText('Advanced')).not.toBeInTheDocument()
  })

  it('reveals the IAM permissions only once isolation is switched on', async () => {
    const user = await openSESDrawer()

    // Off by default: the permissions list is three lines of reference material that only matters
    // to someone turning the switch on.
    expect(screen.queryByText(/ses:CreateTenant/)).not.toBeInTheDocument()

    await user.click(isolationSwitch())
    expect(await screen.findByText(/ses:CreateTenant/)).toBeInTheDocument()

    await user.click(isolationSwitch())
    await waitFor(() => expect(screen.queryByText(/ses:CreateTenant/)).not.toBeInTheDocument())
  })

  it('explains why an invalid tenant name is rejected', async () => {
    // The hint on this field used to be passed as `help`, which replaces the whole explain area
    // and left a rejected name with no message at all.
    const user = await openSESDrawer()

    await user.type(sesTenantField(), 'my tenant!')

    expect(
      await screen.findByText('Up to 64 letters, numbers, hyphens or underscores.')
    ).toBeInTheDocument()
    // The hint stays put alongside the error rather than being replaced by it.
    expect(screen.getByText(/Use a tenant you manage yourself/)).toBeInTheDocument()
  })

  it('names the conflict when isolation is on and a tenant is typed', async () => {
    // The server refuses this combination (AmazonSESSettings.Validate); without a client rule the
    // operator only found out when saving failed.
    const user = await openSESDrawer()

    await user.click(isolationSwitch())
    await user.type(sesTenantField(), 'team-acme')

    expect(
      await screen.findByText(
        'Turn off SES tenant isolation to use your own tenant, or clear this field.'
      )
    ).toBeInTheDocument()
  })

  it('re-checks the conflict when the switch moves, not just when the field is typed in', async () => {
    // dependencies on the switch: a tenant typed first and isolation enabled after is the same
    // invalid state, and has to be reported without touching the field again.
    const user = await openSESDrawer()

    await user.type(sesTenantField(), 'team-acme')
    await waitFor(() =>
      expect(screen.queryByText(/Turn off SES tenant isolation/)).not.toBeInTheDocument()
    )

    await user.click(isolationSwitch())

    expect(await screen.findByText(/Turn off SES tenant isolation/)).toBeInTheDocument()
  })

  it('accepts a tenant name on its own', async () => {
    const user = await openSESDrawer()

    await user.type(sesTenantField(), 'team-acme')

    await waitFor(() =>
      expect(screen.queryByText(/Turn off SES tenant isolation/)).not.toBeInTheDocument()
    )
    expect(
      screen.queryByText('Up to 64 letters, numbers, hyphens or underscores.')
    ).not.toBeInTheDocument()
  })
})

describe('Integrations — Zapier', () => {
  it('offers Zapier in the empty-state catalogue', async () => {
    // The Add Integration dropdown is hidden until the workspace has at least one integration,
    // so on a fresh workspace the catalogue is the only way in.
    renderIntegrations()

    expect(await screen.findByText('Zapier')).toBeInTheDocument()
  })

  it('offers Zapier in the Add Integration dropdown once an integration exists', async () => {
    const user = userEvent.setup()
    renderIntegrations({ integrations: [zapierIntegration] })

    await user.click(screen.getByRole('button', { name: /Add Integration/ }))

    expect(await screen.findByRole('menuitem', { name: /Zapier/ })).toBeInTheDocument()
  })

  it('renders a connected Zapier card with its label and key address', async () => {
    const user = userEvent.setup()
    renderIntegrations({ integrations: [zapierIntegration] })

    await openTab(user, /Other/)
    expect(await screen.findByText('Marketing')).toBeInTheDocument()
    expect(screen.getByText(ZAPIER_KEY_EMAIL)).toBeInTheDocument()
  })

  it('falls back to the generic card when a Zapier record carries no settings', async () => {
    // Reachable: a rollback to a build without the type, or a record written by hand. Reading
    // api_key_email off it unguarded would take the whole Integrations screen down.
    const settingsless = { ...zapierIntegration, zapier_settings: undefined }
    const user = userEvent.setup()
    renderIntegrations({ integrations: [settingsless] })

    await openTab(user, /Other/)
    expect(await screen.findByText('Type: zapier')).toBeInTheDocument()
    expect(screen.queryByText(ZAPIER_KEY_EMAIL)).not.toBeInTheDocument()
  })

  it('connects Zapier and refreshes the workspace without closing the token panel', async () => {
    const user = userEvent.setup()
    const { onSave } = renderIntegrations()

    await user.click(await screen.findByText('Zapier'))
    const label = await screen.findByLabelText('Label')
    await user.clear(label)
    await user.type(label, 'Marketing')
    await user.click(screen.getByRole('button', { name: /Connect Zapier/ }))

    await waitFor(() =>
      expect(workspaceService.connectZapier).toHaveBeenCalledWith({
        workspace_id: 'ws1',
        label: 'Marketing'
      })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(workspaceService.get).toHaveBeenCalledWith('ws1')
    // The token exists in exactly one response. A refresh that closed the drawer would discard
    // the only copy the user will ever be shown.
    expect(screen.getByLabelText('API key token')).toHaveValue('tok_secret_value')
  })

  it('shows a member the Zapier card without Edit or Delete', async () => {
    const user = userEvent.setup()
    const { container } = renderIntegrations({
      integrations: [zapierIntegration],
      isOwner: false
    })

    await openTab(user, /Other/)
    expect(await screen.findByText(ZAPIER_KEY_EMAIL)).toBeInTheDocument()
    expect(container.querySelector('[data-icon="pen-to-square"]')).toBeNull()
    expect(container.querySelector('[data-icon="trash-can"]')).toBeNull()
  })

  it('warns that deleting a Zapier connection revokes its key', async () => {
    const user = userEvent.setup()
    const { container } = renderIntegrations({ integrations: [zapierIntegration] })

    await openTab(user, /Other/)
    await user.click(
      container.querySelector('[data-icon="trash-can"]')?.closest('button') as HTMLElement
    )

    const warning = await screen.findByText(/revokes the API key/)
    expect(warning).toHaveTextContent(/stops working/)
  })
})

const mailjetIntegration = {
  id: 'int_mailjet_1',
  name: 'Transactional',
  type: 'email',
  email_provider: {
    kind: 'mailjet',
    senders: [{ id: 'sender_1', email: 'hello@acme.com', name: 'Acme', is_default: true }],
    rate_limit_per_minute: 25,
    mailjet: { sandbox_mode: false }
  },
  created_at: '2026-08-01T10:00:00Z',
  updated_at: '2026-08-01T10:00:00Z'
} as unknown as Integration

describe('Integrations — webhook registration', () => {
  // The console names no event, so the provider registers its default ones; for Mailjet those
  // include the unsub webhook, registered with 'complaint'. Nothing here can ask for
  // 'unsubscribe', which no provider registers.
  it('registers the provider default events, naming none', async () => {
    vi.mocked(registerWebhook).mockResolvedValue({
      status: { email_provider_kind: 'mailjet', is_registered: true, endpoints: [] }
    })
    const user = userEvent.setup()
    renderIntegrations({ integrations: [mailjetIntegration] })
    await waitFor(() => expect(getWebhookStatus).toHaveBeenCalledTimes(1))

    // The row's "…" menu holds the register action, and it asks before it runs.
    await user.click(await screen.findByRole('button', { name: 'More for Transactional' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Register webhooks' }))
    const confirm = (await screen.findAllByText('Register webhooks?'))[0].closest('.ant-modal') as HTMLElement
    await user.click(within(confirm).getByRole('button', { name: 'Yes' }))

    await waitFor(() => expect(registerWebhook).toHaveBeenCalledTimes(1))
    expect(vi.mocked(registerWebhook).mock.calls[0][0]).toEqual({
      workspace_id: 'ws1',
      integration_id: 'int_mailjet_1',
      base_url: expect.any(String)
    })
  })
})

// A SendGrid card: nothing to type to save it, because every credential is optional when editing,
// so these tests can open the edit drawer, touch the throttle fields and press Save.
const sendgridIntegration = (provider: Partial<EmailProvider> = {}): Integration =>
  ({
    id: 'int_sendgrid_1',
    name: 'Cold sends',
    type: 'email',
    email_provider: {
      kind: 'sendgrid',
      senders: [{ id: 'sender_1', email: 'hello@example.com', name: 'Acme', is_default: true }],
      rate_limit_per_minute: 20,
      sendgrid: {},
      ...provider
    },
    created_at: '2026-08-01T10:00:00Z',
    updated_at: '2026-08-01T10:00:00Z'
  }) as unknown as Integration

const HOUR = 60 * 60 * 1000
const inAnHour = () => new Date(Date.now() + HOUR).toISOString()
const anHourAgo = () => new Date(Date.now() - HOUR).toISOString()

const slowdown = (patch: Partial<DestinationSlowdown> = {}): DestinationSlowdown => ({
  group: 'gmail',
  factor: 0.25,
  until: inAnHour(),
  reason: 'UniOne reported throttling',
  ...patch
})

// The form item of the field labelled `label`, inside the open drawer.
const throttleItem = (label: string) =>
  screen.getByText(label, { selector: 'label' }).closest('.ant-form-item') as HTMLElement
const throttleSwitch = (label: string) => within(throttleItem(label)).getByRole('switch')
const limitInput = () => within(throttleItem('Maximum emails per window')).getByRole('spinbutton')
const windowSelect = () => within(throttleItem('Window size')).getByRole('combobox')

const openEditDrawer = async (
  integration: Integration,
  options: RenderOptions = {}
): Promise<{ user: ReturnType<typeof userEvent.setup>; onSave: ReturnType<typeof renderIntegrations>['onSave'] }> => {
  const user = userEvent.setup()
  const { onSave } = renderIntegrations({ integrations: [integration], ...options })
  await user.click(await screen.findByRole('button', { name: `Edit ${integration.name}` }))
  await screen.findByText('Throttle settings')
  return { user, onSave }
}

// The provider the console handed to updateIntegration on Save.
const savedProvider = async (): Promise<EmailProvider> => {
  await waitFor(() => expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1))
  const request = vi.mocked(workspaceService.updateIntegration).mock.calls[0][0]
  return request.provider as EmailProvider
}

describe('Integrations — SendGrid API domain', () => {
  // The form item of the API domain field, inside the open drawer.
  const apiDomainItem = () =>
    screen.getByText('API Domain', { selector: 'label' }).closest('.ant-form-item') as HTMLElement

  it('saves the typed API domain with the integration', async () => {
    const { user } = await openEditDrawer(sendgridIntegration())

    await user.type(within(apiDomainItem()).getByRole('textbox'), 'sg.powerboxes.app')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect((await savedProvider()).sendgrid?.api_domain).toBe('sg.powerboxes.app')
  })

  it('shows the saved API domain in the edit drawer', async () => {
    await openEditDrawer(sendgridIntegration({ sendgrid: { api_domain: 'sg.example.com' } }))

    expect(within(apiDomainItem()).getByRole('textbox')).toHaveValue('sg.example.com')
  })

  it('sends no api_domain when none was set and nothing was typed', async () => {
    // The untouched field is undefined, which the request drops, so the server keeps
    // whatever it has — the drawer itself always echoes a stored domain back.
    const { user } = await openEditDrawer(sendgridIntegration())

    await user.click(screen.getByRole('button', { name: 'Save' }))

    const sendgrid = (await savedProvider()).sendgrid
    expect(sendgrid).toBeDefined()
    expect(sendgrid?.api_domain).toBeUndefined()
  })
})

describe('Integrations — throttle settings', () => {
  // The window size is the unit of the maximum, and the limits per destination belong to the
  // per-destination switch: values that belong together sit together.
  it('lists the maximum, then its window, then per destination with its limits, then spread', async () => {
    await openEditDrawer(sendgridIntegration())

    const labels = within(screen.getByTestId('throttle-settings'))
      .getAllByText(/./, { selector: 'label' })
      .map((label) => label.textContent)
    const order = [
      'Enable throttling',
      'Maximum emails per window',
      'Window size',
      'Per destination',
      'Spread randomly'
    ].map((label) => labels.indexOf(label))
    expect(order.every((index) => index >= 0)).toBe(true)
    expect([...order].sort((a, b) => a - b)).toEqual(order)

    // The per-destination limits are revealed right under their switch
    const perDestination = throttleItem('Per destination')
    const groupLimits = screen.getByTestId('throttle-group-limits')
    const spread = throttleItem('Spread randomly')
    expect(perDestination.compareDocumentPosition(groupLimits) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(groupLimits.compareDocumentPosition(spread) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('starts a new integration with throttling off and every other field locked', async () => {
    const user = userEvent.setup()
    renderIntegrations()
    await user.click(await screen.findByText('SendGrid'))
    await screen.findByText('Throttle settings')

    expect(throttleSwitch('Enable throttling')).toBeEnabled()
    expect(throttleSwitch('Enable throttling')).not.toBeChecked()
    expect(throttleSwitch('Per destination')).toBeDisabled()
    expect(limitInput()).toBeDisabled()
    expect(windowSelect()).toBeDisabled()
    expect(throttleSwitch('Spread randomly')).toBeDisabled()

    await user.click(throttleSwitch('Enable throttling'))

    await waitFor(() => expect(throttleSwitch('Per destination')).toBeEnabled())
    expect(limitInput()).toBeEnabled()
    expect(windowSelect()).toBeEnabled()
    expect(throttleSwitch('Spread randomly')).toBeEnabled()
    // Per destination is the recommended mode, so it is what a fresh form starts on.
    expect(throttleSwitch('Per destination')).toBeChecked()
  })

  it('explains per destination, spread randomly and the queue', async () => {
    await openEditDrawer(sendgridIntegration())

    expect(
      screen.getByText(/Each receiving provider \(Gmail, Microsoft, Yahoo, Apple, other\) gets a limit of its own inside the maximum above, which caps every destination combined\. Recommended for deliverability\./)
    ).toBeInTheDocument()
    expect(
      screen.getByText("Sends go out with random gaps instead of the whole window's quota at once.")
    ).toBeInTheDocument()
    expect(screen.getByText(/none are dropped/)).toBeInTheDocument()
  })

  it('offers the four window sizes and no other', async () => {
    const { user } = await openEditDrawer(sendgridIntegration())
    await user.click(throttleSwitch('Enable throttling'))
    await user.click(windowSelect())

    await waitFor(() =>
      expect(document.querySelectorAll('.ant-select-item-option-content').length).toBeGreaterThan(0)
    )
    expect(
      Array.from(document.querySelectorAll('.ant-select-item-option-content')).map(
        (option) => option.textContent
      )
    ).toEqual(['1 minute', '5 minutes', '15 minutes', '60 minutes'])
  })

  it('shows the saved throttle block in the edit drawer', async () => {
    await openEditDrawer(
      sendgridIntegration({
        throttle: {
          enabled: true,
          per_destination: false,
          max_per_window: 150,
          window_seconds: 900,
          spread_randomly: true
        }
      })
    )

    expect(throttleSwitch('Enable throttling')).toBeChecked()
    expect(throttleSwitch('Per destination')).not.toBeChecked()
    expect(limitInput()).toHaveValue('150')
    expect(within(throttleItem('Window size')).getByTitle('15 minutes')).toBeInTheDocument()
    expect(throttleSwitch('Spread randomly')).toBeChecked()
  })

  it('saves edited throttle fields with the integration, in the contract shape', async () => {
    const { user } = await openEditDrawer(
      sendgridIntegration({
        throttle: {
          enabled: true,
          per_destination: true,
          max_per_window: 100,
          window_seconds: 3600,
          spread_randomly: false
        }
      })
    )

    await user.clear(limitInput())
    await user.type(limitInput(), '250')
    await user.click(windowSelect())
    await user.click(await screen.findByText('5 minutes', { selector: '.ant-select-item-option-content' }))
    await user.click(throttleSwitch('Per destination'))
    await user.click(throttleSwitch('Spread randomly'))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    const provider = await savedProvider()
    expect(provider.throttle).toEqual({
      enabled: true,
      per_destination: false,
      max_per_window: 250,
      window_seconds: 300,
      spread_randomly: true
    })
    expect(provider.rate_limit_per_minute).toBe(20)
  })

  it('turns throttling on for an integration that had none', async () => {
    const { user } = await openEditDrawer(sendgridIntegration())

    await user.click(throttleSwitch('Enable throttling'))
    await user.type(limitInput(), '1200')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect((await savedProvider()).throttle).toEqual({
      enabled: true,
      per_destination: true,
      max_per_window: 1200,
      window_seconds: 3600,
      spread_randomly: false
    })
  })

  it('refuses to save throttling switched on without a limit', async () => {
    const { user } = await openEditDrawer(sendgridIntegration())

    await user.click(throttleSwitch('Enable throttling'))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(await screen.findByText('Enter a whole number of at least 1')).toBeInTheDocument()
    expect(workspaceService.updateIntegration).not.toHaveBeenCalled()
  })

  it('writes no throttle block for an integration that never had one', async () => {
    // Saving an unrelated change must not start writing a block into every integration.
    const { user } = await openEditDrawer(sendgridIntegration())

    await user.click(screen.getByRole('button', { name: 'Save' }))

    const provider = await savedProvider()
    expect('throttle' in provider).toBe(false)
  })

  it('keeps the numbers of a throttle that is switched off, so switching it back on has them', async () => {
    const { user } = await openEditDrawer(
      sendgridIntegration({
        throttle: {
          enabled: true,
          per_destination: true,
          max_per_window: 180,
          window_seconds: 900,
          spread_randomly: true
        }
      })
    )

    await user.click(throttleSwitch('Enable throttling'))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect((await savedProvider()).throttle).toEqual({
      enabled: false,
      per_destination: true,
      max_per_window: 180,
      window_seconds: 900,
      spread_randomly: true
    })
  })

  it('never sends the destination slowdowns back: the server owns them', async () => {
    // A slowdown set by the sync while the drawer was open would be overwritten by a stale copy.
    const { user } = await openEditDrawer(
      sendgridIntegration({ destination_slowdowns: [slowdown()] })
    )

    await user.click(screen.getByRole('button', { name: 'Save' }))

    const provider = await savedProvider()
    expect('destination_slowdowns' in provider).toBe(false)
  })

  it('says on the Rate limit field that throttling, below, applies on top', async () => {
    await openEditDrawer(sendgridIntegration())

    // The card behind the drawer carries the same sentence, so look inside the drawer only.
    expect(
      within(screen.getByRole('dialog')).getByText(
        'Throttling, below, applies on top of this limit.'
      )
    ).toBeInTheDocument()
  })
})

// The destination groups, in the order the form lists them, and what the inputs are called.
const GROUP_LABELS = ['Gmail', 'Microsoft', 'Yahoo', 'Apple', 'Other']
const groupInput = (label: string) => within(throttleItem(label)).getByRole('spinbutton')

const perDestinationThrottle = (patch: Partial<ThrottleSettings> = {}): ThrottleSettings => ({
  enabled: true,
  per_destination: true,
  max_per_window: 30,
  window_seconds: 300,
  spread_randomly: false,
  ...patch
})

describe('Integrations — limits per destination group', () => {
  it('offers an optional limit for each group while per destination is on', async () => {
    await openEditDrawer(sendgridIntegration({ throttle: perDestinationThrottle() }))

    for (const label of GROUP_LABELS) {
      expect(groupInput(label)).toBeEnabled()
      expect(groupInput(label)).toHaveValue('')
    }
    expect(
      screen.getByText('Optional. A destination left empty uses the maximum above.')
    ).toBeInTheDocument()
  })

  it('shows the maximum per window as the placeholder of every empty group', async () => {
    await openEditDrawer(sendgridIntegration({ throttle: perDestinationThrottle({ max_per_window: 45 }) }))

    for (const label of GROUP_LABELS) {
      expect(groupInput(label)).toHaveAttribute('placeholder', '45')
    }
  })

  it('follows the maximum as it is typed', async () => {
    const { user } = await openEditDrawer(sendgridIntegration({ throttle: perDestinationThrottle() }))

    await user.clear(limitInput())
    await user.type(limitInput(), '80')

    expect(groupInput('Gmail')).toHaveAttribute('placeholder', '80')
  })

  it('hides them while per destination is off, and shows them again when it is on', async () => {
    const { user } = await openEditDrawer(sendgridIntegration({ throttle: perDestinationThrottle() }))
    // Hidden by style and not unmounted: a field that is not mounted is not submitted, and the
    // numbers have to survive the switch (see the test below). The test environment does not
    // compute styles, so it is the style that is read.
    const block = () => screen.getByTestId('throttle-group-limits')
    expect(block().style.display).toBe('')

    await user.click(throttleSwitch('Per destination'))
    await waitFor(() => expect(block().style.display).toBe('none'))

    await user.click(throttleSwitch('Per destination'))
    await waitFor(() => expect(block().style.display).toBe(''))
  })

  it('locks them while throttling is off, like the other fields', async () => {
    await openEditDrawer(
      sendgridIntegration({ throttle: perDestinationThrottle({ enabled: false, group_limits: { gmail: 15 } }) })
    )

    for (const label of GROUP_LABELS) {
      expect(groupInput(label)).toBeDisabled()
    }
    expect(groupInput('Gmail')).toHaveValue('15')
  })

  it('shows the saved limits', async () => {
    await openEditDrawer(
      sendgridIntegration({
        throttle: perDestinationThrottle({
          group_limits: { gmail: 15, microsoft: 20, yahoo: 10, apple: 20, other: 50 }
        })
      })
    )

    expect(['Gmail', 'Microsoft', 'Yahoo', 'Apple', 'Other'].map((label) => groupInput(label).getAttribute('value'))).toEqual([
      '15',
      '20',
      '10',
      '20',
      '50'
    ])
  })

  it('saves the limits typed, in the contract shape, and leaves the empty groups out', async () => {
    const { user } = await openEditDrawer(sendgridIntegration({ throttle: perDestinationThrottle() }))

    await user.type(groupInput('Gmail'), '15')
    await user.type(groupInput('Other'), '50')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect((await savedProvider()).throttle).toEqual({
      enabled: true,
      per_destination: true,
      max_per_window: 30,
      window_seconds: 300,
      spread_randomly: false,
      group_limits: { gmail: 15, other: 50 }
    })
  })

  it('changes and clears a saved limit', async () => {
    const { user } = await openEditDrawer(
      sendgridIntegration({ throttle: perDestinationThrottle({ group_limits: { gmail: 15, yahoo: 10 } }) })
    )

    await user.clear(groupInput('Gmail'))
    await user.type(groupInput('Gmail'), '12')
    await user.clear(groupInput('Yahoo'))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect((await savedProvider()).throttle?.group_limits).toEqual({ gmail: 12 })
  })

  it('saves no group_limits for a block that has none', async () => {
    const { user } = await openEditDrawer(sendgridIntegration({ throttle: perDestinationThrottle() }))

    await user.click(screen.getByRole('button', { name: 'Save' }))

    const throttle = (await savedProvider()).throttle
    expect(throttle).toBeDefined()
    expect('group_limits' in (throttle as ThrottleSettings)).toBe(false)
  })

  it('does not show the previous integration\'s limits on the next one', async () => {
    const user = userEvent.setup()
    renderIntegrations({
      integrations: [
        sendgridIntegration({ throttle: perDestinationThrottle({ group_limits: { gmail: 15 } }) }),
        { ...sendgridIntegration({ throttle: perDestinationThrottle() }), id: 'int_sendgrid_2', name: 'Second' }
      ]
    })

    await user.click(await screen.findByRole('button', { name: 'Edit Cold sends' }))
    await screen.findByText('Throttle settings')
    expect(groupInput('Gmail')).toHaveValue('15')
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByText('Throttle settings')).not.toBeInTheDocument())

    await user.click(screen.getByRole('button', { name: 'Edit Second' }))
    await screen.findByText('Throttle settings')
    expect(groupInput('Gmail')).toHaveValue('')
  })

  it('keeps the limits when per destination is switched off and saved, for when it is switched back on', async () => {
    const { user } = await openEditDrawer(
      sendgridIntegration({ throttle: perDestinationThrottle({ group_limits: { gmail: 15 } }) })
    )

    await user.click(throttleSwitch('Per destination'))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    const throttle = (await savedProvider()).throttle
    expect(throttle?.per_destination).toBe(false)
    expect(throttle?.group_limits).toEqual({ gmail: 15 })
  })

  it('raises a limit typed below one to one, as the maximum per window is', async () => {
    const { user } = await openEditDrawer(sendgridIntegration({ throttle: perDestinationThrottle() }))

    await user.type(groupInput('Gmail'), '0')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect((await savedProvider()).throttle?.group_limits).toEqual({ gmail: 1 })
  })
})

// The listing's Throttle column: the maximum, its window, whether the limit is per
// destination or in total, and the groups' own limits behind a tooltip.
describe('Integrations — throttle on the row', () => {
  it('summarises an enabled throttle with its window and its reach', async () => {
    renderIntegrations({
      integrations: [
        sendgridIntegration({
          throttle: {
            enabled: true,
            per_destination: true,
            max_per_window: 200,
            window_seconds: 300,
            spread_randomly: true
          }
        })
      ]
    })

    expect(await screen.findByText('200 / 5 min')).toBeInTheDocument()
    expect(screen.getByText('per destination')).toBeInTheDocument()
  })

  it('lists the limits of the groups that have one of their own, behind the cell', async () => {
    renderIntegrations({
      integrations: [
        sendgridIntegration({
          throttle: perDestinationThrottle({ max_per_window: 200, group_limits: { gmail: 15, other: 50 } })
        })
      ]
    })

    fireEvent.mouseEnter(await screen.findByText('200 / 5 min'))
    expect(await screen.findByText('Gmail 15, Other 50')).toBeInTheDocument()
  })

  it('lists every group when each has a limit', async () => {
    renderIntegrations({
      integrations: [
        sendgridIntegration({
          throttle: perDestinationThrottle({
            max_per_window: 200,
            group_limits: { gmail: 15, microsoft: 20, yahoo: 10, apple: 20, other: 50 }
          })
        })
      ]
    })

    fireEvent.mouseEnter(await screen.findByText('200 / 5 min'))
    expect(
      await screen.findByText('Gmail 15, Microsoft 20, Yahoo 10, Apple 20, Other 50')
    ).toBeInTheDocument()
  })

  it('says in total, and lists no group limits, with the throttle in total', async () => {
    renderIntegrations({
      integrations: [
        sendgridIntegration({
          throttle: perDestinationThrottle({ max_per_window: 200, per_destination: false, group_limits: { gmail: 15 } })
        })
      ]
    })

    expect(await screen.findByText('200 / 5 min')).toBeInTheDocument()
    expect(screen.getByText('in total')).toBeInTheDocument()
    fireEvent.mouseEnter(screen.getByText('200 / 5 min'))
    await waitFor(() => expect(screen.queryByText(/Gmail 15/)).not.toBeInTheDocument())
  })

  it('says Off when the throttle is off', async () => {
    renderIntegrations({
      integrations: [
        sendgridIntegration({
          throttle: {
            enabled: false,
            per_destination: true,
            max_per_window: 200,
            window_seconds: 300,
            spread_randomly: false
          }
        })
      ]
    })

    expect(await screen.findByText('Off')).toBeInTheDocument()
    expect(screen.queryByText('200 / 5 min')).not.toBeInTheDocument()
  })
})

// The slowdowns live in the integration's drawer now, under its form; the row's Active
// slowdowns column is the one-line version. The drawer is where they are cleared.
describe('Integrations — active slowdowns', () => {
  const drawer = () => document.querySelector('.ant-drawer') as HTMLElement

  it('lists the group, the percentage, the end time and the reason', async () => {
    const until = inAnHour()
    await openEditDrawer(
      sendgridIntegration({
        destination_slowdowns: [slowdown({ group: 'gmail', factor: 0.25, until })]
      })
    )

    const row = await within(drawer()).findByTestId('slowdown-gmail')
    expect(within(row).getByText('Gmail')).toBeInTheDocument()
    expect(row).toHaveTextContent(`25% of the normal limit, until ${dayjs(until).format('YYYY-MM-DD HH:mm')}`)
    expect(within(row).getByText('UniOne reported throttling')).toBeInTheDocument()
  })

  it('shows only the slowdowns that are still running', async () => {
    await openEditDrawer(
      sendgridIntegration({
        destination_slowdowns: [
          slowdown({ group: 'gmail' }),
          slowdown({ group: 'yahoo', until: anHourAgo() }),
          slowdown({ group: 'apple', factor: 0.5 })
        ]
      })
    )

    expect(await within(drawer()).findByTestId('slowdown-gmail')).toBeInTheDocument()
    expect(within(drawer()).getByTestId('slowdown-apple')).toHaveTextContent('50% of the normal limit')
    expect(within(drawer()).queryByTestId('slowdown-yahoo')).not.toBeInTheDocument()
  })

  it('hides the section when there are none, or only expired ones', async () => {
    await openEditDrawer(
      sendgridIntegration({ destination_slowdowns: [slowdown({ until: anHourAgo() })] })
    )

    await within(drawer()).findByText('Throttle settings')
    expect(within(drawer()).queryByText('Active slowdowns')).not.toBeInTheDocument()
    expect(within(drawer()).queryByTestId('destination-slowdowns')).not.toBeInTheDocument()
  })

  it('hides the section for an integration without a slowdowns field at all', async () => {
    await openEditDrawer(sendgridIntegration())

    await within(drawer()).findByText('Throttle settings')
    expect(within(drawer()).queryByText('Active slowdowns')).not.toBeInTheDocument()
  })

  it('clears one group through the API and refreshes the workspace', async () => {
    const withBoth = sendgridIntegration({
      destination_slowdowns: [slowdown({ group: 'gmail' }), slowdown({ group: 'yahoo' })]
    })
    const afterClear = sendgridIntegration({ destination_slowdowns: [slowdown({ group: 'yahoo' })] })
    vi.mocked(workspaceService.clearDestinationSlowdown).mockResolvedValue({
      success: true,
      slowdowns: [slowdown({ group: 'yahoo' })]
    })
    vi.mocked(workspaceService.get).mockResolvedValue({
      workspace: makeWorkspace([afterClear])
    } as unknown as Awaited<ReturnType<typeof workspaceService.get>>)
    const { user, onSave } = await openEditDrawer(withBoth)

    await user.click(await within(drawer()).findByRole('button', { name: 'Clear Gmail slowdown' }))
    // The Popconfirm's buttons live in a portal of their own, outside the drawer.
    await user.click(await screen.findByRole('button', { name: 'Clear' }))

    await waitFor(() =>
      expect(workspaceService.clearDestinationSlowdown).toHaveBeenCalledWith({
        workspace_id: 'ws1',
        integration_id: 'int_sendgrid_1',
        group: 'gmail'
      })
    )
    expect(workspaceService.clearDestinationSlowdown).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(workspaceService.get).toHaveBeenCalledWith('ws1'))
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    // The refreshed workspace is what the drawer now shows.
    await waitFor(() =>
      expect(within(drawer()).queryByTestId('slowdown-gmail')).not.toBeInTheDocument()
    )
    expect(within(drawer()).getByTestId('slowdown-yahoo')).toBeInTheDocument()
  })

  // Clear lifts a protection in one click otherwise, while every other consequential action
  // of the console (activate, delete, re-enable) asks first.
  it('asks before clearing a slowdown, naming the group and what happens', async () => {
    const { user } = await openEditDrawer(
      sendgridIntegration({ destination_slowdowns: [slowdown()] })
    )

    await user.click(await within(drawer()).findByRole('button', { name: 'Clear Gmail slowdown' }))

    expect(await screen.findByText('Clear the Gmail slowdown?')).toBeInTheDocument()
    expect(screen.getByText('Sending to Gmail returns to its normal limit now.')).toBeInTheDocument()
    expect(workspaceService.clearDestinationSlowdown).not.toHaveBeenCalled()
  })

  it('clears nothing when the confirmation is cancelled', async () => {
    const { user } = await openEditDrawer(
      sendgridIntegration({ destination_slowdowns: [slowdown()] })
    )

    await user.click(await within(drawer()).findByRole('button', { name: 'Clear Gmail slowdown' }))
    // The Popconfirm's Cancel, not the drawer footer's: it is the small one.
    const popconfirmCancel = await screen.findAllByRole('button', { name: 'Cancel' }).then(
      (buttons) => buttons.find((button) => button.classList.contains('ant-btn-sm')) as HTMLElement
    )
    await user.click(popconfirmCancel)

    expect(workspaceService.clearDestinationSlowdown).not.toHaveBeenCalled()
    expect(within(drawer()).getByTestId('slowdown-gmail')).toBeInTheDocument()
  })

  it('keeps the slowdown on screen and does not refresh when the clear fails', async () => {
    vi.mocked(workspaceService.clearDestinationSlowdown).mockRejectedValue(new Error('forbidden'))
    // The component reports through antd's static `message`, which renders outside this tree.
    const showError = vi.spyOn(message, 'error').mockImplementation(() => vi.fn() as never)
    const { user, onSave } = await openEditDrawer(
      sendgridIntegration({ destination_slowdowns: [slowdown()] })
    )

    await user.click(await within(drawer()).findByRole('button', { name: 'Clear Gmail slowdown' }))
    // The Popconfirm's buttons live in a portal of their own, outside the drawer.
    await user.click(await screen.findByRole('button', { name: 'Clear' }))

    await waitFor(() => expect(workspaceService.clearDestinationSlowdown).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(showError).toHaveBeenCalledWith('forbidden'))
    showError.mockRestore()
    expect(workspaceService.get).not.toHaveBeenCalled()
    expect(onSave).not.toHaveBeenCalled()
    expect(within(drawer()).getByTestId('slowdown-gmail')).toBeInTheDocument()
    // The button is usable again, not stuck on its loading state.
    await waitFor(() =>
      expect(within(drawer()).getByRole('button', { name: 'Clear Gmail slowdown' })).toBeEnabled()
    )
  })

  it('shows a member the slowdowns without a Clear button', async () => {
    // A member opens the same drawer through the row's details button, fields disabled.
    const user = userEvent.setup()
    renderIntegrations({
      integrations: [sendgridIntegration({ destination_slowdowns: [slowdown()] })],
      isOwner: false
    })

    await user.click(await screen.findByRole('button', { name: 'Details of Cold sends' }))
    expect(await within(drawer()).findByTestId('slowdown-gmail')).toBeInTheDocument()
    expect(within(drawer()).queryByRole('button', { name: /^Clear/ })).not.toBeInTheDocument()
  })
})

describe('Integrations — route and purpose of a sender', () => {
  const twoSenders = () =>
    sendgridIntegration({
      senders: [
        {
          id: 'sender_1',
          email: 'promo@example.com',
          name: 'Promo',
          is_default: true,
          route: 'UniOne EU1',
          purpose: 'Official domain'
        },
        { id: 'sender_2', email: 'old@example.com', name: 'Old', is_default: false }
      ]
    })

  const drawer = () => document.querySelector('.ant-drawer') as HTMLElement
  // The sender form is the antd modal; role and name cannot pick it out, because the test setup
  // gives every dialog the same id for its title.
  const senderModal = () => document.querySelector('.ant-modal') as HTMLElement

  // The pencil of the drawer's sender row with this address.
  const editSenderButton = (email: string) =>
    (within(drawer()).getByText(email).closest('tr') as HTMLElement)
      .querySelector('[data-icon="pen-to-square"]')
      ?.closest('button') as HTMLElement

  const openSender = async (
    user: ReturnType<typeof userEvent.setup>,
    email: string
  ): Promise<HTMLElement> => {
    await user.click(editSenderButton(email))
    await screen.findByText('Edit Sender')
    return senderModal()
  }

  const saveSender = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.click(within(senderModal()).getByRole('button', { name: 'Save' }))
  }

  it('asks for both in the sender form, with a line of help each', async () => {
    const { user } = await openEditDrawer(twoSenders())

    const modal = within(await openSender(user, 'promo@example.com'))

    expect(modal.getByLabelText('Leaves through')).toHaveValue('UniOne EU1')
    expect(modal.getByLabelText('Used for')).toHaveValue('Official domain')
    expect(modal.getByText('Free text, e.g. Postal, mail-dispatch.org')).toBeInTheDocument()
    expect(modal.getByText('What this sender is for')).toBeInTheDocument()
    expect(modal.getByLabelText('Leaves through')).toHaveAttribute('maxlength', '200')
    expect(modal.getByLabelText('Used for')).toHaveAttribute('maxlength', '200')
  })

  it('does not carry the texts of one sender into the form of the next', async () => {
    const { user } = await openEditDrawer(twoSenders())

    await openSender(user, 'promo@example.com')
    await user.click(within(senderModal()).getByRole('button', { name: 'Cancel' }))
    const modal = within(await openSender(user, 'old@example.com'))

    expect(modal.getByLabelText('Leaves through')).toHaveValue('')
    expect(modal.getByLabelText('Used for')).toHaveValue('')
  })

  it('saves what was typed with the integration, trimmed', async () => {
    const { user } = await openEditDrawer(twoSenders())

    const modal = within(await openSender(user, 'old@example.com'))
    await user.type(modal.getByLabelText('Leaves through'), '  Postal, mail-dispatch.org ')
    await user.type(modal.getByLabelText('Used for'), 'Archive players')
    await saveSender(user)
    await user.click(within(drawer()).getByRole('button', { name: 'Save' }))

    const senders = (await savedProvider()).senders
    expect(senders).toEqual([
      {
        id: 'sender_1',
        email: 'promo@example.com',
        name: 'Promo',
        is_default: true,
        route: 'UniOne EU1',
        purpose: 'Official domain'
      },
      {
        id: 'sender_2',
        email: 'old@example.com',
        name: 'Old',
        is_default: false,
        route: 'Postal, mail-dispatch.org',
        purpose: 'Archive players'
      }
    ])
  })

  it('leaves both out of a sender that has none, so it saves as it did before', async () => {
    const { user } = await openEditDrawer(twoSenders())

    const modal = within(await openSender(user, 'old@example.com'))
    await user.type(modal.getByLabelText('Used for'), '   ')
    await saveSender(user)
    await user.click(within(drawer()).getByRole('button', { name: 'Save' }))

    const old = (await savedProvider()).senders.find((sender) => sender.id === 'sender_2')
    expect(old).toEqual({ id: 'sender_2', email: 'old@example.com', name: 'Old', is_default: false })
    expect(Object.keys(old ?? {})).not.toContain('route')
    expect(Object.keys(old ?? {})).not.toContain('purpose')
  })

  it('clears a text that was emptied', async () => {
    const { user } = await openEditDrawer(twoSenders())

    const modal = within(await openSender(user, 'promo@example.com'))
    await user.clear(modal.getByLabelText('Leaves through'))
    await saveSender(user)
    await user.click(within(drawer()).getByRole('button', { name: 'Save' }))

    const promo = (await savedProvider()).senders.find((sender) => sender.id === 'sender_1')
    expect(promo).toEqual({
      id: 'sender_1',
      email: 'promo@example.com',
      name: 'Promo',
      is_default: true,
      purpose: 'Official domain'
    })
  })

  it('keeps the actions of the edit drawer: default, edit and delete', async () => {
    await openEditDrawer(twoSenders())

    const rowOf = (email: string) =>
      within(editSenderButton(email).closest('tr') as HTMLElement)
    // A sender that is not the default can be made it, edited and deleted.
    expect(rowOf('old@example.com').getAllByRole('button')).toHaveLength(3)
    // The default sender is edited or deleted; it carries the Default badge instead of the button.
    expect(rowOf('promo@example.com').getAllByRole('button')).toHaveLength(2)
    expect(rowOf('promo@example.com').getByText('Default')).toBeInTheDocument()
  })
})

// A new email integration starts from the rate limit and throttle the owners set under Settings,
// Sending rules, and what the form shows is what is saved.
describe('Integrations — a new email integration starts from the sending rules', () => {
  const rateLimit = () =>
    within(throttleItem('Rate limit for marketing emails (emails per minute)')).getByRole('spinbutton')

  const sendingRules = (): GetSendingRulesResponse['sending_rules'] =>
    ({
      default_integration_throttle: {
        rate_limit_per_minute: 10,
        throttle: {
          enabled: true,
          per_destination: true,
          max_per_window: 80,
          window_seconds: 900,
          spread_randomly: true,
          group_limits: { gmail: 12, yahoo: 8 }
        }
      }
    }) as GetSendingRulesResponse['sending_rules']

  // Opens the drawer that adds a SendGrid integration, from the empty-state catalogue.
  const openAddDrawer = async () => {
    const user = userEvent.setup()
    renderIntegrations()
    await user.click(await screen.findByText('SendGrid'))
    await screen.findByText('Throttle settings')
    return user
  }

  // A SendGrid integration needs a key and a sender before it can be saved.
  const fillAndSave = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.type(screen.getByLabelText('API Key'), 'SG.testkey')
    await user.click(screen.getByRole('button', { name: 'Add Sender' }))
    await user.type(await screen.findByPlaceholderText('sender@example.com'), 'hello@example.com')
    await user.type(screen.getByPlaceholderText('Sender Name'), 'Acme')
    const modal = screen.getByPlaceholderText('Sender Name').closest('.ant-modal') as HTMLElement
    await user.click(within(modal).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(screen.getByText('hello@example.com')).toBeInTheDocument())
    const footer = document.querySelector('.ant-drawer-footer') as HTMLElement
    await user.click(within(footer).getByRole('button', { name: 'Save' }))
  }

  const createdProvider = async (): Promise<EmailProvider> => {
    await waitFor(() => expect(workspaceService.createIntegration).toHaveBeenCalledTimes(1))
    return vi.mocked(workspaceService.createIntegration).mock.calls[0][0].provider as EmailProvider
  }

  beforeEach(() => {
    vi.mocked(workspaceService.getSendingRules).mockReset()
    vi.mocked(workspaceService.createIntegration).mockReset()
    vi.mocked(workspaceService.createIntegration).mockResolvedValue({ integration_id: 'new' })
    vi.mocked(workspaceService.get).mockResolvedValue({ workspace: makeWorkspace([]) })
  })

  it('opens with the rate limit and throttle of the rules', async () => {
    vi.mocked(workspaceService.getSendingRules).mockResolvedValue({
      sending_rules: sendingRules(),
      defaults: sendingRules()
    })

    await openAddDrawer()

    await waitFor(() => expect(rateLimit()).toHaveValue('10'))
    expect(workspaceService.getSendingRules).toHaveBeenCalledWith('ws1')
    expect(throttleSwitch('Enable throttling')).toBeChecked()
    expect(limitInput()).toHaveValue('80')
    expect(within(throttleItem('Gmail')).getByRole('spinbutton')).toHaveValue('12')
    expect(within(throttleItem('Microsoft')).getByRole('spinbutton')).toHaveValue('')
    expect(throttleSwitch('Spread randomly')).toBeChecked()
  })

  it('saves the integration with the throttle it was shown with', async () => {
    vi.mocked(workspaceService.getSendingRules).mockResolvedValue({
      sending_rules: sendingRules(),
      defaults: sendingRules()
    })
    const user = await openAddDrawer()
    await waitFor(() => expect(rateLimit()).toHaveValue('10'))

    await fillAndSave(user)

    const provider = await createdProvider()
    expect(provider.rate_limit_per_minute).toBe(10)
    expect(provider.throttle).toEqual({
      enabled: true,
      per_destination: true,
      max_per_window: 80,
      window_seconds: 900,
      spread_randomly: true,
      group_limits: { gmail: 12, yahoo: 8 }
    })
  })

  it('keeps its own starting values when the rules cannot be read', async () => {
    vi.mocked(workspaceService.getSendingRules).mockRejectedValue(new Error('403'))

    await openAddDrawer()

    await waitFor(() => expect(workspaceService.getSendingRules).toHaveBeenCalled())
    expect(rateLimit()).toHaveValue('25')
    expect(throttleSwitch('Enable throttling')).not.toBeChecked()
  })

  it('does not overwrite what the owner typed while the rules were loading', async () => {
    let answer: (value: GetSendingRulesResponse) => void = () => {}
    vi.mocked(workspaceService.getSendingRules).mockReturnValue(
      new Promise<GetSendingRulesResponse>((resolve) => {
        answer = resolve
      })
    )
    const user = await openAddDrawer()

    await user.clear(rateLimit())
    await user.type(rateLimit(), '40')
    answer({ sending_rules: sendingRules(), defaults: sendingRules() })
    await waitFor(() => expect(workspaceService.getSendingRules).toHaveBeenCalled())

    expect(rateLimit()).toHaveValue('40')
    expect(throttleSwitch('Enable throttling')).not.toBeChecked()
  })

  it('saves a throttle left off with no block: a rate limit is named, so the integration stays unthrottled', async () => {
    vi.mocked(workspaceService.getSendingRules).mockRejectedValue(new Error('403'))
    const user = await openAddDrawer()

    await fillAndSave(user)

    const provider = await createdProvider()
    expect(provider.rate_limit_per_minute).toBe(25)
    // The server fills a pace in only for a request that names none; this one names a rate.
    expect('throttle' in provider).toBe(false)
  })

  it('fills the rules in although the owner started on the name before they arrived', async () => {
    let answer: (value: GetSendingRulesResponse) => void = () => {}
    vi.mocked(workspaceService.getSendingRules).mockReturnValue(
      new Promise<GetSendingRulesResponse>((resolve) => {
        answer = resolve
      })
    )
    const user = await openAddDrawer()

    // Fields that are not the pace do not stop the pace being filled in.
    const nameInput = screen.getByPlaceholderText('Enter a name for this integration')
    await user.clear(nameInput)
    await user.type(nameInput, 'Marketing')
    answer({ sending_rules: sendingRules(), defaults: sendingRules() })

    await waitFor(() => expect(rateLimit()).toHaveValue('10'))
    expect(throttleSwitch('Enable throttling')).toBeChecked()
    expect(screen.getByPlaceholderText('Enter a name for this integration')).toHaveValue('Marketing')
  })

  it('leaves the pace alone when the owner touched the throttle before the rules arrived', async () => {
    let answer: (value: GetSendingRulesResponse) => void = () => {}
    vi.mocked(workspaceService.getSendingRules).mockReturnValue(
      new Promise<GetSendingRulesResponse>((resolve) => {
        answer = resolve
      })
    )
    const user = await openAddDrawer()

    await user.click(throttleSwitch('Enable throttling'))
    answer({ sending_rules: sendingRules(), defaults: sendingRules() })
    await waitFor(() => expect(workspaceService.getSendingRules).toHaveBeenCalled())
    await new Promise((resolve) => setTimeout(resolve, 50))

    expect(rateLimit()).toHaveValue('25')
    expect(throttleSwitch('Enable throttling')).toBeChecked()
    expect(limitInput()).toHaveValue('')
  })

})

const emailValidationIntegration = {
  id: 'int_ev_1',
  name: 'Probe',
  type: 'email_validation',
  email_validation_settings: {
    provider: 'reacher',
    endpoint_url: 'https://validator-api.example.com',
    access_client_id: 'cf-client-1',
    enabled: true,
    pace_per_minute: 6,
    mail_lane_per_minute: 2,
    daily_cap: 0,
    unknown_retry_minutes: 60
  },
  credential_hints: { 'email_validation.access_client_secret': 'wxyz' },
  created_at: '2026-08-01T10:00:00Z',
  updated_at: '2026-08-01T10:00:00Z'
} as unknown as Integration

describe('Integrations — email validation', () => {
  // The probe is the second tab; the empty-state catalogue and the Add Integration dropdown
  // are the only ways in from the first.
  const openValidationTab = async (user: ReturnType<typeof userEvent.setup>) => {
    await openTab(user, /Email validation/)
  }

  it('offers email validation in the empty-state catalogue', async () => {
    renderIntegrations()

    expect(await screen.findByText('Email validation')).toBeInTheDocument()
  })

  it('offers it in the Add Integration dropdown while the workspace has none', async () => {
    const user = userEvent.setup()
    renderIntegrations({ integrations: [zapierIntegration] })

    await user.click(screen.getByRole('button', { name: /Add Integration/ }))

    expect(await screen.findByRole('menuitem', { name: /Email validation/ })).toBeInTheDocument()
  })

  it('leaves it out of the Add Integration dropdown once the workspace has one', async () => {
    // One probe a workspace: the server refuses a second, so the console does not offer it.
    const user = userEvent.setup()
    renderIntegrations({ integrations: [emailValidationIntegration, zapierIntegration] })

    await user.click(screen.getByRole('button', { name: /Add Integration/ }))

    expect(await screen.findByRole('menuitem', { name: /Zapier/ })).toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: /Email validation/ })).not.toBeInTheDocument()
  })

  it('renders the row with the endpoint host, the switch, the checks a minute and the cap', async () => {
    const user = userEvent.setup()
    renderIntegrations({ integrations: [emailValidationIntegration] })

    await openValidationTab(user)
    expect(await screen.findByText('Probe')).toBeInTheDocument()
    expect(screen.getByText('validator-api.example.com')).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: 'Switch Probe' })).toBeChecked()
    const row = screen.getByText('Probe').closest('tr') as HTMLElement
    expect(within(row).getByText('2')).toBeInTheDocument()
    expect(within(row).queryByText('6')).not.toBeInTheDocument()
    expect(within(row).getByText('No daily cap')).toBeInTheDocument()
    expect(within(row).getByText('Configured')).toBeInTheDocument()
  })

  it('shows a switched-off probe as off', async () => {
    const disabled = {
      ...emailValidationIntegration,
      email_validation_settings: {
        ...emailValidationIntegration.email_validation_settings,
        enabled: false
      }
    } as Integration
    const user = userEvent.setup()
    renderIntegrations({ integrations: [disabled] })

    await openValidationTab(user)
    expect(await screen.findByText('Probe')).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: 'Switch Probe' })).not.toBeChecked()
  })

  it('renders the row when the record carries no settings, saying so in words', async () => {
    // Reachable: a rollback or a hand-written record. Reading the settings off it unguarded
    // would take the whole screen down.
    const settingsless = { ...emailValidationIntegration, email_validation_settings: undefined }
    const user = userEvent.setup()
    renderIntegrations({ integrations: [settingsless as unknown as Integration] })

    await openValidationTab(user)
    expect(await screen.findByText('Probe')).toBeInTheDocument()
    expect(screen.getByText('No endpoint')).toBeInTheDocument()
    expect(screen.getByText('Not tested yet')).toBeInTheDocument()
  })

  it('shows a member the row with no pen and a disabled test', async () => {
    const user = userEvent.setup()
    renderIntegrations({
      integrations: [emailValidationIntegration],
      isOwner: false
    })

    await openValidationTab(user)
    expect(await screen.findByText('validator-api.example.com')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Edit Probe' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Test connection for Probe' })).toBeDisabled()
  })

  it('creates the integration from the empty-state catalogue and refreshes the workspace', async () => {
    const user = userEvent.setup()
    vi.mocked(workspaceService.createIntegration).mockResolvedValue({ integration_id: 'int_new' })
    const { onSave } = renderIntegrations()

    await user.click(await screen.findByText('Email validation'))
    await user.type(await screen.findByLabelText('Endpoint URL'), 'https://validator-api.example.com')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() =>
      expect(workspaceService.createIntegration).toHaveBeenCalledWith({
        workspace_id: 'ws1',
        name: 'Email validation',
        type: 'email_validation',
        email_validation_settings: {
          endpoint_url: 'https://validator-api.example.com',
          enabled: true,
          pace_per_minute: 4,
          daily_cap: 5000,
          unknown_retry_minutes: 30,
          typo_suggestions: true,
          disposable_check: true
        }
      })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(workspaceService.get).toHaveBeenCalledWith('ws1')
  })

  it('updates the integration from its row, with no secret when none was typed', async () => {
    const user = userEvent.setup()
    vi.mocked(workspaceService.updateIntegration).mockResolvedValue({ status: 'success' })
    renderIntegrations({ integrations: [emailValidationIntegration] })

    await openValidationTab(user)
    await user.click(await screen.findByRole('button', { name: 'Edit Probe' }))
    await waitFor(() =>
      expect(screen.getByLabelText('Endpoint URL')).toHaveValue('https://validator-api.example.com')
    )
    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1))
    const request = vi.mocked(workspaceService.updateIntegration).mock.calls[0][0]
    expect(request).toMatchObject({ workspace_id: 'ws1', integration_id: 'int_ev_1', name: 'Probe' })
    expect(request.email_validation_settings).toMatchObject({
      endpoint_url: 'https://validator-api.example.com',
      access_client_id: 'cf-client-1',
      pace_per_minute: 6
    })
    expect(request.email_validation_settings).not.toHaveProperty('access_client_secret')
  })
})

describe('Integrations: who may do what in the drawers', () => {
  const sending = {
    id: 'int_send',
    name: 'Cold sends',
    type: 'email',
    credential_hints: { 'sendgrid.api_key': 'a3f9' },
    email_provider: {
      kind: 'sendgrid',
      sendgrid: {},
      rate_limit_per_minute: 25,
      senders: [
        { id: 's1', email: 'one@example.com', name: 'One', is_default: true },
        { id: 's2', email: 'two@example.com', name: 'Two', is_default: false, route: 'Postal' }
      ]
    },
    created_at: '2026-08-01T10:00:00Z',
    updated_at: '2026-08-01T10:00:00Z'
  } as unknown as Integration
  const probe = {
    id: 'int_probe',
    name: 'Probe',
    type: 'email_validation',
    email_validation_settings: { endpoint_url: 'https://validator-api.example.com', enabled: true, daily_cap: 0 },
    created_at: '2026-08-01T10:00:00Z',
    updated_at: '2026-08-01T10:00:00Z'
  } as unknown as Integration
  const openDrawer = async (name: string) => {
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name }))
    await waitFor(() => expect(document.querySelector('.ant-drawer-open')).not.toBeNull())
    return { user, drawer: within(document.querySelector('.ant-drawer-open') as HTMLElement) }
  }

  it('gives a member nothing to write with, and no part of a key', async () => {
    renderIntegrations({ integrations: [sending], isOwner: false })
    const { drawer } = await openDrawer('Details of Cold sends')
    for (const name of ['Save', 'Test Integration', 'Delete', 'Default']) {
      expect(drawer.queryByRole('button', { name })).not.toBeInTheDocument()
    }
    expect(document.querySelector('.ant-drawer-open [data-icon="pen-to-square"]')).toBeNull()
    expect(document.querySelector('.ant-drawer-open [data-icon="trash-can"]')).toBeNull()
    expect(document.querySelector('[placeholder*="a3f9"]')).toBeNull()
  })

  it('gives an owner all of it, and shows how each sender leaves', async () => {
    renderIntegrations({ integrations: [sending] })
    const { drawer } = await openDrawer('Edit Cold sends')
    for (const name of ['Save', 'Test Integration', 'Delete', 'Default']) {
      expect(drawer.getByRole('button', { name })).toBeInTheDocument()
    }
    expect(document.querySelector('[placeholder*="a3f9"]')).not.toBeNull()
    expect(drawer.getByText(/Leaves through: Postal/)).toBeInTheDocument()
  })

  it('says in the drawer why an integration is switched off', async () => {
    renderIntegrations({
      integrations: [{ ...sending, enabled: false, disabled_reason: 'Provider refuses us' } as Integration]
    })
    const { drawer } = await openDrawer('Edit Cold sends')
    expect(drawer.getByText('Reason: Provider refuses us')).toBeInTheDocument()
    expect(drawer.getByRole('button', { name: 'Use for transactional' })).toBeDisabled()
  })

  it('deletes the validation integration from its drawer, which then closes', async () => {
    vi.mocked(workspaceService.deleteIntegration).mockResolvedValue({ status: 'success' } as never)
    vi.mocked(workspaceService.get).mockResolvedValue({ workspace: makeWorkspace([sending]) } as never)
    renderIntegrations({ integrations: [probe] })
    // The only integration is the probe, so the page opens on its tab.
    const { user, drawer } = await openDrawer('Edit Probe')
    await user.click(drawer.getByRole('button', { name: 'Delete' }))
    await user.click(await screen.findByRole('button', { name: 'Yes' }))
    await waitFor(() =>
      expect(workspaceService.deleteIntegration).toHaveBeenCalledWith({
        workspace_id: 'ws1',
        integration_id: 'int_probe'
      })
    )
    await waitFor(() => expect(document.querySelector('.ant-drawer-open')).toBeNull())
  })

  it('gives a member no part of the validation secret either', async () => {
    const withSecret = {
      ...probe,
      credential_hints: { 'email_validation.access_client_secret': 'wxyz' },
      email_validation_settings: { ...probe.email_validation_settings, access_client_id: 'id' }
    } as Integration
    renderIntegrations({ integrations: [withSecret], isOwner: false })
    await openDrawer('Details of Probe')
    expect(document.querySelector('[placeholder*="wxyz"]')).toBeNull()
  })

  it('names in the drawer what the provider does not report', async () => {
    vi.mocked(getWebhookStatus).mockResolvedValue({
      status: {
        email_provider_kind: 'sendgrid',
        is_registered: true,
        endpoints: [
          { webhook_id: 'w', url: 'https://x', event_type: 'delivered', active: true },
          { webhook_id: 'w', url: 'https://x', event_type: 'bounce', active: true }
        ]
      }
    })
    renderIntegrations({ integrations: [sending] })
    const { drawer } = await openDrawer('Edit Cold sends')
    expect(await drawer.findByTestId('webhooks-missing')).toHaveTextContent('complaint')
    expect(drawer.getByTestId('webhooks-missing')).not.toHaveTextContent('bounce')
  })
})
