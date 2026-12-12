import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { Sender } from '../../services/api/types'
import { SenderGroupsTable } from './SenderGroupsTable'
import { senderDomainService } from '../../services/api/senderDomains'
import type { SenderDomainView } from '../../services/api/senderDomains'

// The state's date is read on the workspace's clock: Kiritimati is a day ahead of every
// browser zone these tests run in when the hold below begins.
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({
    workspaces: [{ id: 'ws1', settings: { timezone: 'Pacific/Kiritimati' } }]
  })
}))

vi.mock('../../services/api/senderDomains', () => ({
  senderDomainService: {
    list: vi.fn(),
    update: vi.fn()
  }
}))

i18n.loadAndActivate({ locale: 'en', messages: {} })

beforeEach(() => {
  vi.clearAllMocks()
})

const sender = (id: string, email: string, notes: Partial<Sender> = {}): Sender => ({
  id,
  email,
  name: email.split('@')[0],
  is_default: false,
  ...notes
})

// The table asks for the domain records through the query client even when the caller
// names no workspace (it asks nothing then), so the harness holds one for every render.
const renderTable = (senders: Sender[]) => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } }
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <SenderGroupsTable senders={senders} />
      </I18nProvider>
    </QueryClientProvider>
  )
}

// The body rows: each one a group of senders.
const bodyRows = () =>
  screen.getAllByRole('row').filter((row) => row.classList.contains('ant-table-row'))

describe('SenderGroupsTable', () => {
  it('headed Sender, Leaves through and Used for', () => {
    renderTable([sender('1', 'a@x.com')])

    const headers = screen.getAllByRole('columnheader').map((header) => header.textContent)
    expect(headers).toEqual(['Sender', 'Leaves through', 'Used for'])
  })

  it('lists senders with the same texts in one row, and a different route in another', () => {
    renderTable([
      sender('1', 'promo@kangapokies1.com', {
        route: 'UniOne EU1',
        purpose: "Kanga's official domain"
      }),
      sender('2', 'hi@mail.royalreels.com', {
        route: 'Postal, mail-dispatch.org',
        purpose: 'Old-brand domains for archive players'
      }),
      sender('3', 'hi@mail.thepokies.com', {
        route: 'Postal, mail-dispatch.org',
        purpose: 'Old-brand domains for archive players'
      }),
      sender('4', 'hi@mail.reelspokies.com', {
        route: 'Postal, mail-dispatch.org',
        purpose: 'Old-brand domains for archive players'
      })
    ])

    const rows = bodyRows()
    expect(rows).toHaveLength(2)

    expect(within(rows[0]).getByText('promo <promo@kangapokies1.com>')).toBeInTheDocument()
    expect(within(rows[0]).getByText('UniOne EU1')).toBeInTheDocument()
    expect(within(rows[0]).getByText("Kanga's official domain")).toBeInTheDocument()

    const archive = within(rows[1])
    expect(archive.getByText('hi <hi@mail.royalreels.com>')).toBeInTheDocument()
    expect(archive.getByText('hi <hi@mail.thepokies.com>')).toBeInTheDocument()
    expect(archive.getByText('hi <hi@mail.reelspokies.com>')).toBeInTheDocument()
    expect(archive.getByText('Postal, mail-dispatch.org')).toBeInTheDocument()
    expect(archive.getByText('Old-brand domains for archive players')).toBeInTheDocument()
  })

  it('puts the senders with no texts last, with an em dash in both text columns', () => {
    renderTable([
      sender('1', 'plain@x.com'),
      sender('2', 'promo@x.com', { route: 'UniOne EU1', purpose: 'Official' }),
      sender('3', 'plain2@x.com')
    ])

    const rows = bodyRows()
    expect(rows).toHaveLength(2)
    expect(within(rows[0]).getByText('UniOne EU1')).toBeInTheDocument()

    const last = within(rows[1])
    expect(last.getByText('plain <plain@x.com>')).toBeInTheDocument()
    expect(last.getByText('plain2 <plain2@x.com>')).toBeInTheDocument()
    expect(last.getAllByText('\u2014')).toHaveLength(2)
  })

  it('shows one row of em dashes for senders that were never described', () => {
    renderTable([sender('1', 'a@x.com'), sender('2', 'b@x.com')])

    const rows = bodyRows()
    expect(rows).toHaveLength(1)
    expect(within(rows[0]).getAllByText('\u2014')).toHaveLength(2)
  })

  it('shows an em dash only in the column a group has no text for', () => {
    renderTable([sender('1', 'a@x.com', { route: 'Postal' })])

    const row = within(bodyRows()[0])
    expect(row.getByText('Postal')).toBeInTheDocument()
    expect(row.getAllByText('\u2014')).toHaveLength(1)
  })

  it('marks the default sender', () => {
    renderTable([
      sender('1', 'a@x.com', { is_default: true, route: 'Postal' }),
      sender('2', 'b@x.com', { route: 'Postal' })
    ])

    const row = within(bodyRows()[0])
    expect(row.getAllByText('Default')).toHaveLength(1)
    expect(row.getByText('a <a@x.com>').closest('.ant-tag')).toHaveTextContent('Default')
    expect(row.getByText('b <b@x.com>').closest('.ant-tag')).not.toHaveTextContent('Default')
  })

  it('lays 17 senders out as wrapping chips in the rows of their groups', () => {
    const many = Array.from({ length: 17 }, (_, i) =>
      sender(`s${i}`, `n${i}@mail.example.com`, { route: 'Postal', purpose: 'Old brands' })
    )

    renderTable(many)

    const rows = bodyRows()
    expect(rows).toHaveLength(1)
    const chips = within(rows[0]).getByTestId('sender-group-addresses')
    expect(chips).toHaveClass('flex-wrap')
    expect(chips.querySelectorAll('.ant-tag')).toHaveLength(17)
  })
})

const makeView = (domain: string, state: string, reason?: string): SenderDomainView => ({
  domain,
  daily_cap: 480,
  state,
  state_reason: reason,
  state_since: '2026-12-11T10:30:00Z',
  state_by: 'user-7',
  has_record: true,
  updated_at: '2026-12-10T00:05:00Z',
  updated_by: 'migration',
  integrations: [],
  pools: [],
  last_24h: { sent: 0, delivered: 0, deferred: 0, bounced: 0 }
})

// The table with the state column, as the integration card renders it: the workspace named,
// a list that answers the domain records the senders' domains are held by.
const renderStateful = async (senders: Sender[], views: SenderDomainView[], canManage = true) => {
  vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: views })
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } }
  })
  render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <SenderGroupsTable senders={senders} workspaceId="ws1" canManage={canManage} />
      </I18nProvider>
    </QueryClientProvider>
  )
  await screen.findAllByText('State')
  await vi.waitFor(() => expect(senderDomainService.list).toHaveBeenCalled())
}

describe('SenderGroupsTable — the state of each sender\'s domain', () => {
  const senders = (): Sender[] => [
    sender('s-one', 'news@bird.example'),
    sender('s-two', 'promo@live.example')
  ]

  it('shows each sender with the state of its own domain, held or active', async () => {
    await renderStateful(senders(), [
      makeView('bird.example', 'held_manual', 'Bird refusing logins, 11 Dec'),
      makeView('live.example', 'active')
    ])

    const held = await screen.findByTestId('sender-state-news@bird.example')
    await vi.waitFor(() =>
      expect(within(held).getByTestId('sender-domain-state')).toHaveTextContent('Held')
    )
    const live = screen.getByTestId('sender-state-promo@live.example')
    expect(within(live).getByTestId('sender-domain-state')).toHaveTextContent('Active')
  })

  it('dates the hold on the workspace clock, not the browser one', async () => {
    await renderStateful(senders(), [makeView('bird.example', 'held_manual', 'Bird refusing logins')])

    const held = await screen.findByTestId('sender-state-news@bird.example')
    await userEvent.hover(await within(held).findByTestId('sender-domain-state'))

    // 10:30 UTC on the 11th is half past midnight on the 12th in the workspace's zone.
    const onTheWorkspaceClock = new Date('2026-12-12T12:00:00Z').toLocaleDateString(undefined, {
      timeZone: 'UTC'
    })
    expect(await screen.findByTestId('sender-domain-state-detail')).toHaveTextContent(
      onTheWorkspaceClock
    )
  })

  it('holds a domain through the button, with the reason it asks for', async () => {
    vi.mocked(senderDomainService.update).mockResolvedValue({
      sender_domain: makeView('bird.example', 'held_manual')
    })
    await renderStateful(senders(), [
      makeView('bird.example', 'active'),
      makeView('live.example', 'active')
    ])
    const user = userEvent.setup()

    const row = await screen.findByTestId('sender-state-news@bird.example')
    await user.click(await within(row).findByRole('button', { name: 'Hold this domain' }))
    const modal = await screen.findByRole('dialog')
    expect(within(modal).getByText(/Transactional mail is not held/)).toBeInTheDocument()
    await user.type(within(modal).getByTestId('hold-reason'), 'Bird refusing logins, 11 Dec')
    await user.click(within(modal).getByRole('button', { name: 'Hold' }))

    await vi.waitFor(() =>
      expect(senderDomainService.update).toHaveBeenCalledWith({
        workspace_id: 'ws1',
        domain: 'bird.example',
        state: 'held_manual',
        state_reason: 'Bird refusing logins, 11 Dec'
      })
    )
  })

  it('will not hold without a reason', async () => {
    await renderStateful(senders(), [makeView('bird.example', 'active')])
    const user = userEvent.setup()

    const row = await screen.findByTestId('sender-state-news@bird.example')
    await user.click(await within(row).findByRole('button', { name: 'Hold this domain' }))
    const modal = await screen.findByRole('dialog')

    expect(within(modal).getByRole('button', { name: 'Hold' })).toBeDisabled()
    expect(senderDomainService.update).not.toHaveBeenCalled()
  })

  it('releases a manual hold through the button, asking why: the release is audited with its reason', async () => {
    vi.mocked(senderDomainService.update).mockResolvedValue({
      sender_domain: makeView('bird.example', 'active')
    })
    await renderStateful(senders(), [
      makeView('bird.example', 'held_manual', 'Bird refusing logins, 11 Dec'),
      makeView('live.example', 'active')
    ])
    const user = userEvent.setup()

    const row = await screen.findByTestId('sender-state-news@bird.example')
    await user.click(await within(row).findByRole('button', { name: 'Release' }))
    const modal = await screen.findByRole('dialog')
    expect(within(modal).getByRole('button', { name: 'Release' })).toBeDisabled()
    await user.type(within(modal).getByTestId('hold-reason'), 'Bird accepted the logins again')
    await user.click(within(modal).getByRole('button', { name: 'Release' }))

    await vi.waitFor(() =>
      expect(senderDomainService.update).toHaveBeenCalledWith({
        workspace_id: 'ws1',
        domain: 'bird.example',
        state: 'active',
        state_reason: 'Bird accepted the logins again'
      })
    )
  })

  it('offers no Release for the controllers\' holds, and says who releases them', async () => {
    await renderStateful(senders(), [
      makeView('bird.example', 'held_gate', 'the gate\'s own words'),
      makeView('live.example', 'held_blocklist', 'listed on a domain blocklist')
    ])

    const gate = await screen.findByTestId('sender-state-news@bird.example')
    await vi.waitFor(() =>
      expect(within(gate).getByText('Released by the warm-up gate')).toBeInTheDocument()
    )
    expect(within(gate).queryByRole('button')).not.toBeInTheDocument()

    const listing = screen.getByTestId('sender-state-promo@live.example')
    expect(within(listing).getByText('Released when the domain is delisted')).toBeInTheDocument()
    expect(within(listing).queryByRole('button')).not.toBeInTheDocument()
  })

  it('a sender whose domain no record holds sends as it always did', async () => {
    await renderStateful([sender('s-one', 'news@unrecorded.example')], [])

    const row = await screen.findByTestId('sender-state-news@unrecorded.example')
    expect(within(row).getByText('Sends as it always did')).toBeInTheDocument()
    expect(within(row).queryByRole('button')).not.toBeInTheDocument()
  })

  it('without the workspace, the table is the read view it always was and asks for nothing', () => {
    renderTable(senders())

    expect(screen.queryByText('State')).not.toBeInTheDocument()
    expect(screen.getByText('Leaves through')).toBeInTheDocument()
    expect(senderDomainService.list).not.toHaveBeenCalled()
  })

  it('a member who cannot manage sees the state but no button', async () => {
    await renderStateful([sender('s-one', 'news@bird.example')], [
      makeView('bird.example', 'held_manual', 'Bird refusing logins, 11 Dec')
    ], false)

    const held = await screen.findByTestId('sender-state-news@bird.example')
    await vi.waitFor(() =>
      expect(within(held).getByTestId('sender-domain-state')).toHaveTextContent('Held')
    )
    expect(within(held).queryByRole('button')).not.toBeInTheDocument()
  })
})
