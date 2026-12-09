import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App, message } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { ApiError } from '../services/api/errors'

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
  auth: { workspaces: [{ id: 'ws1', name: 'Workspace' }] },
  permissions: { permissions: { lists: { read: true, write: true } } }
}))
vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => authMock.auth,
  useWorkspacePermissions: () => authMock.permissions
}))

// The icon is the only content of the delete button; render something a test can find.
vi.mock('@fortawesome/react-fontawesome', () => ({
  FontAwesomeIcon: ({ icon }: { icon: { iconName: string } }) => (
    <span data-icon={icon.iconName} />
  )
}))

// Keep the page render shallow: these children play no part in deleting a list.
// The drawer is rendered for the create button and for every list; it records the
// category suggestions each one is offered.
const drawerCategories = vi.hoisted(() => [] as string[][])
vi.mock('../components/lists/ListDrawer', () => ({
  CreateListDrawer: ({ categories }: { categories?: string[] }) => {
    drawerCategories.push(categories ?? [])
    return null
  }
}))
vi.mock('../components/lists/ImportContactsToListButton', () => ({
  ImportContactsToListButton: () => null
}))
vi.mock('../components/lists/ListStats', () => ({ ListStats: () => null }))
vi.mock('../components/templates/TemplatePreviewDrawer', () => ({ default: () => null }))
vi.mock('../components/templates/CreateTemplateDrawer', () => ({
  CreateTemplateDrawer: () => null
}))
vi.mock('../services/api/template', () => ({ templatesApi: { get: vi.fn() } }))

const deleteList = vi.fn()
vi.mock('../services/api/list', () => ({
  listsApi: {
    list: vi.fn().mockResolvedValue({
      lists: [
        {
          id: 'newsletter',
          name: 'Newsletter',
          is_double_optin: false,
          is_public: false,
          created_at: '2026-01-01T00:00:00Z',
          updated_at: '2026-01-01T00:00:00Z'
        }
      ]
    }),
    delete: (...args: unknown[]) => deleteList(...args)
  }
}))

import { listsApi } from '../services/api/list'
import { ListsPage } from './ListsPage'

const renderPage = () => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <App>
          <ListsPage />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
}

// Opens the delete dialog of the one list, confirms with its id and submits.
const deleteTheList = async (container: HTMLElement) => {
  await screen.findByText('Newsletter')
  const trash = container.querySelector('[data-icon="trash-can"]')?.closest('button')
  expect(trash).toBeTruthy()
  fireEvent.click(trash as HTMLButtonElement)

  fireEvent.change(await screen.findByPlaceholderText('Enter list ID to confirm'), {
    target: { value: 'newsletter' }
  })
  fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
}

describe('ListsPage list deletion', () => {
  beforeEach(() => {
    deleteList.mockReset()
    vi.mocked(message.error).mockClear()
  })

  // The 409 lists the automations holding the list, which the generic "Failed to delete list"
  // left the user no way to find out. The console says it in its own, translated words, and
  // leaves it on screen long enough to read the names.
  const refusedWith = (automations: string[], count = automations.length) =>
    new ApiError('the server sentence', 409, {
      error: 'the server sentence',
      automations: automations.map((name, i) => ({ id: `auto-${i}`, name })),
      automations_count: count
    })

  it.each([
    {
      case: 'one automation, named',
      refusal: refusedWith(['Welcome series']),
      shown:
        'The list "Newsletter" can\'t be deleted while the live automation "Welcome series" uses it. Pause it first, or change it to stop using the list.'
    },
    {
      case: 'two automations, both named',
      refusal: refusedWith(['Welcome series', 'Win-back']),
      shown:
        'The list "Newsletter" can\'t be deleted while the live automations "Welcome series" and "Win-back" use it. Pause them first, or change them to stop using the list.'
    },
    {
      case: 'three automations, all named',
      refusal: refusedWith(['A', 'B', 'C']),
      shown:
        'The list "Newsletter" can\'t be deleted while the live automations "A", "B" and "C" use it. Pause them first, or change them to stop using the list.'
    },
    // Past three, the others are counted rather than named.
    {
      case: 'four automations, three named and one counted',
      refusal: refusedWith(['A', 'B', 'C', 'D']),
      shown:
        'The list "Newsletter" can\'t be deleted while the live automations "A", "B", "C" and 1 more use it. Pause them first, or change them to stop using the list.'
    },
    {
      case: 'five automations, three named and two counted',
      refusal: refusedWith(['A', 'B', 'C', 'D', 'E']),
      shown:
        'The list "Newsletter" can\'t be deleted while the live automations "A", "B", "C" and 2 more use it. Pause them first, or change them to stop using the list.'
    },
    // A member who may not read automations is told how many, and not which.
    {
      case: 'one automation, counted',
      refusal: refusedWith([], 1),
      shown:
        'The list "Newsletter" can\'t be deleted while a live automation uses it. Ask someone with access to automations to pause it.'
    },
    {
      case: 'several automations, counted',
      refusal: refusedWith([], 3),
      shown:
        'The list "Newsletter" can\'t be deleted while 3 live automations use it. Ask someone with access to automations to pause them.'
    }
  ])('explains a refusal while live automations use the list: $case', async ({ refusal, shown }) => {
    deleteList.mockRejectedValue(refusal)

    const { container } = renderPage()
    await deleteTheList(container)

    await waitFor(() => expect(message.error).toHaveBeenCalledWith({ content: shown, duration: 10 }))
    expect(deleteList).toHaveBeenCalledWith({ workspace_id: 'ws1', id: 'newsletter' })
  })

  it("shows the server's sentence for a refusal that lists no automations", async () => {
    // A body without the automations: an older server, or another conflict.
    const refusal =
      'cannot delete list "Newsletter" while the live automation "Welcome series" uses it: pause the automation first, or change it to stop using the list'
    deleteList.mockRejectedValue(new ApiError(refusal, 409, { error: refusal }))

    const { container } = renderPage()
    await deleteTheList(container)

    await waitFor(() =>
      expect(message.error).toHaveBeenCalledWith({ content: refusal, duration: 10 })
    )
  })

  it('keeps the generic message for any other failure', async () => {
    deleteList.mockRejectedValue(new ApiError('pq: connection reset', 500))

    const { container } = renderPage()
    await deleteTheList(container)

    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Failed to delete list'))
    expect(message.error).not.toHaveBeenCalledWith('pq: connection reset')
  })
})

// The search patch of the last navigation that carried one, applied to a previous state
const lastSearchPatch = (calls: unknown[][]): Record<string, unknown> => {
  const withSearch = calls
    .map((call) => call[0] as { search?: (prev: Record<string, unknown>) => Record<string, unknown> })
    .filter((arg) => typeof arg.search === 'function')
  expect(withSearch.length).toBeGreaterThan(0)
  return withSearch[withSearch.length - 1].search!({ keep: 'me' })
}

describe('ListsPage filters', () => {
  beforeEach(() => {
    currentSearch = {}
    navigateMock.mockReset()
    vi.mocked(listsApi.list).mockResolvedValue({
      lists: [
        {
          id: 'newsletter',
          name: 'Newsletter',
          is_double_optin: false,
          is_public: true,
          category: 'promo',
          tags: ['vip', 'q4'],
          created_at: '2026-01-01T00:00:00Z',
          updated_at: '2026-01-01T00:00:00Z'
        },
        {
          id: 'alerts',
          name: 'Internal alerts',
          is_double_optin: false,
          is_public: false,
          created_at: '2026-01-02T00:00:00Z',
          updated_at: '2026-01-02T00:00:00Z'
        }
      ]
    })
  })

  // The URL filters are applied client side over the loaded lists.
  it.each([
    ['name', { q: 'news' }, ['newsletter']],
    ['id', { q: 'alert' }, ['alerts']],
    ['category', { category: 'promo' }, ['newsletter']],
    ['no-category sentinel', { category: '__none__' }, ['alerts']],
    ['tags', { tags: ['vip'] }, ['newsletter']],
    ['public visibility', { visibility: 'public' }, ['newsletter']],
    ['private visibility', { visibility: 'private' }, ['alerts']]
  ])('filters by %s', async (_label, search, expected) => {
    currentSearch = search
    renderPage()

    // Wait for the data, then count the rendered cards by their delete buttons.
    await waitFor(() => {
      const trashButtons = document.querySelectorAll('[data-icon="trash-can"]')
      expect(trashButtons.length).toBe(expected.length)
    })
    for (const id of expected) {
      expect(
        screen.getByText(id === 'newsletter' ? 'Newsletter' : 'Internal alerts')
      ).toBeInTheDocument()
    }
  })

  // Two lists filed under the same category must offer it once.
  it('offers each existing category once to the drawers', async () => {
    drawerCategories.length = 0
    vi.mocked(listsApi.list).mockResolvedValue({
      lists: ['a', 'b', 'c'].map((id, index) => ({
        id,
        name: `List ${id}`,
        is_double_optin: false,
        is_public: true,
        category: index < 2 ? 'promo' : 'alerts',
        created_at: '2026-01-01T00:00:00Z',
        updated_at: '2026-01-01T00:00:00Z'
      }))
    })
    renderPage()

    await screen.findByText('List a')
    expect(drawerCategories.length).toBeGreaterThan(0)
    for (const categories of drawerCategories.filter((c) => c.length > 0)) {
      expect(categories).toEqual(['alerts', 'promo'])
    }
  })

  it('debounces the search box into the URL', async () => {
    renderPage()

    await screen.findByText('Newsletter')
    const input = screen
      .getByTestId('lists-search')
      .querySelector('input') as HTMLInputElement
    fireEvent.change(input, { target: { value: 'news' } })

    expect(navigateMock).not.toHaveBeenCalled()
    await waitFor(() => expect(navigateMock).toHaveBeenCalled(), { timeout: 2000 })

    const arg = navigateMock.mock.calls[0][0] as {
      search: (prev: Record<string, unknown>) => Record<string, unknown>
    }
    expect(arg.search({ keep: 'me' })).toEqual({ keep: 'me', q: 'news' })
  })

  it('writes the category filter to the URL', async () => {
    renderPage()

    await screen.findByText('Newsletter')
    // antd's select opens its dropdown on a mousedown of the component root.
    fireEvent.mouseDown(screen.getByTestId('lists-category-filter'))
    fireEvent.click(await screen.findByText('promo (1)'))

    await waitFor(() => {
      const withSearch = navigateMock.mock.calls
        .map((call) => call[0] as { search?: (prev: Record<string, unknown>) => Record<string, unknown> })
        .filter((c) => typeof c.search === 'function')
      expect(withSearch.length).toBeGreaterThan(0)
      expect(
        withSearch[withSearch.length - 1].search!({ keep: 'me' })
      ).toEqual({ keep: 'me', category: 'promo' })
    })
  })

  it('shows the empty state when nothing matches, with a way out', async () => {
    currentSearch = { q: 'no-such-list', category: 'promo', tags: ['vip'], visibility: 'public' }
    renderPage()

    await screen.findByText('No lists match these filters')
    expect(screen.getByText('Try changing or clearing the filters.')).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(lastSearchPatch(navigateMock.mock.calls)).toEqual({
      keep: 'me',
      q: undefined,
      category: undefined,
      tags: undefined,
      visibility: undefined
    })
  })
})
