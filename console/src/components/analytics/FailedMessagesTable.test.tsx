import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { FailedMessagesTable } from './FailedMessagesTable'
import { listMessages } from '../../services/api/messages_history'
import type { MessageHistory } from '../../services/api/messages_history'
import type { Workspace } from '../../services/api/types'

vi.mock('@tanstack/react-router', () => ({ useNavigate: () => vi.fn() }))
vi.mock('../../services/api/messages_history', () => ({ listMessages: vi.fn() }))
vi.mock('../../services/api/template', () => ({
  templatesApi: {
    get: vi.fn().mockResolvedValue({ template: null }),
    list: vi.fn().mockResolvedValue({ templates: [{ id: 'welcome', name: 'Welcome email' }] })
  }
}))
vi.mock('../../services/api/automation', () => ({ automationApi: { list: vi.fn() } }))
vi.mock('../../services/api/broadcast', () => ({ broadcastApi: { list: vi.fn() } }))
vi.mock('../../services/api/list', () => ({ listsApi: { list: vi.fn() } }))

const workspace = { id: 'ws-1', name: 'WS', settings: { timezone: 'UTC' } } as unknown as Workspace

const failed = (id: string): MessageHistory =>
  ({
    id,
    contact_email: `${id}@example.invalid`,
    template_id: 'welcome',
    template_version: 1,
    channel: 'email',
    message_data: { data: {} },
    status_info: `provider said no, message ${id}`,
    sent_at: '2026-12-10T04:40:00Z',
    failed_at: '2026-12-10T04:40:00Z',
    created_at: '2026-12-10T04:40:00Z',
    updated_at: '2026-12-10T04:40:00Z'
  }) as MessageHistory

const renderCard = () =>
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <ConfigProvider>
        <App>
          <FailedMessagesTable workspace={workspace} />
        </App>
      </ConfigProvider>
    </QueryClientProvider>
  )

// The dashboard card showed eleven columns, four of them rows of dashes, and ran out of the page.
describe('FailedMessagesTable', () => {
  beforeEach(() => {
    vi.mocked(listMessages).mockResolvedValue({ messages: [failed('a'), failed('b')] } as never)
  })

  it('leaves out the columns that are empty for every failed message, and keeps the ones with data', async () => {
    renderCard()
    await screen.findByText('a@example.invalid')

    const headers = Array.from(document.querySelectorAll('th')).map((th) => th.textContent)
    for (const empty of ['External ID', 'Metadata', 'Flow or broadcast', 'List', 'Integration', 'Sender']) {
      expect(headers, empty).not.toContain(empty)
    }
    expect(headers).toEqual(expect.arrayContaining(['Contact Email', 'Template', 'Events', 'Reason', 'Created At']))
  })

  it('shows a column again as soon as one message has something in it', async () => {
    vi.mocked(listMessages).mockResolvedValue({
      messages: [failed('a'), { ...failed('b'), external_id: 'ext-9', broadcast_id: 'bc-9' }]
    } as never)
    renderCard()
    await screen.findByText('a@example.invalid')

    const headers = Array.from(document.querySelectorAll('th')).map((th) => th.textContent)
    expect(headers).toEqual(expect.arrayContaining(['External ID', 'Flow or broadcast']))
    expect(headers).not.toContain('Metadata')
  })

  it('keeps each row to one line, with the reason cut to a fixed width and the technical text left to the hover', async () => {
    renderCard()
    await screen.findByText('a@example.invalid')

    expect(document.querySelector('.ant-table-wrapper')).toHaveClass('message-history-table')
    const [reason] = screen.getAllByText('The provider refused the email')
    expect(reason).toHaveClass('truncate', 'max-w-[240px]')
    expect(screen.queryByText('provider said no, message a')).not.toBeInTheDocument()
  })

  it('asks for the five most recent failed sends only', async () => {
    renderCard()
    await waitFor(() =>
      expect(listMessages).toHaveBeenCalledWith('ws-1', { limit: 5, is_failed: true })
    )
  })
})
