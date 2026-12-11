import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App, ConfigProvider } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { DeleteWorkspaceSection } from './DeleteWorkspace'
import { workspaceService } from '../../services/api/workspace'
import type { Workspace } from '../../services/api/types'

vi.mock('../../services/api/workspace', () => ({ workspaceService: { delete: vi.fn() } }))

i18n.loadAndActivate({ locale: 'en', messages: {} })

const workspace = { id: 'acme', name: 'Acme', settings: { timezone: 'UTC' } } as unknown as Workspace

const renderSection = (onDeleteSuccess = vi.fn()) => {
  render(
    <I18nProvider i18n={i18n}>
      <ConfigProvider>
        <App>
          <DeleteWorkspaceSection workspace={workspace} onDeleteSuccess={onDeleteSuccess} />
        </App>
      </ConfigProvider>
    </I18nProvider>
  )
  return onDeleteSuccess
}

describe('DeleteWorkspaceSection', () => {
  beforeEach(() => vi.clearAllMocks())

  // Nothing on this page used to signal danger: a grey title, a plain paragraph and a grey button.
  it('says it in a danger alert that names the workspace and the ID to type', () => {
    renderSection()

    const alert = screen.getByRole('alert')
    expect(alert).toHaveClass('ant-alert-error')
    expect(alert).toHaveTextContent('permanently delete the workspace "Acme"')
    expect(alert).toHaveTextContent('acme')
  })

  it('keeps the delete button locked until the typed text is the ID, then offers it as a danger button', async () => {
    renderSection()
    const button = screen.getByRole('button', { name: 'Delete Workspace' })
    expect(button).toBeDisabled()
    expect(button).toHaveClass('ant-btn-dangerous')

    await userEvent.type(screen.getByPlaceholderText('Enter workspace ID'), 'acm')
    expect(button).toBeDisabled()

    await userEvent.type(screen.getByPlaceholderText('Enter workspace ID'), 'e')
    expect(button).toBeEnabled()
    expect(button).toHaveClass('ant-btn-dangerous', 'ant-btn-variant-solid')
  })

  it('marks the field as an error while what is typed is not the ID', async () => {
    renderSection()
    const input = screen.getByPlaceholderText('Enter workspace ID')
    expect(input).not.toHaveClass('ant-input-status-error')

    await userEvent.type(input, 'ac')
    expect(input).toHaveClass('ant-input-status-error')

    await userEvent.type(input, 'me')
    expect(input).not.toHaveClass('ant-input-status-error')
  })

  it('deletes only once the ID matches', async () => {
    vi.mocked(workspaceService.delete).mockResolvedValue(undefined as never)
    const onDeleteSuccess = renderSection()

    await userEvent.type(screen.getByPlaceholderText('Enter workspace ID'), 'acme')
    await userEvent.click(screen.getByRole('button', { name: 'Delete Workspace' }))

    expect(workspaceService.delete).toHaveBeenCalledWith({ id: 'acme' })
    await vi.waitFor(() => expect(onDeleteSuccess).toHaveBeenCalled())
  })
})
