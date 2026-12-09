import '../__tests__/resizeObserverMock'
import { describe, it, expect, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App, ConfigProvider } from 'antd'
import { ReactNode } from 'react'
import { DeliverabilityPage } from './DeliverabilityPage'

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
  it('renders the daily outcomes, the top bounce reasons and the suppressed rows', async () => {
    render(<DeliverabilityPage />, { wrapper: Wrapper })

    await waitFor(() => expect(screen.getByText('2026-12-07')).toBeInTheDocument())
    // Rates are derived client-side from the counts.
    expect(screen.getByText('90.0%')).toBeInTheDocument()
    expect(screen.getByText('5.1.1 mailbox not found')).toBeInTheDocument()
    expect(await screen.findByText('hard@example.com')).toBeInTheDocument()
  })
})
