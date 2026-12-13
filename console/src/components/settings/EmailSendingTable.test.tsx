import { describe, it, expect, vi, beforeEach } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { EmailSendingTable } from './EmailSendingTable'
import type { EmailProvider, Integration, Workspace } from '../../services/api/types'
import type { WorkspaceMember } from '../../services/api/workspace'
import { workspaceService, type IntegrationHealthEntry } from '../../services/api/workspace'
import { senderDomainService } from '../../services/api/senderDomains'
import type { SenderDomainView } from '../../services/api/senderDomains'
import {
  getWebhookStatus,
  registerWebhook,
  type WebhookRegistrationStatus
} from '../../services/api/webhook_registration'

i18n.loadAndActivate({ locale: 'en', messages: {} })

vi.mock('../../services/api/senderDomains', () => ({
  senderDomainService: {
    list: vi.fn(),
    update: vi.fn()
  }
}))
vi.mock('../../services/api/webhook_registration', () => ({
  getWebhookStatus: vi.fn(),
  registerWebhook: vi.fn()
}))
vi.mock('../../services/api/workspace', () => ({
  workspaceService: {
    // A server without the route, as it was before: the tests of the route name an answer.
    integrationHealth: vi.fn(async () => {
      const { ApiError } = await import('../../services/api/errors')
      throw new ApiError('Not found', 404)
    }),
    get: vi.fn(),
    setIntegrationEnabled: vi.fn()
  }
}))

// The held-state tooltip reads its dates on the workspace's clock, through the auth
// context's list of workspaces.
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: { timezone: 'UTC' } }] })
}))

// The workspace's members, so a switched-off row can name who switched it.
const members = [{ user_id: 'u-adrian', email: 'adrian@example.com', type: 'user' }] as WorkspaceMember[]

const emailIntegration = (patch: Partial<Integration> = {}, provider: Partial<EmailProvider> = {}): Integration =>
  ({
    id: 'int_send_1',
    name: 'Cold sends',
    type: 'email',
    email_provider: {
      kind: 'sendgrid',
      senders: [{ id: 'sender_1', email: 'hello@example.com', name: 'Acme', is_default: true }],
      rate_limit_per_minute: 25,
      ...provider
    },
    created_at: '2026-08-01T10:00:00Z',
    updated_at: '2026-08-01T10:00:00Z',
    ...patch
  }) as unknown as Integration

const makeWorkspace = (integrations: Integration[]): Workspace =>
  ({
    id: 'ws1',
    name: 'Acme',
    settings: {},
    integrations
  }) as unknown as Workspace

const domainView = (domain: string, patch: Partial<SenderDomainView> = {}): SenderDomainView =>
  ({
    domain,
    daily_cap: 480,
    state: 'active',
    has_record: true,
    updated_at: '2026-12-10T00:05:00Z',
    updated_by: 'migration',
    integrations: [{ integration_id: 'int_send_1', integration_name: 'Cold sends', sender_addresses: [] }],
    pools: [],
    last_24h: { sent: 312, delivered: 310, deferred: 1, bounced: 1 },
    ...patch
  }) as SenderDomainView

// A timezone fixed against the test runner's clock, so a "since" line reads the same
// whenever the suite runs.
const TIMEZONE = 'UTC'

/** A provider that reports both what the page cares for. */
const REGISTERED: WebhookRegistrationStatus = {
  email_provider_kind: 'sendgrid',
  is_registered: true,
  endpoints: [
    { webhook_id: 'w1', url: 'https://x', event_type: 'bounce', active: true },
    { webhook_id: 'w1', url: 'https://x', event_type: 'complaint', active: true }
  ]
}

/** What the server answers when nothing was cancelled. */
const noRelease = {
  released_waiting: 0,
  cancelled: 0,
  cancelled_self_excluded: 0,
  cancelled_disabled: 0,
  already_going_out: 0
}

interface RenderOptions {
  integrations?: Integration[]
  views?: SenderDomainView[]
  isOwner?: boolean
  narrow?: boolean
  /** The read of the sender domains fails instead of answering `views`. */
  readFails?: boolean
}

const setViewportNarrow = (narrow: boolean) => {
  vi.mocked(window.matchMedia).mockImplementation(
    (query: string) =>
      ({
        matches: narrow && query.includes('max-width'),
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn()
      }) as unknown as MediaQueryList
  )
}

const renderTable = ({
  integrations = [emailIntegration()],
  views = [domainView('example.com')],
  isOwner = true,
  narrow = false,
  readFails = false
}: RenderOptions = {}) => {
  if (readFails) {
    vi.mocked(senderDomainService.list).mockRejectedValue(new Error('boom'))
  } else {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: views })
  }
  setViewportNarrow(narrow)
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } }
  })
  const onSave = vi.fn()
  const onEdit = vi.fn()
  const onTest = vi.fn()
  const props = {
    workspace: makeWorkspace(integrations),
    members,
    isOwner,
    timezone: TIMEZONE,
    onSave,
    addButton: <button type="button">Add Integration</button>,
    onEdit,
    onTest,
    onSetDefault: vi.fn(),
    onDelete: vi.fn()
  }
  const utils = render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <App>
          <EmailSendingTable {...props} />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
  return { ...utils, onSave, onEdit, onTest, props }
}

beforeEach(() => {
  vi.clearAllMocks()
  setViewportNarrow(false)
  vi.mocked(getWebhookStatus).mockResolvedValue({
    status: REGISTERED
  })
  vi.mocked(workspaceService.get).mockResolvedValue({
    workspace: makeWorkspace([emailIntegration()])
  } as unknown as Awaited<ReturnType<typeof workspaceService.get>>)
})

describe('EmailSendingTable — the row', () => {
  it('shows the name, its purposes, the provider and the pace', async () => {
    renderTable({
      integrations: [
        emailIntegration(
          {},
          { rate_limit_per_minute: 40, senders: [{ id: 's1', email: 'news@example.com', name: 'Acme', is_default: true }] }
        )
      ]
    })

    expect(await screen.findByText('Cold sends')).toBeInTheDocument()
    expect(screen.getByText('SendGrid')).toBeInTheDocument()
    // No purpose is assigned: a word, not a blank.
    expect(screen.getAllByText('Not assigned').length).toBeGreaterThan(0)
    expect(screen.getByText('40')).toBeInTheDocument()
  })

  it('tags marketing and transactional from the workspace settings', async () => {
    const workspace = makeWorkspace([emailIntegration()])
    workspace.settings.marketing_email_provider_id = 'int_send_1'
    workspace.settings.transactional_email_provider_id = 'int_send_1'
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [domainView('example.com')] })
    setViewportNarrow(false)
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={queryClient}>
        <I18nProvider i18n={i18n}>
          <App>
            <EmailSendingTable
              workspace={workspace}
              members={members}
              isOwner={true}
              timezone={TIMEZONE}
              onSave={vi.fn()}
              onEdit={vi.fn()}
              onTest={vi.fn()}
              onSetDefault={vi.fn()}
              onDelete={vi.fn()}
            />
          </App>
        </I18nProvider>
      </QueryClientProvider>
    )

    expect(await screen.findByText('Marketing')).toBeInTheDocument()
    expect(screen.getByText('Transactional')).toBeInTheDocument()
    expect(screen.queryByText('Not assigned')).not.toBeInTheDocument()
  })

  it('says No senders for an integration whose provider has none', async () => {
    renderTable({
      integrations: [emailIntegration({}, { senders: [] })],
      views: []
    })

    expect(await screen.findAllByText('No senders')).not.toHaveLength(0)
  })

  it('adds up the sent of the last 24 hours against the cap in force', async () => {
    // Rate 25/min is 36,000 a day; the domain cap of 480 is the one in force.
    renderTable()

    expect(await screen.findByText('312 / 480')).toBeInTheDocument()
    expect(screen.getByText('domain cap')).toBeInTheDocument()
    expect(screen.getByText('480/day')).toBeInTheDocument()
  })

  it('shows the sent with held, not sending while every domain is held', async () => {
    renderTable({
      views: [
        domainView('example.com', { state: 'held_manual', state_reason: 'Provider refusing' })
      ]
    })

    expect(await screen.findByText('312 sent')).toBeInTheDocument()
    expect(screen.getByText('held, not sending')).toBeInTheDocument()
    expect(screen.getByText('0 now · held')).toBeInTheDocument()
    expect(screen.getByText('When released: 480/day')).toBeInTheDocument()
  })
})

describe('EmailSendingTable — the sender state', () => {
  it('says active with a green dot while every domain may send', async () => {
    renderTable()

    expect(await screen.findByText('active')).toBeInTheDocument()
  })

  it('shows the worst hold and who wrote it, for one domain', async () => {
    renderTable({
      views: [
        domainView('example.com', {
          state: 'held_manual',
          state_reason: 'Provider refusing mail',
          state_by: 'u-adrian',
          state_since: '2026-12-01T20:00:00Z'
        })
      ]
    })

    expect(await screen.findByText('held: manual')).toBeInTheDocument()
    expect(screen.getByText('by adrian · 1 Dec')).toBeInTheDocument()
  })

  it('counts the held domains of more than one, and says since when', async () => {
    renderTable({
      integrations: [
        emailIntegration(
          {},
          {
            senders: [
              { id: 's1', email: 'a@example.com', name: 'A', is_default: true },
              { id: 's2', email: 'b@shop.example', name: 'B', is_default: false }
            ]
          }
        )
      ],
      views: [
        domainView('example.com', { state: 'held_blocklist', state_since: '2026-12-01T20:00:00Z' }),
        domainView('shop.example')
      ]
    })

    expect(await screen.findByText('held: blocklist')).toBeInTheDocument()
    expect(screen.getByText('1 of 2 domains · since 1 Dec')).toBeInTheDocument()
  })

  it('says Sending normally when no domain of the senders has a record', async () => {
    renderTable({ views: [] })

    expect(await screen.findByText('Sending normally')).toBeInTheDocument()
  })

  it('shows a switched-off integration with who switched it and why', async () => {
    renderTable({
      integrations: [
        emailIntegration({
          enabled: false,
          disabled_reason: 'Too many bounces this week',
          disabled_at: '2026-12-01T20:00:00Z',
          disabled_by: 'u-adrian'
        })
      ]
    })

    expect(await screen.findByText('switched off')).toBeInTheDocument()
    expect(screen.getByText('by adrian · 1 Dec')).toBeInTheDocument()
    await userEvent.hover(screen.getByText('switched off'))
    expect(await screen.findByText('Too many bounces this week')).toBeInTheDocument()
    // The name is muted and the switch reads off.
    expect(screen.getByRole('switch', { name: 'Switch Cold sends' })).not.toBeChecked()
  })
})

describe('EmailSendingTable — health and slowdowns', () => {
  const answer = (entry: Partial<IntegrationHealthEntry>) =>
    vi.mocked(workspaceService.integrationHealth).mockResolvedValueOnce({
      since: '2026-12-01T14:00:00Z',
      integrations: {
        int_send_1: {
          last_sent_at: null,
          errors_last_hour: null,
          recipient_errors_last_hour: null,
          last_error: null,
          last_error_class: null,
          last_error_at: null,
          waiting: 0,
          ...entry
        }
      }
    })

  it('says OK with the last send, on the clock of the workspace', async () => {
    answer({ last_sent_at: '2026-12-01T14:36:00Z', errors_last_hour: 0 })
    renderTable()

    expect(await screen.findByText('OK')).toBeInTheDocument()
    expect(screen.getByText('last send 1 Dec 14:36')).toBeInTheDocument()
    expect(workspaceService.integrationHealth).toHaveBeenCalledTimes(1)
  })

  it('says that nothing was sent since the server started, and never OK', async () => {
    answer({})
    renderTable()

    expect(await screen.findByText('No sends since 1 Dec 14:00')).toBeInTheDocument()
    expect(screen.queryByText('OK')).not.toBeInTheDocument()
  })

  it('keeps bad addresses out of the errors', async () => {
    answer({ errors_last_hour: 0, recipient_errors_last_hour: 1 })
    renderTable()

    expect(await screen.findByText('No sends since 1 Dec 14:00')).toBeInTheDocument()
    expect(screen.getByText('1 bad address in 1 h')).toBeInTheDocument()
    expect(screen.getByTestId('email-sending-summary')).not.toHaveTextContent('with an error')
  })

  it('says in red that sends are failing, counts the row, and gives the words of the provider', async () => {
    answer({
      last_sent_at: '2026-12-01T14:36:00Z',
      errors_last_hour: 4,
      last_error: '401 Unauthorized',
      last_error_at: '2026-12-01T14:31:00Z'
    })
    renderTable()

    const cell = await screen.findByTestId('health-errors')
    expect(cell).toHaveTextContent('Sends are failing')
    expect(cell).toHaveTextContent('1 Dec 14:31 · 4 errors in 1 h')
    expect(screen.getByTestId('email-sending-summary')).toHaveTextContent('1 with an error')
    await userEvent.hover(cell)
    expect(await screen.findByText('401 Unauthorized')).toBeInTheDocument()
  })

  it('says Could not read when the sends could not be read', async () => {
    vi.mocked(workspaceService.integrationHealth).mockRejectedValueOnce(new Error('boom'))
    renderTable()

    expect(await screen.findByText('Could not read')).toBeInTheDocument()
    expect(screen.queryByText('Reports bounces')).not.toBeInTheDocument()
  })

  it('says the provider reports bounces once its webhooks are registered', async () => {
    renderTable()

    expect(await screen.findByText('Reports bounces')).toBeInTheDocument()
  })

  it('warns when the webhooks are not registered, and what that costs', async () => {
    vi.mocked(getWebhookStatus).mockResolvedValue({
      status: { email_provider_kind: 'sendgrid', is_registered: false, endpoints: [] }
    })
    renderTable()

    expect(await screen.findByText('Webhooks not registered')).toBeInTheDocument()
    expect(screen.getByText('Bounces and complaints are not reported')).toBeInTheDocument()
  })

  it('says Could not read when the status read fails', async () => {
    vi.mocked(getWebhookStatus).mockRejectedValue(new Error('boom'))
    renderTable()

    expect(await screen.findByText('Could not read')).toBeInTheDocument()
  })

  it('says Not reported by SMTP for an SMTP integration', async () => {
    renderTable({
      integrations: [emailIntegration({}, { kind: 'smtp' })]
    })

    expect(await screen.findByText('Not reported by SMTP')).toBeInTheDocument()
    expect(getWebhookStatus).not.toHaveBeenCalled()
  })

  it('says None with no slowdown in force, and counts the ones that are', async () => {
    const inAnHour = () => new Date(Date.now() + 60 * 60 * 1000).toISOString()
    renderTable({
      integrations: [
        emailIntegration({
          id: 'int_off',
          name: 'Quiet'
        }),
        emailIntegration(
          { id: 'int_slow', name: 'Slowed' },
          {
            destination_slowdowns: [
              { group: 'gmail', factor: 0.5, until: inAnHour(), reason: '421s' },
              { group: 'yahoo', factor: 0.25, until: inAnHour(), reason: '421s' }
            ]
          }
        )
      ],
      views: []
    })

    expect(await screen.findAllByText('None')).not.toHaveLength(0)
    const slowed = screen.getByText('Slowed').closest('tr') as HTMLElement
    await waitFor(() => expect(within(slowed).getByText(/Gmail 50%, Yahoo 25%/)).toBeInTheDocument())
    expect(within(slowed).getByText(/until (\d{1,2} \w{3} )?\d{2}:\d{2}/)).toBeInTheDocument()
  })
})

describe('EmailSendingTable — a shared domain', () => {
  it('says, behind the sent, that another integration sends from the domain too', async () => {
    renderTable({
      integrations: [
        emailIntegration(
          {},
          {
            senders: [
              { id: 's1', email: 'news@news.example.com', name: 'Acme', is_default: true }
            ]
          }
        )
      ],
      views: [
        domainView('news.example.com', {
          integrations: [
            { integration_id: 'int_send_1', integration_name: 'Cold sends', sender_addresses: [] },
            { integration_id: 'int_postal', integration_name: 'Postal', sender_addresses: [] }
          ]
        })
      ]
    })

    const sent = await screen.findByText('312 / 480')
    fireEvent.mouseEnter(sent)
    expect(
      await screen.findByText('news.example.com also sends from Postal; this counts both.')
    ).toBeInTheDocument()
  })

  it('says nothing of a domain only this integration sends from', async () => {
    renderTable()

    await screen.findByText('312 / 480')
    expect(screen.queryByText(/also sends from/)).not.toBeInTheDocument()
  })
})

describe('EmailSendingTable — the switch', () => {
  const switchOf = () => screen.getByRole('switch', { name: 'Switch Cold sends' })

  it('asks before switching off, and needs a reason', async () => {
    const user = userEvent.setup()
    renderTable()

    await user.click(switchOf())
    const modal = (await screen.findByTestId('switch-reason')).closest('.ant-modal') as HTMLElement
    expect(within(modal).getByLabelText("Reason (required, shown while it's off)")).toBeInTheDocument()
    expect(within(modal).getByText('Switch off Cold sends?')).toBeInTheDocument()
    expect(
      within(modal).getByText(/Nothing is sent through Cold sends until it is switched on again/)
    ).toBeInTheDocument()
    // Nothing is sent by the click itself, and the reason is required.
    expect(workspaceService.setIntegrationEnabled).not.toHaveBeenCalled()
    expect(within(modal).getByRole('button', { name: 'Switch off' })).toBeDisabled()
    await user.type(within(modal).getByTestId('switch-reason'), 'Provider is refusing mail')
    expect(within(modal).getByRole('button', { name: 'Switch off' })).toBeEnabled()
  })

  it('sends exactly the contract, refreshes and says how many wait', async () => {
    const user = userEvent.setup()
    vi.mocked(workspaceService.setIntegrationEnabled).mockResolvedValue({
      integration: emailIntegration({ enabled: false }),
      waiting: 120,
      release: noRelease
    })
    const { onSave } = renderTable()

    await user.click(switchOf())
    const modal = (await screen.findByTestId('switch-reason')).closest('.ant-modal') as HTMLElement
    await user.type(within(modal).getByTestId('switch-reason'), 'Provider is refusing mail')
    await user.click(within(modal).getByRole('button', { name: 'Switch off' }))

    await waitFor(() =>
      expect(workspaceService.setIntegrationEnabled).toHaveBeenCalledWith({
        workspace_id: 'ws1',
        integration_id: 'int_send_1',
        enabled: false,
        reason: 'Provider is refusing mail'
      })
    )
    await waitFor(() => expect(workspaceService.get).toHaveBeenCalledWith('ws1'))
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(await screen.findByText('Cold sends is off. 120 emails are waiting.')).toBeInTheDocument()
  })

  it('leaves the waiting sentence out when nothing waits', async () => {
    const user = userEvent.setup()
    vi.mocked(workspaceService.setIntegrationEnabled).mockResolvedValue({
      integration: emailIntegration({ enabled: false }),
      waiting: 0,
      release: noRelease
    })
    renderTable()

    await user.click(switchOf())
    const modal = (await screen.findByTestId('switch-reason')).closest('.ant-modal') as HTMLElement
    await user.type(within(modal).getByTestId('switch-reason'), 'x')
    await user.click(within(modal).getByRole('button', { name: 'Switch off' }))

    expect(await screen.findByText('Cold sends is off.')).toBeInTheDocument()
    expect(screen.queryByText(/waiting/)).not.toBeInTheDocument()
  })

  it('switches an off integration on, with a reason both ways', async () => {
    const user = userEvent.setup()
    vi.mocked(workspaceService.setIntegrationEnabled).mockResolvedValue({
      integration: emailIntegration(),
      waiting: 0,
      release: noRelease
    })
    renderTable({
      integrations: [emailIntegration({ enabled: false })]
    })

    await user.click(switchOf())
    const modal = (await screen.findByTestId('switch-reason')).closest('.ant-modal') as HTMLElement
    // The reason of switching on is shown nowhere afterwards, so the label promises nothing.
    expect(within(modal).getByLabelText('Reason (required)')).toBeInTheDocument()
    expect(within(modal).getByText('Switch on Cold sends?')).toBeInTheDocument()
    expect(
      within(modal).getByText(/Waiting emails start going out at once/)
    ).toBeInTheDocument()
    await user.type(within(modal).getByTestId('switch-reason'), 'Back up')
    await user.click(within(modal).getByRole('button', { name: 'Switch on' }))

    await waitFor(() =>
      expect(workspaceService.setIntegrationEnabled).toHaveBeenCalledWith({
        workspace_id: 'ws1',
        integration_id: 'int_send_1',
        enabled: true,
        reason: 'Back up'
      })
    )
  })

  it('leaves the switch as it was when the write fails', async () => {
    const user = userEvent.setup()
    vi.mocked(workspaceService.setIntegrationEnabled).mockRejectedValue(new Error('forbidden'))
    const { onSave } = renderTable()

    await user.click(switchOf())
    const modal = (await screen.findByTestId('switch-reason')).closest('.ant-modal') as HTMLElement
    await user.type(within(modal).getByTestId('switch-reason'), 'x')
    await user.click(within(modal).getByRole('button', { name: 'Switch off' }))

    await waitFor(() => expect(workspaceService.setIntegrationEnabled).toHaveBeenCalledTimes(1))
    // The row still reads the workspace, which was never refreshed.
    expect(workspaceService.get).not.toHaveBeenCalled()
    expect(onSave).not.toHaveBeenCalled()
    expect(await within(modal).findByText('forbidden')).toBeInTheDocument()
    expect(screen.queryByText(/Cold sends is off/)).not.toBeInTheDocument()
  })

  it('reads a missing enabled as on', async () => {
    renderTable({ integrations: [emailIntegration()] })

    expect(await screen.findByRole('switch', { name: 'Switch Cold sends' })).toBeChecked()
    // And the row counts it as switched on: no "switched off" in the summary.
    const summary = await screen.findByTestId('email-sending-summary')
    expect(summary).toHaveTextContent('1 integration')
    expect(summary).not.toHaveTextContent('switched off')
  })
})

describe('EmailSendingTable — members', () => {
  it('shows a member no actions but a details button, and a switch that does nothing', async () => {
    renderTable({ isOwner: false })

    expect(await screen.findByText('Cold sends')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Edit Cold sends' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'More for Cold sends' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Details of Cold sends' })).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: 'Switch Cold sends' })).toBeDisabled()
  })

  it('opens the same drawer for a member through the details button', async () => {
    const user = userEvent.setup()
    const { onEdit } = renderTable({ isOwner: false })

    await user.click(await screen.findByRole('button', { name: 'Details of Cold sends' }))
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({ id: 'int_send_1' }))
  })
})

describe('EmailSendingTable — actions of the "…" menu', () => {
  it('edits and tests through the buttons, and offers the rest behind the dots', async () => {
    const user = userEvent.setup()
    const { onEdit, onTest } = renderTable()

    await user.click(await screen.findByRole('button', { name: 'Edit Cold sends' }))
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({ id: 'int_send_1' }))

    await user.click(screen.getByRole('button', { name: 'More for Cold sends' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Test' }))
    expect(onTest).toHaveBeenCalledWith('int_send_1')
  })

  it('offers everything a sendgrid integration can be asked for, except what it already is', async () => {
    const user = userEvent.setup()
    renderTable()

    await user.click(await screen.findByRole('button', { name: 'More for Cold sends' }))
    const labels = await screen.findAllByRole('menuitem')
    expect(labels.map((item) => item.textContent)).toEqual([
      'Test',
      'Use for marketing',
      'Use for transactional',
      'Re-register webhooks',
      'Delete'
    ])
  })

  it('offers no Use for marketing to a kind that cannot serve marketing', async () => {
    const user = userEvent.setup()
    renderTable({
      integrations: [emailIntegration({ id: 'int_mj', name: 'Receipts' }, { kind: 'mailjet' })],
      views: []
    })

    await user.click(await screen.findByRole('button', { name: 'More for Receipts' }))
    const labels = (await screen.findAllByRole('menuitem')).map((item) => item.textContent)
    expect(labels).toContain('Use for transactional')
    expect(labels).not.toContain('Use for marketing')
  })

  it('offers no webhook registration to an SMTP integration', async () => {
    const user = userEvent.setup()
    renderTable({
      integrations: [emailIntegration({ id: 'int_smtp', name: 'Offers SMTP' }, { kind: 'smtp' })],
      views: []
    })

    await user.click(await screen.findByRole('button', { name: 'More for Offers SMTP' }))
    const labels = (await screen.findAllByRole('menuitem')).map((item) => item.textContent)
    expect(labels.some((label) => label?.includes('webhooks'))).toBe(false)
  })

  it('asks before deleting, with today’s words, and deletes nothing yet', async () => {
    const user = userEvent.setup()
    const { props } = renderTable()

    await user.click(await screen.findByRole('button', { name: 'More for Cold sends' }))
    await user.click(await screen.findByRole('menuitem', { name: 'Delete' }))
    expect(await screen.findAllByText('Delete this integration?')).not.toHaveLength(0)
    expect(screen.getByText('This action cannot be undone.')).toBeInTheDocument()
    expect(props.onDelete).not.toHaveBeenCalled()
  })
})

describe('EmailSendingTable — the listing itself', () => {
  it('counts the integrations, the held and the switched off above the table', async () => {
    renderTable({
      integrations: [
        emailIntegration(),
        emailIntegration(
          { id: 'int_2', name: 'Held one' },
          {
            senders: [{ id: 's2', email: 'b@shop.example', name: 'B', is_default: true }]
          }
        ),
        emailIntegration({ id: 'int_3', name: 'Off one', enabled: false })
      ],
      views: [
        domainView('example.com'),
        domainView('shop.example', { state: 'held_gate', state_since: '2026-12-01T20:00:00Z' })
      ]
    })

    const summary = await screen.findByTestId('email-sending-summary')
    await waitFor(() =>
      expect(summary).toHaveTextContent('3 integrations·1 with a held sender·1 switched off')
    )
  })

  it('says the order of the checks below the table, and what a held sender does', async () => {
    renderTable()

    expect(
      await screen.findByText(/suppression, list status, sender state, sender pool, daily cap/)
    ).toBeInTheDocument()
    expect(screen.getByText(/A held sender is skipped and the pool uses the next one/)).toBeInTheDocument()
  })

  it('never shows an em dash anywhere it renders', async () => {
    const { container } = renderTable()

    await screen.findByText('Cold sends')
    expect(container.textContent).not.toContain('—')
  })

  it('is cards on a phone, with the same facts and actions', async () => {
    const user = userEvent.setup()
    const { onEdit, onTest } = renderTable({ narrow: true })

    const card = await screen.findByTestId('email-integration-card')
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(within(card).getByText('Cold sends')).toBeInTheDocument()
    expect(within(card).getByRole('switch', { name: 'Switch Cold sends' })).toBeInTheDocument()
    expect(await within(card).findByText('312 / 480')).toBeInTheDocument()
    expect(within(card).getByText('active')).toBeInTheDocument()
    await user.click(within(card).getByRole('button', { name: 'Edit' }))
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({ id: 'int_send_1' }))
    await user.click(within(card).getByRole('button', { name: 'Test' }))
    expect(onTest).toHaveBeenCalledWith('int_send_1')
  })
})

describe('EmailSendingTable: what is not known is never said', () => {
  it('says neither a state nor a count while the domains are read, nor when the read failed', async () => {
    renderTable({ readFails: true })
    expect(screen.queryByText('Sending normally')).not.toBeInTheDocument()
    // Sender state, sent and effective cap.
    expect((await screen.findAllByText('Could not read')).length).toBeGreaterThanOrEqual(3)
    expect(screen.queryByText('Sending normally')).not.toBeInTheDocument()
    expect(screen.queryByText(/^0 \//)).not.toBeInTheDocument()
  })

  it('draws a full bar for a cap of 0, never a broken one', async () => {
    const { container } = renderTable({ views: [domainView('example.com', { daily_cap: 0 })] })
    await screen.findByText('312 / 0')
    expect(container.querySelector<HTMLElement>('.bg-gray-400')?.style.width).toBe('100%')
  })

  it('shows a switched-off integration as sending nothing, with the cap that comes back', async () => {
    renderTable({ integrations: [emailIntegration({ enabled: false })] })
    expect(await screen.findByText('0 now · switched off')).toBeInTheDocument()
    expect(screen.getByText('When switched on: 480/day')).toBeInTheDocument()
    expect(screen.getByText('switched off, not sending')).toBeInTheDocument()
  })

  it('follows a webhook registration made from the menu', async () => {
    vi.mocked(getWebhookStatus).mockResolvedValue({ status: { is_registered: false } } as never)
    vi.mocked(registerWebhook).mockImplementation(async () => {
      vi.mocked(getWebhookStatus).mockResolvedValue({ status: REGISTERED } as never)
      return { status: REGISTERED } as never
    })
    const user = userEvent.setup()
    renderTable()
    await screen.findByText('Webhooks not registered')
    await user.click(screen.getByRole('button', { name: 'More for Cold sends' }))
    await user.click(await screen.findByText('Register webhooks'))
    await user.click(await screen.findByRole('button', { name: 'Yes' }))
    expect(await screen.findByText('Reports bounces')).toBeInTheDocument()
  })
})

describe('EmailSendingTable: the switch, when things go wrong or mail is cancelled', () => {
  const switchIt = async (name: 'Switch on' | 'Switch off') => {
    const user = userEvent.setup()
    await user.click(screen.getByRole('switch', { name: 'Switch Cold sends' }))
    await user.type(await screen.findByTestId('switch-reason'), 'QA')
    await user.click(screen.getByRole('button', { name }))
  }

  it('shows the refusal in the dialog and keeps the reason', async () => {
    vi.mocked(workspaceService.setIntegrationEnabled).mockRejectedValue(new Error('cancelling failed'))
    renderTable({ integrations: [emailIntegration({ enabled: false })] })
    await switchIt('Switch on')
    expect(await screen.findByText('cancelling failed')).toBeInTheDocument()
    expect(screen.getByTestId('switch-reason')).toHaveValue('QA')
  })

  it('says how many emails were cancelled, by the total and not the two causes added up', async () => {
    vi.mocked(workspaceService.setIntegrationEnabled).mockResolvedValue({
      integration: emailIntegration(),
      waiting: 40,
      release: { ...noRelease, cancelled: 2, cancelled_self_excluded: 2, cancelled_disabled: 1 }
    })
    renderTable({ integrations: [emailIntegration({ enabled: false })] })
    await switchIt('Switch on')
    expect(await screen.findByText(/Cold sends is on\. 2 waiting emails were cancelled/)).toBeInTheDocument()
  })

  it('does not call the switch failed when only the refresh after it failed', async () => {
    vi.mocked(workspaceService.setIntegrationEnabled).mockResolvedValue({
      integration: emailIntegration({ enabled: false }),
      waiting: 0,
      release: noRelease
    })
    vi.mocked(workspaceService.get).mockRejectedValue(new Error('offline'))
    renderTable()
    await switchIt('Switch off')
    expect(await screen.findByText('Cold sends is off.')).toBeInTheDocument()
    expect(await screen.findByText(/The switch is saved, but the page could not be refreshed/)).toBeInTheDocument()
  })

  it('offers a member on a phone no Test, no menu and so no Delete', async () => {
    renderTable({ isOwner: false, narrow: true })
    const card = await screen.findByTestId('email-integration-card')
    expect(within(card).getAllByRole('button').map((button) => button.textContent)).toEqual(['Details'])
  })
})

describe('EmailSendingTable: switching on says what will go out, before it does', () => {
  it('previews without a reason, and only for switching on', async () => {
    vi.mocked(workspaceService.setIntegrationEnabled).mockResolvedValue({
      integration: emailIntegration(),
      waiting: 118,
      release: { ...noRelease, cancelled: 2, cancelled_self_excluded: 2 }
    })
    const user = userEvent.setup()
    renderTable({ integrations: [emailIntegration({ enabled: false })] })
    await user.click(screen.getByRole('switch', { name: 'Switch Cold sends' }))

    const numbers = await screen.findByTestId('release-numbers')
    expect(numbers).toHaveTextContent('118 waiting emails go out')
    expect(numbers).toHaveTextContent('2 emails are cancelled')
    expect(vi.mocked(workspaceService.setIntegrationEnabled).mock.calls).toEqual([
      [{ workspace_id: 'ws1', integration_id: 'int_send_1', enabled: true, preview: true }]
    ])
  })

  it('asks nothing of the server when switching off', async () => {
    const user = userEvent.setup()
    renderTable()
    await user.click(screen.getByRole('switch', { name: 'Switch Cold sends' }))
    await screen.findByTestId('switch-reason')
    expect(screen.queryByTestId('release-numbers')).not.toBeInTheDocument()
    expect(workspaceService.setIntegrationEnabled).not.toHaveBeenCalled()
  })
})

describe('EmailSendingTable: what the outside review found', () => {
  const openSwitch = async () => {
    const user = userEvent.setup()
    await user.click(screen.getByRole('switch', { name: 'Switch Cold sends' }))
    await screen.findByTestId('switch-reason')
    return user
  }
  const renderAs = (settings: Partial<Workspace['settings']>, integration = emailIntegration()) => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [domainView('example.com')] })
    const workspace = { ...makeWorkspace([integration]), settings } as Workspace
    const props = { members, isOwner: true, timezone: TIMEZONE, onSave: vi.fn(), onEdit: vi.fn(), onTest: vi.fn(), onSetDefault: vi.fn(), onDelete: vi.fn() }
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const tree = (shown: Workspace) => (
      <QueryClientProvider client={queryClient}>
        <I18nProvider i18n={i18n}>
          <App>
            <EmailSendingTable workspace={shown} {...props} />
          </App>
        </I18nProvider>
      </QueryClientProvider>
    )
    const { rerender } = render(tree(workspace))
    return { workspace, show: (next: Workspace) => rerender(tree(next)) }
  }

  it.each([
    ['only deliveries are reported', { is_registered: true, endpoints: [{ event_type: 'delivered', active: true }] }],
    ['the bounce webhook is switched off at the provider', { is_registered: true, endpoints: [{ event_type: 'bounce', active: false }, { event_type: 'complaint', active: true }] }],
    ['complaints are missing', { is_registered: true, endpoints: [{ event_type: 'bounce', active: true }] }]
  ])('never says Reports bounces when %s', async (_case, status) => {
    vi.mocked(getWebhookStatus).mockResolvedValue({ status } as never)
    renderTable()
    expect(await screen.findByText('Webhooks incomplete')).toBeInTheDocument()
    expect(screen.queryByText('Reports bounces')).not.toBeInTheDocument()
  })

  it('says what stops when the default for transactional or marketing is switched off', async () => {
    renderAs({ transactional_email_provider_id: 'int_send_1', marketing_email_provider_id: 'int_send_1' } as never)
    await openSwitch()
    expect(screen.getByText(/Password resets and sign-up confirmations will fail/)).toBeInTheDocument()
    expect(screen.getByText(/This is the integration your marketing emails use/)).toBeInTheDocument()
  })

  it('does not warn about a default it is not', async () => {
    renderAs({})
    await openSwitch()
    expect(screen.queryByText(/This is the integration your/)).not.toBeInTheDocument()
  })

  it('cannot make a switched-off integration the default', async () => {
    const user = userEvent.setup()
    renderAs({}, emailIntegration({ enabled: false }))
    await user.click(await screen.findByRole('button', { name: 'More for Cold sends' }))
    for (const label of [/^Use for marketing/, /^Use for transactional/]) {
      const item = (await screen.findByText(label)).closest('[role="menuitem"]')
      expect(item).toHaveAttribute('aria-disabled', 'true')
      expect(item).toHaveTextContent('switch it on first')
    }
  })

  it('keeps asking what the click asked, when the row changes meanwhile', async () => {
    const { workspace, show } = renderAs({})
    const user = await openSwitch()
    show({ ...workspace, integrations: [emailIntegration({ enabled: false })] })
    expect(screen.getByText('Switch off Cold sends?')).toBeInTheDocument()
    vi.mocked(workspaceService.setIntegrationEnabled).mockResolvedValue({
      integration: emailIntegration({ enabled: false }),
      waiting: 0,
      release: noRelease
    })
    await user.type(screen.getByTestId('switch-reason'), 'QA')
    await user.click(screen.getByRole('button', { name: 'Switch off' }))
    await waitFor(() =>
      expect(workspaceService.setIntegrationEnabled).toHaveBeenCalledWith(
        expect.objectContaining({ enabled: false })
      )
    )
  })

  it('does not let a switch-on be confirmed before its numbers are there', async () => {
    let answer: (value: never) => void = () => undefined
    vi.mocked(workspaceService.setIntegrationEnabled).mockReturnValue(
      new Promise<never>((resolve) => {
        answer = resolve
      })
    )
    renderAs({}, emailIntegration({ enabled: false }))
    const user = await openSwitch()
    await user.type(screen.getByTestId('switch-reason'), 'QA')
    expect(screen.getByRole('button', { name: 'Switch on' })).toBeDisabled()
    answer({ integration: emailIntegration(), waiting: 3, release: noRelease } as never)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Switch on' })).toBeEnabled())
  })

  it('says in sight, not only under the pointer, that a count is shared, and gives none when off', async () => {
    const shared = domainView('example.com', {
      integrations: [
        { integration_id: 'int_send_1', integration_name: 'Cold sends', sender_addresses: [] },
        { integration_id: 'int_other', integration_name: 'Postal', sender_addresses: [] }
      ]
    })
    renderTable({ views: [shared] })
    expect(await screen.findByText('shared with Postal')).toBeInTheDocument()
  })

  it('gives a switched-off integration no count that may be another one’s', async () => {
    renderTable({
      integrations: [emailIntegration({ enabled: false })],
      views: [
        domainView('example.com', {
          integrations: [{ integration_id: 'int_other', integration_name: 'Postal', sender_addresses: [] }]
        })
      ]
    })
    expect(await screen.findByText('switched off, not sending')).toBeInTheDocument()
    expect(screen.queryByText('312 sent')).not.toBeInTheDocument()
  })

  it('says above the table that held senders could not be read', async () => {
    renderTable({ readFails: true })
    expect(await screen.findByText('held senders could not be read')).toBeInTheDocument()
  })

  it('reads the webhooks again once the integration was saved, and drops an answer a later read could not confirm', async () => {
    const { workspace, show } = renderAs({})
    expect(await screen.findByText('Reports bounces')).toBeInTheDocument()
    vi.mocked(getWebhookStatus).mockRejectedValue(new Error('401'))
    show({ ...workspace, integrations: [emailIntegration({ updated_at: '2026-12-12T00:00:00Z' })] })
    await waitFor(() => expect(getWebhookStatus).toHaveBeenCalledTimes(2))
    expect(await screen.findByText('Could not read')).toBeInTheDocument()
    expect(screen.queryByText('Reports bounces')).not.toBeInTheDocument()
  })

  it('waits for the numbers again each time the question is opened', async () => {
    vi.mocked(workspaceService.setIntegrationEnabled).mockResolvedValueOnce({
      integration: emailIntegration(),
      waiting: 3,
      release: noRelease
    })
    renderAs({}, emailIntegration({ enabled: false }))
    const user = await openSwitch()
    await user.type(screen.getByTestId('switch-reason'), 'QA')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Switch on' })).toBeEnabled())
    await user.click(screen.getByRole('button', { name: 'Cancel' }))

    vi.mocked(workspaceService.setIntegrationEnabled).mockReturnValue(new Promise(() => undefined))
    await user.click(screen.getByRole('switch', { name: 'Switch Cold sends' }))
    await user.type(await screen.findByTestId('switch-reason'), 'QA')
    expect(screen.getByRole('button', { name: 'Switch on' })).toBeDisabled()
  })
})
