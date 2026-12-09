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

// The page's effects depend on the workspace, so every call must answer the same
// objects: a fresh array per render would re-run them forever.
const authMock = vi.hoisted(() => ({
  auth: {
    workspaces: [
      {
        id: 'ws1',
        name: 'Workspace',
        settings: { marketing_email_provider_id: 'int-1' },
        integrations: [
          {
            id: 'int-1',
            email_provider: {
              senders: [{ id: 'sender-1', name: 'Promo', email: 'promo@example.com' }]
            }
          }
        ]
      }
    ]
  },
  permissions: { permissions: { broadcasts: { read: true, write: true } } }
}))
vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => authMock.auth,
  useWorkspacePermissions: () => authMock.permissions
}))

// Keep the page render shallow — the card's own behaviour is covered by its tests.
vi.mock('../components/broadcasts/BroadcastStats', () => ({ BroadcastStats: () => null }))
vi.mock('../components/broadcasts/BroadcastAnalyticsLinks', () => ({
  BroadcastAnalyticsLinks: () => null
}))
vi.mock('../components/broadcasts/SendingProgress', () => ({ SendingProgress: () => null }))
vi.mock('../components/broadcasts/SendOrScheduleModal', () => ({ SendOrScheduleModal: () => null }))
vi.mock('../components/broadcasts/BroadcastLinkStats', () => ({ BroadcastLinkStats: () => null }))
vi.mock('../components/broadcasts/SendVariationTestModal', () => ({
  SendVariationTestModal: () => null
}))
vi.mock('../components/templates/TemplatePreviewDrawer', () => ({ default: () => null }))
const drawerProps: { current: Record<string, unknown> | undefined } = { current: undefined }
vi.mock('../components/broadcasts/UpsertBroadcastDrawer', () => ({
  UpsertBroadcastDrawer: (props: Record<string, unknown>) => {
    drawerProps.current = props
    return null
  }
}))

const broadcastList = vi.fn()
// An explicit mock: the real module pulls in the API client, which imports the
// router. It supplies the page's runtime exports with the real status-group
// semantics.
vi.mock('../services/api/broadcast', () => {
  const groups: Record<string, string[]> = {
    draft: ['draft'],
    scheduled: ['scheduled'],
    sending: ['processing', 'paused', 'testing', 'winner_selected'],
    sent: ['processed', 'test_completed'],
    failed: ['failed', 'cancelled']
  }
  return {
    NO_CATEGORY_FILTER: '__none__',
    getStatusesForGroup: (group: string | undefined) =>
      !group || group === 'all' ? undefined : groups[group],
    broadcastApi: {
      list: (...args: unknown[]) => broadcastList(...args),
      getTestResults: vi.fn(),
      selectWinner: vi.fn(),
      delete: vi.fn(),
      pause: vi.fn(),
      retryFailed: vi.fn(),
      resume: vi.fn(),
      cancel: vi.fn()
    }
  }
})
vi.mock('../services/api/list', () => ({
  listsApi: { list: vi.fn().mockResolvedValue({ lists: [] }) }
}))
vi.mock('../services/api/segment', () => ({
  listSegments: vi.fn().mockResolvedValue({ segments: [] })
}))
vi.mock('../services/api/task', () => ({
  taskApi: { findByBroadcastId: vi.fn().mockResolvedValue(null) }
}))
vi.mock('../services/api/messages_history', () => ({
  getBroadcastVariationStats: vi.fn().mockResolvedValue({ stats: {} })
}))

import { BroadcastsPage } from './BroadcastsPage'

const makeBroadcast = (id: string, overrides: Record<string, unknown> = {}) => ({
  id,
  workspace_id: 'ws1',
  name: `Broadcast ${id}`,
  channel_type: 'email',
  status: 'draft',
  category: '',
  tags: [],
  audience: { list: 'list1', segments: [], exclude_unsubscribed: true },
  schedule: { is_scheduled: false, use_recipient_timezone: false },
  test_settings: {
    enabled: false,
    sample_percentage: 50,
    auto_send_winner: false,
    variations: []
  },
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
          <BroadcastsPage />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
}

describe('BroadcastsPage filters', () => {
  beforeEach(() => {
    currentSearch = {}
    navigateMock.mockReset()
    broadcastList.mockReset()
    broadcastList.mockResolvedValue({
      broadcasts: [],
      total_count: 0,
      categories: [],
      tags: []
    })
  })

  it('sends the URL filters to the list query', async () => {
    currentSearch = {
      status: 'draft',
      q: 'promo',
      category: 'q4',
      tags: ['vip'],
      sender: 'sender-1'
    }
    renderPage()

    await waitFor(() => expect(broadcastList).toHaveBeenCalled())
    expect(broadcastList.mock.calls[0][0]).toMatchObject({
      workspace_id: 'ws1',
      statuses: ['draft'],
      search: 'promo',
      category: 'q4',
      tags: ['vip'],
      sender: 'sender-1'
    })
  })

  it('debounces the search box into the URL', async () => {
    broadcastList.mockResolvedValue({
      broadcasts: [makeBroadcast('bc-1')],
      total_count: 1,
      categories: [],
      tags: []
    })
    renderPage()

    await screen.findByText('Broadcast bc-1')
    const wrapper = screen.getByTestId('broadcasts-search')
    const input = (
      wrapper.tagName === 'INPUT' ? wrapper : wrapper.querySelector('input')
    ) as HTMLInputElement
    fireEvent.change(input, { target: { value: 'promo' } })

    expect(navigateMock).not.toHaveBeenCalled()
    await waitFor(() => expect(navigateMock).toHaveBeenCalled(), { timeout: 2000 })

    const withSearch = navigateMock.mock.calls
      .map((call) => call[0] as { search?: (prev: Record<string, unknown>) => Record<string, unknown> })
      .filter((c) => typeof c.search === 'function')
    expect(withSearch.length).toBeGreaterThan(0)
    expect(withSearch[withSearch.length - 1].search!({ keep: 'me' })).toEqual({
      keep: 'me',
      q: 'promo'
    })
  })

  // The server matches the subjects of the templates a broadcast sends as well as its
  // name, so the box says so rather than promising a name-only search.
  it('says the search also matches subjects', async () => {
    broadcastList.mockResolvedValue({
      broadcasts: [makeBroadcast('bc-1')],
      total_count: 1,
      categories: [],
      tags: []
    })
    renderPage()

    await screen.findByText('Broadcast bc-1')
    expect(screen.getByPlaceholderText('Search by name or subject')).toBeInTheDocument()
    expect(screen.queryByPlaceholderText('Search by name')).not.toBeInTheDocument()
  })

  it('shows the classification on the card and offers the aggregates in the filters', async () => {
    broadcastList.mockResolvedValue({
      broadcasts: [makeBroadcast('bc-1', { category: 'promo', tags: ['q4'] })],
      total_count: 1,
      categories: [
        { category: 'promo', count: 1 },
        { category: '', count: 2 }
      ],
      tags: [{ tag: 'q4', count: 1 }]
    })
    renderPage()

    await screen.findByText('Broadcast bc-1')
    // The classification sits compactly under the name.
    expect(screen.getByText('promo')).toBeInTheDocument()
    expect(screen.getByText('q4')).toBeInTheDocument()
    // The category is its own tag with a folder, apart from the tags: they cannot read as
    // one run ("promo q4")
    expect(screen.getByTestId('classification-category')).toHaveTextContent('promo')
    expect(screen.getAllByTestId('classification-tag').map((tag) => tag.textContent)).toEqual(['q4'])

    // The category dropdown is fed by the workspace-wide aggregate.
    fireEvent.mouseDown(screen.getByTestId('broadcasts-category-filter'))
    // antd's option markup can wrap the text in more than one node, so count matches.
    expect((await screen.findAllByText('promo (1)')).length).toBeGreaterThan(0)
    expect((await screen.findAllByText('No category (2)')).length).toBeGreaterThan(0)
  })

  it('offers the marketing provider senders in the sender filter', async () => {
    broadcastList.mockResolvedValue({
      broadcasts: [makeBroadcast('bc-1')],
      total_count: 1,
      categories: [],
      tags: []
    })
    renderPage()

    await screen.findByText('Broadcast bc-1')
    fireEvent.mouseDown(screen.getByTestId('broadcasts-sender-filter'))
    expect((await screen.findAllByText('Promo <promo@example.com>')).length).toBeGreaterThan(0)
  })

  it('passes the existing categories to the create drawer', async () => {
    broadcastList.mockResolvedValue({
      broadcasts: [makeBroadcast('bc-1')],
      total_count: 1,
      categories: [
        { category: 'promo', count: 1 },
        { category: '', count: 2 }
      ],
      tags: []
    })
    renderPage()

    await screen.findByText('Broadcast bc-1')
    expect(drawerProps.current?.categories).toEqual(['promo'])
  })

  it('passes the workspace tags to the create drawer, for its tags field to offer', async () => {
    broadcastList.mockResolvedValue({
      broadcasts: [makeBroadcast('bc-1')],
      total_count: 1,
      categories: [],
      tags: [
        { tag: 'q4', count: 2 },
        { tag: 'vip', count: 1 }
      ]
    })
    renderPage()

    await screen.findByText('Broadcast bc-1')
    expect(drawerProps.current?.tagSuggestions).toEqual(['q4', 'vip'])
  })

  it('answers filters that match nothing with the way out', async () => {
    currentSearch = { q: 'nothing-matches' }
    renderPage()

    await screen.findByText('No broadcasts match these filters')
    expect(screen.getByText('Try changing or clearing the filters.')).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    const withSearch = navigateMock.mock.calls
      .map((call) => call[0] as { search?: (prev: Record<string, unknown>) => Record<string, unknown> })
      .filter((arg) => typeof arg.search === 'function')
    expect(withSearch[withSearch.length - 1].search!({ keep: 'me', q: 'nothing-matches' })).toMatchObject({
      keep: 'me',
      q: undefined,
      status: undefined,
      category: undefined,
      tags: undefined,
      sender: undefined
    })
  })
})
