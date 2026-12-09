import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App, ConfigProvider } from 'antd'
import { MessageHistoryTab } from './MessageHistoryTab'

const STORAGE_KEY = 'message_columns_visibility_v2'

// vi.mock factories are hoisted above every top-level binding, so the fixture the
// listMessages mock resolves to has to be hoisted with them.
const state = vi.hoisted(() => ({
  sentMessage: {
    id: 'msg-1',
    contact_email: 'bob@example.com',
    template_id: 'tpl-1',
    template_version: 1,
    channel: 'email',
    message_data: { data: {}, metadata: { order_id: '9912' } },
    sent_at: '2026-08-01T10:00:00Z',
    created_at: '2026-08-01T10:00:00Z',
    updated_at: '2026-08-01T10:00:00Z'
  }
}))

vi.mock('../../services/api/messages_history', async () => {
  const actual = await vi.importActual<typeof import('../../services/api/messages_history')>(
    '../../services/api/messages_history'
  )
  return {
    ...actual,
    listMessages: vi.fn().mockResolvedValue({ messages: [state.sentMessage], has_more: false })
  }
})

vi.mock('../../services/api/broadcast', () => ({
  broadcastApi: { list: vi.fn().mockResolvedValue({ broadcasts: [] }) }
}))

vi.mock('../../services/api/list', () => ({
  listsApi: { list: vi.fn().mockResolvedValue({ lists: [] }) }
}))

vi.mock('../../services/api/template', () => ({
  templatesApi: { get: vi.fn().mockResolvedValue({ template: null }) }
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({
    workspaces: [
      { id: 'ws-1', name: 'Test Workspace', settings: { timezone: 'UTC' } }
    ]
  })
}))

const renderTab = () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <ConfigProvider>
        <App>
          <MessageHistoryTab workspaceId="ws-1" />
        </App>
      </ConfigProvider>
    </QueryClientProvider>
  )
}

// The v2 defaults: Message ID, Metadata and Integration start hidden, Sender starts
// visible. The storage key was bumped to _v2 so every map saved under the v1 defaults
// (metadata and id visible, no sender key) is left behind unread.
describe('MessageHistoryTab default column visibility', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  it('shows the sender column and hides id, metadata and integration on a first visit', async () => {
    renderTab()

    await waitFor(() => expect(screen.getByText('bob@example.com')).toBeInTheDocument())
    expect(screen.getByText('Sender')).toBeInTheDocument()
    // 'Message ID' is also the label of an id filter button, so one match = filter only.
    expect(screen.getAllByText('Message ID').length).toBe(1)
    expect(screen.queryByText('Metadata')).not.toBeInTheDocument()
    expect(screen.queryByText('Integration')).not.toBeInTheDocument()
  })

  it('ignores the map saved under the v1 storage key', async () => {
    localStorage.setItem(
      'message_columns_visibility',
      JSON.stringify({ id: true, metadata: true, contact_email: true })
    )
    renderTab()

    await waitFor(() => expect(screen.getByText('bob@example.com')).toBeInTheDocument())
    expect(screen.getAllByText('Message ID').length).toBe(1)
    expect(screen.queryByText('Metadata')).not.toBeInTheDocument()
  })

  it('still honours an explicit choice saved under the v2 key', async () => {
    localStorage.setItem(STORAGE_KEY, JSON.stringify({ metadata: true }))
    renderTab()

    await waitFor(() => expect(screen.getByText('bob@example.com')).toBeInTheDocument())
    expect(screen.getByText('Metadata')).toBeInTheDocument()
    expect(screen.getByText(/order_id/)).toBeInTheDocument()
  })
})

// The Error column is where a send failure explains itself, so it is on by default.
// It is keyed on `status_info` — the field it renders — rather than on `error`, which
// is the name of the column that never worked: every stored map written before this
// carries `error: false`, and that value records the old default, not a choice.
describe('MessageHistoryTab error column default', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  it('shows the error column on a first visit', async () => {
    renderTab()

    await waitFor(() => expect(screen.getByText('bob@example.com')).toBeInTheDocument())
    expect(screen.getByText('Error')).toBeInTheDocument()
  })

  it('ignores the stale preference left by the column that never worked', async () => {
    localStorage.setItem(STORAGE_KEY, JSON.stringify({ id: true, error: false }))
    renderTab()

    await waitFor(() => expect(screen.getByText('bob@example.com')).toBeInTheDocument())
    expect(screen.getByText('Error')).toBeInTheDocument()
  })

  it('hides the column once the user turns it off', async () => {
    localStorage.setItem(STORAGE_KEY, JSON.stringify({ status_info: false }))
    renderTab()

    await waitFor(() => expect(screen.getByText('bob@example.com')).toBeInTheDocument())
    expect(screen.queryByText('Error')).not.toBeInTheDocument()
  })
})
