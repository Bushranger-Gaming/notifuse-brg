import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, waitFor, fireEvent, screen, within } from '@testing-library/react'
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

// The URL is the page's state, so the test drives it directly: currentSearch is what
// useSearch answers, and every navigation is captured for inspection.
let currentSearch: Record<string, unknown> = {}
const navigateMock = vi.fn()
vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ workspaceId: 'ws1' }),
  useSearch: () => currentSearch,
  useNavigate: () => navigateMock
}))
vi.mock('../router', () => ({
  workspaceAutomationsRoute: { id: '/console/workspace/$workspaceId/automations' }
}))

vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', name: 'Workspace' }] }),
  useWorkspacePermissions: () => ({ permissions: { automations: { write: true } } })
}))

// Keep the page render shallow — these children are exercised by their own tests.
// The markers let the tests tell the two views and the drawer apart.
vi.mock('../components/automations/AutomationCard', () => ({
  AutomationCard: ({ automation }: { automation: { id: string } }) => (
    <div data-testid="automation-card">{automation.id}</div>
  )
}))
vi.mock('../components/automations/AutomationsTable', () => ({
  AutomationsTable: ({
    automations,
    loading
  }: {
    automations: { id: string }[]
    loading?: boolean
  }) => (
    <div data-testid="automations-table" data-loading={String(Boolean(loading))}>
      {automations.map((a) => a.id).join(',')}
    </div>
  )
}))
const drawerProps: { current: Record<string, unknown> | undefined } = { current: undefined }
vi.mock('../components/automations/UpsertAutomationDrawer', () => ({
  UpsertAutomationDrawer: (props: Record<string, unknown>) => {
    drawerProps.current = props
    return null
  }
}))

const templatesList = vi.fn().mockResolvedValue({ templates: [] })
vi.mock('../services/api/template', () => ({
  templatesApi: { list: (...args: unknown[]) => templatesList(...args) }
}))
const automationList = vi.fn().mockResolvedValue({
  automations: [],
  total: 0,
  categories: []
})
vi.mock('../services/api/automation', () => ({
  automationApi: { list: (...args: unknown[]) => automationList(...args) },
  NO_CATEGORY_FILTER: '__none__'
}))
vi.mock('../services/api/list', () => ({
  listsApi: { list: vi.fn().mockResolvedValue({ lists: [] }) }
}))
vi.mock('../services/api/segment', () => ({
  listSegments: vi.fn().mockResolvedValue({ segments: [] })
}))

import { AutomationsPage } from './AutomationsPage'

const makeAutomation = (id: string, overrides: Record<string, unknown> = {}) => ({
  id,
  workspace_id: 'ws1',
  name: `Automation ${id}`,
  status: 'draft',
  list_id: '',
  category: '',
  tags: [],
  root_node_id: '',
  nodes: [],
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  ...overrides
})

const renderPage = () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const tree = () => (
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <App>
          <AutomationsPage />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
  const utils = render(tree())
  // The URL is read through a mock, so a test that changes it re-renders by hand
  return { ...utils, rerenderPage: () => utils.rerender(tree()) }
}

// A navigation's search updater applied to a previous state, so assertions read the
// patch the page asked for rather than the callback that carries it.
const appliedPatch = (call: unknown): Record<string, unknown> => {
  const search = (call as { search: (prev: Record<string, unknown>) => Record<string, unknown> }).search
  return search({ page: 3, keep: 'me' })
}

// The last navigation that carried a search updater — view clicks can queue calls
// that carry none.
const lastPatch = (): Record<string, unknown> => {
  const withSearch = navigateMock.mock.calls
    .map((call) => call[0] as { search?: (prev: Record<string, unknown>) => Record<string, unknown> })
    .filter((arg) => typeof arg.search === 'function')
  expect(withSearch.length).toBeGreaterThan(0)
  return withSearch[withSearch.length - 1].search!({ page: 3, keep: 'me' })
}

describe('AutomationsPage', () => {
  beforeEach(() => {
    currentSearch = {}
    navigateMock.mockReset()
    automationList.mockClear()
    automationList.mockResolvedValue({ automations: [], total: 0, categories: [] })
    window.localStorage.clear()
    drawerProps.current = undefined
  })
  afterEach(() => vi.useRealTimers())

  // Automations was the one page with a 4-level title and no padding of its own
  it('has the header every other list page has: a 24px title in the page padding', () => {
    const { container } = renderPage()

    const title = screen.getByText('Automations')
    expect(title).toHaveClass('text-2xl', 'font-medium')
    expect(container.firstElementChild?.firstElementChild).toHaveClass('p-6')
    expect(screen.queryByRole('heading', { name: 'Automations' })).not.toBeInTheDocument()
  })

  it('fetches all email templates (no category filter) so email nodes resolve any selected template', async () => {
    renderPage()

    await waitFor(() => expect(templatesList).toHaveBeenCalled())
    const params = templatesList.mock.calls[0][0] as {
      workspace_id: string
      channel?: string
      category?: string
    }
    expect(params.workspace_id).toBe('ws1')
    expect(params.channel).toBe('email')
    expect(params.category).toBeUndefined()
  })

  it('sends the URL filters to the list query', async () => {
    currentSearch = {
      q: 'cross',
      status: ['live'],
      category: '__none__',
      tags: ['on-hold'],
      sort: 'name:asc',
      page: 2,
      pageSize: 25
    }
    renderPage()

    await waitFor(() => expect(automationList).toHaveBeenCalled())
    expect(automationList.mock.calls[0][0]).toEqual({
      workspace_id: 'ws1',
      limit: 25,
      offset: 25,
      q: 'cross',
      status: ['live'],
      category: '__none__',
      tags: ['on-hold'],
      sort: 'name:asc'
    })
  })

  it('debounces the search box and resets the page when it lands', async () => {
    vi.useFakeTimers()
    renderPage()

    const wrapper = screen.getByTestId('automations-search')
    const input = (wrapper.tagName === 'INPUT' ? wrapper : wrapper.querySelector('input')) as HTMLInputElement
    fireEvent.change(input, { target: { value: 'cross' } })

    // Nothing navigates before the debounce elapses.
    expect(navigateMock).not.toHaveBeenCalled()
    vi.advanceTimersByTime(300)

    expect(navigateMock).toHaveBeenCalledTimes(1)
    const patch = appliedPatch(navigateMock.mock.calls[0][0])
    expect(patch.q).toBe('cross')
    // a new search restarts from page 1
    expect(patch.page).toBeUndefined()
    // the other state survives the patch
    expect(patch.keep).toBe('me')
  })

  it('defaults to the table view and remembers the browser choice', async () => {
    automationList.mockResolvedValue({
      automations: [makeAutomation('auto-1')],
      total: 1,
      categories: []
    })

    const { unmount } = renderPage()
    await waitFor(() => expect(screen.getByTestId('automations-table')).toBeInTheDocument())
    expect(screen.queryByTestId('automation-card')).not.toBeInTheDocument()
    unmount()

    // A browser that last chose cards opens on cards, URL or no URL.
    window.localStorage.setItem('notifuse.automations.view', 'cards')
    renderPage()
    await waitFor(() => expect(screen.getByTestId('automation-card')).toBeInTheDocument())
    expect(screen.queryByTestId('automations-table')).not.toBeInTheDocument()
  })

  it('lets the URL view win over the remembered choice in both directions', async () => {
    automationList.mockResolvedValue({
      automations: [makeAutomation('auto-1')],
      total: 1,
      categories: []
    })

    // The shared link says table while this browser last chose cards.
    window.localStorage.setItem('notifuse.automations.view', 'cards')
    currentSearch = { view: 'table' }
    const { unmount } = renderPage()
    await waitFor(() => expect(screen.getByTestId('automations-table')).toBeInTheDocument())
    expect(screen.queryByTestId('automation-card')).not.toBeInTheDocument()
    unmount()

    // The shared link says cards while this browser never chose (the table is the
    // default).
    window.localStorage.clear()
    currentSearch = { view: 'cards' }
    renderPage()
    await waitFor(() => expect(screen.getByTestId('automation-card')).toBeInTheDocument())
    expect(screen.queryByTestId('automations-table')).not.toBeInTheDocument()
  })

  it('writes the explicit view choice to the URL, table included', async () => {
    renderPage()

    fireEvent.click(screen.getByText('Cards'))
    expect(lastPatch().view).toBe('cards')

    fireEvent.click(screen.getByText('Table'))
    expect(lastPatch().view).toBe('table')
  })

  it('groups the table into category sections with counts', async () => {
    currentSearch = { group: true }
    automationList.mockResolvedValue({
      automations: [
        makeAutomation('auto-1', { category: 'Cross-sell' }),
        makeAutomation('auto-2', { category: 'Cross-sell' }),
        makeAutomation('auto-3', {})
      ],
      total: 3,
      categories: []
    })
    renderPage()

    await waitFor(() => expect(screen.getByText('Cross-sell (2)')).toBeInTheDocument())
    expect(screen.getByText('No category (1)')).toBeInTheDocument()
  })

  it('offers the workspace-wide tags for the filter, plus any selected tag', async () => {
    // The aggregate reaches past the loaded page: a tag no row on this page carries
    // is still offered, and so is a tag a shared link selected that exists nowhere
    // but in the link.
    automationList.mockResolvedValue({
      automations: [makeAutomation('auto-1', { tags: ['page-tag'] })],
      total: 1,
      categories: [],
      tags: [
        { tag: 'on-hold', count: 2 },
        { tag: 'bitstarz', count: 1 }
      ]
    })
    currentSearch = { tags: ['link-tag'] }
    renderPage()

    // antd's select opens its dropdown on a mousedown of the component root.
    fireEvent.mouseDown(screen.getByTestId('automations-tags-filter'))

    // antd's option markup wraps the text in more than one node, so the assertions
    // count matches rather than demanding a single one.
    expect(await screen.findByText('on-hold')).toBeInTheDocument()
    expect(screen.getAllByText('bitstarz').length).toBeGreaterThan(0)
    expect(screen.getAllByText('link-tag').length).toBeGreaterThan(0)
  })

  it('offers the workspace categories as suggestions to the editor', async () => {
    automationList.mockResolvedValue({
      automations: [makeAutomation('auto-1')],
      total: 1,
      categories: [
        { category: 'Cross-sell', count: 1 },
        { category: '', count: 0 }
      ]
    })
    renderPage()

    await waitFor(() => expect(drawerProps.current?.categories).toEqual(['Cross-sell']))
  })

  it('shows the filtered empty state when nothing matches, with a way out', async () => {
    currentSearch = { q: 'nothing-matches', status: ['live'], category: 'Welcome', tags: ['vip'], page: 2 }
    renderPage()

    await waitFor(() =>
      expect(screen.getByText('No automations match these filters')).toBeInTheDocument()
    )
    expect(screen.getByText('Try changing or clearing the filters.')).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(lastPatch()).toEqual({
      page: undefined,
      keep: 'me',
      q: undefined,
      status: undefined,
      category: undefined,
      tags: undefined
    })
  })
  // The query key changes on every filter, sort, page and debounced keystroke. The old
  // rows stay on screen while the next answer loads, so the table does not blink out
  // and back.
  describe('while the list loads', () => {
    it('shows a skeleton on the first load only', async () => {
      let resolveFirst: (value: unknown) => void = () => {}
      automationList.mockReturnValueOnce(new Promise((resolve) => (resolveFirst = resolve)))
      renderPage()

      expect(screen.getByRole('status', { name: 'Loading automations...' })).toBeInTheDocument()
      expect(screen.queryByTestId('automations-table')).not.toBeInTheDocument()

      resolveFirst({ automations: [makeAutomation('a1')], total: 1, categories: [] })
      await waitFor(() => expect(screen.getByTestId('automations-table')).toHaveTextContent('a1'))
      expect(screen.queryByRole('status', { name: 'Loading automations...' })).not.toBeInTheDocument()
    })

    it('keeps the previous rows, marked as loading, while a new filter loads', async () => {
      automationList.mockResolvedValueOnce({
        automations: [makeAutomation('a1')],
        total: 1,
        categories: []
      })
      const { rerenderPage } = renderPage()
      await waitFor(() => expect(screen.getByTestId('automations-table')).toHaveTextContent('a1'))
      expect(screen.getByTestId('automations-table')).toHaveAttribute('data-loading', 'false')

      let resolveNext: (value: unknown) => void = () => {}
      automationList.mockReturnValueOnce(new Promise((resolve) => (resolveNext = resolve)))
      currentSearch = { q: 'next' }
      rerenderPage()

      await waitFor(() =>
        expect(screen.getByTestId('automations-table')).toHaveAttribute('data-loading', 'true')
      )
      // The old rows are still there, and no skeleton replaced them
      expect(screen.getByTestId('automations-table')).toHaveTextContent('a1')
      expect(screen.queryByRole('status', { name: 'Loading automations...' })).not.toBeInTheDocument()

      resolveNext({ automations: [makeAutomation('a2')], total: 1, categories: [] })
      await waitFor(() => expect(screen.getByTestId('automations-table')).toHaveTextContent('a2'))
      expect(screen.getByTestId('automations-table')).toHaveAttribute('data-loading', 'false')
    })
  })

  // A failed load used to replace the whole page, header and toolbar included, with a
  // title and the raw error in red, and no way to try again.
  describe('when the list cannot be loaded', () => {
    it('shows the error with Retry and keeps the header and the toolbar', async () => {
      automationList.mockRejectedValueOnce(new Error('upstream unavailable'))
      renderPage()

      const alert = await screen.findByRole('alert')
      expect(alert).toHaveTextContent('Could not load automations')
      expect(alert).toHaveTextContent('upstream unavailable')
      expect(screen.getByText('Automations')).toBeInTheDocument()
      expect(screen.getByTestId('automations-search')).toBeInTheDocument()
      expect(screen.getByTestId('automations-status-filter')).toBeInTheDocument()
      expect(screen.queryByTestId('automations-table')).not.toBeInTheDocument()
      expect(screen.queryByText('No automations yet')).not.toBeInTheDocument()
    })

    it('loads the list when Retry succeeds', async () => {
      automationList.mockRejectedValueOnce(new Error('upstream unavailable'))
      renderPage()

      automationList.mockResolvedValueOnce({
        automations: [makeAutomation('a1')],
        total: 1,
        categories: []
      })
      await userEvent.click(await within(await screen.findByRole('alert')).findByRole('button', { name: /retry/i }))

      await waitFor(() => expect(screen.getByTestId('automations-table')).toHaveTextContent('a1'))
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
      expect(automationList).toHaveBeenCalledTimes(2)
    })
  })
})
