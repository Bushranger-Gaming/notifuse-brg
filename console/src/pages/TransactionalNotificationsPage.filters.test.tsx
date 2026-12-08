import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, waitFor, fireEvent, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'

// jsdom lacks these browser APIs that antd touches.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
vi.stubGlobal('ResizeObserver', ResizeObserverStub)
vi.stubGlobal('matchMedia', () => ({
  matches: false,
  addListener() {},
  removeListener() {},
  addEventListener() {},
  removeEventListener() {}
}))

// The URL is the page's state, so the test drives it directly: currentSearch is
// what useSearch answers, and every navigation is captured for inspection.
let currentSearch: Record<string, unknown> = {}
const navigateMock = vi.fn()
vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ workspaceId: 'ws1' }),
  useSearch: () => currentSearch,
  useNavigate: () => navigateMock
}))

// Every call must answer the same objects: a fresh workspaces array per render
// would re-run any effect that depends on it forever.
const authMock = vi.hoisted(() => ({
  auth: {
    workspaces: [{ id: 'ws1', name: 'Workspace', settings: {}, integrations: [] }]
  },
  permissions: { permissions: { transactional: { read: true, write: true } } }
}))
vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => authMock.auth,
  useWorkspacePermissions: () => authMock.permissions
}))

// Keep the page render shallow — the card's inner previews have their own tests.
// The drawer drags in the template selector and with it the whole email builder; its
// own test file covers it.
vi.mock('../components/transactional/UpsertTransactionalNotificationDrawer', () => ({
  default: () => null,
  UpsertTransactionalNotificationDrawer: () => null
}))
vi.mock('../components/transactional/ApiCommandModal', () => ({
  ApiCommandModal: () => null
}))
vi.mock('../components/templates/SendTemplateModal', () => ({ default: () => null }))
vi.mock('../components/templates/TemplatePreviewDrawer', () => ({ default: () => null }))
vi.mock('@fortawesome/react-fontawesome', () => ({
  FontAwesomeIcon: ({ icon }: { icon: { iconName: string } }) => (
    <span data-icon={icon.iconName} />
  )
}))

const notificationsList = vi.fn()
vi.mock('../services/api/transactional_notifications', () => ({
  transactionalNotificationsApi: {
    list: (...args: unknown[]) => notificationsList(...args)
  }
}))
vi.mock('../services/api/template', () => ({
  templatesApi: { get: vi.fn().mockResolvedValue({}) }
}))
vi.mock('../services/api/analytics', () => ({
  analyticsService: { query: vi.fn().mockResolvedValue({ data: [] }) }
}))

import { TransactionalNotificationsPage } from './TransactionalNotificationsPage'

const makeNotification = (id: string, overrides: Record<string, unknown> = {}) => ({
  id,
  name: `Notification ${id}`,
  description: '',
  channels: { email: { template_id: 'tpl-1' } },
  tracking_settings: {},
  tags: [],
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  ...overrides
})

const renderPage = () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <App>
          <TransactionalNotificationsPage />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
}

describe('TransactionalNotificationsPage filters', () => {
  beforeEach(() => {
    currentSearch = {}
    navigateMock.mockReset()
    notificationsList.mockReset()
    notificationsList.mockResolvedValue({
      notifications: [makeNotification('password-reset', { tags: ['auth'] })],
      total: 1
    })
  })

  it('sends the URL search and tags to the list query', async () => {
    currentSearch = { q: 'password', tags: ['auth'] }
    renderPage()

    await waitFor(() => expect(notificationsList).toHaveBeenCalled())
    expect(notificationsList.mock.calls[0][0]).toMatchObject({
      workspace_id: 'ws1',
      search: 'password',
      tags: ['auth']
    })
  })

  it('shows the tags on the card', async () => {
    renderPage()

    await screen.findByText('Notification password-reset')
    expect(screen.getByText('auth')).toBeInTheDocument()
  })

  it('debounces the search box into the URL', async () => {
    renderPage()

    await screen.findByText('Notification password-reset')
    const wrapper = screen.getByTestId('transactional-search')
    const input = (
      wrapper.tagName === 'INPUT' ? wrapper : wrapper.querySelector('input')
    ) as HTMLInputElement
    fireEvent.change(input, { target: { value: 'password' } })

    expect(navigateMock).not.toHaveBeenCalled()
    await waitFor(() => expect(navigateMock).toHaveBeenCalled(), { timeout: 2000 })

    const withSearch = navigateMock.mock.calls
      .map((call) => call[0] as { search?: (prev: Record<string, unknown>) => Record<string, unknown> })
      .filter((c) => typeof c.search === 'function')
    expect(withSearch.length).toBeGreaterThan(0)
    expect(withSearch[withSearch.length - 1].search!({ keep: 'me' })).toEqual({
      keep: 'me',
      q: 'password'
    })
  })
})
