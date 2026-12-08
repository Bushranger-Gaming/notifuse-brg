import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach, type Mock } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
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

const renderDrawer = (list: List) => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <AntApp>
        <CreateListDrawer workspaceId="ws1" list={list} categories={['promo']} />
      </AntApp>
    </QueryClientProvider>
  )
}

// The list update replaces the whole list, so the drawer must send the category
// and tags it shows; an edit that touched neither still carries what is stored,
// and a list without any sends an explicit empty tag list.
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

  it('sends no category and an empty tag list for a list without any', async () => {
    renderDrawer(makeList())
    await userEvent.click(screen.getByRole('button', { name: /Edit List/i }))

    await userEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(listsApi.update).toHaveBeenCalled())
    const payload = (listsApi.update as Mock).mock.calls[0][0]
    expect(payload.category).toBeUndefined()
    expect(payload.tags).toEqual([])
  })
})
