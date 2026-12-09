import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, waitFor, fireEvent, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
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
// A button stands in for the drawer's trigger, so the tests can see where Create is offered.
vi.mock('../components/transactional/UpsertTransactionalNotificationDrawer', () => {
  const Trigger = ({ buttonContent }: { buttonContent?: string }) => (
    <button type="button">{buttonContent}</button>
  )
  return { default: Trigger, UpsertTransactionalNotificationDrawer: Trigger }
})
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

// The same page, with a way to render it again once currentSearch (the URL) has moved.
const renderPageWithRerender = () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const tree = () => (
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <App>
          <TransactionalNotificationsPage />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
  const view = render(tree())
  return { ...view, rerender: () => view.rerender(tree()) }
}

// The search patch of the last navigation that carried one, applied to a previous state
const lastSearchPatch = (calls: unknown[][]): Record<string, unknown> => {
  const withSearch = calls
    .map((call) => call[0] as { search?: (prev: Record<string, unknown>) => Record<string, unknown> })
    .filter((arg) => typeof arg.search === 'function')
  expect(withSearch.length).toBeGreaterThan(0)
  return withSearch[withSearch.length - 1].search!({ keep: 'me' })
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

  // The server answers a tag filter with the matching notifications only, so the tag
  // options cannot come from that answer: picking one tag would hide every other.
  it('offers every tag of the workspace while a tag filter is applied', async () => {
    const everything = [
      makeNotification('password-reset', { tags: ['auth'] }),
      makeNotification('welcome', { tags: ['onboarding'] }),
      makeNotification('login-alert', { tags: ['security', 'auth'] })
    ]
    notificationsList.mockImplementation(async (params: { tags?: string[] }) => {
      const notifications = params.tags
        ? everything.filter((n) => n.tags.some((tag: string) => params.tags!.includes(tag)))
        : everything
      return { notifications, total: notifications.length }
    })
    currentSearch = { tags: ['onboarding'] }
    renderPage()

    // Only the filtered notification is on the page...
    await screen.findByText('Notification welcome')
    expect(screen.queryByText('Notification password-reset')).not.toBeInTheDocument()

    // ...but the dropdown still offers the other tags.
    fireEvent.mouseDown(screen.getByRole('combobox'))
    await waitFor(() => {
      const offered = Array.from(document.querySelectorAll('.ant-select-item-option-content')).map(
        (el) => el.textContent
      )
      expect(offered).toEqual(expect.arrayContaining(['auth', 'onboarding', 'security']))
    })
  })

  it('does not fetch the whole list a second time when no filter is applied', async () => {
    renderPage()

    await screen.findByText('Notification password-reset')
    expect(notificationsList).toHaveBeenCalledTimes(1)
  })

  it('keeps the filter bar and the rows on screen while a changed filter loads', async () => {
    const welcome = makeNotification('welcome', { tags: ['onboarding'] })
    notificationsList.mockImplementation(async (params: { search?: string }) => {
      if (params.search === 'wel') return new Promise(() => {}) // the changed filter never answers
      const notifications = params.search ? [welcome] : [welcome, makeNotification('login-alert')]
      return { notifications, total: notifications.length }
    })
    currentSearch = { q: 'welcome' }
    const { rerender } = renderPageWithRerender()
    await screen.findByText('Notification welcome')

    // The operator edits the search: the new answer is still on its way.
    currentSearch = { q: 'wel' }
    rerender()

    // The previous rows and the bar stay, instead of the page blinking into skeleton cards.
    expect(screen.getByText('Notification welcome')).toBeInTheDocument()
    expect(screen.getByTestId('transactional-search')).toBeInTheDocument()
    expect(screen.getByTestId('transactional-tags-filter')).toBeInTheDocument()
    expect(document.querySelector('.ant-card-loading')).toBeNull()
  })

  it('says no notification matches the filters, and still offers Create', async () => {
    notificationsList.mockResolvedValue({ notifications: [], total: 0 })
    currentSearch = { q: 'nothing-matches' }
    renderPage()

    await screen.findByText('No notifications match these filters')
    expect(screen.queryByText('Create your first notification to get started')).not.toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Create Notification' }).length).toBeGreaterThan(0)
  })

  it('offers Clear filters when the filters match nothing', async () => {
    notificationsList.mockResolvedValue({ notifications: [], total: 0 })
    currentSearch = { q: 'nothing-matches', tags: ['vip'] }
    renderPage()

    await screen.findByText('No notifications match these filters')
    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))

    expect(lastSearchPatch(navigateMock.mock.calls)).toEqual({
      keep: 'me',
      q: undefined,
      tags: undefined
    })
  })

  it('keeps the first-notification invitation for a workspace with none', async () => {
    notificationsList.mockResolvedValue({ notifications: [], total: 0 })
    renderPage()

    await screen.findByText('Create your first notification to get started')
    expect(screen.queryByText('No notifications match these filters')).not.toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Create Notification' }).length).toBeGreaterThan(0)
  })
})
