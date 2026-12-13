import '../../__tests__/resizeObserverMock'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App } from 'antd'
import { listMessages, type MessageHistory } from '../../services/api/messages_history'
import { automationApi } from '../../services/api/automation'
import { broadcastApi } from '../../services/api/broadcast'
import { templatesApi } from '../../services/api/template'
import type { Workspace } from '../../services/api/types'
import { MessageHistoryTab } from './MessageHistoryTab'
import { MessageHistoryTable } from './MessageHistoryTable'

const FLOW = '3f1c2a55-aaaa-4bbb-8ccc-000000000001'
const GONE = '9d9d9d9d-aaaa-4bbb-8ccc-000000000002'
const BROADCAST = '7b7b7b7b-aaaa-4bbb-8ccc-000000000003'

vi.mock('../../services/api/automation', () => ({ automationApi: { list: vi.fn() } }))
vi.mock('../../services/api/broadcast', () => ({ broadcastApi: { list: vi.fn() } }))
vi.mock('../../services/api/template', () => ({ templatesApi: { get: vi.fn(), list: vi.fn() } }))
vi.mock('../../services/api/list', () => ({
  listsApi: { list: vi.fn().mockResolvedValue({ lists: [{ id: 'vip', name: 'VIP players' }] }) }
}))
vi.mock('../../services/api/messages_history', () => ({ listMessages: vi.fn() }))
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'kanga', name: 'Kanga', settings: { timezone: 'UTC' } }] })
}))

const message = (id: string, more: Partial<MessageHistory>): MessageHistory => ({
  id,
  contact_email: `${id}@example.com`,
  template_id: 'welcome-1',
  template_version: 2,
  channel: 'email',
  message_data: { data: {} },
  sent_at: '2026-12-01T10:00:00Z',
  created_at: '2026-12-01T10:00:00Z',
  updated_at: '2026-12-01T10:00:00Z',
  ...more
})

const wrap = (ui: React.ReactNode) =>
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <App>{ui}</App>
    </QueryClientProvider>
  )

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.clear()
  window.history.pushState({}, '', '/')
  vi.mocked(automationApi.list).mockResolvedValue({ automations: [{ id: FLOW, name: 'Welcome flow' }] } as never)
  vi.mocked(broadcastApi.list).mockResolvedValue({ broadcasts: [{ id: BROADCAST, name: 'Friday spins', audience: { list: 'vip' } }] } as never)
  vi.mocked(templatesApi.list).mockResolvedValue({ templates: [{ id: 'welcome-1', name: 'Welcome, email 1' }] } as never)
  vi.mocked(templatesApi.get).mockResolvedValue({ template: null } as never)
})

const table = (messages: MessageHistory[], visibleColumns?: Record<string, boolean>) =>
  wrap(
    <MessageHistoryTable
      messages={messages}
      loading={false}
      isLoadingMore={false}
      onLoadMore={() => {}}
      workspace={{ id: 'kanga', settings: { timezone: 'UTC' } } as unknown as Workspace}
      visibleColumns={visibleColumns}
    />
  )

describe('what sent a message, by name', () => {
  it('names the flow, the broadcast and the template, and a deleted flow as deleted', async () => {
    table([message('a', { automation_id: FLOW }), message('b', { broadcast_id: BROADCAST }), message('c', { automation_id: GONE })])
    expect(await screen.findByText('Welcome flow')).toBeInTheDocument()
    expect(await screen.findByText('Friday spins')).toBeInTheDocument()
    expect(screen.getByText('Deleted flow')).toBeInTheDocument()
    expect(await screen.findAllByText('Welcome, email 1')).toHaveLength(3)
    expect(screen.queryByText(/3f1c2a55/)).not.toBeInTheDocument()
  })

  it('shows the start of the id, not "Deleted", when the flows cannot be read', async () => {
    vi.mocked(automationApi.list).mockRejectedValue(new Error('no permission'))
    table([message('a', { automation_id: FLOW })])
    await waitFor(() => expect(automationApi.list).toHaveBeenCalled())
    expect(screen.getByText('3f1c2a55...')).toBeInTheDocument()
    expect(screen.queryByText('Deleted flow')).not.toBeInTheDocument()
  })

  it('asks for no names that no row on screen needs', async () => {
    table([message('a', {})], { template_id: false })
    await screen.findByText('a@example.com')
    expect(automationApi.list).not.toHaveBeenCalled()
    expect(broadcastApi.list).not.toHaveBeenCalled()
    expect(templatesApi.list).not.toHaveBeenCalled()
  })

  it('reads every page of broadcasts: the server gives 100 at a time', async () => {
    const page = Array.from({ length: 100 }, (_, i) => ({ id: `b${i}`, name: `B ${i}`, audience: {} }))
    vi.mocked(broadcastApi.list)
      .mockResolvedValueOnce({ broadcasts: page } as never)
      .mockResolvedValueOnce({ broadcasts: [{ id: BROADCAST, name: 'An old one', audience: {} }] } as never)
    table([message('b', { broadcast_id: BROADCAST })])
    expect(await screen.findByText('An old one')).toBeInTheDocument()
    expect(vi.mocked(broadcastApi.list).mock.calls.map(([params]) => params.offset)).toEqual([0, 100])
  })
})

describe('the filters of Logs', () => {
  it('finds a flow by its name and asks the server for its id', async () => {
    vi.mocked(listMessages).mockResolvedValue({ messages: [message('a', { automation_id: FLOW })], has_more: false })
    wrap(<MessageHistoryTab workspaceId="kanga" />)
    await screen.findByText('Welcome flow')

    await userEvent.click(screen.getByRole('button', { name: 'Flow' }))
    await userEvent.type(await screen.findByRole('combobox', { name: 'Flow' }), 'welc')
    await userEvent.click(await screen.findByText('Welcome flow', { selector: '.ant-select-item-option-content' }))
    const popover = screen.getByRole('combobox', { name: 'Flow' }).closest<HTMLElement>('.ant-popover')!
    await userEvent.click(within(popover).getByRole('button', { name: 'Apply' }))

    await waitFor(() =>
      expect(vi.mocked(listMessages).mock.lastCall).toEqual(['kanga', expect.objectContaining({ automation_id: FLOW })])
    )
    // The button carries the name; the address keeps the id, so a link opens the same view
    expect(screen.getByRole('button', { name: 'Flow: Welcome flow' })).toBeInTheDocument()
    expect(window.location.search).toBe(`?automation_id=${FLOW}`)
  })

  it('says that the names could not be loaded, not that there are no flows', async () => {
    vi.mocked(automationApi.list).mockRejectedValue(new Error('down'))
    vi.mocked(listMessages).mockResolvedValue({ messages: [], has_more: false })
    wrap(<MessageHistoryTab workspaceId="kanga" />)
    await userEvent.click(await screen.findByRole('button', { name: 'Flow' }))
    await userEvent.click(await screen.findByRole('combobox', { name: 'Flow' }))
    expect(await screen.findByText('The names could not be loaded. Try again later.')).toBeInTheDocument()
  })

  it('has no field left that asks for the id of a list, template or broadcast', async () => {
    vi.mocked(listMessages).mockResolvedValue({ messages: [], has_more: false })
    wrap(<MessageHistoryTab workspaceId="kanga" />)
    expect(await screen.findByRole('button', { name: 'List' })).toBeInTheDocument()
    for (const label of ['List ID', 'Template ID', 'Broadcast ID']) expect(screen.queryByText(label)).not.toBeInTheDocument()
  })
})
