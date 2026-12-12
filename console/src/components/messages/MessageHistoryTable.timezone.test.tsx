import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App, ConfigProvider } from 'antd'
import { MessageHistoryTable } from './MessageHistoryTable'
import { browserIsIn } from '../../__tests__/browserTimezone'
import type { MessageHistory } from '../../services/api/messages_history'
import type { Workspace } from '../../services/api/types'

// A message log shows the moment a message was created. The "browser" is in Malta and the
// workspace in Brisbane: the log must read in Brisbane, and say so.
browserIsIn('Europe/Malta')

vi.mock('../../services/api/template', () => ({
  templatesApi: { get: vi.fn().mockResolvedValue({ template: null }) }
}))

// 20:00 UTC on 11 December 2026: 21:00 in Malta, 06:00 on the 12th in Brisbane, 05:00 on the
// 12th in Tokyo. The page "now" is five minutes later, so the cell reads "5 minutes ago".
const CREATED = '2026-12-11T20:00:00Z'
const NOW = new Date('2026-12-11T20:05:00Z')

const workspaceIn = (timezone: string | undefined) =>
  ({ id: 'ws-1', name: 'Test', settings: { timezone } }) as unknown as Workspace

const message = {
  id: 'm1',
  contact_email: 'bob@example.com',
  template_id: 'tpl-1',
  template_version: 1,
  channel: 'email',
  message_data: { data: {} },
  sent_at: CREATED,
  created_at: CREATED,
  updated_at: CREATED
} as unknown as MessageHistory

function renderTable(workspace: Workspace, timezone?: string) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <ConfigProvider>
        <App>
          <MessageHistoryTable
            messages={[message]}
            loading={false}
            isLoadingMore={false}
            onLoadMore={() => {}}
            workspace={workspace}
            timezone={timezone}
            visibleColumns={{ created_at: true }}
          />
        </App>
      </ConfigProvider>
    </QueryClientProvider>
  )
}

async function hoverCreatedAt() {
  fireEvent.mouseEnter(screen.getByText('5 minutes ago'))
  return screen.findByRole('tooltip')
}

describe('MessageHistoryTable dates', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(NOW)
  })

  afterEach(() => {
    cleanup()
    vi.useRealTimers()
  })

  it("shows a date on the workspace's clock, not the browser's", async () => {
    renderTable(workspaceIn('Australia/Brisbane'))

    const tooltip = await hoverCreatedAt()

    expect(tooltip).toHaveTextContent('Dec 12, 2026 6:00 AM in Australia/Brisbane')
    expect(tooltip).not.toHaveTextContent('9:00 PM')
  })

  it("falls back to the browser's zone for a workspace with no timezone", async () => {
    renderTable(workspaceIn(undefined))

    const tooltip = await hoverCreatedAt()

    expect(tooltip).toHaveTextContent('Dec 11, 2026 9:00 PM in Europe/Malta')
  })

  it('shows the zone the page picked when it passes one', async () => {
    renderTable(workspaceIn('Australia/Brisbane'), 'Asia/Tokyo')

    const tooltip = await hoverCreatedAt()

    expect(tooltip).toHaveTextContent('Dec 12, 2026 5:00 AM in Asia/Tokyo')
  })
})
