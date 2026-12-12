import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import { App } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Integrations } from './Integrations'
import type { Integration, Workspace } from '../../services/api/types'

i18n.loadAndActivate({ locale: 'en', messages: {} })

// The kinds the console treats as transactional-only. Integrations.tsx has to read them from the
// shared list in utils/marketingSenders, so a test can move that list and watch the page follow.
const transactionalOnly = vi.hoisted(() => ({ kinds: ['mailjet'] as string[] }))
vi.mock('../../utils/marketingSenders', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../utils/marketingSenders')>()),
  get TRANSACTIONAL_ONLY_EMAIL_PROVIDERS() {
    return transactionalOnly.kinds
  }
}))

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
vi.mock('../../services/api/workspace', () => ({
  workspaceService: {
    get: vi.fn(),
    connectZapier: vi.fn(),
    createIntegration: vi.fn(),
    updateIntegration: vi.fn(),
    deleteIntegration: vi.fn(),
    update: vi.fn()
  }
}))

const emailIntegration = (id: string, name: string, kind: string) =>
  ({
    id,
    name,
    type: 'email',
    email_provider: {
      kind,
      senders: [{ id: `${id}-sender`, email: `${id}@example.com`, name, is_default: true }],
      rate_limit_per_minute: 25
    },
    created_at: '2026-08-01T10:00:00Z',
    updated_at: '2026-08-01T10:00:00Z'
  }) as unknown as Integration

// No provider is assigned yet, so every email integration is offered "Use for Marketing"
// unless its kind cannot serve marketing sends
// The sender domain records the integration card's sender block asks for (the state of
// each sender's domain): answered empty, which says every one of them sends as it
// always did.
vi.mock('../../services/api/senderDomains', () => ({
  senderDomainService: {
    list: vi.fn(),
    update: vi.fn()
  }
}))

const renderIntegrations = () => {
  const workspace = {
    id: 'ws1',
    name: 'Acme',
    settings: { integrations: [] },
    integrations: [
      emailIntegration('int_smtp', 'Offers SMTP', 'smtp'),
      emailIntegration('int_mailjet', 'Receipts Mailjet', 'mailjet')
    ]
  } as unknown as Workspace
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nProvider i18n={i18n}>
        <App>
          <Integrations workspace={workspace} onSave={vi.fn()} loading={false} isOwner={true} />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
}

describe('Integrations — marketing provider offer follows the shared transactional-only list', () => {
  beforeEach(() => {
    transactionalOnly.kinds = ['mailjet']
  })

  it('offers "Use for Marketing" to an SMTP integration and not to a Mailjet one', async () => {
    renderIntegrations()

    await screen.findByText('Offers SMTP')
    expect(screen.getAllByRole('button', { name: 'Use for Marketing' })).toHaveLength(1)
  })

  it('stops offering it to a kind added to the shared list', async () => {
    transactionalOnly.kinds = ['mailjet', 'smtp']
    renderIntegrations()

    await screen.findByText('Offers SMTP')
    expect(screen.queryByRole('button', { name: 'Use for Marketing' })).not.toBeInTheDocument()
  })
})
