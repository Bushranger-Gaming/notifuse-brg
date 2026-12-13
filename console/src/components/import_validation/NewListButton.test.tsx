import '../../__tests__/resizeObserverMock'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { List } from '../../services/api/types'
import { listsApi } from '../../services/api/list'
import { importQueryKeys } from './hooks'
import { NewListButton } from './NewListButton'

vi.mock('../../services/api/list', () => ({ listsApi: { create: vi.fn(), list: vi.fn() } }))

const known = [{ id: 'vip', name: 'VIP' }] as List[]

function setup() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(importQueryKeys.lists('kanga'), known)
  const onCreated = vi.fn()
  render(
    <QueryClientProvider client={client}>
      <NewListButton workspaceId="kanga" lists={known} onCreated={onCreated} />
    </QueryClientProvider>
  )
  return { client, onCreated }
}

describe('NewListButton', () => {
  beforeEach(() => vi.clearAllMocks())

  it('makes a private list from a name alone, adds it to the choice and chooses it', async () => {
    vi.mocked(listsApi.create).mockImplementation(async (request) => ({ list: { ...request } as unknown as List }))
    const { client, onCreated } = setup()
    await userEvent.click(screen.getByRole('button', { name: 'Make a new list' }))
    await userEvent.type(screen.getByRole('textbox', { name: 'Name of the new list' }), '  December upload {Enter}')

    await waitFor(() => expect(onCreated).toHaveBeenCalledTimes(1))
    const request = vi.mocked(listsApi.create).mock.calls[0][0]
    expect(request).toMatchObject({ workspace_id: 'kanga', name: 'December upload', is_double_optin: false, is_public: false })
    expect(request.id).toMatch(/^decemberupload[a-z0-9]{6}$/)
    expect(onCreated).toHaveBeenCalledWith(request.id)
    expect(client.getQueryData<List[]>(importQueryKeys.lists('kanga'))?.map((list) => list.name)).toEqual(['VIP', 'December upload'])
    expect(screen.getByRole('button', { name: 'Make a new list' })).toBeInTheDocument()
  })

  it('does not make a second list with the same name', async () => {
    setup()
    await userEvent.click(screen.getByRole('button', { name: 'Make a new list' }))
    await userEvent.type(screen.getByRole('textbox'), 'vip{Enter}')
    expect(screen.getByRole('alert')).toHaveTextContent('There is already a list with this name.')
    expect(screen.getByRole('button', { name: 'Make list' })).toBeDisabled()
    expect(listsApi.create).not.toHaveBeenCalled()
  })

  it('says why a list could not be made and keeps the name', async () => {
    vi.mocked(listsApi.create).mockRejectedValue(new Error('no write permission'))
    const { onCreated } = setup()
    await userEvent.click(screen.getByRole('button', { name: 'Make a new list' }))
    await userEvent.type(screen.getByRole('textbox'), 'Cold{Enter}')
    expect(await screen.findByRole('alert')).toHaveTextContent('The list could not be made: no write permission')
    expect(screen.getByRole('textbox')).toHaveValue('Cold')
    expect(onCreated).not.toHaveBeenCalled()
  })
})
