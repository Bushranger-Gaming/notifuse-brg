import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { App } from 'antd'
import { ApiError } from '../../services/api/errors'
import type { Contact } from '../../services/api/contacts'
import { EmailCheckPanel } from './EmailCheck'
import { mayHaveSuppression } from './emailCheckLabels'

const lift = vi.fn()
vi.mock('../../services/api/contacts', async (importOriginal) => {
  const original = await importOriginal<typeof import('../../services/api/contacts')>()
  return { ...original, emailSuppressionsApi: { lift: (...args: unknown[]) => lift(...args) } }
})

function contact(more: Partial<Contact> = {}): Contact {
  return {
    email: 'sam@example.com',
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    contact_lists: [],
    ...more
  } as Contact
}

function renderPanel(subject?: Contact, onLifted = vi.fn()) {
  render(
    <I18nProvider i18n={i18n}>
      <App>
        <EmailCheckPanel workspaceId="ws1" contact={subject} onLifted={onLifted} />
      </App>
    </I18nProvider>
  )
  return onLifted
}

beforeEach(() => {
  lift.mockReset()
})

describe('EmailCheckPanel', () => {
  it('shows the four check fields', async () => {
    renderPanel(
      contact({
        email_check_status: 'risky',
        email_check_reason: 'role',
        email_check_source: 'import_rules',
        email_check_at: '2026-12-10T09:30:00Z'
      })
    )

    expect(screen.getByText('Risky')).toBeInTheDocument()
    expect(screen.getByTestId('email-check-reason')).toHaveTextContent('Shared role address')
    expect(screen.getByTestId('email-check-source')).toHaveTextContent('Import rules')
    await userEvent.hover(screen.getByTestId('email-check-at'))
    expect(await screen.findByText(/Checked .*2026/)).toBeInTheDocument()
  })

  it('calls a contact from before the check unchecked, and offers no lift', () => {
    renderPanel(contact())
    expect(screen.getByText('Unchecked')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Lift suppression' })).not.toBeInTheDocument()
  })

  it('shows a validator code as it is', () => {
    renderPanel(contact({ email_check_status: 'invalid', email_check_reason: 'validator_invalid', email_check_source: 'bouncezero' }))
    expect(screen.getByTestId('email-check-reason')).toHaveTextContent('validator_invalid')
    expect(screen.getByTestId('email-check-source')).toHaveTextContent('BounceZero')
  })

  it('lifts a suppression only after asking for a reason, and reads the contact again', async () => {
    lift.mockResolvedValue({ success: true })
    const onLifted = renderPanel(
      contact({ email_check_status: 'invalid', email_check_reason: 'suppressed_bounced', email_check_source: 'import_rules' })
    )

    await userEvent.click(screen.getByRole('button', { name: 'Lift suppression' }))
    const dialog = await screen.findByRole('dialog')
    const okButton = Array.from(dialog.querySelectorAll('button')).find((b) => b.textContent === 'Lift suppression')!
    // Nothing to send until a reason is typed.
    expect(okButton).toBeDisabled()
    expect(lift).not.toHaveBeenCalled()

    await userEvent.type(screen.getByLabelText('Reason', { selector: 'textarea' }), '  Player fixed their mailbox  ')
    expect(okButton).toBeEnabled()
    await userEvent.click(okButton)

    await waitFor(() => expect(lift).toHaveBeenCalledTimes(1))
    expect(lift).toHaveBeenCalledWith({
      workspace_id: 'ws1',
      email: 'sam@example.com',
      reason: 'Player fixed their mailbox'
    })
    await waitFor(() => expect(onLifted).toHaveBeenCalledTimes(1))
  })

  it('says so when there was nothing to lift', async () => {
    lift.mockRejectedValue(new ApiError('This address has no suppression', 404, null))
    const onLifted = renderPanel(
      contact({ contact_lists: [{ email: 'sam@example.com', list_id: 'l1', status: 'bounced', created_at: '', updated_at: '' }] })
    )

    await userEvent.click(screen.getByRole('button', { name: 'Lift suppression' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.type(screen.getByLabelText('Reason', { selector: 'textarea' }), 'check')
    const okButton = Array.from(dialog.querySelectorAll('button')).find((b) => b.textContent === 'Lift suppression')!
    await userEvent.click(okButton)

    expect(await screen.findByText('This address has no suppression to lift')).toBeInTheDocument()
    expect(onLifted).not.toHaveBeenCalled()
  })
})

describe('mayHaveSuppression', () => {
  it('is true for a suppressed reason or a bounced or complained list', () => {
    expect(mayHaveSuppression({ email_check_reason: 'suppressed_complained', contact_lists: [] })).toBe(true)
    expect(
      mayHaveSuppression({ contact_lists: [{ email: 'a', list_id: 'l', status: 'complained', created_at: '', updated_at: '' }] })
    ).toBe(true)
  })

  it('is false otherwise', () => {
    expect(mayHaveSuppression({ email_check_reason: 'role', contact_lists: [] })).toBe(false)
    expect(
      mayHaveSuppression({ contact_lists: [{ email: 'a', list_id: 'l', status: 'active', created_at: '', updated_at: '' }] })
    ).toBe(false)
  })
})
