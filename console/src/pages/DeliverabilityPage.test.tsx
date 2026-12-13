import '../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App, ConfigProvider } from 'antd'
import { ReactNode } from 'react'
import { DeliverabilityPage } from './DeliverabilityPage'
import { getDailyStats, getTopBounceReasons } from '../services/api/deliverability'
import { DEFAULT_SENDING_RULES } from '../hooks/useSendingRules'
import { workspaceService } from '../services/api/workspace'
import type { SendingRules } from '../services/api/types'

const state = vi.hoisted(() => ({
  days: [
    {
      date: '2026-12-07',
      sent: 100,
      delivered: 90,
      bounce_hard: 5,
      bounce_soft: 3,
      complaint: 2
    }
  ],
  reasons: [{ reason: '5.1.1 mailbox not found', count: 12 }],
  addresses: [
    {
      email: 'hard@example.com',
      status: 'bounced',
      list_count: 1,
      reason: 'hardbounce unione 5.1.1 mailbox not found',
      date: '2026-12-06T09:00:00Z',
      lists: [
        {
          email: 'hard@example.com',
          list_id: 'l1',
          status: 'bounced',
          reason: 'hardbounce unione 5.1.1 mailbox not found',
          date: '2026-12-06T09:00:00Z'
        }
      ]
    }
  ]
}))

vi.mock('@tanstack/react-router', async () => {
  const actual = await vi.importActual('@tanstack/react-router')
  return {
    ...actual,
    useParams: () => ({ workspaceId: 'ws-1' })
  }
})

vi.mock('../services/api/deliverability', () => ({
  getDailyStats: vi.fn().mockResolvedValue({ days: state.days }),
  getTopBounceReasons: vi.fn().mockResolvedValue({ reasons: state.reasons }),
  listSuppressedByAddress: vi.fn().mockResolvedValue({ addresses: state.addresses, has_more: false })
}))

vi.mock('../services/api/workspace', () => ({
  workspaceService: { getSendingRules: vi.fn() }
}))

vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws-1', settings: { timezone: 'Australia/Brisbane' } }] }),
  useWorkspacePermissions: () => ({
    permissions: { lists: { read: true, write: true }, contacts: { read: true, write: true } },
    loading: false
  })
}))

const Wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
    <ConfigProvider>
      <App>{children}</App>
    </ConfigProvider>
  </QueryClientProvider>
)

const sendingRulesWith = (thresholds: Partial<SendingRules['deliverability_thresholds']>) => ({
  sending_rules: {
    ...DEFAULT_SENDING_RULES,
    deliverability_thresholds: { ...DEFAULT_SENDING_RULES.deliverability_thresholds, ...thresholds }
  },
  defaults: DEFAULT_SENDING_RULES
})

// A table cell by its whole text, so a count and its rate in one cell read as one figure.
const cellsWithText = (text: string) =>
  screen.getAllByText((_, element) => element?.tagName === 'TD' && element.textContent === text)
const cellText = (text: string) => {
  const cells = cellsWithText(text)
  expect(cells).toHaveLength(1)
  return cells[0]
}

describe('DeliverabilityPage', () => {
  beforeEach(() => {
    vi.mocked(workspaceService.getSendingRules).mockReset()
    vi.mocked(workspaceService.getSendingRules).mockResolvedValue(sendingRulesWith({}))
    vi.mocked(getDailyStats).mockReset()
    vi.mocked(getTopBounceReasons).mockReset()
    vi.mocked(getDailyStats).mockResolvedValue({ days: state.days })
    vi.mocked(getTopBounceReasons).mockResolvedValue({ reasons: state.reasons })
  })

  it('renders the daily outcomes, the top bounce reasons and the suppressed rows', async () => {
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    await waitFor(() => expect(screen.getByText('2026-12-07')).toBeInTheDocument())
    // Rates are derived client-side from the counts, each beside its count in one cell.
    expect(cellText('90 · 90%')).toBeInTheDocument()
    // (this day's 5% hard bounces and 2% complaints are at or over their red limits, and say so)
    expect(cellText('5 · 5.0%High')).toBeInTheDocument()
    expect(cellText('3 · 3.0%')).toBeInTheDocument()
    expect(cellText('2 · 2.0%High')).toBeInTheDocument()
    expect(screen.getByText('5.1.1 mailbox not found')).toBeInTheDocument()
    expect(await screen.findByText('hard@example.com')).toBeInTheDocument()
  })
  it('says what the page covers, including the unsubscribed', async () => {
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    expect(
      await screen.findByText('Daily delivery outcomes, and the contacts who bounced, complained or unsubscribed.')
    ).toBeInTheDocument()
  })

  it('asks for the days of the workspace, not of UTC or of this computer', async () => {
    vi.useFakeTimers({ now: new Date('2026-12-12T15:30:00Z'), toFake: ['Date'] })
    try {
      render(<DeliverabilityPage />, { wrapper: Wrapper })
      // 15:30 UTC on the 12th is 01:30 on the 13th in Brisbane
      await waitFor(() => expect(getDailyStats).toHaveBeenCalledWith('ws-1', '2026-12-07', '2026-12-13', 'Australia/Brisbane'))
      expect(getTopBounceReasons).toHaveBeenCalledWith('ws-1', '2026-12-07', '2026-12-13', 'Australia/Brisbane', 10)
    } finally {
      vi.useRealTimers()
    }
  })

  it('says "Not reported", not zero, for a day nothing came back about', async () => {
    const day = { delivered: 0, bounce_hard: 0, bounce_soft: 0, complaint: 0 }
    vi.mocked(getDailyStats).mockResolvedValue({
      days: [
        { date: '2026-12-11', sent: 500, ...day },
        { date: '2026-12-12', sent: 500, ...day, delivered: 498 }
      ]
    } as never)
    render(<DeliverabilityPage />, { wrapper: Wrapper })
    const row = (await screen.findByText('2026-12-11')).closest('tr') as HTMLElement
    expect(within(row).getAllByText('Not reported')).toHaveLength(4)
    const other = screen.getByText('2026-12-12').closest('tr') as HTMLElement
    expect(within(other).queryByText('Not reported')).not.toBeInTheDocument()
  })

  // On this page an empty table is the good outcome: it says which, instead of "No data"
  it('says an empty period is empty, not "No data"', async () => {
    vi.mocked(getDailyStats).mockResolvedValue({ days: [] })
    vi.mocked(getTopBounceReasons).mockResolvedValue({ reasons: [] })
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    expect(await screen.findByText('No emails were sent in this period')).toBeInTheDocument()
    expect(screen.getByText('No bounces in this period')).toBeInTheDocument()
  })

  // Eight columns of counts and rates forced a sideways scroll: each count now shares a
  // cell with its rate, leaving Date, Sent, Delivered, Hard bounces, Soft bounces and
  // Complaints.
  it('shows six columns, with each count and its rate in one cell', async () => {
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    await waitFor(() => expect(screen.getByText('2026-12-07')).toBeInTheDocument())
    const card = screen.getByText('Daily outcomes').closest('.ant-card') as HTMLElement
    const headers = within(card)
      .getAllByRole('columnheader')
      .map((header) => header.textContent)
    expect(headers).toEqual([
      'Date',
      'Sent',
      'Delivered',
      'Hard bounces',
      'Soft bounces',
      'Complaints'
    ])
  })

  it('shows the no-data dash instead of a rate for a day that sent nothing', async () => {
    vi.mocked(getDailyStats).mockResolvedValue({
      days: [{ date: '2026-12-06', sent: 0, delivered: 0, bounce_hard: 0, bounce_soft: 0, complaint: 0 }]
    })
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    await waitFor(() => expect(screen.getByText('2026-12-06')).toBeInTheDocument())
    // Delivered, hard bounces, soft bounces and complaints
    expect(cellsWithText('0 · –')).toHaveLength(4)
  })

  // The one risky figure per day is marked with a word as well as a colour
  describe('rates over their limit', () => {
    const dayOf = (over: Record<string, number>) => ({
      date: '2026-12-05',
      sent: 1000,
      delivered: 950,
      bounce_hard: 0,
      bounce_soft: 0,
      complaint: 0,
      ...over
    })
    const rowOf = (date: string) => screen.getByText(date).closest('tr') as HTMLElement
    // The status the thresholds paint on a row's complaint and hard bounce figures
    const statusesOf = (date: string) => {
      const row = rowOf(date)
      const headers = Array.from(row.closest('table')?.querySelectorAll('thead th') ?? []).map(
        (th) => th.textContent
      )
      const flagged = (title: string) => {
        const cell = row.querySelectorAll('td')[headers.indexOf(title)]
        return cell.querySelector('[data-rate-status]')?.getAttribute('data-rate-status') ?? 'ok'
      }
      return { complaint: flagged('Complaints'), hardBounce: flagged('Hard bounces') }
    }
    // 0.2% complaints and 1% hard bounces, 0.4% and 6%, and a day that sent nothing
    const threeDays = [
      { date: '2026-12-05', sent: 1000, delivered: 980, bounce_hard: 10, bounce_soft: 0, complaint: 2 },
      { date: '2026-12-06', sent: 1000, delivered: 900, bounce_hard: 60, bounce_soft: 0, complaint: 4 },
      { date: '2026-12-07', sent: 0, delivered: 0, bounce_hard: 0, bounce_soft: 0, complaint: 0 }
    ]

    it('colours the rates by the default thresholds when the owners saved none', async () => {
      vi.mocked(getDailyStats).mockResolvedValue({ days: threeDays })
      render(<DeliverabilityPage />, { wrapper: Wrapper })

      await waitFor(() => expect(screen.getByText('2026-12-05')).toBeInTheDocument())
      await waitFor(() => expect(statusesOf('2026-12-06').complaint).toBe('red'))

      // 0.2% sits between the default amber (0.1) and red (0.3) numbers; 1% is under the 2% amber
      expect(statusesOf('2026-12-05')).toEqual({ complaint: 'amber', hardBounce: 'ok' })
      expect(statusesOf('2026-12-06')).toEqual({ complaint: 'red', hardBounce: 'red' })
      expect(statusesOf('2026-12-07')).toEqual({ complaint: 'ok', hardBounce: 'ok' })
    })

    it('colours the rates by the thresholds the workspace saved, not by numbers of its own', async () => {
      vi.mocked(workspaceService.getSendingRules).mockResolvedValue(
        sendingRulesWith({
          complaint_amber_pct: 0.25,
          complaint_red_pct: 0.5,
          hard_bounce_amber_pct: 0.5,
          hard_bounce_red_pct: 2
        })
      )
      vi.mocked(getDailyStats).mockResolvedValue({ days: threeDays })
      render(<DeliverabilityPage />, { wrapper: Wrapper })

      await waitFor(() => expect(workspaceService.getSendingRules).toHaveBeenCalledWith('ws-1'))
      await waitFor(() => expect(statusesOf('2026-12-05').hardBounce).toBe('amber'))

      expect(statusesOf('2026-12-05')).toEqual({ complaint: 'ok', hardBounce: 'amber' })
      expect(statusesOf('2026-12-06')).toEqual({ complaint: 'amber', hardBounce: 'red' })
    })

    it('keeps showing the table, on the default thresholds, when the rules cannot be read', async () => {
      vi.mocked(workspaceService.getSendingRules).mockRejectedValue(new Error('403'))
      vi.mocked(getDailyStats).mockResolvedValue({ days: threeDays })
      render(<DeliverabilityPage />, { wrapper: Wrapper })

      await waitFor(() => expect(screen.getByText('2026-12-05')).toBeInTheDocument())
      expect(statusesOf('2026-12-05')).toEqual({ complaint: 'amber', hardBounce: 'ok' })
    })

    // The colour alone is not the warning: the word is, and it says how bad
    it('also writes the word, Elevated for amber and High for red, beside the figure', async () => {
      vi.mocked(getDailyStats).mockResolvedValue({ days: threeDays })
      render(<DeliverabilityPage />, { wrapper: Wrapper })

      await waitFor(() => expect(screen.getByText('2026-12-05')).toBeInTheDocument())
      expect(within(rowOf('2026-12-05')).getAllByText(/^(Elevated|High)$/).map((tag) => tag.textContent)).toEqual(['Elevated'])
      expect(within(rowOf('2026-12-06')).getAllByText(/^(Elevated|High)$/).map((tag) => tag.textContent)).toEqual(['High', 'High'])
      expect(within(rowOf('2026-12-07')).queryByText(/^(Elevated|High)$/)).not.toBeInTheDocument()
    })

    it('puts the word in the cell of the rate it judges, and no other', async () => {
      vi.mocked(getDailyStats).mockResolvedValue({ days: [dayOf({ complaint: 5 })] })
      render(<DeliverabilityPage />, { wrapper: Wrapper })

      const cell = await screen.findByText('High')
      expect(cell.closest('td')).toHaveTextContent('5 · 0.5%High')
      // The delivered, bounce and soft-bounce cells carry no word
      const table = cell.closest('table') as HTMLElement
      expect(within(table).getAllByText(/Elevated|High/)).toHaveLength(1)
    })

    it('states the limits it uses, the workspace saved ones, under the table', async () => {
      vi.mocked(workspaceService.getSendingRules).mockResolvedValue(
        sendingRulesWith({ complaint_amber_pct: 0.25, complaint_red_pct: 0.5 })
      )
      render(<DeliverabilityPage />, { wrapper: Wrapper })

      expect(
        await screen.findByText(/Elevated from 0\.25% of complaints or 2% of hard bounces, and High from 0\.5% or 5%/)
      ).toBeInTheDocument()
    })
  })

  // Changing the range used to blank the table, then bring it back
  it('keeps the rows on screen while a new date range loads', async () => {
    render(<DeliverabilityPage />, { wrapper: Wrapper })
    await waitFor(() => expect(screen.getByText('2026-12-07')).toBeInTheDocument())

    let finish: (value: { days: typeof state.days }) => void = () => {}
    vi.mocked(getDailyStats).mockReturnValue(new Promise((resolve) => (finish = resolve)))
    const [start] = screen.getAllByPlaceholderText('Start date')
    await userEvent.click(start)
    await userEvent.click((await screen.findAllByText('1'))[0])
    await userEvent.click((await screen.findAllByText('2'))[0])

    // The old day is still there, under the spinner, while the new range loads
    await waitFor(() => expect(getDailyStats).toHaveBeenCalledTimes(2))
    expect(screen.getByText('2026-12-07')).toBeInTheDocument()
    expect(document.querySelector('.ant-spin-spinning')).not.toBeNull()

    finish({ days: [{ ...state.days[0], date: '2026-11-02' }] })
    await waitFor(() => expect(screen.getByText('2026-11-02')).toBeInTheDocument())
    expect(screen.queryByText('2026-12-07')).not.toBeInTheDocument()
  })

  // A failed fetch used to fall through to the table's default "No data", which on a
  // monitoring page reads as "nothing bounced, all good".
  it('shows an error with Retry in the daily outcomes card, not an empty table', async () => {
    vi.mocked(getDailyStats).mockRejectedValue(new Error('stats are down'))
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    const card = (await screen.findByText('Daily outcomes')).closest('.ant-card') as HTMLElement
    const alert = await within(card).findByRole('alert')
    expect(alert).toHaveTextContent('Could not load the daily outcomes')
    expect(alert).toHaveTextContent('stats are down')
    expect(within(card).queryByText(/no data/i)).not.toBeInTheDocument()
    expect(within(card).queryByRole('table')).not.toBeInTheDocument()
    // The other card is unaffected
    expect(await screen.findByText('5.1.1 mailbox not found')).toBeInTheDocument()
  })

  it('shows an error with Retry in the bounce reasons card', async () => {
    vi.mocked(getTopBounceReasons).mockRejectedValue(new Error('reasons are down'))
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    const card = (await screen.findByText('Top bounce reasons')).closest('.ant-card') as HTMLElement
    const alert = await within(card).findByRole('alert')
    expect(alert).toHaveTextContent('Could not load the bounce reasons')
    expect(alert).toHaveTextContent('reasons are down')
    expect(within(card).queryByText(/no data/i)).not.toBeInTheDocument()
  })

  it('loads the daily outcomes when Retry succeeds', async () => {
    vi.mocked(getDailyStats).mockRejectedValueOnce(new Error('stats are down'))
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    const card = (await screen.findByText('Daily outcomes')).closest('.ant-card') as HTMLElement
    await userEvent.click(await within(card).findByRole('button', { name: /retry/i }))

    await waitFor(() => expect(screen.getByText('2026-12-07')).toBeInTheDocument())
    expect(within(card).queryByRole('alert')).not.toBeInTheDocument()
    expect(getDailyStats).toHaveBeenCalledTimes(2)
  })
})
