import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App, ConfigProvider } from 'antd'
import { SuppressedTable } from './SuppressedTable'
import { ApiError } from '../../services/api/errors'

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
  reenableSuppressed: vi.fn(),
  listSuppressed: vi.fn(),
  // What the signed-in user may do; null is "not loaded yet", as the hook reports it.
  permissions: null as null | Record<string, { read: boolean; write: boolean }>
}))

vi.mock('../../services/api/deliverability', () => ({
  listSuppressed: state.listSuppressed,
  reenableSuppressed: state.reenableSuppressed
}))

vi.mock('../../contexts/AuthContext', () => ({
  useWorkspacePermissions: () => ({ permissions: state.permissions, loading: false })
}))

const writes = {
  lists: { read: true, write: true },
  contacts: { read: true, write: true }
}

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
    state.listSuppressed.mockReset()
    state.listSuppressed.mockResolvedValue({ contacts: state.contacts, has_more: false })
    state.permissions = writes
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

  // A bounced row whose history does not show it was subscribed before the bounce is
  // refused with a 409 and a message; the operator reads why instead of "Failed".
  // The row goes back to the status it had before the bounce: a double opt-in that never
  // confirmed is pending again, not subscribed, and the toast must not say it is re-enabled
  // as if it were
  it('says a contact that went back to pending is still awaiting confirmation', async () => {
    state.reenableSuppressed.mockResolvedValue({ success: true, status: 'pending' })
    renderTable()

    await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
    await userEvent.click(screen.getByTestId('re-enable-hard@example.com'))
    const reEnableButtons = await screen.findAllByRole('button', { name: /re-enable/i })
    await userEvent.click(reEnableButtons[reEnableButtons.length - 1])

    expect(
      await screen.findByText(/re-enabled as pending: they still have to confirm/i)
    ).toBeInTheDocument()
  })

  it('keeps the plain message for a contact that went back to active', async () => {
    state.reenableSuppressed.mockResolvedValue({ success: true, status: 'active' })
    renderTable()

    await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
    await userEvent.click(screen.getByTestId('re-enable-hard@example.com'))
    const reEnableButtons = await screen.findAllByRole('button', { name: /re-enable/i })
    await userEvent.click(reEnableButtons[reEnableButtons.length - 1])

    expect(await screen.findByText('Contact re-enabled')).toBeInTheDocument()
    expect(screen.queryByText(/as pending/i)).not.toBeInTheDocument()
  })

  it("shows the server's reason when the re-enable is refused with a 409", async () => {
    const reason =
      'this contact is bounced, but its history does not show that it was subscribed, so it may have unsubscribed'
    state.reenableSuppressed.mockRejectedValue(new ApiError(reason, 409))
    renderTable()

    await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
    await userEvent.click(screen.getByTestId('re-enable-hard@example.com'))
    const reEnableButtons = await screen.findAllByRole('button', { name: /re-enable/i })
    await userEvent.click(reEnableButtons[reEnableButtons.length - 1])

    expect(await screen.findByText(reason)).toBeInTheDocument()
    expect(screen.queryByText('Failed to re-enable the contact')).not.toBeInTheDocument()
  })

  it('keeps the generic message for any other failure', async () => {
    state.reenableSuppressed.mockRejectedValue(new ApiError('Failed to re-enable contact', 500))
    renderTable()

    await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
    await userEvent.click(screen.getByTestId('re-enable-hard@example.com'))
    const reEnableButtons = await screen.findAllByRole('button', { name: /re-enable/i })
    await userEvent.click(reEnableButtons[reEnableButtons.length - 1])

    expect(await screen.findByText('Failed to re-enable the contact')).toBeInTheDocument()
  })

  // The endpoint behind the button answers 403 unless the caller holds lists write
  // and contacts write, so a user without both must not be offered it.
  describe('who is offered Re-enable', () => {
    const cases: Array<[string, Record<string, { read: boolean; write: boolean }> | null]> = [
      ['lists write only', { lists: { read: true, write: true }, contacts: { read: true, write: false } }],
      ['contacts write only', { lists: { read: true, write: false }, contacts: { read: true, write: true } }],
      ['read access only', { lists: { read: true, write: false }, contacts: { read: true, write: false } }],
      ['no permissions loaded yet', null]
    ]

    it.each(cases)('hides it from a user with %s', async (_label, permissions) => {
      state.permissions = permissions
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      expect(screen.queryByTestId('re-enable-hard@example.com')).not.toBeInTheDocument()
      expect(screen.getByTestId('no-re-enable-hard@example.com')).toBeInTheDocument()
    })

    it('shows it to a user with lists write and contacts write, on the bounced row only', async () => {
      state.permissions = writes
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      expect(screen.getByTestId('re-enable-hard@example.com')).toBeInTheDocument()
      expect(screen.queryByTestId('re-enable-angry@example.com')).not.toBeInTheDocument()
      expect(screen.queryByTestId('re-enable-left@example.com')).not.toBeInTheDocument()
    })
  })

  // The cursor an earlier page issued belongs to the search it was issued for.
  // Entering a new search must not send a request that carries it.
  describe('paging', () => {
    const firstPage = { contacts: [state.contacts[0]], has_more: true, next_cursor: 'cursor-after-hard' }
    const searchPage = { contacts: [state.contacts[1]], has_more: false }

    it('never sends the old cursor with a new search', async () => {
      state.listSuppressed.mockImplementation(async (_ws: string, params: { search?: string; cursor?: string }) => {
        if (params.search === 'angry') return searchPage
        if (params.cursor === 'cursor-after-hard') return { contacts: [state.contacts[2]], has_more: false }
        return firstPage
      })
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      await userEvent.click(screen.getByRole('button', { name: /load more/i }))
      await waitFor(() => expect(screen.getByText('left@example.com')).toBeInTheDocument())
      expect(state.listSuppressed).toHaveBeenCalledWith(
        'ws-1',
        expect.objectContaining({ cursor: 'cursor-after-hard' })
      )

      state.listSuppressed.mockClear()
      await userEvent.type(screen.getByPlaceholderText('Search by email'), 'angry{enter}')

      await waitFor(() => expect(screen.getByText('angry@example.com')).toBeInTheDocument())
      // The first page of the new search, and no page of it asked for with the old cursor.
      expect(state.listSuppressed).toHaveBeenCalled()
      for (const [, params] of state.listSuppressed.mock.calls) {
        expect(params.search).toBe('angry')
        expect(params.cursor).toBeUndefined()
      }
      // And the rows of the old search are gone, not left beside the new ones.
      expect(screen.queryByText('hard@example.com')).not.toBeInTheDocument()
      expect(screen.queryByText('left@example.com')).not.toBeInTheDocument()
    })

    it('appends the next page to the rows already shown', async () => {
      state.listSuppressed.mockImplementation(async (_ws: string, params: { cursor?: string }) =>
        params.cursor
          ? { contacts: [state.contacts[2]], has_more: false }
          : firstPage
      )
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      await userEvent.click(screen.getByRole('button', { name: /load more/i }))

      await waitFor(() => expect(screen.getByText('left@example.com')).toBeInTheDocument())
      expect(screen.getByText('hard@example.com')).toBeInTheDocument()
      expect(screen.queryByRole('button', { name: /load more/i })).not.toBeInTheDocument()
    })
  })
})
