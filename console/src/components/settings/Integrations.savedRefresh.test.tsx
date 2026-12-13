import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App, message } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Integrations } from './Integrations'
import { LicenseContext, UNKNOWN_LICENSE } from '../../contexts/licenseState'
import type { Integration, Workspace } from '../../services/api/types'
import { workspaceService } from '../../services/api/workspace'
import { senderDomainService } from '../../services/api/senderDomains'

i18n.loadAndActivate({ locale: 'en', messages: {} })

// A save that went through must not read as a failed one when only the reading of the workspace
// afterwards fails. These tests make exactly that happen: the change is accepted and
// workspaceService.get rejects.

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
vi.mock('../../services/api/webhook_registration', () => ({
  getWebhookStatus: vi.fn().mockResolvedValue({ status: { endpoints: [] } }),
  registerWebhook: vi.fn(),
  WebhookRegistrationStatus: {}
}))
vi.mock('../../services/api/senderDomains', () => ({
  senderDomainService: { list: vi.fn(), update: vi.fn() }
}))
vi.mock('../../services/api/workspace', () => ({
  workspaceService: {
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

const SAVED_WARNING = "Saved, but the page couldn't be refreshed. Reload it to see the change."
const DELETED_WARNING = "Deleted, but the page couldn't be refreshed. Reload it to see the change."

const makeWorkspace = (integrations: Integration[]) =>
  ({
    id: 'ws1',
    name: 'Acme',
    settings: { integrations: [] },
    integrations
  }) as unknown as Workspace

const sendgrid = {
  id: 'int_sendgrid_1',
  name: 'Cold sends',
  type: 'email',
  email_provider: {
    kind: 'sendgrid',
    senders: [{ id: 'sender_1', email: 'hello@example.com', name: 'Acme', is_default: true }],
    rate_limit_per_minute: 20,
    sendgrid: {}
  },
  created_at: '2026-08-01T10:00:00Z',
  updated_at: '2026-08-01T10:00:00Z'
} as unknown as Integration

const probe = {
  id: 'int_probe',
  name: 'Probe',
  type: 'email_validation',
  email_validation_settings: {
    endpoint_url: 'https://validator-api.example.com',
    enabled: true,
    daily_cap: 0
  },
  created_at: '2026-08-01T10:00:00Z',
  updated_at: '2026-08-01T10:00:00Z'
} as unknown as Integration

const renderIntegrations = (integrations: Integration[] = []) => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } }
  })
  const onSave = vi.fn(async () => {})
  const tree = (
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <App>
          <LicenseContext.Provider value={{ ...UNKNOWN_LICENSE, entitlements: null }}>
            <Integrations
              workspace={makeWorkspace(integrations)}
              onSave={onSave as unknown as (workspace: Workspace) => Promise<void>}
              loading={false}
              isOwner
              members={[]}
            />
          </LicenseContext.Provider>
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
  return { ...render(tree), onSave }
}

let showError: ReturnType<typeof vi.spyOn>
let showWarning: ReturnType<typeof vi.spyOn>
let showSuccess: ReturnType<typeof vi.spyOn>

beforeEach(() => {
  vi.clearAllMocks()
  showError = vi.spyOn(message, 'error').mockImplementation(() => vi.fn() as never)
  showWarning = vi.spyOn(message, 'warning').mockImplementation(() => vi.fn() as never)
  showSuccess = vi.spyOn(message, 'success').mockImplementation(() => vi.fn() as never)
  vi.spyOn(console, 'error').mockImplementation(() => {})
  vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [] })
  vi.mocked(workspaceService.getSendingRules).mockRejectedValue(new Error('not needed'))
  vi.mocked(workspaceService.createIntegration).mockResolvedValue({ integration_id: 'int_new' })
  vi.mocked(workspaceService.updateIntegration).mockResolvedValue({ status: 'success' })
  vi.mocked(workspaceService.deleteIntegration).mockResolvedValue({ status: 'success' } as never)
  vi.mocked(workspaceService.update).mockResolvedValue(undefined as never)
  // The change works; only the reading afterwards fails.
  vi.mocked(workspaceService.get).mockRejectedValue(new Error('Failed to fetch'))
})

afterEach(() => {
  vi.restoreAllMocks()
})

const drawerOpen = () => document.querySelector('.ant-drawer-open') !== null
const drawerClosed = () => waitFor(() => expect(drawerOpen()).toBe(false))

// A SendGrid integration needs a key and a sender before it can be saved.
const fillAndSaveNewSendGrid = async (user: ReturnType<typeof userEvent.setup>) => {
  await user.click(await screen.findByText('SendGrid'))
  await screen.findByText('Throttle settings')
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

const failedToSave = () =>
  showError.mock.calls.filter(([text]: unknown[]) => String(text).startsWith('Failed to save'))

describe('Integrations: a save that worked when only the reading failed', () => {
  it('creates an email integration once, closes the form and warns', async () => {
    const user = userEvent.setup()
    renderIntegrations()

    await fillAndSaveNewSendGrid(user)

    await waitFor(() => expect(showWarning).toHaveBeenCalledWith(SAVED_WARNING))
    await drawerClosed()
    expect(workspaceService.createIntegration).toHaveBeenCalledTimes(1)
    expect(showSuccess).toHaveBeenCalledWith('Integration created successfully')
    expect(showWarning).toHaveBeenCalledTimes(1)
    expect(showError).not.toHaveBeenCalled()
  })

  it('updates an email integration, closes the form and warns', async () => {
    const user = userEvent.setup()
    renderIntegrations([sendgrid])
    await user.click(await screen.findByRole('button', { name: 'Edit Cold sends' }))
    await screen.findByText('Throttle settings')

    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(showWarning).toHaveBeenCalledWith(SAVED_WARNING))
    await drawerClosed()
    expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1)
    expect(showSuccess).toHaveBeenCalledWith('Integration updated successfully')
    expect(showWarning).toHaveBeenCalledTimes(1)
    expect(showError).not.toHaveBeenCalled()
  })

  it('creates an email validation integration once, closes the form and warns', async () => {
    const user = userEvent.setup()
    renderIntegrations()

    await user.click(await screen.findByText('Email validation'))
    await user.type(
      await screen.findByLabelText('Endpoint URL'),
      'https://validator-api.example.com'
    )
    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(showWarning).toHaveBeenCalledWith(SAVED_WARNING))
    await drawerClosed()
    expect(workspaceService.createIntegration).toHaveBeenCalledTimes(1)
    expect(showSuccess).toHaveBeenCalledWith('Email validation integration saved successfully')
    expect(failedToSave()).toHaveLength(0)
  })

  it('updates an email validation integration, closes the form and warns', async () => {
    const user = userEvent.setup()
    renderIntegrations([probe])
    await user.click(await screen.findByRole('button', { name: 'Edit Probe' }))
    await user.click(await screen.findByRole('button', { name: 'Save' }))

    await waitFor(() => expect(showWarning).toHaveBeenCalledWith(SAVED_WARNING))
    await drawerClosed()
    expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1)
    expect(failedToSave()).toHaveLength(0)
  })

  it('deletes, closes the drawer and says it was deleted', async () => {
    const user = userEvent.setup()
    renderIntegrations([probe])
    await user.click(await screen.findByRole('button', { name: 'Edit Probe' }))
    const drawer = within(document.querySelector('.ant-drawer-open') as HTMLElement)
    await user.click(drawer.getByRole('button', { name: 'Delete' }))
    await user.click(await screen.findByRole('button', { name: 'Yes' }))

    await waitFor(() => expect(showWarning).toHaveBeenCalledWith(DELETED_WARNING))
    await drawerClosed()
    expect(workspaceService.deleteIntegration).toHaveBeenCalledTimes(1)
    expect(showSuccess).toHaveBeenCalledWith('Integration deleted successfully')
    expect(showWarning).toHaveBeenCalledTimes(1)
    expect(showError).not.toHaveBeenCalled()
  })
})

describe('Integrations: a change that failed', () => {
  it('still says "Failed to save integration" and keeps the form open for a new one', async () => {
    vi.mocked(workspaceService.createIntegration).mockRejectedValue(new Error('Failed to fetch'))
    const user = userEvent.setup()
    renderIntegrations()

    await fillAndSaveNewSendGrid(user)

    await waitFor(() => expect(showError).toHaveBeenCalledWith('Failed to save integration'))
    expect(drawerOpen()).toBe(true)
    // Nothing was read again and nothing was said about a refresh.
    expect(workspaceService.get).not.toHaveBeenCalled()
    expect(showWarning).not.toHaveBeenCalled()
    expect(showSuccess).not.toHaveBeenCalled()
  })

  it('still says "Failed to save integration" and keeps the form open for an update', async () => {
    vi.mocked(workspaceService.updateIntegration).mockRejectedValue(new Error('Failed to fetch'))
    const user = userEvent.setup()
    renderIntegrations([sendgrid])
    await user.click(await screen.findByRole('button', { name: 'Edit Cold sends' }))
    await screen.findByText('Throttle settings')

    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(showError).toHaveBeenCalledWith('Failed to save integration'))
    expect(drawerOpen()).toBe(true)
    expect(workspaceService.get).not.toHaveBeenCalled()
    expect(showWarning).not.toHaveBeenCalled()
  })

  it('still says "Failed to delete integration" and keeps the drawer open', async () => {
    vi.mocked(workspaceService.deleteIntegration).mockRejectedValue(new Error('Failed to fetch'))
    const user = userEvent.setup()
    renderIntegrations([probe])
    await user.click(await screen.findByRole('button', { name: 'Edit Probe' }))
    const drawer = within(document.querySelector('.ant-drawer-open') as HTMLElement)
    await user.click(drawer.getByRole('button', { name: 'Delete' }))
    await user.click(await screen.findByRole('button', { name: 'Yes' }))

    await waitFor(() => expect(showError).toHaveBeenCalledWith('Failed to delete integration'))
    expect(drawerOpen()).toBe(true)
    expect(showWarning).not.toHaveBeenCalled()
  })
})
