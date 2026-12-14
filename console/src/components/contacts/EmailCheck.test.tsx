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

function renderPanel(subject?: Contact, onLifted = vi.fn(), timezone?: string) {
  const view = render(
    <I18nProvider i18n={i18n}>
      <App>
        <EmailCheckPanel workspaceId="ws1" contact={subject} timezone={timezone} onLifted={onLifted} />
      </App>
    </I18nProvider>
  )
  return Object.assign(onLifted, { view })
}

beforeEach(() => {
  lift.mockReset()
})

describe('EmailCheckPanel', () => {
  const sentence = () => screen.getByTestId('email-check-sentence').textContent

  it('says what the mailbox check found and when, on the clock of the workspace, without hovering', async () => {
    // 20:30 UTC is already the next day in Brisbane.
    renderPanel(contact({ email_check_status: 'valid', email_check_source: 'smtp_probe', email_check_at: '2026-12-11T20:30:00Z' }), vi.fn(), 'Australia/Brisbane')
    expect(screen.getByText('Valid')).toBeInTheDocument()
    expect(sentence()).toBe('Checked 12 Dec 2026: mailbox works')
    await userEvent.hover(screen.getByTestId('email-check-at'))
    expect(await screen.findByText(/Checked December 12, 2026 6:30 AM, by: Mailbox check/)).toBeInTheDocument()
  })

  it.each([
    ['invalid', 'mailbox_missing', 'smtp_probe', "Checked 12 Dec 2026: mailbox doesn't exist"],
    ['invalid', 'full_mailbox', 'smtp_probe', 'Checked 12 Dec 2026: mailbox is full'],
    ['risky', 'full_inbox', 'smtp_probe', 'Checked 12 Dec 2026: mailbox is full'],
    ['risky', 'accepts_all', 'smtp_probe', "Checked 12 Dec 2026: the mail server accepts every address, so we can't be sure"],
    ['risky', 'disabled', 'smtp_probe', 'Checked 12 Dec 2026: mailbox is switched off'],
    ['valid', undefined, 'delivery_history', 'Checked 12 Dec 2026: an email was delivered to it before'],
    ['valid', undefined, 'unione_validation', 'Checked 12 Dec 2026: the address is valid'],
    ['risky', 'role', 'import_rules', 'Checked 12 Dec 2026: Shared role address'],
    ['invalid', 'validator_invalid', 'bouncezero', 'Checked 12 Dec 2026: validator_invalid'],
    ['unchecked', 'no_answer', 'smtp_probe', 'Checked 12 Dec 2026: the mail server gave no answer'],
    ['unchecked', 'not_checked', 'smtp_probe', 'Not checked yet'],
    ['risky', 'mailbox_unknown', 'import_rules', 'Not checked yet']
  ])('%s, %s, %s reads: %s', (status, reason, source, words) => {
    renderPanel(
      contact({ email_check_status: status as Contact['email_check_status'], email_check_reason: reason, email_check_source: source, email_check_at: '2026-12-12T03:00:00Z' }),
      vi.fn(),
      'Australia/Brisbane'
    )
    expect(sentence()).toBe(words)
  })

  it('never lets an address that was not or cannot be checked look like a good one', () => {
    const cases: [string, Partial<Contact>, string][] = [
      ['sam@example.com', {}, 'Not checked yet'],
      ['sam@yahoo.com.au', {}, "Yahoo can't be checked"],
      ['sam@ymail.com', { email_check_status: 'unchecked', email_check_reason: 'not_checked', email_check_source: 'smtp_probe', email_check_at: '2026-12-12T03:00:00Z' }, "Yahoo can't be checked"],
      ['sam@yahoo.com', { email_check_status: 'risky', email_check_reason: 'mailbox_unknown', email_check_source: 'import_rules', email_check_at: '2026-12-12T03:00:00Z' }, "Yahoo can't be checked"],
      ['sam@aol.com', {}, "AOL can't be checked"],
      ['sam@hotmail.com', { email_check_status: 'unchecked', email_check_reason: 'no_answer', email_check_source: 'smtp_probe', email_check_at: '2026-12-12T03:00:00Z' }, 'Checked 12 Dec 2026: Microsoft gave no answer'],
      ['sam@hotmail.com', {}, 'Not checked yet'],
      ['sam@notyahoo.example.com', {}, 'Not checked yet'],
      // Delivered to before: that is known, Yahoo or not.
      ['sam@yahoo.com', { email_check_status: 'valid', email_check_source: 'delivery_history', email_check_at: '2026-12-12T03:00:00Z' }, 'Checked 12 Dec 2026: an email was delivered to it before']
    ]
    for (const [email, check, words] of cases) {
      const { unmount } = renderPanel(contact({ email, ...check }), vi.fn(), 'Australia/Brisbane').view
      expect(sentence(), `${email} ${check.email_check_reason}`).toBe(words)
      unmount()
    }
  })

  it('calls a contact from before the check unchecked, and offers no lift', () => {
    renderPanel(contact())
    expect(screen.getByText('Unchecked')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Lift suppression' })).not.toBeInTheDocument()
  })

  it('does not call an address risky only because nobody asked its mailbox', () => {
    renderPanel(contact({ email_check_status: 'risky', email_check_reason: 'mailbox_unknown', email_check_source: 'import_rules' }))
    expect(screen.getByText('Unchecked')).toBeInTheDocument()
    expect(screen.queryByText('Risky')).not.toBeInTheDocument()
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

  it('says how many lists the person is back on, and how many still say bounced', async () => {
    lift.mockResolvedValue({
      success: true,
      lift: { restored_lists: [{ list_id: 'a', status: 'active' }, { list_id: 'b', status: 'pending' }], bounced_lists: ['c'] }
    })
    renderPanel(contact({ email_check_status: 'invalid', email_check_reason: 'suppressed_bounced' }))
    await userEvent.click(screen.getByRole('button', { name: 'Lift suppression' }))
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent('on the lists that were closed because it bounced. An unsubscribe or a complaint stays.')
    await userEvent.type(screen.getByLabelText('Reason'), 'not a bad address')
    await userEvent.click(Array.from(dialog.querySelectorAll('button')).find((b) => b.textContent === 'Lift suppression')!)
    expect(
      await screen.findByText('Suppression lifted. Back on 2 lists. 1 list still says bounced: nothing shows that it was open before, or the person opted out since.')
    ).toBeInTheDocument()
  })

  it('shows a block set by hand with its source, and sends that source', async () => {
    lift.mockRejectedValueOnce(
      new ApiError('This address was blocked by hand (manual-owner). Name that source to lift it.', 409, {
        error: 'This address was blocked by hand (manual-owner). Name that source to lift it.',
        source: 'manual-owner',
        by_hand: true
      })
    )
    lift.mockResolvedValueOnce({ success: true })
    const onLifted = renderPanel(contact({ email_check_status: 'invalid', email_check_reason: 'suppressed_bounced' }))

    await userEvent.click(screen.getByRole('button', { name: 'Lift suppression' }))
    const dialog = await screen.findByRole('dialog')
    expect(screen.queryByTestId('email-check-hand-source')).not.toBeInTheDocument()
    await userEvent.type(screen.getByLabelText('Reason'), 'it was a mistake')
    const okButton = () => Array.from(dialog.querySelectorAll('button')).find((b) => b.textContent === 'Lift suppression')!
    await userEvent.click(okButton())

    // The first try names no source and changed nothing; the dialog stays open and says who blocked it
    await waitFor(() => expect(screen.getByTestId('email-check-hand-source')).toHaveTextContent('Blocked by hand: manual-owner'))
    expect(lift).toHaveBeenCalledTimes(1)
    expect(lift.mock.calls[0][0]).toEqual({ workspace_id: 'ws1', email: 'sam@example.com', reason: 'it was a mistake' })
    expect(onLifted).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog')).toBeInTheDocument()

    await userEvent.click(okButton())
    await waitFor(() => expect(lift).toHaveBeenCalledTimes(2))
    expect(lift.mock.calls[1][0]).toEqual({
      workspace_id: 'ws1',
      email: 'sam@example.com',
      reason: 'it was a mistake',
      source: 'manual-owner'
    })
    await waitFor(() => expect(onLifted).toHaveBeenCalledTimes(1))
  })

  it('sends no source for a block that was not set by hand, and says a refusal that is not about one', async () => {
    lift.mockRejectedValueOnce(
      new ApiError('The block on this address has the source "bounce_sync", not the one named. Nothing was lifted.', 409, {
        error: 'The block on this address has the source "bounce_sync", not the one named. Nothing was lifted.',
        source: 'bounce_sync',
        by_hand: false
      })
    )
    renderPanel(contact({ email_check_status: 'invalid', email_check_reason: 'suppressed_bounced' }))

    await userEvent.click(screen.getByRole('button', { name: 'Lift suppression' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.type(screen.getByLabelText('Reason'), 'x')
    await userEvent.click(Array.from(dialog.querySelectorAll('button')).find((b) => b.textContent === 'Lift suppression')!)

    await waitFor(() => expect(lift).toHaveBeenCalledTimes(1))
    expect(lift.mock.calls[0][0]).not.toHaveProperty('source')
    expect(screen.queryByTestId('email-check-hand-source')).not.toBeInTheDocument()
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
