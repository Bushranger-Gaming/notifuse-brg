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

// The page's effects depend on workspaces, so every call must answer the same
// objects: a fresh array per render would re-run them forever.
const authMock = vi.hoisted(() => ({
  auth: {
    workspaces: [
      {
        id: 'ws1',
        name: 'Workspace',
        settings: {},
        integrations: []
      }
    ]
  },
  permissions: { permissions: { templates: { read: true, write: true } } }
}))
vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => authMock.auth,
  useWorkspacePermissions: () => authMock.permissions
}))

// Keep the page render shallow — the drawer's own behaviour is covered by its tests.
// importOriginal would load the whole email builder, so the mock is the drawer plus a
// faithful renderCategoryTag: the page reads it through the templates barrel, which
// re-exports it from this very module.
vi.mock('../components/templates/CreateTemplateDrawer', async () => {
  const { Tag } = await import('antd')
  return {
    CreateTemplateDrawer: () => null,
    renderCategoryTag: (category: string) => (
      <Tag variant="filled">
        {category.charAt(0).toUpperCase() + category.slice(1).replace('_', '-')}
      </Tag>
    )
  }
})
vi.mock('../components/templates/TemplatePreviewDrawer', () => ({ default: () => null }))
vi.mock('../components/templates/SendTemplateModal', () => ({ default: () => null }))
vi.mock('@fortawesome/react-fontawesome', () => ({
  FontAwesomeIcon: ({ icon }: { icon: { iconName: string } }) => (
    <span data-icon={icon.iconName} />
  )
}))

const templatesList = vi.fn()
vi.mock('../services/api/template', () => ({
  templatesApi: { list: (...args: unknown[]) => templatesList(...args) }
}))

import { TemplatesPage } from './TemplatesPage'

const makeTemplate = (id: string, overrides: Record<string, unknown> = {}) => ({
  id,
  name: `Template ${id}`,
  version: 1,
  channel: 'email',
  category: 'marketing',
  tags: [],
  email: {
    sender_id: '',
    subject: `Subject of ${id}`,
    compiled_preview: '<p>x</p>',
    visual_editor_tree: {}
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
          <TemplatesPage />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
}

// The search patch of the last navigation that carried one, applied to a previous state
const lastSearchPatch = (calls: unknown[][]): Record<string, unknown> => {
  const withSearch = calls
    .map((call) => call[0] as { search?: (prev: Record<string, unknown>) => Record<string, unknown> })
    .filter((arg) => typeof arg.search === 'function')
  expect(withSearch.length).toBeGreaterThan(0)
  return withSearch[withSearch.length - 1].search!({ keep: 'me' })
}

describe('TemplatesPage filters', () => {
  beforeEach(() => {
    currentSearch = {}
    navigateMock.mockReset()
    templatesList.mockReset()
    templatesList.mockResolvedValue({
      templates: [
        makeTemplate('welcome', { tags: ['vip'] }),
        makeTemplate('receipt')
      ]
    })
  })

  it('filters client side by name', async () => {
    currentSearch = { q: 'welcome' }
    renderPage()

    await screen.findByText('Template welcome')
    expect(screen.queryByText('Template receipt')).not.toBeInTheDocument()
  })

  it('filters client side by subject too', async () => {
    currentSearch = { q: 'Subject of receipt' }
    renderPage()

    await screen.findByText('Template receipt')
    expect(screen.queryByText('Template welcome')).not.toBeInTheDocument()
  })

  it('filters client side by tags', async () => {
    currentSearch = { tags: ['vip'] }
    renderPage()

    await screen.findByText('Template welcome')
    expect(screen.queryByText('Template receipt')).not.toBeInTheDocument()
  })

  it('shows the tags in the row', async () => {
    renderPage()

    await screen.findByText('Template welcome')
    expect(screen.getByText('vip')).toBeInTheDocument()
  })

  it('offers the loaded templates tags in the filter', async () => {
    renderPage()

    await screen.findByText('Template welcome')
    fireEvent.mouseDown(screen.getByTestId('templates-tags-filter'))
    // The row's own tag also reads "vip", so count matches rather than demanding one.
    expect((await screen.findAllByText('vip')).length).toBeGreaterThan(1)
  })

  it('debounces the search box into the URL', async () => {
    renderPage()

    await screen.findByText('Template welcome')
    const wrapper = screen.getByTestId('templates-search')
    const input = (
      wrapper.tagName === 'INPUT' ? wrapper : wrapper.querySelector('input')
    ) as HTMLInputElement
    fireEvent.change(input, { target: { value: 'receipt' } })

    expect(navigateMock).not.toHaveBeenCalled()
    await waitFor(() => expect(navigateMock).toHaveBeenCalled(), { timeout: 2000 })

    const withSearch = navigateMock.mock.calls
      .map((call) => call[0] as { search?: (prev: Record<string, unknown>) => Record<string, unknown> })
      .filter((c) => typeof c.search === 'function')
    expect(withSearch.length).toBeGreaterThan(0)
    expect(withSearch[withSearch.length - 1].search!({ keep: 'me' })).toEqual({
      keep: 'me',
      q: 'receipt'
    })
  })

  it('shows the no-match empty state for a search that matches nothing, with a way out', async () => {
    currentSearch = { q: 'no-such-template', tags: ['vip'] }
    renderPage()

    await screen.findByText('No templates match these filters')
    expect(screen.getByText('Try changing or clearing the filters.')).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(lastSearchPatch(navigateMock.mock.calls)).toEqual({
      keep: 'me',
      q: undefined,
      tags: undefined
    })
    // The search box is emptied with the filters, not left holding the old term
    expect(screen.getByPlaceholderText('Search by name or subject')).toHaveValue('')
  })
})
