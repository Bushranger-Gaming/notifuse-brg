import '../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App, ConfigProvider } from 'antd'
import { ReactNode } from 'react'
import { DeliverabilityPage } from './DeliverabilityPage'
import { getDailyStats, getTopBounceReasons } from '../services/api/deliverability'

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
  contacts: [
    {
      email: 'hard@example.com',
      list_id: 'l1',
      status: 'bounced',
      reason: 'hardbounce unione 5.1.1 mailbox not found',
      date: '2026-12-06T09:00:00Z'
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
  listSuppressed: vi.fn().mockResolvedValue({ contacts: state.contacts, has_more: false })
}))

vi.mock('../contexts/AuthContext', () => ({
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

describe('DeliverabilityPage', () => {
  beforeEach(() => {
    vi.mocked(getDailyStats).mockReset()
    vi.mocked(getTopBounceReasons).mockReset()
    vi.mocked(getDailyStats).mockResolvedValue({ days: state.days })
    vi.mocked(getTopBounceReasons).mockResolvedValue({ reasons: state.reasons })
  })

  it('renders the daily outcomes, the top bounce reasons and the suppressed rows', async () => {
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    await waitFor(() => expect(screen.getByText('2026-12-07')).toBeInTheDocument())
    // Rates are derived client-side from the counts.
    expect(screen.getByText('90.0%')).toBeInTheDocument()
    expect(screen.getByText('5.1.1 mailbox not found')).toBeInTheDocument()
    expect(await screen.findByText('hard@example.com')).toBeInTheDocument()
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
