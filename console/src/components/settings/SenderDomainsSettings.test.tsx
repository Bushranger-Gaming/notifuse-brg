import { describe, it, expect, vi, beforeEach } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from 'antd'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { SenderDomainsSettings } from './SenderDomainsSettings'
import { senderDomainService } from '../../services/api/senderDomains'
import { nightPauseApi } from '../../services/api/nightPause'
import type { SenderDomainView } from '../../services/api/senderDomains'
import type { WorkspaceMember } from '../../services/api/workspace'

i18n.loadAndActivate({ locale: 'en', messages: {} })

vi.mock('../../services/api/senderDomains', () => ({
  senderDomainService: {
    list: vi.fn(),
    update: vi.fn()
  }
}))

vi.mock('../../services/api/nightPause', () => ({ nightPauseApi: { list: vi.fn(), set: vi.fn() } }))

// The workspace's clock, ahead of the test runner's UTC, so a date read on the wrong one shows.
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' } }] })
}))

const members = [
  { user_id: 'u-adrian', email: 'adrian@example.com', type: 'user' }
] as WorkspaceMember[]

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

const makeView = (overrides: Partial<SenderDomainView> = {}): SenderDomainView => ({
  domain: 'mail.example.com',
  daily_cap: 480,
  state: 'active',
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
  const utils = render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <App>
          <SenderDomainsSettings workspaceId="ws1" members={members} canManage={canManage} />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
  return { ...utils, queryClient }
}

beforeEach(() => {
  vi.clearAllMocks()
  setViewportNarrow(false)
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
    expect(screen.getByText('No cap set')).toBeInTheDocument()
    // Warm-up day and status.
    expect(screen.getByText('Day 4')).toBeInTheDocument()
    expect(screen.getByText('warming')).toBeInTheDocument()
    // Blocklist verdicts.
    expect(screen.getByText('Listed')).toBeInTheDocument()
    expect(screen.getByText('Clean')).toBeInTheDocument()
    expect(screen.getByText('checked 11 Dec')).toBeInTheDocument()
    expect(screen.getByText('Not checked')).toBeInTheDocument()
    // Last 24 hours.
    const row = screen.getByText('mail.example.com').closest('tr') as HTMLElement
    expect(within(row).getByText('412')).toBeInTheDocument()
    expect(within(row).getByText('410')).toBeInTheDocument()
    expect(within(row).getByText('0.2%')).toBeInTheDocument()
    expect(screen.getByText('No sends')).toBeInTheDocument()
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
      await screen.findByText('Broadcast December newsletter, Automation Welcome series')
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
        daily_cap: 600
      })
    )
  })

  it('sends only what was changed, so the warm-up written meanwhile is not put back', async () => {
    const warming = { warmup_day: 4, warmup_status: 'warming', warmup_gates_enabled: true }
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView(warming)] })
    vi.mocked(senderDomainService.update).mockResolvedValue({ sender_domain: makeView(warming) })
    const user = await openDrawer()

    const cap = screen.getByLabelText('Cap per day')
    await user.clear(cap)
    await user.type(cap, '600')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(senderDomainService.update).toHaveBeenCalledTimes(1))
    expect(vi.mocked(senderDomainService.update).mock.calls[0][0]).toStrictEqual({
      workspace_id: 'ws1',
      domain: 'mail.example.com',
      daily_cap: 600
    })
  })

  it('sends each warm-up field a person changes, as the server takes it', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    vi.mocked(senderDomainService.update).mockResolvedValue({ sender_domain: makeView() })
    const user = await openDrawer()
    const choose = async (label: string, option: string) => {
      fireEvent.mouseDown(screen.getByLabelText(label))
      const options = await screen.findAllByText(option, { selector: '.ant-select-item-option-content' })
      await user.click(options[options.length - 1])
    }

    await user.type(screen.getByLabelText('Warm-up day'), '3')
    await choose('Warm-up status', 'Warming up')
    await choose('Health gates', 'On')
    await choose('Hold the cap', 'Off')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(senderDomainService.update).toHaveBeenCalledTimes(1))
    expect(vi.mocked(senderDomainService.update).mock.calls[0][0]).toStrictEqual({
      workspace_id: 'ws1',
      domain: 'mail.example.com',
      warmup_day: 3,
      warmup_status: 'warming',
      warmup_gates_enabled: true,
      warmup_hold: false
    })
  })

  it('writes nothing when nothing was changed, and the shown cap when the domain has none yet', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [makeView(), makeView({ domain: 'new.example.com', has_record: false })]
    })
    vi.mocked(senderDomainService.update).mockResolvedValue({ sender_domain: makeView() })
    const user = await openDrawer()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(senderDomainService.update).not.toHaveBeenCalled()

    await user.click(screen.getByRole('button', { name: 'Edit new.example.com' }))
    await user.click(await screen.findByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(senderDomainService.update).toHaveBeenCalledWith({
        workspace_id: 'ws1',
        domain: 'new.example.com',
        daily_cap: 480
      })
    )
  })

  it('says the old and the new cap before a change is saved, and nothing while it is the same', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [makeView({ daily_cap: 1500 }), makeView({ domain: 'new.example.com', has_record: false })]
    })
    const user = await openDrawer()
    expect(screen.queryByTestId('cap-change')).not.toBeInTheDocument()

    const cap = screen.getByLabelText('Cap per day')
    await user.clear(cap)
    await user.type(cap, '15000')
    expect(await screen.findByTestId('cap-change')).toHaveTextContent(
      'Now 1,500 emails a day. After saving: 15,000.'
    )
    expect(senderDomainService.update).not.toHaveBeenCalled()

    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    await user.click(screen.getByRole('button', { name: 'Edit new.example.com' }))
    expect(await screen.findByTestId('cap-change')).toHaveTextContent(
      'Now no cap. After saving: 480 emails a day.'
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

    const facts = screen.getByTestId('sender-domain-facts')
    expect(within(facts).getByText('Listed')).toBeInTheDocument()
    expect(within(facts).getByText('since 1 Dec')).toBeInTheDocument()
    expect(within(facts).getByText('held: 12% deferred')).toBeInTheDocument()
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
        // "Off" is in the row behind the drawer too.
        expect((await screen.findAllByText(`xx ${label}`)).length).toBeGreaterThan(0)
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

describe('SenderDomainsSettings — the sender state', () => {
  it('shows each domain\'s state in its own column, held or active', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [
        makeView({ state: 'held_manual', state_reason: 'Bird refusing logins, 11 Dec' }),
        makeView({
          domain: 'shop.example.org',
          state: 'held_blocklist',
          state_reason: 'listed on a domain blocklist'
        }),
        makeView({ domain: 'free.example.net' })
      ]
    })
    renderPage()

    const tags = await screen.findAllByTestId('sender-domain-state')
    expect(tags).toHaveLength(3)
    expect(tags[0]).toHaveTextContent('held: manual')
    expect(tags[1]).toHaveTextContent('held: blocklist')
    expect(tags[2]).toHaveTextContent('active')
  })

  it('says the binding rule in plain words, and that transactional mail is not held', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    renderPage()

    expect(await screen.findByText(/A held domain sends no broadcasts or automations/)).toBeInTheDocument()
    expect(screen.getByText(/wait until one is released/)).toBeInTheDocument()
    expect(screen.getByText(/Transactional emails are not held/)).toBeInTheDocument()
  })

  it('names the order things are judged in, in a help line', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    renderPage()

    expect(await screen.findByText(/suppression, list status, sender state/)).toBeInTheDocument()
  })

  it('holds a domain through the button, with the reason it asks for', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    vi.mocked(senderDomainService.update).mockResolvedValue({
      sender_domain: makeView({ state: 'held_manual' })
    })
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: 'Edit mail.example.com' }))
    await user.click(await screen.findByRole('button', { name: 'Hold this domain' }))
    const modal = (await screen.findByTestId('hold-reason')).closest('.ant-modal') as HTMLElement
    expect(within(modal).getByText('Hold this domain?')).toBeInTheDocument()
    expect(within(modal).getByLabelText("Reason (required, shown while it's held)")).toBeInTheDocument()
    await user.type(within(modal).getByTestId('hold-reason'), 'Bird refusing logins, 11 Dec')
    await user.click(within(modal).getByRole('button', { name: 'Hold domain' }))

    await waitFor(() =>
      expect(senderDomainService.update).toHaveBeenCalledWith({
        workspace_id: 'ws1',
        domain: 'mail.example.com',
        state: 'held_manual',
        state_reason: 'Bird refusing logins, 11 Dec'
      })
    )
  })

  it('will not hold without a reason: the server demands one', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: 'Edit mail.example.com' }))
    await user.click(await screen.findByRole('button', { name: 'Hold this domain' }))
    const modal = (await screen.findByTestId('hold-reason')).closest('.ant-modal') as HTMLElement
    expect(within(modal).getByText('Hold this domain?')).toBeInTheDocument()

    expect(within(modal).getByRole('button', { name: 'Hold domain' })).toBeDisabled()
    expect(senderDomainService.update).not.toHaveBeenCalled()
  })

  it('releases a manual hold through the button, with the reason of the release', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [makeView({ state: 'held_manual', state_reason: 'Bird refusing logins' })]
    })
    vi.mocked(senderDomainService.update).mockResolvedValue({ sender_domain: makeView() })
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: 'Edit mail.example.com' }))
    await user.click(await screen.findByRole('button', { name: 'Release' }))
    const modal = (await screen.findByTestId('hold-reason')).closest('.ant-modal') as HTMLElement
    expect(within(modal).getByText('Release this domain?')).toBeInTheDocument()
    // The reason of a release is shown nowhere afterwards, so the label promises nothing.
    expect(within(modal).getByLabelText('Reason (required)')).toBeInTheDocument()
    expect(within(modal).getByRole('button', { name: 'Release' })).toBeDisabled()
    await user.type(within(modal).getByTestId('hold-reason'), 'Bird accepted the logins again')
    await user.click(within(modal).getByRole('button', { name: 'Release' }))

    await waitFor(() =>
      expect(senderDomainService.update).toHaveBeenCalledWith({
        workspace_id: 'ws1',
        domain: 'mail.example.com',
        state: 'active',
        state_reason: 'Bird accepted the logins again'
      })
    )
  })

  it('shows no Release for the gate\'s or a listing\'s hold, and says who releases it', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [
        makeView({
          state: 'held_gate',
          state_reason: 'the gate\'s own words',
          state_resumes_at: '2026-12-13T00:00:00Z'
        }),
        makeView({ domain: 'shop.example.org', state: 'held_blocklist', state_reason: 'listed' })
      ]
    })
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: 'Edit mail.example.com' }))
    const block = await screen.findByTestId('sender-domain-hold-block')
    expect(within(block).getByText('Starts again by itself at 10:00 (00:00 UTC)')).toBeInTheDocument()
    expect(within(block).getByText(/the gate's own words/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Release' })).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    await user.click(screen.getByRole('button', { name: 'Edit shop.example.org' }))
    expect(await screen.findByText(/off the blocklist/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Release' })).not.toBeInTheDocument()
  })

  it('a member who cannot manage sees the state but no button', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    const user = userEvent.setup()
    renderPage({ canManage: false })

    await user.click(await screen.findByRole('button', { name: 'Details of mail.example.com' }))
    expect(await screen.findByTestId('sender-domain-hold-block')).toHaveTextContent('active')
    expect(screen.queryByRole('button', { name: 'Hold this domain' })).not.toBeInTheDocument()
  })
})

describe('SenderDomainsSettings: what the rows add up to', () => {
  const sends = (sent: number, bounced: number) => ({
    last_24h: { sent, delivered: sent - bounced, deferred: 0, bounced }
  })

  it('counts the held domains and the ones at the bounce gate: 5% itself is, a handful of sends is not', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [
        makeView({ domain: 'a.example.com', state: 'held_gate', ...sends(764, 47) }),
        makeView({ domain: 'b.example.com', ...sends(100, 5) }),
        makeView({ domain: 'c.example.com', ...sends(0, 0) }),
        makeView({ domain: 'e.example.com', ...sends(1000, 49) }),
        // Too few sends for the gate to judge.
        makeView({ domain: 'd.example.com', ...sends(99, 33) })
      ]
    })
    renderPage()

    const summary = await screen.findByTestId('sender-domains-summary')
    expect(summary).toHaveTextContent('5 domains·1 held·2 at the 5% bounce gate')
    expect(screen.getByText('6.2%').closest('.ant-tag')).not.toBeNull()
    expect(screen.getByText('5.0%').closest('.ant-tag')).not.toBeNull()
    expect(screen.getByText('4.9%').closest('.ant-tag')).toBeNull()
    expect(screen.getByText('33.3%').closest('.ant-tag')).toBeNull()
  })

  it("says who holds a domain by name and since when on the workspace's clock", async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [
        // 20:00 UTC on the 1st is the 2nd in Brisbane.
        makeView({ state: 'held_manual', state_by: 'u-adrian', state_since: '2026-12-01T20:00:00Z' }),
        makeView({
          domain: 'left.example.com',
          state: 'held_manual',
          state_by: 'u-gone',
          state_since: '2026-12-01T20:00:00Z'
        })
      ]
    })
    renderPage()

    expect(await screen.findByText('by adrian · 2 Dec')).toBeInTheDocument()
    expect(screen.getByText('since 2 Dec')).toBeInTheDocument()
    expect(screen.queryByText(/u-gone/)).not.toBeInTheDocument()
  })

  it('never shows a bare dash for a domain nothing has been written about', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [makeView({ has_record: false, integrations: [], ...sends(0, 0) })]
    })
    const user = userEvent.setup()
    const { baseElement } = renderPage()

    await user.click(await screen.findByRole('button', { name: 'Edit mail.example.com' }))
    await screen.findByTestId('sender-domain-facts')
    expect(baseElement.textContent).not.toContain('\u2014')
  })

  it('says there is no domain yet instead of showing an empty table', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [] })
    renderPage()
    expect(await screen.findByText(/No sending domain yet/)).toBeInTheDocument()
  })

  it('is cards on a phone, the held domains first', async () => {
    setViewportNarrow(true)
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [
        makeView({ domain: 'free.example.com' }),
        makeView({ domain: 'held.example.com', state: 'held_manual', state_reason: 'x' })
      ]
    })
    const user = userEvent.setup()
    renderPage()

    const cards = await screen.findAllByTestId('sender-domain-card')
    expect(cards.map((card) => card.getAttribute('aria-label'))).toEqual([
      'held.example.com',
      'free.example.com'
    ])
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    await user.click(within(cards[0]).getByRole('button', { name: 'Edit' }))
    expect(await screen.findByTestId('sender-domain-hold-block')).toBeInTheDocument()
  })

  it('warns that releasing a listed domain does not make it send', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [
        makeView({ state: 'held_manual', state_reason: 'x', blocklist_status: 'listed' })
      ]
    })
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: 'Edit mail.example.com' }))
    await user.click(await screen.findByRole('button', { name: 'Release' }))
    expect(await screen.findByText(/stays held until it is off the list/)).toBeInTheDocument()
  })

  it('shows why a hold was refused, and keeps the reason typed', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    vi.mocked(senderDomainService.update).mockRejectedValue(new Error('This domain is held by the gate'))
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: 'Edit mail.example.com' }))
    await user.click(await screen.findByRole('button', { name: 'Hold this domain' }))
    await user.type(await screen.findByTestId('hold-reason'), 'logins refused')
    await user.click(screen.getByRole('button', { name: 'Hold domain' }))

    expect(await screen.findByText('This domain is held by the gate')).toBeInTheDocument()
    expect(screen.getByTestId('hold-reason')).toHaveValue('logins refused')
  })

  it('says that holding a domain without a cap gives it one, and only then', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [makeView({ domain: 'new.example.com', has_record: false }), makeView()]
    })
    const user = userEvent.setup()
    renderPage()

    await user.click(await screen.findByRole('button', { name: 'Edit new.example.com' }))
    await user.click(await screen.findByRole('button', { name: 'Hold this domain' }))
    expect(await screen.findByText(/gives it one: 480 emails a day/)).toBeInTheDocument()
  })
})

describe('SenderDomainsSettings: what a release will do, said before it', () => {
  const counts = {
    released_waiting: 1203,
    cancelled: 2,
    cancelled_self_excluded: 2,
    cancelled_disabled: 1,
    already_going_out: 0
  }
  const openRelease = async (view: SenderDomainView) => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [view] })
    const user = userEvent.setup()
    renderPage()
    await user.click(await screen.findByRole('button', { name: 'Edit mail.example.com' }))
    await user.click(await screen.findByRole('button', { name: 'Release' }))
    return user
  }

  it('asks the server without writing, and shows both numbers by the total', async () => {
    vi.mocked(senderDomainService.update).mockResolvedValue({ sender_domain: makeView(), release: counts })
    await openRelease(makeView({ state: 'held_manual', state_reason: 'x' }))

    const numbers = await screen.findByTestId('release-numbers')
    expect(numbers).toHaveTextContent('1203 waiting emails go out, within the daily limits.')
    expect(numbers).toHaveTextContent('2 emails are cancelled')
    expect(vi.mocked(senderDomainService.update).mock.calls).toEqual([
      [{ workspace_id: 'ws1', domain: 'mail.example.com', state: 'active', preview: true }]
    ])
  })

  it('still lets the release go when the numbers cannot be read, and says so', async () => {
    vi.mocked(senderDomainService.update).mockRejectedValueOnce(new Error('timeout'))
    vi.mocked(senderDomainService.update).mockResolvedValue({ sender_domain: makeView(), release: counts })
    const user = await openRelease(makeView({ state: 'held_manual', state_reason: 'x' }))

    expect(await screen.findByText(/could not be counted/)).toBeInTheDocument()
    await user.type(screen.getByTestId('hold-reason'), 'logins work')
    const modal = screen.getByTestId('hold-reason').closest('.ant-modal') as HTMLElement
    await user.click(within(modal).getByRole('button', { name: 'Release' }))
    await waitFor(() =>
      expect(senderDomainService.update).toHaveBeenLastCalledWith({
        workspace_id: 'ws1',
        domain: 'mail.example.com',
        state: 'active',
        state_reason: 'logins work'
      })
    )
  })

  it('stays a release when somebody else released the domain meanwhile, and asks again after a cancel', async () => {
    const heldView = makeView({ state: 'held_manual', state_reason: 'x' })
    vi.mocked(senderDomainService.update).mockResolvedValue({ sender_domain: makeView(), release: counts })
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [heldView] })
    const user = userEvent.setup()
    const { queryClient } = renderPage()
    await user.click(await screen.findByRole('button', { name: 'Edit mail.example.com' }))
    await user.click(await screen.findByRole('button', { name: 'Release' }))
    await screen.findByTestId('release-numbers')

    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    await queryClient.invalidateQueries()
    await waitFor(() =>
      expect(screen.getByTestId('sender-domain-hold-block')).toHaveTextContent('active')
    )
    expect(screen.getByText('Release this domain?')).toBeInTheDocument()
    expect(screen.queryByText('Hold this domain?')).not.toBeInTheDocument()
  })

  it('cannot be confirmed before the numbers are there', async () => {
    let answer: (value: never) => void = () => undefined
    vi.mocked(senderDomainService.update).mockReturnValue(
      new Promise<never>((resolve) => {
        answer = resolve
      })
    )
    const user = await openRelease(makeView({ state: 'held_manual', state_reason: 'x' }))
    await user.type(await screen.findByTestId('hold-reason'), 'logins work')
    const modal = screen.getByTestId('hold-reason').closest('.ant-modal') as HTMLElement
    expect(within(modal).getByRole('button', { name: 'Release' })).toBeDisabled()
    answer({ sender_domain: makeView(), release: counts } as never)
    await waitFor(() => expect(within(modal).getByRole('button', { name: 'Release' })).toBeEnabled())
  })

  it('counts nothing for a hold, nor for a listed domain, which stays held', async () => {
    await openRelease(makeView({ state: 'held_manual', state_reason: 'x', blocklist_status: 'listed' }))
    expect(await screen.findByText(/stays held until it is off the list/)).toBeInTheDocument()
    expect(senderDomainService.update).not.toHaveBeenCalled()
  })

  it('says that raising a cap from 0 lets the waiting mail go', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView({ daily_cap: 0 })] })
    const user = userEvent.setup()
    renderPage()
    await user.click(await screen.findByRole('button', { name: 'Edit mail.example.com' }))
    const cap = await screen.findByLabelText('Cap per day')
    await user.clear(cap)
    await user.type(cap, '500')
    expect(await screen.findByTestId('cap-change')).toHaveTextContent(/Waiting emails start going out/)
  })
})

describe('SenderDomainsSettings: the night pause of a domain', () => {
  const follows: Partial<SenderDomainView> = {
    night_pause: { mode: 'follow' },
    night_pause_in_force: { mode: 'hours', from: '01:00', to: '08:00', source: 'workspace', paused_now: false }
  }
  const openPause = async (view: SenderDomainView, canManage = true) => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [view] })
    vi.mocked(senderDomainService.update).mockResolvedValue({ sender_domain: view })
    vi.mocked(nightPauseApi.set).mockResolvedValue({ night_pause: { mode: 'never' }, night_pause_in_force: follows.night_pause_in_force! })
    vi.mocked(nightPauseApi.list).mockResolvedValue({
      workspace: {
        rule: { mode: 'hours', from: '01:00', to: '08:00', time_zone: 'Australia/Brisbane' },
        in_force: follows.night_pause_in_force!
      },
      items: [
        { type: 'sender', id: 'other.example.com', name: 'other.example.com', night_pause: { mode: 'never' } },
        { type: 'automation', id: 'f1', name: 'Welcome series', night_pause: { mode: 'never' } }
      ]
    })
    const user = userEvent.setup()
    renderPage({ canManage })
    await user.click(await screen.findByText(view.domain))
    await screen.findByTestId('sender-domain-hold-block')
    return user
  }

  it('says what is in force, and which flows keep their own', async () => {
    await openPause(makeView(follows))
    const card = await screen.findByTestId('sender-night-pause')
    expect(within(card).getByRole('radio', { name: 'Follow Sending rules' })).toBeChecked()
    expect(card).toHaveTextContent('Pauses 01:00 to 08:00, from Sending rules.')
    expect(card).toHaveTextContent('Flows and broadcasts with their own setting keep it, also from this sender: Welcome series.')
    expect(card).not.toHaveTextContent('other.example.com')
  })

  it('saves the pause on its own when nothing else changed', async () => {
    const user = await openPause(makeView(follows))
    await user.click(await screen.findByRole('radio', { name: 'Never pause' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(nightPauseApi.set).toHaveBeenCalledWith({ workspace_id: 'ws1', kind: 'sender', id: 'mail.example.com', mode: 'never' })
    )
    expect(senderDomainService.update).not.toHaveBeenCalled()
  })

  it('saves a changed cap without naming the pause', async () => {
    const user = await openPause(makeView(follows))
    const cap = screen.getByLabelText('Cap per day')
    await user.clear(cap)
    await user.type(cap, '600')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(senderDomainService.update).toHaveBeenCalledTimes(1))
    expect(nightPauseApi.set).not.toHaveBeenCalled()
  })

  it('stays open with the reason when the pause cannot be saved', async () => {
    const user = await openPause(makeView(follows))
    vi.mocked(nightPauseApi.set).mockRejectedValue(new Error('no such sender'))
    await user.click(await screen.findByRole('radio', { name: 'Never pause' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('no such sender')).toBeInTheDocument()
    expect(screen.getByTestId('sender-night-pause')).toBeInTheDocument()
  })

  it('can be read without the right to change it', async () => {
    await openPause(makeView(follows), false)
    expect(await screen.findByRole('radio', { name: 'Never pause' })).toBeDisabled()
  })

  it('is not there for a server without it', async () => {
    await openPause(makeView())
    expect(screen.queryByTestId('sender-night-pause')).not.toBeInTheDocument()
    expect(nightPauseApi.list).not.toHaveBeenCalled()
  })
})
