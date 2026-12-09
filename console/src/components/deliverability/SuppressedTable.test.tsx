import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App, ConfigProvider } from 'antd'
import { SuppressedTable } from './SuppressedTable'

// vi.mock factories are hoisted above every top-level binding, so the fixture the
// listSuppressedByAddress mock resolves to has to be hoisted with them.
const state = vi.hoisted(() => {
  const list = (list_id: string, list_name: string, status: string, over: Record<string, string> = {}) => ({
    list_id,
    list_name,
    status,
    email: '',
    ...over
  })
  return {
    list,
    // One hard bounce marked all three lists of this address
    player: {
      email: 'hard@example.com',
      status: 'bounced',
      list_count: 3,
      reason: 'hardbounce unione 5.1.1 mailbox not found',
      date: '2026-12-06T09:00:00Z',
      lists: [
        list('l1', 'VIPs', 'bounced', { reason: 'older reason', date: '2026-12-05T09:00:00Z' }),
        list('l2', 'News', 'bounced', {
          reason: 'hardbounce unione 5.1.1 mailbox not found',
          date: '2026-12-06T09:00:00Z'
        }),
        list('l3', 'Promos', 'bounced', { date: '2026-12-05T10:00:00Z' })
      ]
    },
    addresses: [] as Array<Record<string, unknown>>,
    reenableSuppressed: vi.fn(),
    listSuppressedByAddress: vi.fn(),
    // What the signed-in user may do; null is "not loaded yet", as the hook reports it.
    permissions: null as null | Record<string, { read: boolean; write: boolean }>
  }
})

vi.mock('../../services/api/deliverability', () => ({
  listSuppressedByAddress: state.listSuppressedByAddress,
  reenableSuppressed: state.reenableSuppressed
}))

vi.mock('../../contexts/AuthContext', () => ({
  useWorkspacePermissions: () => ({ permissions: state.permissions, loading: false })
}))

const writes = {
  lists: { read: true, write: true },
  contacts: { read: true, write: true }
}

const complained = {
  email: 'angry@example.com',
  status: 'complained',
  list_count: 1,
  reason: 'spam report',
  date: '2026-12-06T10:00:00Z',
  lists: [state.list('l1', 'VIPs', 'complained', { reason: 'spam report', date: '2026-12-06T10:00:00Z' })]
}

const unsubscribed = {
  email: 'left@example.com',
  status: 'unsubscribed',
  list_count: 1,
  date: '2026-12-06T11:00:00Z',
  lists: [state.list('l1', 'VIPs', 'unsubscribed', { date: '2026-12-06T11:00:00Z' })]
}

const mixed = {
  email: 'mixed@example.com',
  status: 'mixed',
  list_count: 2,
  reason: 'spam report',
  date: '2026-12-06T12:00:00Z',
  lists: [
    state.list('l1', 'VIPs', 'bounced', { date: '2026-12-05T09:00:00Z' }),
    state.list('l2', 'News', 'complained', { reason: 'spam report', date: '2026-12-06T12:00:00Z' })
  ]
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

const rowOf = (email: string) => screen.getByText(email).closest('tr') as HTMLElement

const expandRow = async (email: string) => {
  await userEvent.click(within(rowOf(email)).getByRole('button', { name: /expand row/i }))
}

describe('SuppressedTable', () => {
  beforeEach(() => {
    state.addresses = [state.player, complained, unsubscribed]
    state.reenableSuppressed.mockReset()
    state.reenableSuppressed.mockImplementation(async (_ws: string, _email: string, listIds: string[]) => ({
      success: true,
      results: listIds.map((list_id) => ({ list_id, outcome: 'reenabled' }))
    }))
    state.listSuppressedByAddress.mockReset()
    state.listSuppressedByAddress.mockImplementation(async () => ({
      addresses: state.addresses,
      has_more: false
    }))
    state.permissions = writes
  })

  describe('one row per address', () => {
    it('shows an address on three lists once, with its status, list count, latest reason and date', async () => {
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      // One row for the address, not one per list
      expect(screen.getAllByText('hard@example.com')).toHaveLength(1)
      const row = rowOf('hard@example.com')
      expect(within(row).getByText('Bounced')).toBeInTheDocument()
      expect(within(row).getByText('3 lists')).toBeInTheDocument()
      expect(within(row).getByText(/5.1.1 mailbox not found/)).toBeInTheDocument()
      // The list names are inside the expanded row, not columns of this one
      expect(screen.queryByText('Promos')).not.toBeInTheDocument()
      // The other tag texts
      expect(screen.getByText('Complained')).toBeInTheDocument()
      expect(screen.getByText('Unsubscribed')).toBeInTheDocument()
    })

    // The daily table above is in UTC and says so: this one used to print the browser's
    // locale with seconds and no zone
    it('prints the date in UTC, to the minute, under a header that says so', async () => {
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      const row = rowOf('hard@example.com')
      expect(within(row).getByText('2026-12-06 09:00')).toBeInTheDocument()
      expect(screen.getAllByText('Date (UTC)').length).toBeGreaterThan(0)
    })

    // red and volcano were almost the same hue, side by side on the first tab
    it('colours a bounce orange and a complaint red, an unsubscribe plain', async () => {
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      const tagOf = (email: string) => within(rowOf(email)).getAllByText(/Bounced|Complained|Unsubscribed/)[0].closest('.ant-tag')
      expect(tagOf('hard@example.com')).toHaveClass('ant-tag-orange')
      expect(tagOf('angry@example.com')).toHaveClass('ant-tag-red')
      expect(tagOf('left@example.com')).not.toHaveClass('ant-tag-orange')
      expect(tagOf('left@example.com')).not.toHaveClass('ant-tag-red')
      expect(tagOf('hard@example.com')).not.toHaveClass('ant-tag-volcano')
    })

    it('says one list for an address on one list', async () => {
      renderTable()

      await waitFor(() => expect(screen.getByText('angry@example.com')).toBeInTheDocument())
      expect(within(rowOf('angry@example.com')).getByText('1 list')).toBeInTheDocument()
    })

    it('shows Mixed for an address whose lists differ', async () => {
      state.addresses = [mixed]
      renderTable()

      await waitFor(() => expect(screen.getByText('mixed@example.com')).toBeInTheDocument())
      expect(within(rowOf('mixed@example.com')).getByText('Mixed')).toBeInTheDocument()
      expect(within(rowOf('mixed@example.com')).getByText('2 lists')).toBeInTheDocument()
    })

    it('expands to each list with its own status, reason and date', async () => {
      state.addresses = [mixed]
      renderTable()

      await waitFor(() => expect(screen.getByText('mixed@example.com')).toBeInTheDocument())
      await expandRow('mixed@example.com')

      expect(await screen.findByText('VIPs')).toBeInTheDocument()
      expect(screen.getByText('News')).toBeInTheDocument()
      const expanded = screen.getByText('VIPs').closest('table') as HTMLElement
      expect(within(expanded).getByText('Bounced')).toBeInTheDocument()
      expect(within(expanded).getByText('Complained')).toBeInTheDocument()
      expect(within(expanded).getByText('spam report')).toBeInTheDocument()
    })

    it('asks for the grouped list and pages by address', async () => {
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      expect(state.listSuppressedByAddress).toHaveBeenCalledWith(
        'ws-1',
        expect.objectContaining({ status: 'suppressed', limit: 20 })
      )
    })
  })

  describe('Re-enable', () => {
    it('offers Re-enable only on addresses that have a bounced list, never on complaints alone', async () => {
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      // The bounced address carries the action; the complained one does not.
      expect(screen.getByTestId('re-enable-hard@example.com')).toBeInTheDocument()
      expect(screen.getByTestId('no-re-enable-angry@example.com')).toBeInTheDocument()
      expect(screen.queryByTestId('re-enable-angry@example.com')).not.toBeInTheDocument()
    })

    it('explains the dash of a missing action by its name, from the keyboard too', async () => {
      renderTable()

      await waitFor(() => expect(screen.getByText('angry@example.com')).toBeInTheDocument())
      const dash = screen.getByTestId('no-re-enable-angry@example.com')
      expect(dash).toHaveAttribute('tabindex', '0')
      expect(dash).toHaveAccessibleName('Only hard bounces can be re-enabled')
    })

    it('offers it on a mixed address too, for its bounced lists only', async () => {
      state.addresses = [mixed]
      renderTable()

      await userEvent.click(await screen.findByTestId('re-enable-mixed@example.com'))

      const dialog = await screen.findByRole('dialog')
      expect(within(dialog).getByRole('checkbox', { name: 'VIPs' })).toBeChecked()
      expect(within(dialog).queryByRole('checkbox', { name: 'News' })).not.toBeInTheDocument()
      expect(within(dialog).getByRole('button', { name: 'Re-enable 1 list' })).toBeInTheDocument()
    })

    it('asks which bounced lists, all ticked, and confirms with the count', async () => {
      renderTable()

      await userEvent.click(await screen.findByTestId('re-enable-hard@example.com'))

      const dialog = await screen.findByRole('dialog')
      for (const name of ['VIPs', 'News', 'Promos']) {
        expect(within(dialog).getByRole('checkbox', { name })).toBeChecked()
      }
      expect(within(dialog).getByRole('button', { name: 'Re-enable 3 lists' })).toBeEnabled()
    })

    // A hard bounce marked every list, but the operator may want the contact back on
    // some of them only: the lists left unticked are never sent to the server.
    it('re-enables only the lists left ticked, leaving the others bounced', async () => {
      // The server's state after a subset was re-enabled: the other lists stay bounced
      let remaining = state.player.lists
      state.listSuppressedByAddress.mockImplementation(async () => ({
        addresses: [{ ...state.player, list_count: remaining.length, lists: remaining }],
        has_more: false
      }))
      state.reenableSuppressed.mockImplementation(async (_ws: string, _email: string, listIds: string[]) => {
        remaining = remaining.filter((list) => !listIds.includes(list.list_id))
        return { success: true, results: listIds.map((list_id) => ({ list_id, outcome: 'reenabled' })) }
      })
      renderTable()

      await userEvent.click(await screen.findByTestId('re-enable-hard@example.com'))
      const dialog = await screen.findByRole('dialog')
      await userEvent.click(within(dialog).getByRole('checkbox', { name: 'News' }))
      expect(within(dialog).getByRole('button', { name: 'Re-enable 2 lists' })).toBeInTheDocument()
      await userEvent.click(within(dialog).getByRole('button', { name: 'Re-enable 2 lists' }))

      await waitFor(() =>
        expect(state.reenableSuppressed).toHaveBeenCalledWith('ws-1', 'hard@example.com', ['l1', 'l3'])
      )
      expect(state.reenableSuppressed).toHaveBeenCalledTimes(1)
      // The page reloads: the unticked list is still bounced, and the address still offers Re-enable
      await waitFor(() => expect(screen.getByText('1 list')).toBeInTheDocument())
      expect(screen.getByTestId('re-enable-hard@example.com')).toBeInTheDocument()
      await expandRow('hard@example.com')
      expect(await screen.findByText('News')).toBeInTheDocument()
      expect(screen.queryByText('VIPs')).not.toBeInTheDocument()
    })

    it('Select all toggles every list on and off, and nothing ticked cannot be confirmed', async () => {
      renderTable()

      await userEvent.click(await screen.findByTestId('re-enable-hard@example.com'))
      const dialog = await screen.findByRole('dialog')
      const selectAll = within(dialog).getByRole('checkbox', { name: 'Select all' })
      expect(selectAll).toBeChecked()

      await userEvent.click(selectAll)
      for (const name of ['VIPs', 'News', 'Promos']) {
        expect(within(dialog).getByRole('checkbox', { name })).not.toBeChecked()
      }
      expect(within(dialog).getByRole('button', { name: 'Re-enable 0 lists' })).toBeDisabled()

      await userEvent.click(selectAll)
      expect(within(dialog).getByRole('button', { name: 'Re-enable 3 lists' })).toBeEnabled()
    })

    it('sends nothing when the dialog is cancelled', async () => {
      renderTable()

      await userEvent.click(await screen.findByTestId('re-enable-hard@example.com'))
      const dialog = await screen.findByRole('dialog')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))

      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(state.reenableSuppressed).not.toHaveBeenCalled()
    })

    it('re-enables a single list from the expanded row, through a confirmation', async () => {
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      await expandRow('hard@example.com')
      await userEvent.click(await screen.findByTestId('re-enable-list-hard@example.com-l2'))

      // The confirm popover shares the row button's label, so pick the one it owns:
      // antd mounts popovers at the end of the body, after the table.
      const buttons = await screen.findAllByRole('button', { name: /re-enable/i })
      await userEvent.click(buttons[buttons.length - 1])

      await waitFor(() =>
        expect(state.reenableSuppressed).toHaveBeenCalledWith('ws-1', 'hard@example.com', ['l2'])
      )
      expect(state.reenableSuppressed).toHaveBeenCalledTimes(1)
    })

    it('offers no per-list action on a complained list', async () => {
      state.addresses = [mixed]
      renderTable()

      await waitFor(() => expect(screen.getByText('mixed@example.com')).toBeInTheDocument())
      await expandRow('mixed@example.com')

      expect(await screen.findByTestId('re-enable-list-mixed@example.com-l1')).toBeInTheDocument()
      expect(screen.getByTestId('no-re-enable-list-mixed@example.com-l2')).toBeInTheDocument()
      expect(screen.queryByTestId('re-enable-list-mixed@example.com-l2')).not.toBeInTheDocument()
    })

    // The lists are judged one by one: one that changed since the page loaded is
    // refused on its own and the rest go through, and the operator is told which.
    it('reports a partly refused re-enable instead of calling it a success', async () => {
      state.reenableSuppressed.mockResolvedValue({
        success: false,
        results: [
          { list_id: 'l1', outcome: 'reenabled' },
          { list_id: 'l2', outcome: 'refused', status: 'complained' },
          { list_id: 'l3', outcome: 'reenabled' }
        ]
      })
      renderTable()

      await userEvent.click(await screen.findByTestId('re-enable-hard@example.com'))
      const dialog = await screen.findByRole('dialog')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Re-enable 3 lists' }))

      expect(await screen.findByText(/Re-enabled on 2 of 3 lists/)).toBeInTheDocument()
      expect(screen.queryByText(/Contact re-enabled on/)).not.toBeInTheDocument()
    })

    it('says nothing was re-enabled when every list was refused', async () => {
      state.reenableSuppressed.mockResolvedValue({
        success: false,
        results: [{ list_id: 'l1', outcome: 'refused', status: 'unsubscribed' }]
      })
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      await expandRow('hard@example.com')
      await userEvent.click(await screen.findByTestId('re-enable-list-hard@example.com-l1'))
      const buttons = await screen.findAllByRole('button', { name: /re-enable/i })
      await userEvent.click(buttons[buttons.length - 1])

      expect(await screen.findByText(/Nothing was re-enabled/)).toBeInTheDocument()
    })

    it('confirms what was done when every list went through', async () => {
      renderTable()

      await userEvent.click(await screen.findByTestId('re-enable-hard@example.com'))
      const dialog = await screen.findByRole('dialog')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Re-enable 3 lists' }))

      expect(await screen.findByText('Contact re-enabled on 3 lists')).toBeInTheDocument()
    })

    it('tells the operator when the request itself fails', async () => {
      state.reenableSuppressed.mockRejectedValue(new Error('boom'))
      renderTable()

      await userEvent.click(await screen.findByTestId('re-enable-hard@example.com'))
      const dialog = await screen.findByRole('dialog')
      await userEvent.click(within(dialog).getByRole('button', { name: 'Re-enable 3 lists' }))

      expect(await screen.findByText('Failed to re-enable the contact')).toBeInTheDocument()
    })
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
      // nor on the expanded row's list
      await expandRow('hard@example.com')
      expect(await screen.findByTestId('no-re-enable-list-hard@example.com-l1')).toBeInTheDocument()
      expect(screen.queryByTestId('re-enable-list-hard@example.com-l1')).not.toBeInTheDocument()
    })

    it('shows it to a user with lists write and contacts write, on addresses with a bounced list only', async () => {
      state.permissions = writes
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      expect(screen.getByTestId('re-enable-hard@example.com')).toBeInTheDocument()
      expect(screen.queryByTestId('re-enable-angry@example.com')).not.toBeInTheDocument()
      expect(screen.queryByTestId('re-enable-left@example.com')).not.toBeInTheDocument()
    })
  })

  describe('when there is nothing to list', () => {
    it('says no one has bounced or complained', async () => {
      state.addresses = []
      renderTable()

      expect(await screen.findByText('No contacts have bounced or complained')).toBeInTheDocument()
      expect(screen.queryByText(/no data/i)).not.toBeInTheDocument()
    })

    it('says no one has unsubscribed on the Unsubscribed tab', async () => {
      state.addresses = []
      renderTable('unsubscribed')

      expect(await screen.findByText('No contacts have unsubscribed')).toBeInTheDocument()
    })

    it('says nothing matched a search, rather than that no one bounced', async () => {
      renderTable()
      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())

      state.addresses = []
      await userEvent.type(screen.getByPlaceholderText('Search by email'), 'nobody{enter}')

      expect(await screen.findByText('No contacts match this search')).toBeInTheDocument()
    })
  })

  it('has no per-list actions on the Unsubscribed tab', async () => {
    state.addresses = [unsubscribed]
    renderTable('unsubscribed')

    await waitFor(() => expect(screen.getByText('left@example.com')).toBeInTheDocument())
    await expandRow('left@example.com')

    const expanded = (await screen.findByText('VIPs')).closest('table') as HTMLElement
    expect(within(expanded).queryByText('Actions')).not.toBeInTheDocument()
    expect(state.listSuppressedByAddress).toHaveBeenCalledWith(
      'ws-1',
      expect.objectContaining({ status: 'unsubscribed' })
    )
  })

  // A failed fetch must not render as an empty table: on this page an empty list
  // reads as "no one bounced".
  describe('when the list cannot be loaded', () => {
    it('says so with the cause and offers Retry, instead of an empty table', async () => {
      state.listSuppressedByAddress.mockRejectedValue(new Error('upstream unavailable'))
      renderTable()

      const alert = await screen.findByRole('alert')
      expect(alert).toHaveTextContent('Could not load the contacts')
      expect(alert).toHaveTextContent('upstream unavailable')
      expect(screen.queryByText(/no data/i)).not.toBeInTheDocument()
      expect(screen.queryByRole('table')).not.toBeInTheDocument()
    })

    it('loads the rows when Retry succeeds', async () => {
      state.listSuppressedByAddress.mockRejectedValueOnce(new Error('upstream unavailable'))
      renderTable()

      await userEvent.click(await screen.findByRole('button', { name: /retry/i }))

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
      expect(state.listSuppressedByAddress).toHaveBeenCalledTimes(2)
    })
  })

  // The cursor an earlier page issued belongs to the search it was issued for.
  // Entering a new search must not send a request that carries it.
  describe('paging', () => {
    const firstPage = { addresses: [state.player], has_more: true, next_cursor: 'cursor-after-hard' }
    const searchPage = { addresses: [complained], has_more: false }

    it('never sends the old cursor with a new search', async () => {
      state.listSuppressedByAddress.mockImplementation(
        async (_ws: string, params: { search?: string; cursor?: string }) => {
          if (params.search === 'angry') return searchPage
          if (params.cursor === 'cursor-after-hard') return { addresses: [unsubscribed], has_more: false }
          return firstPage
        }
      )
      renderTable()

      await waitFor(() => expect(screen.getByText('hard@example.com')).toBeInTheDocument())
      await userEvent.click(screen.getByRole('button', { name: /load more/i }))
      await waitFor(() => expect(screen.getByText('left@example.com')).toBeInTheDocument())
      expect(state.listSuppressedByAddress).toHaveBeenCalledWith(
        'ws-1',
        expect.objectContaining({ cursor: 'cursor-after-hard' })
      )

      state.listSuppressedByAddress.mockClear()
      await userEvent.type(screen.getByPlaceholderText('Search by email'), 'angry{enter}')

      await waitFor(() => expect(screen.getByText('angry@example.com')).toBeInTheDocument())
      // The first page of the new search, and no page of it asked for with the old cursor.
      expect(state.listSuppressedByAddress).toHaveBeenCalled()
      for (const [, params] of state.listSuppressedByAddress.mock.calls) {
        expect(params.search).toBe('angry')
        expect(params.cursor).toBeUndefined()
      }
      // And the rows of the old search are gone, not left beside the new ones.
      expect(screen.queryByText('hard@example.com')).not.toBeInTheDocument()
      expect(screen.queryByText('left@example.com')).not.toBeInTheDocument()
    })

    it('appends the next page to the rows already shown', async () => {
      state.listSuppressedByAddress.mockImplementation(async (_ws: string, params: { cursor?: string }) =>
        params.cursor ? { addresses: [unsubscribed], has_more: false } : firstPage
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
