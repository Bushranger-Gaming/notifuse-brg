import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App, ConfigProvider } from 'antd'
import { SuppressedTable } from './SuppressedTable'

// vi.mock factories are hoisted above every top-level binding, so the fixture the
// listSuppressed mock resolves to has to be hoisted with them.
const state = vi.hoisted(() => ({
  contacts: [
    {
      email: 'hard@example.com',
      list_id: 'l1',
      list_name: 'VIPs',
      status: 'bounced',
      reason: 'hardbounce unione 5.1.1 mailbox not found',
      date: '2026-12-06T09:00:00Z'
    },
    {
      email: 'angry@example.com',
      list_id: 'l1',
      list_name: 'VIPs',
      status: 'complained',
      reason: 'spam report',
      date: '2026-12-06T10:00:00Z'
    },
    {
      email: 'left@example.com',
      list_id: 'l1',
      list_name: 'VIPs',
      status: 'unsubscribed',
      date: '2026-12-06T11:00:00Z'
    }
  ],
  reenableSuppressed: vi.fn()
}))

vi.mock('../../services/api/deliverability', () => ({
  listSuppressed: vi.fn().mockResolvedValue({ contacts: state.contacts, has_more: false }),
  reenableSuppressed: state.reenableSuppressed
}))

const renderTable = (status: 'suppressed' | 'unsubscribed' = 'suppressed') => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <ConfigProvider>
        <App>
          <SuppressedTable workspaceId="ws-1" status={status} />
        </App>
      </ConfigProvider>
    </QueryClientProvider>
  )
}

describe('SuppressedTable', () => {
  beforeEach(() => {
    state.reenableSuppressed.mockReset()
    state.reenableSuppressed.mockResolvedValue({ success: true })
  })

  it('renders the suppressed rows with their reasons', async () => {
    renderTable()

    await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
    expect(screen.getByText('angry@example.com')).toBeInTheDocument()
    expect(screen.getByText(/5.1.1 mailbox not found/)).toBeInTheDocument()
    expect(screen.getByText('Bounced')).toBeInTheDocument()
    expect(screen.getByText('Complained')).toBeInTheDocument()
    expect(screen.getByText('Unsubscribed')).toBeInTheDocument()
  })

  it('offers Re-enable only on hard-bounced rows, never on complaints', async () => {
    renderTable()

    await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
    // The hard-bounced row carries the action; the complained row does not.
    expect(screen.getByTestId('re-enable-hard@example.com')).toBeInTheDocument()
    expect(screen.getByTestId('no-re-enable-angry@example.com')).toBeInTheDocument()
    expect(screen.queryByTestId('re-enable-angry@example.com')).not.toBeInTheDocument()
  })

  it('re-enables through a confirmation and the dedicated guarded endpoint', async () => {
    renderTable()

    await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
    await userEvent.click(screen.getByTestId('re-enable-hard@example.com'))

    // The confirm dialog guards the change like other contact changes. Its OK
    // button shares the row button's label, so pick the one the popover owns:
    // antd mounts popovers at the end of the body, after the table.
    const reEnableButtons = await screen.findAllByRole('button', { name: /re-enable/i })
    await userEvent.click(reEnableButtons[reEnableButtons.length - 1])

    await waitFor(() =>
      expect(state.reenableSuppressed).toHaveBeenCalledWith('ws-1', 'hard@example.com', 'l1')
    )
  })
})
