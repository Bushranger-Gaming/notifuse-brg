import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ImportContactsToListButton } from './ImportContactsToListButton'
import type { List } from '../../services/api/types'

const navigate = vi.fn()
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => navigate }))

beforeEach(() => navigate.mockReset())

const list = { id: 'list-players', name: 'Kanga players' } as List

describe('ImportContactsToListButton', () => {
  it('leads to the start page of an import with this list chosen', async () => {
    render(<ImportContactsToListButton list={list} workspaceId="ws1" />)
    await userEvent.setup().click(screen.getByRole('button'))

    expect(navigate).toHaveBeenCalledTimes(1)
    expect(navigate).toHaveBeenCalledWith({
      to: '/console/workspace/$workspaceId/contacts/import/new',
      params: { workspaceId: 'ws1' },
      search: { list: 'list-players' }
    })
  })

  it('does nothing while it is disabled', async () => {
    render(<ImportContactsToListButton list={list} workspaceId="ws1" disabled />)
    await userEvent.setup().click(screen.getByRole('button'))
    expect(navigate).not.toHaveBeenCalled()
  })
})
