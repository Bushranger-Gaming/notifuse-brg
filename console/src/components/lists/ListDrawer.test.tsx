import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach, type Mock } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App as AntApp } from 'antd'
import { CreateListDrawer } from './ListDrawer'
import { listsApi } from '../../services/api/list'
import type { List } from '../../services/api/types'

// The double opt-in template selector pulls in the whole template editor.
vi.mock('../templates', () => ({ TemplateSelectorInput: () => null }))

vi.mock('../../services/api/list', () => ({
  listsApi: { create: vi.fn(), update: vi.fn() }
}))

const makeList = (overrides: Partial<List> = {}): List =>
  ({
    id: 'newsletter',
    name: 'Newsletter',
    description: '',
    is_double_optin: false,
    is_public: false,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...overrides
  }) as unknown as List

const renderDrawer = (list: List, props: { tagSuggestions?: string[] } = {}) => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <AntApp>
        <CreateListDrawer workspaceId="ws1" list={list} categories={['promo']} {...props} />
      </AntApp>
    </QueryClientProvider>
  )
}

// The server keeps the stored category and tags when an update names neither, so the
// drawer must always name them: an edit that touched neither still carries what is
// stored, and clearing a field sends an explicit empty value (an omitted key would
// keep the old one).
describe('CreateListDrawer category and tags', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    ;(listsApi.update as Mock).mockResolvedValue({ list: {} })
  })

  it('sends the stored category and tags through an edit that never touched them', async () => {
    renderDrawer(makeList({ category: 'promo', tags: ['vip', 'q4'] }))
    await userEvent.click(screen.getByRole('button', { name: /Edit List/i }))

    await userEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(listsApi.update).toHaveBeenCalled())
    const payload = (listsApi.update as Mock).mock.calls[0][0]
    expect(payload.category).toBe('promo')
    expect(payload.tags).toEqual(['vip', 'q4'])
  })

  // The tags field used to hide its contract: no hint, no limits, placeholders that repeated
  // the label. The shared field says how tags are added and keeps to the server's limits.
  it('explains the tags field and holds category and tags to the server limits', async () => {
    renderDrawer(makeList({ category: 'promo', tags: ['vip'] }))
    await userEvent.click(screen.getByRole('button', { name: /Edit List/i }))

    expect(screen.getByTestId('tags-hint')).toHaveTextContent(
      'Press Enter, comma or space to add a tag. Tags are saved in lowercase.'
    )
    expect(document.querySelector('input[maxlength="64"]')).not.toBeNull()
    expect(screen.queryByPlaceholderText('Category')).not.toBeInTheDocument()
    expect(screen.queryByPlaceholderText('Tags')).not.toBeInTheDocument()
  })

  it('offers the workspace tags as suggestions, and saves a tag lowercased', async () => {
    renderDrawer(makeList({ tags: [] }), { tagSuggestions: ['vip', 'q4'] })
    await userEvent.click(screen.getByRole('button', { name: /Edit List/i }))

    const tags = within(screen.getByTestId('tags-hint').parentElement as HTMLElement).getByRole('combobox')
    await userEvent.click(tags)
    expect((await screen.findAllByRole('option')).map((option) => option.textContent)).toEqual(['vip', 'q4'])
    await userEvent.type(tags, 'Welcome{enter}')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(listsApi.update).toHaveBeenCalled())
    expect((listsApi.update as Mock).mock.calls[0][0].tags).toEqual(['welcome'])
  })

  it('sends an empty category and an empty tag list for a list without any', async () => {
    renderDrawer(makeList())
    await userEvent.click(screen.getByRole('button', { name: /Edit List/i }))

    await userEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(listsApi.update).toHaveBeenCalled())
    const payload = (listsApi.update as Mock).mock.calls[0][0]
    expect(payload.category).toBe('')
    expect(payload.tags).toEqual([])
  })

  it('sends an empty category and empty tags when the operator clears them', async () => {
    renderDrawer(makeList({ category: 'promo', tags: ['vip'] }))
    await userEvent.click(screen.getByRole('button', { name: /Edit List/i }))

    // The clear icon makes the field undefined (typing the text away makes it '').
    await userEvent.click(document.querySelector('.ant-select-clear') as HTMLElement)
    // The tag is removed through its own remove control.
    const remove = document.querySelector('.ant-select-selection-item-remove') as HTMLElement
    await userEvent.click(remove)
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(listsApi.update).toHaveBeenCalled())
    const payload = (listsApi.update as Mock).mock.calls[0][0]
    // Present and empty, not undefined: JSON drops an undefined key and the server
    // would read the update as "leave the category alone".
    expect(payload.category).toBe('')
    expect(payload.tags).toEqual([])
  })

  it('creates a list without a category key', async () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    ;(listsApi.create as Mock).mockResolvedValue({ list: {} })
    render(
      <QueryClientProvider client={queryClient}>
        <AntApp>
          <CreateListDrawer workspaceId="ws1" categories={['promo']} />
        </AntApp>
      </QueryClientProvider>
    )
    await userEvent.click(screen.getByRole('button', { name: /Create List/i }))
    await userEvent.type(screen.getByPlaceholderText('Enter list name'), 'News')
    await userEvent.click(screen.getByRole('button', { name: 'Create' }))

    await waitFor(() => expect(listsApi.create).toHaveBeenCalled())
    const payload = (listsApi.create as Mock).mock.calls[0][0]
    expect(payload.category).toBeUndefined()
    expect(payload.tags).toEqual([])
  })
})

describe('CreateListDrawer and the id', () => {
  it('asks for a name only, and makes the id itself', async () => {
    vi.clearAllMocks()
    ;(listsApi.create as Mock).mockResolvedValue({ list: {} })
    render(
      <QueryClientProvider client={new QueryClient()}>
        <AntApp>
          <CreateListDrawer workspaceId="ws1" />
        </AntApp>
      </QueryClientProvider>
    )
    await userEvent.click(screen.getByRole('button', { name: /Create List/i }))
    expect(screen.queryByText('List ID')).not.toBeInTheDocument()
    await userEvent.type(screen.getByPlaceholderText('Enter list name'), 'VIP members')
    await userEvent.click(screen.getByRole('button', { name: 'Create' }))

    await waitFor(() => expect(listsApi.create).toHaveBeenCalledTimes(1))
    expect((listsApi.create as Mock).mock.calls[0][0]).toMatchObject({
      name: 'VIP members',
      id: expect.stringMatching(/^vipmembers[a-z0-9]{6}$/)
    })
  })
})
