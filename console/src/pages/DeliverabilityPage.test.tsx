import '../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App, ConfigProvider } from 'antd'
import { ReactNode } from 'react'
import { DeliverabilityPage } from './DeliverabilityPage'
import { DEFAULT_SENDING_RULES } from '../hooks/useSendingRules'
import { workspaceService } from '../services/api/workspace'
import { getDailyStats } from '../services/api/deliverability'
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

vi.mock('../services/api/workspace', () => ({
  workspaceService: { getSendingRules: vi.fn() }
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

const sendingRulesWith = (thresholds: Partial<SendingRules['deliverability_thresholds']>) => ({
  sending_rules: {
    ...DEFAULT_SENDING_RULES,
    deliverability_thresholds: { ...DEFAULT_SENDING_RULES.deliverability_thresholds, ...thresholds }
  },
  defaults: DEFAULT_SENDING_RULES
})

describe('DeliverabilityPage', () => {
  beforeEach(() => {
    vi.mocked(workspaceService.getSendingRules).mockResolvedValue(sendingRulesWith({}))
  })

  it('renders the daily outcomes, the top bounce reasons and the suppressed rows', async () => {
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    await waitFor(() => expect(screen.getByText('2026-12-07')).toBeInTheDocument())
    // Rates are derived client-side from the counts.
    expect(screen.getByText('90.0%')).toBeInTheDocument()
    expect(screen.getByText('5.1.1 mailbox not found')).toBeInTheDocument()
    expect(await screen.findByText('hard@example.com')).toBeInTheDocument()
  })

  // Three days: a complaint rate of 0.2% with 1% hard bounces, 0.4% with 6%, and a day that sent
  // nothing. The cells of the two rate columns carry the status the thresholds give them.
  const threeDays = [
    { date: '2026-12-05', sent: 1000, delivered: 980, bounce_hard: 10, bounce_soft: 0, complaint: 2 },
    { date: '2026-12-06', sent: 1000, delivered: 900, bounce_hard: 60, bounce_soft: 0, complaint: 4 },
    { date: '2026-12-07', sent: 0, delivered: 0, bounce_hard: 0, bounce_soft: 0, complaint: 0 }
  ]

  // The statuses painted on a row's complaint rate and hard bounce rate cells, in that order.
  const statusesOf = (date: string) => {
    const row = screen.getByText(date).closest('tr') as HTMLElement
    const flagged = (title: string) => {
      const headers = Array.from(
        row.closest('table')?.querySelectorAll('thead th') ?? []
      ).map((th) => th.textContent)
      const cell = row.querySelectorAll('td')[headers.indexOf(title)]
      return cell.querySelector('[data-rate-status]')?.getAttribute('data-rate-status') ?? 'ok'
    }
    return { complaint: flagged('Complaint rate'), hardBounce: flagged('Hard bounce rate') }
  }

  it('colours the rates by the default thresholds when the owners saved none', async () => {
    vi.mocked(getDailyStats).mockResolvedValueOnce({ days: threeDays })
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    await waitFor(() => expect(screen.getByText('2026-12-05')).toBeInTheDocument())
    await waitFor(() => expect(statusesOf('2026-12-06').complaint).toBe('red'))

    // 0.2% sits between the default amber (0.1) and red (0.3) numbers; 1% is under the 2% amber.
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
    vi.mocked(getDailyStats).mockResolvedValueOnce({ days: threeDays })
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    await waitFor(() => expect(workspaceService.getSendingRules).toHaveBeenCalledWith('ws-1'))
    await waitFor(() => expect(statusesOf('2026-12-05').hardBounce).toBe('amber'))

    // 0.2% is now under the amber number of 0.25, 0.4% is amber, and 1% bounces are amber while
    // 6% are red.
    expect(statusesOf('2026-12-05')).toEqual({ complaint: 'ok', hardBounce: 'amber' })
    expect(statusesOf('2026-12-06')).toEqual({ complaint: 'amber', hardBounce: 'red' })
  })

  it('keeps showing the table, on the default thresholds, when the rules cannot be read', async () => {
    vi.mocked(workspaceService.getSendingRules).mockRejectedValue(new Error('403'))
    vi.mocked(getDailyStats).mockResolvedValueOnce({ days: threeDays })
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    await waitFor(() => expect(screen.getByText('2026-12-05')).toBeInTheDocument())
    expect(statusesOf('2026-12-05')).toEqual({ complaint: 'amber', hardBounce: 'ok' })
  })
})
