import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { browserIsIn } from '../__tests__/browserTimezone'

// The audit log is the log page's own timezone-aware tab: it is told which zone to read its
// days and labels in. That zone is the workspace's, and the browser's only when it has none.
browserIsIn('Europe/Malta')

const state = vi.hoisted(() => ({
  workspaces: [] as Array<{ id: string; settings: { timezone?: string } }>
}))

vi.mock('../services/api/client', () => ({
  api: { get: vi.fn(), post: vi.fn(), download: vi.fn() }
}))
vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => vi.fn(),
  useParams: () => ({ workspaceId: 'ws1' }),
  useSearch: () => ({ tab: 'audit' })
}))
vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({ user: { id: 'u1', email: 'ann@example.com' }, workspaces: state.workspaces })
}))
vi.mock('../hooks/useAuditLogAccess', () => ({
  useAuditLogAccess: () => ({ canRead: true, isRoot: false, loading: false })
}))
vi.mock('../components/messages/MessageHistoryTab', () => ({ MessageHistoryTab: () => null }))
vi.mock('../components/webhooks/InboundWebhookEventsTab', () => ({
  InboundWebhookEventsTab: () => null
}))
vi.mock('../components/webhooks/OutgoingWebhooksTab', () => ({ OutgoingWebhooksTab: () => null }))
vi.mock('../components/logs/AuditLogsTab', async () => {
  const { forwardRef } = await import('react')
  return {
    AuditLogsTab: forwardRef(function FakeAuditLogsTab(props: { timezone?: string }, _ref) {
      return <div data-testid="audit-tab" data-timezone={props.timezone} />
    })
  }
})

import { LogsPage } from './LogsPage'

i18n.loadAndActivate({ locale: 'en', messages: {} })

const renderPage = () =>
  render(
    <QueryClientProvider client={new QueryClient()}>
      <I18nProvider i18n={i18n}>
        <ConfigProvider>
          <App>
            <LogsPage />
          </App>
        </ConfigProvider>
      </I18nProvider>
    </QueryClientProvider>
  )

describe('LogsPage timezone', () => {
  beforeEach(() => {
    state.workspaces = [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' } }]
  })

  afterEach(() => cleanup())

  it('reads the audit log in the workspace timezone', () => {
    renderPage()
    fireEvent.click(screen.getByText('Audit logs'))

    expect(screen.getByTestId('audit-tab')).toHaveAttribute('data-timezone', 'Australia/Brisbane')
  })

  it("reads it in the browser's zone when the workspace has none", () => {
    state.workspaces = [{ id: 'ws1', settings: {} }]

    renderPage()
    fireEvent.click(screen.getByText('Audit logs'))

    expect(screen.getByTestId('audit-tab')).toHaveAttribute('data-timezone', 'Europe/Malta')
  })
})
