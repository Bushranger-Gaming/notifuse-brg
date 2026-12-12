import { describe, it, expect, vi, beforeEach } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from 'antd'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { SenderDomainsSettings } from './SenderDomainsSettings'
import { senderDomainService } from '../../services/api/senderDomains'
import type { SenderDomainView } from '../../services/api/senderDomains'

i18n.loadAndActivate({ locale: 'en', messages: {} })

// The page reads the workspace list for its timezone; no auth flows are under test here.
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [] })
}))

vi.mock('../../services/api/senderDomains', () => ({
  senderDomainService: {
    list: vi.fn(),
    update: vi.fn()
  }
}))

const makeView = (overrides: Partial<SenderDomainView> = {}): SenderDomainView => ({
  domain: 'mail.example.com',
  daily_cap: 480,
  has_record: true,
  updated_at: '2026-12-10T00:05:00Z',
  updated_by: 'migration',
  integrations: [
    { integration_id: 'smtp', integration_name: 'Postal', sender_addresses: ['news@mail.example.com'] }
  ],
  pools: [],
  last_24h: { sent: 412, delivered: 410, deferred: 1, bounced: 1 },
  ...overrides
})

const renderPage = ({ canManage = true }: { canManage?: boolean } = {}) => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } }
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <App>
          <SenderDomainsSettings workspaceId="ws1" canManage={canManage} />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
}

beforeEach(() => {
  vi.clearAllMocks()
})

describe('SenderDomainsSettings — the page', () => {
  it('shows one row per domain with its cap, warm-up, blocklist and last 24 hours', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [
        makeView(),
        makeView({
          domain: 'shop.example.org',
          has_record: false,
          warmup_day: 4,
          warmup_status: 'warming',
          warmup_gates_enabled: true,
          blocklist_status: 'clear',
          blocklist_checked_at: '2026-12-11T00:00:00Z',
          integrations: [],
          last_24h: { sent: 0, delivered: 0, deferred: 0, bounced: 0 }
        }),
        makeView({
          domain: 'bad.example.net',
          daily_cap: 976,
          blocklist_status: 'listed',
          blocklist_since: '2026-12-01T00:00:00Z',
          integrations: [
            { integration_id: 'unione', integration_name: 'UniOne', sender_addresses: ['a@bad.example.net'] }
          ],
          last_24h: { sent: 970, delivered: 900, deferred: 40, bounced: 30 }
        })
      ]
    })
    renderPage()

    expect(await screen.findByText('mail.example.com')).toBeInTheDocument()
    expect(screen.getByText('shop.example.org')).toBeInTheDocument()
    expect(screen.getByText('bad.example.net')).toBeInTheDocument()

    // The cap of a stored record; the tag of a domain no record holds.
    expect(screen.getByText('480')).toBeInTheDocument()
    expect(screen.getByText('Not held')).toBeInTheDocument()
    // Warm-up day and status.
    expect(screen.getByText('Day 4')).toBeInTheDocument()
    expect(screen.getByText('Warming')).toBeInTheDocument()
    // Blocklist verdicts.
    expect(screen.getByText('Listed')).toBeInTheDocument()
    expect(screen.getByText('Clear')).toBeInTheDocument()
    // Last 24 hours.
    expect(screen.getByText('412 sent, 410 delivered, 1 deferred, 1 bounced')).toBeInTheDocument()
    // What sends from it, and what does not.
    expect(screen.getByText('Postal (1)')).toBeInTheDocument()
    expect(screen.getByText('Nothing sends from it')).toBeInTheDocument()
  })

  it('names the sender pools that use a domain, and the drawer says whose they are', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [
        makeView({
          pools: [
            { kind: 'broadcast', id: 'bc1', name: 'December newsletter' },
            { kind: 'automation', id: 'au1', name: 'Welcome series' }
          ]
        }),
        makeView({ domain: 'shop.example.org' })
      ]
    })
    const user = userEvent.setup()
    renderPage()

    expect(await screen.findByText('December newsletter, Welcome series')).toBeInTheDocument()

    await user.click(screen.getByText('mail.example.com'))
    expect(
      await screen.findByText(/Broadcast December newsletter, Automation Welcome series/)
    ).toBeInTheDocument()
  })

  it('shows a retry when the list fails, instead of an empty table', async () => {
    vi.mocked(senderDomainService.list).mockRejectedValue(new Error('boom'))
    renderPage()

    expect(await screen.findByText('Failed to load the sender domains')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Try again' })).toBeInTheDocument()
  })
})

describe('SenderDomainsSettings — the drawer', () => {
  const openDrawer = async () => {
    const user = userEvent.setup()
    renderPage()
    await user.click(await screen.findByText('mail.example.com'))
    // The table's column is also called "Cap per day", so wait for the form field, which
    // only the drawer holds.
    await waitFor(() => expect(screen.getByLabelText('Cap per day')).toBeInTheDocument())
    return user
  }

  it('saves the fields the form holds', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    vi.mocked(senderDomainService.update).mockResolvedValue({
      sender_domain: { ...makeView(), daily_cap: 600 }
    })
    const user = await openDrawer()

    const cap = screen.getByLabelText('Cap per day')
    await user.clear(cap)
    await user.type(cap, '600')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() =>
      expect(senderDomainService.update).toHaveBeenCalledWith({
        workspace_id: 'ws1',
        domain: 'mail.example.com',
        daily_cap: 600,
        warmup_day: undefined,
        warmup_status: undefined,
        warmup_gates_enabled: undefined,
        warmup_hold: undefined
      })
    )
  })

  it('refuses an empty cap before anything is sent', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    const user = await openDrawer()

    const cap = screen.getByLabelText('Cap per day')
    await user.clear(cap)
    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(
      () => expect(screen.getByText('The cap is required')).toBeInTheDocument(),
      { timeout: 5000 }
    )
    expect(senderDomainService.update).not.toHaveBeenCalled()
  })

  it('shows the blocklist verdicts as read-only, with no field to edit them', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [
        makeView({
          blocklist_status: 'listed',
          blocklist_since: '2026-12-01T00:00:00Z',
          last_reason: 'held: 12% deferred'
        })
      ]
    })
    await openDrawer()

    const readonly = screen.getByText(/Blocklist:/).closest('div') as HTMLElement
    expect(within(readonly).getByText(/Listed since/)).toBeInTheDocument()
    expect(screen.getByText(/held: 12% deferred/)).toBeInTheDocument()
    // The console cannot write the verdict: there is no field for it, and the block it is
    // shown in says it is read only.
    expect(screen.queryByLabelText('Blocklist status')).not.toBeInTheDocument()
    expect(screen.getByText('Read only')).toBeInTheDocument()
  })

  it('offers the five warm-up statuses in the language of the console, not in English only', async () => {
    // A catalogue that translates only these five: whatever the drawer shows, in the status
    // field, has to come out of it. A label written as a plain string would stay English.
    const labels = ['Warming up', 'Held', 'Stepped back', 'Warm (ramp finished)', 'Off']
    const messages = Object.fromEntries(labels.map((label) => [label, `xx ${label}`]))
    i18n.loadAndActivate({ locale: 'xx', messages })
    try {
      vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
      await openDrawer()

      fireEvent.mouseDown(screen.getByLabelText('Warm-up status'))

      for (const label of labels) {
        expect(await screen.findByText(`xx ${label}`)).toBeInTheDocument()
      }
      expect(screen.queryByText('Warming up')).not.toBeInTheDocument()
    } finally {
      i18n.loadAndActivate({ locale: 'en', messages: {} })
    }
  })

  it('a member who cannot manage reads but never edits', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    const user = userEvent.setup()
    renderPage({ canManage: false })

    await user.click(await screen.findByText('mail.example.com'))
    await waitFor(() => expect(screen.getByLabelText('Cap per day')).toBeInTheDocument())
    expect(screen.getByLabelText('Cap per day')).toBeDisabled()
    expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument()
  })
})
