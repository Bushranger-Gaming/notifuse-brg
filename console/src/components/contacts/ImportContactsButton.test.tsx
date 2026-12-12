import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ImportContactsButton } from './ImportContactsButton'

const navigate = vi.fn()
vi.mock('@tanstack/react-router', () => ({ useNavigate: () => navigate }))

beforeEach(() => navigate.mockReset())

describe('ImportContactsButton', () => {
  it('leads to the start page of an import, with no list chosen', async () => {
    render(<ImportContactsButton workspaceId="ws1" />)
    await userEvent.setup().click(screen.getByRole('button', { name: /Import from CSV/ }))

    expect(navigate).toHaveBeenCalledTimes(1)
    expect(navigate).toHaveBeenCalledWith({ to: '/console/workspace/$workspaceId/contacts/import/new', params: { workspaceId: 'ws1' } })
  })

  it('does nothing while it is disabled', async () => {
    render(<ImportContactsButton workspaceId="ws1" disabled />)
    await userEvent.setup().click(screen.getByRole('button', { name: /Import from CSV/ }))
    expect(navigate).not.toHaveBeenCalled()
  })
})
