import { useRef } from 'react'
import type React from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Button, message } from 'antd'
import { EmailValidationIntegration } from './EmailValidationIntegration'
import {
  getEmailValidationStatus,
  type EmailValidationStatusBlock,
  type EmailValidationHotmailAnswer,
  type EmailValidationSpecialAnswer
} from '../../services/api/emailValidation'
import type { EmailValidationLaneStop } from '../../services/api/emailValidationJob'
import type { Integration, Workspace } from '../../services/api/types'
import type { EmailValidationSettings, EmailValidationMicrosoftMailServer } from '../../services/api/workspace'

vi.mock('../../services/api/emailValidation', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../services/api/emailValidation')>()),
  getEmailValidationStatus: vi.fn(),
  testEmailValidationConnection: vi.fn()
}))

const ENDPOINT = 'https://validator-api.example.com'
const workspace = {
  id: 'ws1',
  name: 'Acme',
  settings: { timezone: 'Australia/Brisbane' },
  integrations: []
} as unknown as Workspace

/** Microsoft on Check, with or without a pace of its own, and with whatever mail server object is stored. */
const stored = (
  mail?: EmailValidationMicrosoftMailServer,
  secondsBetweenChecks?: number,
  overrides: Partial<EmailValidationSettings> = {}
): Integration => ({
  id: 'int_ev_1',
  name: 'Probe',
  type: 'email_validation',
  email_validation_settings: {
    provider: 'reacher',
    endpoint_url: ENDPOINT,
    access_client_id: 'cf-client-1',
    enabled: true,
    pace_per_minute: 6,
    daily_cap: 0,
    unknown_retry_minutes: 60,
    typo_suggestions: false,
    disposable_check: false,
    groups: {
      microsoft: { method: 'browser', ...(secondsBetweenChecks ? { seconds_between_checks: secondsBetweenChecks } : {}) }
    },
    ...(mail !== undefined ? { microsoft_mail_server: mail } : {}),
    ...overrides
  },
  credential_hints: { 'email_validation.access_client_secret': 'wxyz' },
  created_at: '2026-08-01T10:00:00Z',
  updated_at: '2026-08-02T10:00:00Z'
})

const status = (
  waiting: Record<string, number>,
  extra: Partial<EmailValidationStatusBlock> = {}
): EmailValidationStatusBlock => ({
  configured: true,
  on: true,
  dnsbl: [],
  probes_today: 0,
  daily_capacity: 5000,
  pace_per_minute: 4,
  daily_cap: null,
  timezone: 'Australia/Brisbane',
  waiting_by_group: waiting,
  microsoft_lane: { stopped: false },
  ...extra
})

const statusCall = vi.mocked(getEmailValidationStatus)

interface RenderOptions {
  integration?: Integration
  isOwner?: boolean
  onSave?: (integration: Integration) => Promise<void>
}

/** The form with the drawer's Save button beside it: what Save does is submit the form, as it does in the drawer. */
const renderForm = ({ integration, isOwner = true, onSave }: RenderOptions = {}) => {
  const save = vi.fn<(integration: Integration) => Promise<void>>(onSave ?? (() => Promise.resolve()))
  function Harness() {
    const formRef = useRef<{ submit: () => void } | null>(null)
    return (
      <>
        <EmailValidationIntegration
          integration={integration}
          workspace={workspace}
          onSave={save}
          isOwner={isOwner}
          formRef={formRef as React.RefObject<{ submit: () => void } | null>}
        />
        <Button onClick={() => formRef.current?.submit()}>Save</Button>
      </>
    )
  }
  const user = userEvent.setup()
  render(<Harness />)
  return { user, save }
}

const saveButton = () => screen.getByRole('button', { name: 'Save' })
const radio = (choice: string) => within(screen.getByRole('radiogroup', { name: 'Microsoft' })).getByRole('radio', { name: choice })

const HOTMAIL = 'Check hotmail.com addresses at their mail server'
const OTHERS = 'Check all other Microsoft addresses at their mail server'
const OTHERS_HELP =
  'On: outlook.com, Live, MSN, hotmail.com.au and the rest are checked at the same pace, and Microsoft\'s special reply counts as "this mailbox exists". Off: they are checked through Microsoft\'s web page, more slowly.'
const CHECKS = 'Checks a minute by the mail server'
const TEXT = "Microsoft's special reply contains"
const PACE = 'Minutes between two checks at Microsoft'

/** The help under the first switch, as it reads with N checks a minute. */
const hotmailHelp = (n: number) =>
  n === 1
    ? 'On: up to 1 person a minute is checked, for both switches together. Off: they are checked through Microsoft\'s web page, more slowly.'
    : `On: up to ${n} people a minute are checked, for both switches together. Off: they are checked through Microsoft's web page, more slowly.`

const hotmailSwitch = () => screen.getByRole('switch', { name: HOTMAIL })
const othersSwitch = () => screen.getByRole('switch', { name: OTHERS })
const checksField = () => screen.getByLabelText(CHECKS)
const textField = () => screen.getByLabelText(TEXT)
// A long text in one step: typed letter by letter, 200 of them take seconds.
const pasteText = async (user: ReturnType<typeof userEvent.setup>, text: string) => {
  await user.click(textField())
  await user.paste(text)
}
const advancedButton = () => screen.getByTestId('mail-server-advanced')
const part = () => screen.getByTestId('microsoft-mail-server')
const hotmailRow = () => screen.getByTestId('mail-server-hotmail')

/** The one save's `microsoft_mail_server`, or undefined when the save carried none. */
const savedMailServer = (save: ReturnType<typeof renderForm>['save']) => {
  expect(save).toHaveBeenCalledTimes(1)
  return save.mock.calls[0][0].email_validation_settings?.microsoft_mail_server
}

/** The form, loaded with the stored values and the first read of the people waiting. */
const open = async (options: RenderOptions) => {
  const view = renderForm(options)
  await waitFor(() => expect(screen.getByLabelText('Integration Name')).toHaveValue('Probe'))
  await waitFor(() => expect(statusCall).toHaveBeenCalled())
  return view
}

/** Advanced opened, with the hotmail switch on (the least the part needs to show it). */
const openAdvanced = async (options: RenderOptions = {}) => {
  const view = await open(options)
  // antd's Switch is a button: whether it is on is its aria-checked, not a .checked property.
  if (hotmailSwitch().getAttribute('aria-checked') !== 'true') await view.user.click(hotmailSwitch())
  await view.user.click(advancedButton())
  return view
}

beforeEach(() => {
  vi.clearAllMocks()
  statusCall.mockResolvedValue(status({ microsoft: 5400 }))
})

describe('Microsoft by its mail server: the part', () => {
  it('sits under the first line of Check with its heading and both switches', async () => {
    await open({ integration: stored() })

    const microsoft = screen.getByTestId('provider-microsoft')
    expect(within(microsoft).getByRole('heading', { name: 'How Microsoft is asked' })).toBeInTheDocument()
    expect(hotmailSwitch()).not.toBeChecked()
    expect(othersSwitch()).not.toBeChecked()
    // Under the line of the pace of the web page, inside Microsoft's row only.
    expect(within(microsoft).getByText('No own pace: up to 2 checks a minute.').compareDocumentPosition(part()) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(within(screen.getByTestId('provider-yahoo')).queryByTestId('microsoft-mail-server')).not.toBeInTheDocument()
  })

  it('says what each switch does', async () => {
    await open({ integration: stored() })
    expect(part()).toHaveTextContent(hotmailHelp(2))
    expect(part()).toHaveTextContent(OTHERS_HELP)
  })

  it('is shown only while Microsoft is on Check: Pause and Off hide it', async () => {
    const { user } = await open({ integration: stored() })
    await user.click(radio('Pause'))
    expect(screen.queryByTestId('microsoft-mail-server')).not.toBeInTheDocument()
    await user.click(radio('Off'))
    expect(screen.queryByTestId('microsoft-mail-server')).not.toBeInTheDocument()
    await user.click(radio('Check'))
    expect(part()).toBeInTheDocument()
  })

  it('reads what is stored: both switches on, the number and the text', async () => {
    await open({
      integration: stored({ hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'my words', checks_per_minute: 3 })
    })
    expect(hotmailSwitch()).toBeChecked()
    expect(othersSwitch()).toBeChecked()
  })

  it('shows a stored others without special_answer_exists as off: the form shows what counts', async () => {
    await open({ integration: stored({ others: true }) })
    expect(othersSwitch()).not.toBeChecked()
    expect(hotmailSwitch()).not.toBeChecked()
  })
})

describe('Microsoft by its mail server: Advanced', () => {
  it('is not there while both switches are off, and is a closed button with aria-expanded once one is on', async () => {
    const { user } = await open({ integration: stored() })
    expect(screen.queryByTestId('mail-server-advanced')).not.toBeInTheDocument()
    await user.click(hotmailSwitch())
    const button = advancedButton()
    expect(button).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByLabelText(CHECKS)).not.toBeInTheDocument()

    await user.click(button)
    expect(button).toHaveAttribute('aria-expanded', 'true')
    expect(checksField()).toBeInTheDocument()
  })

  it('asks for the number with its unit beside it and says what the bound is', async () => {
    await openAdvanced({ integration: stored() })
    expect(checksField()).toHaveValue('2')
    expect(part()).toHaveTextContent('checks a minute by the mail server')
    expect(part()).toHaveTextContent('All mail servers together get at most 4 checks a minute, Gmail included.')
  })

  it('asks for the text only while the second switch is on, and says what an empty one means', async () => {
    const { user } = await openAdvanced({ integration: stored() })
    expect(screen.queryByLabelText(TEXT)).not.toBeInTheDocument()

    await user.click(othersSwitch())
    expect(textField()).toBeInTheDocument()
    expect(textField()).toHaveValue('')
    expect(textField()).toHaveAttribute('placeholder', 'belong to multiple regions')
    expect(part()).toHaveTextContent('Change this only if Microsoft changes its wording. Empty means the standard text.')
  })

  it('goes back to the stored number, or 2, when the emptied field is left', async () => {
    const { user } = await openAdvanced({ integration: stored({ hotmail: true, checks_per_minute: 3 }) })
    await user.clear(checksField())
    expect(checksField()).toHaveValue('')
    await user.tab()
    expect(checksField()).toHaveValue('3')
    cleanup()

    await openAdvanced({ integration: stored() })
    await user.clear(checksField())
    await user.tab()
    expect(checksField()).toHaveValue('2')
  })
})

describe('Microsoft by its mail server: the closed Advanced line', () => {
  it('says only Advanced with the standard values, and keeps saying them while it is open', async () => {
    const { user } = await openAdvanced({ integration: stored() })
    expect(advancedButton()).toHaveAccessibleName('Advanced')

    await user.click(advancedButton())
    expect(advancedButton()).toHaveAccessibleName('Advanced')
  })

  it('names a number that is not the standard 2 a minute', async () => {
    const { user } = await openAdvanced({ integration: stored() })
    await user.clear(checksField())
    await user.type(checksField(), '3')
    await user.tab()
    await user.click(advancedButton())
    expect(advancedButton()).toHaveAccessibleName('Advanced: 3 checks a minute')

    await user.click(advancedButton())
    await user.clear(checksField())
    await user.type(checksField(), '1')
    await user.tab()
    await user.click(advancedButton())
    expect(advancedButton()).toHaveAccessibleName('Advanced: 1 check a minute')

    await user.click(advancedButton())
    await user.clear(checksField())
    await user.type(checksField(), '2')
    await user.tab()
    await user.click(advancedButton())
    expect(advancedButton()).toHaveAccessibleName('Advanced')
  })

  it('names a stored number that is not the standard without anything being touched', async () => {
    await open({ integration: stored({ hotmail: true, checks_per_minute: 4 }) })
    expect(advancedButton()).toHaveAccessibleName('Advanced: 4 checks a minute')
  })

  it('names an own text for the special reply, and both separated by a comma', async () => {
    const { user } = await openAdvanced({ integration: stored() })
    await user.click(othersSwitch())
    await user.type(textField(), 'my words')
    await user.click(advancedButton())
    expect(advancedButton()).toHaveAccessibleName('Advanced: own text for the special reply')

    await user.click(advancedButton())
    await user.clear(checksField())
    await user.type(checksField(), '3')
    await user.tab()
    await user.click(advancedButton())
    expect(advancedButton()).toHaveAccessibleName('Advanced: 3 checks a minute, own text for the special reply')
  })

  it('counts an emptied field as the number that applies: the stored one', async () => {
    const { user } = await openAdvanced({ integration: stored({ hotmail: true, checks_per_minute: 3 }) })
    await user.clear(checksField())
    await user.click(advancedButton())
    expect(advancedButton()).toHaveAccessibleName('Advanced: 3 checks a minute')
    await user.click(advancedButton())
    await user.tab()
    expect(checksField()).toHaveValue('3')
  })
})

describe('Microsoft by its mail server: what a save refuses', () => {
  it('says it under the field and stops Save when the number is not a whole number from 1 to 16', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    for (const typed of ['17', '0', '2.5']) {
      await user.clear(checksField())
      await user.type(checksField(), typed)
      expect(screen.getByText('Enter a whole number from 1 to 16')).toBeInTheDocument()
      await user.click(saveButton())
      await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter a whole number from 1 to 16'))
      expect(save).not.toHaveBeenCalled()
    }

    // Typed back inside the bounds: the reason is gone and the save goes through.
    await user.clear(checksField())
    await user.type(checksField(), '3')
    await user.tab()
    expect(screen.queryByText('Enter a whole number from 1 to 16')).not.toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
  })

  it('says it under the field and stops Save when the text is under the bound: the edges 9 and 10', { timeout: 20000 }, async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.click(othersSwitch())
    await user.type(textField(), 'a'.repeat(9))
    expect(screen.getByText('Enter 10 to 200 characters, or leave it empty')).toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter 10 to 200 characters, or leave it empty'))
    expect(save).not.toHaveBeenCalled()

    // The bound included, and spaces around the text are nothing: trimmed first, then counted.
    await user.clear(textField())
    await user.type(textField(), `  ${'a'.repeat(10)}  `)
    expect(screen.queryByText('Enter 10 to 200 characters, or leave it empty')).not.toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toMatchObject({ special_answer_text: 'a'.repeat(10) })
  })

  it('says it under the field and stops Save when the text is over the bound: the edges 201 and 200', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.click(othersSwitch())
    await pasteText(user, 'a'.repeat(201))
    expect(screen.getByText('Enter 10 to 200 characters, or leave it empty')).toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter 10 to 200 characters, or leave it empty'))
    expect(save).not.toHaveBeenCalled()

    // The bound included.
    await user.clear(textField())
    await pasteText(user, 'a'.repeat(200))
    expect(screen.queryByText('Enter 10 to 200 characters, or leave it empty')).not.toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toMatchObject({ special_answer_text: 'a'.repeat(200) })
  })

  it('shows a stored text outside the bounds as it is stored, and it stops nothing until the text changes or the special switch is switched on', async () => {
    const outside = stored({ others: true, special_answer_exists: true, special_answer_text: 'abc' })
    // Nothing touched: the field shows the stored text, nothing is refused, and a save sends nothing of the part.
    const untouched = await open({ integration: outside })
    await untouched.user.click(advancedButton())
    expect(textField()).toHaveValue('abc')
    expect(screen.queryByText('Enter 10 to 200 characters, or leave it empty')).not.toBeInTheDocument()
    await untouched.user.click(saveButton())
    await waitFor(() => expect(untouched.save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(untouched.save)).toBeUndefined()
    cleanup()

    // Another switch changed: the text is not sent, so it stops nothing and the save sends that switch alone.
    const other = await open({ integration: outside })
    await other.user.click(advancedButton())
    await other.user.click(hotmailSwitch())
    expect(screen.queryByText('Enter 10 to 200 characters, or leave it empty')).not.toBeInTheDocument()
    await other.user.click(saveButton())
    await waitFor(() => expect(other.save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(other.save)).toEqual({ hotmail: true })
    cleanup()

    // The text itself changed: the bounds apply and the save is stopped with the field's words.
    const { user, save } = await open({ integration: outside })
    await user.click(advancedButton())
    await user.type(textField(), 'd')
    expect(screen.getByText('Enter 10 to 200 characters, or leave it empty')).toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter 10 to 200 characters, or leave it empty'))
    expect(save).not.toHaveBeenCalled()
    cleanup()

    // The special switch switched on sets the text, which the server refuses outside the bounds.
    const switchedOn = await open({ integration: stored({ special_answer_text: 'abc' }) })
    await switchedOn.user.click(othersSwitch())
    await switchedOn.user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter 10 to 200 characters, or leave it empty'))
    expect(switchedOn.save).not.toHaveBeenCalled()
  })

  it('refuses only what is shown: with both switches off a bad number saves, and the stored number is kept', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.clear(checksField())
    await user.type(checksField(), '17')
    expect(screen.getByText('Enter a whole number from 1 to 16')).toBeInTheDocument()
    await user.click(hotmailSwitch())
    expect(screen.queryByText('Enter a whole number from 1 to 16')).not.toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toBeUndefined()
  })

  it('refuses a long text only while the special switch is on: switched off, the stored text is kept', async () => {
    const { user, save } = await openAdvanced({
      integration: stored({ others: true, special_answer_exists: true, special_answer_text: 'abc' })
    })
    await pasteText(user, 'a'.repeat(201))
    expect(screen.getByText('Enter 10 to 200 characters, or leave it empty')).toBeInTheDocument()
    await user.click(othersSwitch())
    expect(screen.queryByText('Enter 10 to 200 characters, or leave it empty')).not.toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    // The hotmail switch that openAdvanced turned on, and both halves of the special switch: the text is not sent.
    expect(savedMailServer(save)).toEqual({ hotmail: true, others: false, special_answer_exists: false })
  })
})

describe('Microsoft by its mail server: the pace its texts promise', () => {
  it('says the number under Advanced, 2 by default, and that both switches share it', async () => {
    await open({ integration: stored() })
    expect(hotmailRow()).toHaveTextContent(hotmailHelp(2))
  })

  it('follows the field while somebody types: 1 and 4 as typed, the fallback for an emptied field and for 17', async () => {
    const { user } = await openAdvanced({ integration: stored({ hotmail: true, checks_per_minute: 3 }) })
    expect(hotmailRow()).toHaveTextContent(hotmailHelp(3))

    await user.clear(checksField())
    await user.type(checksField(), '1')
    expect(hotmailRow()).toHaveTextContent(hotmailHelp(1))

    await user.clear(checksField())
    await user.type(checksField(), '4')
    expect(hotmailRow()).toHaveTextContent(hotmailHelp(4))

    // An emptied field counts as the number that applies: the stored one.
    await user.clear(checksField())
    expect(hotmailRow()).toHaveTextContent(hotmailHelp(3))

    // 9 is refused under the field; the text promises no more than the number that applies.
    await user.clear(checksField())
    await user.type(checksField(), '17')
    expect(screen.getByText('Enter a whole number from 1 to 16')).toBeInTheDocument()
    expect(hotmailRow()).toHaveTextContent(hotmailHelp(3))
  })
})

describe('Microsoft by its mail server: a refused save under a closed Advanced', () => {
  it('opens Advanced on the wrong number and puts the field in focus and in view', async () => {
    // jsdom has no scrollIntoView: this gives it one, so what the refusal does is seen.
    const before = (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView
    const scrollIntoView = vi.fn()
    Element.prototype.scrollIntoView = scrollIntoView
    try {
      const { user, save } = await openAdvanced({ integration: stored() })
      await user.clear(checksField())
      await user.type(checksField(), '17')
      await user.click(advancedButton())
      expect(advancedButton()).toHaveAttribute('aria-expanded', 'false')

      await user.click(saveButton())
      await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter a whole number from 1 to 16'))
      expect(save).not.toHaveBeenCalled()
      expect(advancedButton()).toHaveAttribute('aria-expanded', 'true')
      expect(checksField()).toHaveFocus()
      expect(scrollIntoView).toHaveBeenCalledWith({ block: 'center' })
      expect(screen.getByText('Enter a whole number from 1 to 16')).toBeInTheDocument()
    } finally {
      // What jsdom never had is taken away again, and what it had is put back.
      if (before === undefined) delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView
      else (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView = before
    }
  })

  it('forgets a refusal when the part is shown anew: Pause and Check again opens nothing and takes no focus', async () => {
    const { user } = await openAdvanced({ integration: stored() })
    await user.clear(checksField())
    await user.type(checksField(), '17')
    await user.click(saveButton())
    await waitFor(() => expect(checksField()).toHaveFocus())

    const microsoft = within(screen.getByTestId('provider-microsoft'))
    await user.click(microsoft.getByRole('radio', { name: 'Pause' }))
    await user.click(microsoft.getByRole('radio', { name: 'Check' }))
    expect(advancedButton()).toHaveAttribute('aria-expanded', 'false')
  })

  it('opens it on a wrong text and puts that field in focus', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.click(othersSwitch())
    await user.type(textField(), 'a'.repeat(9))
    await user.click(advancedButton())
    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter 10 to 200 characters, or leave it empty'))
    expect(save).not.toHaveBeenCalled()
    expect(advancedButton()).toHaveAttribute('aria-expanded', 'true')
    expect(textField()).toHaveFocus()
  })

  it('puts the number first when both are wrong, as today', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.clear(checksField())
    await user.type(checksField(), '17')
    await user.click(othersSwitch())
    await user.type(textField(), 'a'.repeat(9))
    await user.click(advancedButton())
    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter a whole number from 1 to 16'))
    expect(save).not.toHaveBeenCalled()
    expect(advancedButton()).toHaveAttribute('aria-expanded', 'true')
    expect(checksField()).toHaveFocus()
  })

  it('opens it again on a second press after it was closed again', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.clear(checksField())
    await user.type(checksField(), '17')
    await user.click(advancedButton())
    await user.click(saveButton())
    await waitFor(() => expect(advancedButton()).toHaveAttribute('aria-expanded', 'true'))
    expect(checksField()).toHaveFocus()

    await user.click(advancedButton())
    expect(advancedButton()).toHaveAttribute('aria-expanded', 'false')
    await user.click(saveButton())
    await waitFor(() => expect(advancedButton()).toHaveAttribute('aria-expanded', 'true'))
    expect(checksField()).toHaveFocus()
    expect(save).not.toHaveBeenCalled()
  })

  it('steals no focus when the save goes through', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(saveButton()).toHaveFocus()
  })
})

describe('Microsoft by its mail server: what Save sends', () => {
  it('sends no microsoft_mail_server when the form is opened and saved with nothing touched', async () => {
    const { user, save } = await open({
      integration: stored({ hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'abc', checks_per_minute: 4 })
    })
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('microsoft_mail_server')
  })

  it('sends the hotmail switch alone when it is switched on', async () => {
    const { user, save } = await open({ integration: stored() })
    await user.click(hotmailSwitch())
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toEqual({ hotmail: true })
  })

  it('sends hotmail: false when the switch is switched off: false is a change, not a missing value', async () => {
    const { user, save } = await open({ integration: stored({ hotmail: true, checks_per_minute: 3 }) })
    await user.click(hotmailSwitch())
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toEqual({ hotmail: false })
  })

  it('does not send the hotmail switch when a number is changed: another owner may have switched it on meanwhile', async () => {
    // Stored: hotmail off, the other switch on. The form is open, a number is changed and saved.
    const { user, save } = await open({ integration: stored({ others: true, special_answer_exists: true, special_answer_text: 'my words and more' }) })
    expect(hotmailSwitch()).not.toBeChecked()
    await user.click(advancedButton())
    await user.clear(checksField())
    await user.type(checksField(), '4')
    await user.tab()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    const sent = savedMailServer(save)
    expect(sent).not.toHaveProperty('hotmail')
    expect(sent).toEqual({ checks_per_minute: 4 })
  })

  it('sends a new integration the switch only when it is on', async () => {
    const off = renderForm({ integration: undefined })
    await waitFor(() => expect(screen.getByLabelText('Integration Name')).toHaveValue('Email validation'))
    await off.user.type(screen.getByLabelText('Endpoint URL'), ENDPOINT)
    await off.user.click(saveButton())
    await waitFor(() => expect(off.save).toHaveBeenCalledTimes(1))
    expect(off.save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('microsoft_mail_server')
    cleanup()
    vi.clearAllMocks()
    statusCall.mockResolvedValue(status({}))

    const on = renderForm({ integration: undefined })
    await waitFor(() => expect(screen.getByLabelText('Integration Name')).toHaveValue('Email validation'))
    await on.user.type(screen.getByLabelText('Endpoint URL'), ENDPOINT)
    await on.user.click(radio('Check'))
    await on.user.click(hotmailSwitch())
    await on.user.click(saveButton())
    await waitFor(() => expect(on.save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(on.save)).toEqual({ hotmail: true })
  })

  it('sends nothing when the switch is turned off again before Save', async () => {
    const { user, save } = await open({ integration: stored() })
    await user.click(hotmailSwitch())
    await user.click(hotmailSwitch())
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('microsoft_mail_server')
  })

  it('sets others and special_answer_exists together with the second switch', async () => {
    const { user, save } = await open({ integration: stored() })
    await user.click(othersSwitch())
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toMatchObject({ others: true, special_answer_exists: true })
  })

  it('clears both together, and sends a stored half state as both false once something else is saved', async () => {
    const { user, save } = await open({ integration: stored({ others: true, special_answer_exists: true }) })
    await user.click(othersSwitch())
    await user.click(hotmailSwitch())
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toEqual({ hotmail: true, others: false, special_answer_exists: false })
  })

  it('sends the special switch alone, as both halves, when it is the only one changed', async () => {
    const { user, save } = await open({ integration: stored({ hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'my words and more' }) })
    await user.click(othersSwitch())
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toEqual({ others: false, special_answer_exists: false })
  })

  it('sends the text alone when only the text changed, and an emptied one as an empty string', async () => {
    const integration = stored({ hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'my words and more' })
    const { user, save } = await open({ integration })
    await user.click(advancedButton())
    await user.clear(textField())
    await user.type(textField(), '  some other words ')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toEqual({ special_answer_text: 'some other words' })
    cleanup()

    const emptied = await open({ integration })
    await emptied.user.click(advancedButton())
    await emptied.user.clear(textField())
    await emptied.user.click(saveButton())
    await waitFor(() => expect(emptied.save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(emptied.save)).toEqual({ special_answer_text: '' })
  })

  it('sends the number with the switch that was changed, and nothing else', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.clear(checksField())
    await user.type(checksField(), '4')
    await user.tab()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toEqual({ hotmail: true, checks_per_minute: 4 })
  })

  it('sends nothing with Pause or Off: what was changed in the part is not shown and not sent', async () => {
    const { user, save } = await open({ integration: stored() })
    await user.click(hotmailSwitch())
    await user.click(radio('Pause'))
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('microsoft_mail_server')
  })
})

describe('Microsoft by its mail server: the pace of the web page beside it', () => {
  it('hides the pace with both switches on: nobody is asked through the web page any more', async () => {
    const { user } = await open({ integration: stored(undefined, 180) })
    expect(screen.getByLabelText(PACE)).toHaveValue('3')
    await user.click(hotmailSwitch())
    expect(screen.getByLabelText(PACE)).toBeInTheDocument()
    await user.click(othersSwitch())
    expect(screen.queryByLabelText(PACE)).not.toBeInTheDocument()
    expect(screen.queryByTestId('microsoft-no-pace')).not.toBeInTheDocument()
    expect(screen.queryByTestId('microsoft-pace-web-page')).not.toBeInTheDocument()
    expect(screen.queryByTestId('microsoft-pace-takes')).not.toBeInTheDocument()
  })

  it('keeps the pace with exactly one switch on, says who it is for, and leaves out how long the waiting people take', async () => {
    const { user } = await open({ integration: stored(undefined, 180) })
    expect(await screen.findByTestId('microsoft-pace-takes')).toHaveTextContent('5400 waiting people take about')
    expect(screen.queryByText(/waiting for their check/)).not.toBeInTheDocument()

    await user.click(hotmailSwitch())

    expect(screen.getByLabelText(PACE)).toHaveValue('3')
    expect(screen.getByTestId('microsoft-pace-web-page')).toHaveTextContent(
      'This pace is for the addresses that are still asked through the web page.'
    )
    // That sum would be wrong: most people are checked in about a second now. The number itself
    // still stands, by the line it stood in before the pace had its own line for it.
    expect(screen.queryByTestId('microsoft-pace-takes')).not.toBeInTheDocument()
    expect(screen.getByText('5400 people are waiting for their check.')).toBeInTheDocument()
  })
})

describe("Microsoft by its mail server: the special reply distrusted", () => {
  const withText = { others: true, special_answer_exists: true, special_answer_text: 'abc' }

  it('warns under the two switches while the stored others switch is on, with the time and the way back', async () => {
    statusCall.mockResolvedValue(
      status({ microsoft: 5400 }, { special_answer: { state: 'distrusted', since: '2026-12-12T09:52:00Z' } })
    )
    await open({ integration: stored(withText) })

    const notice = await screen.findByTestId('mail-server-distrusted')
    expect(notice).toHaveTextContent("Microsoft's special reply is not trusted any more")
    expect(notice).toHaveTextContent(
      'Since Sat 12 Dec, 19:52 (Australia/Brisbane) an invented address got the same reply, so it no longer counts as "this mailbox exists".'
    )
    expect(notice).toHaveTextContent(
      'To trust it again, switch "Check all other Microsoft addresses at their mail server" off and save, then switch it on and save.'
    )
    // Under the two switches.
    expect(
      screen.getByTestId('mail-server-others').compareDocumentPosition(notice) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
  })

  it('says it without the time when the server sent none', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { special_answer: { state: 'distrusted' } }))
    await open({ integration: stored(withText) })

    const notice = await screen.findByTestId('mail-server-distrusted')
    expect(notice).toHaveTextContent(
      'An invented address got the same reply, so it no longer counts as "this mailbox exists".'
    )
    expect(notice).not.toHaveTextContent('Since')
  })

  it('follows the stored switch, not the form one: switching it off in the form keeps the warning until the save', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { special_answer: { state: 'distrusted' } }))
    const { user } = await open({ integration: stored(withText) })
    await screen.findByTestId('mail-server-distrusted')

    await user.click(othersSwitch())
    expect(screen.getByTestId('mail-server-distrusted')).toBeInTheDocument()
  })

  it('shows nothing while the stored others switch is off, whatever the form holds', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { special_answer: { state: 'distrusted' } }))
    const { user } = await open({ integration: stored() })
    await user.click(othersSwitch())
    await screen.findByText('5400 people are waiting for their check.')
    expect(screen.queryByTestId('mail-server-distrusted')).not.toBeInTheDocument()
  })

  it('shows nothing for the ok state, for a state it does not know, and while an older server sends no special_answer', async () => {
    const states: EmailValidationSpecialAnswer[] = [
      { state: 'ok' },
      { state: 'rechecked' } as unknown as EmailValidationSpecialAnswer
    ]
    for (const specialAnswer of states) {
      statusCall.mockResolvedValue(status({ microsoft: 5400 }, { special_answer: specialAnswer }))
      await open({ integration: stored(withText) })
      await screen.findByText('5400 people are waiting for their check.')
      expect(screen.queryByTestId('mail-server-distrusted')).not.toBeInTheDocument()
      cleanup()
    }

    statusCall.mockResolvedValue(status({ microsoft: 5400 }))
    await open({ integration: stored(withText) })
    await screen.findByText('5400 people are waiting for their check.')
    expect(screen.queryByTestId('mail-server-distrusted')).not.toBeInTheDocument()
  })
})

describe("Microsoft by its mail server: the special reply that does not count for now", () => {
  const withText = { others: true, special_answer_exists: true, special_answer_text: 'abc' }
  const UNCONFIRMED_SPECIAL: EmailValidationSpecialAnswer = {
    state: 'unconfirmed',
    since: '2026-12-12T09:52:00Z',
    // The server's words are for developers: none of them reaches the screen.
    text: 'The made-up control at outlook.com got no good answer again after the lane\'s rest'
  }

  it('warns under the two switches while the stored others switch is on, with the time, and never shows the server text', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { special_answer: UNCONFIRMED_SPECIAL }))
    await open({ integration: stored(withText) })

    const notice = await screen.findByTestId('mail-server-special-unconfirmed')
    expect(notice).toHaveTextContent("Microsoft's special reply doesn't count for now")
    expect(notice).toHaveTextContent(
      'Since Sat 12 Dec, 19:52 (Australia/Brisbane) our test with an invented address gets no clear answer. Until it does, the special reply doesn\'t count as "this mailbox exists". The checks go on, and this ends by itself.'
    )
    expect(notice).not.toHaveTextContent('made-up control')
    expect(screen.queryByTestId('mail-server-distrusted')).not.toBeInTheDocument()
    expect(
      screen.getByTestId('mail-server-others').compareDocumentPosition(notice) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
  })

  it('says it without the time when the server sent none', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { special_answer: { state: 'unconfirmed' } }))
    await open({ integration: stored(withText) })

    const notice = await screen.findByTestId('mail-server-special-unconfirmed')
    expect(notice).toHaveTextContent(
      'Our test with an invented address gets no clear answer. Until it does, the special reply doesn\'t count as "this mailbox exists". The checks go on, and this ends by itself.'
    )
    expect(notice).not.toHaveTextContent('Since')
  })

  it('shows nothing while the stored others switch is off, even with the hotmail switch on or the form switched on', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { special_answer: UNCONFIRMED_SPECIAL }))
    const { user } = await open({ integration: stored({ hotmail: true }) })
    await user.click(othersSwitch())
    await screen.findByText('5400 people are waiting for their check.')
    expect(screen.queryByTestId('mail-server-special-unconfirmed')).not.toBeInTheDocument()
  })

  it('follows the stored switch: switching it off in the form keeps the notice until the save', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { special_answer: UNCONFIRMED_SPECIAL }))
    const { user } = await open({ integration: stored(withText) })
    await screen.findByTestId('mail-server-special-unconfirmed')
    await user.click(othersSwitch())
    expect(screen.getByTestId('mail-server-special-unconfirmed')).toBeInTheDocument()
  })
})

describe('Microsoft by its mail server: a yes from hotmail.com that is not certain', () => {
  const HOTMAIL_ANSWER: EmailValidationHotmailAnswer = {
    state: 'unconfirmed',
    since: '2026-12-12T09:52:00Z',
    text: 'A made-up address at hotmail.com was taken three times in a row'
  }

  it('warns while the stored hotmail switch is on, with the time and the console\'s own words for accepts_all', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { hotmail_answer: HOTMAIL_ANSWER }))
    await open({ integration: stored({ hotmail: true }) })

    const notice = await screen.findByTestId('mail-server-hotmail-unconfirmed')
    expect(notice).toHaveTextContent('A yes from hotmail.com is not certain for now')
    expect(notice).toHaveTextContent(
      'Since Sat 12 Dec, 19:52 (Australia/Brisbane) our test with an invented address at hotmail.com does not get a clear "no such mailbox", so Microsoft may accept every address there. People who get a yes at hotmail.com, hotmail.fr and hotmail.nl pass as "Catch-all domain, mailbox cannot be confirmed". The checks go on, and this ends by itself.'
    )
    expect(notice).toHaveTextContent('At most 50 people a day pass this way. After that, these checks rest.')
    expect(notice).not.toHaveTextContent('made-up address')
    expect(
      screen.getByTestId('mail-server-others').compareDocumentPosition(notice) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()
  })

  it('says it without the time when the server sent none', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { hotmail_answer: { state: 'unconfirmed' } }))
    await open({ integration: stored({ hotmail: true }) })
    const notice = await screen.findByTestId('mail-server-hotmail-unconfirmed')
    expect(notice).toHaveTextContent('Our test with an invented address at hotmail.com does not get a clear "no such mailbox"')
    expect(notice).not.toHaveTextContent('Since')
  })

  it('shows nothing while the stored hotmail switch is off, even with the others switch on or the form switched on', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { hotmail_answer: HOTMAIL_ANSWER }))
    const { user } = await open({ integration: stored({ others: true, special_answer_exists: true }) })
    await user.click(hotmailSwitch())
    await screen.findByText('5400 people are waiting for their check.')
    expect(screen.queryByTestId('mail-server-hotmail-unconfirmed')).not.toBeInTheDocument()
  })

  it('shows nothing for a state it does not know, and while the server sends no hotmail_answer', async () => {
    statusCall.mockResolvedValue(
      status({ microsoft: 5400 }, { hotmail_answer: { state: 'rechecked' } as unknown as EmailValidationHotmailAnswer })
    )
    await open({ integration: stored({ hotmail: true }) })
    await screen.findByText('5400 people are waiting for their check.')
    expect(screen.queryByTestId('mail-server-hotmail-unconfirmed')).not.toBeInTheDocument()
    cleanup()

    statusCall.mockResolvedValue(status({ microsoft: 5400 }))
    await open({ integration: stored({ hotmail: true }) })
    await screen.findByText('5400 people are waiting for their check.')
    expect(screen.queryByTestId('mail-server-hotmail-unconfirmed')).not.toBeInTheDocument()
  })

  it('shows beside the special reply notice when both are said, each once', async () => {
    statusCall.mockResolvedValue(
      status(
        { microsoft: 5400 },
        { hotmail_answer: HOTMAIL_ANSWER, special_answer: { state: 'unconfirmed', since: '2026-12-12T10:00:00Z' } }
      )
    )
    await open({ integration: stored({ hotmail: true, others: true, special_answer_exists: true }) })
    expect(await screen.findAllByTestId('mail-server-hotmail-unconfirmed')).toHaveLength(1)
    expect(screen.getAllByTestId('mail-server-special-unconfirmed')).toHaveLength(1)
  })
})

describe("Microsoft by its mail server: the checks at the mail server stopped", () => {
  const both = { hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'abc' }
  const STOPPED: EmailValidationLaneStop = {
    stopped: true,
    since: '2026-12-12T09:52:00Z',
    resumes_at: '2026-12-13T09:52:00Z'
  }

  it('warns under the two switches while at least one stored switch is on, with when, why, and when they go on again', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { microsoft_mail_lane: STOPPED }))
    await open({ integration: stored(both) })

    const notice = await screen.findByTestId('mail-server-stopped')
    expect(notice).toHaveTextContent("The checks at Microsoft's mail server stopped")
    expect(notice).toHaveTextContent(
      'They stopped themselves on Sat 12 Dec, 19:52 (Australia/Brisbane), because Microsoft gave no usable answers.'
    )
    expect(notice).toHaveTextContent('They go on by themselves on Sun 13 Dec, 19:52 (Australia/Brisbane).')
  })

  it('leaves out what is missing: the sentence of going on without resumes_at, the time without since', async () => {
    statusCall.mockResolvedValue(
      status({ microsoft: 5400 }, { microsoft_mail_lane: { stopped: true, since: '2026-12-12T09:52:00Z' } })
    )
    await open({ integration: stored({ hotmail: true }) })
    const notice = await screen.findByTestId('mail-server-stopped')
    expect(notice).not.toHaveTextContent('go on by themselves')
    cleanup()

    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { microsoft_mail_lane: { stopped: true } }))
    await open({ integration: stored({ hotmail: true }) })
    const bare = await screen.findByTestId('mail-server-stopped')
    expect(bare).toHaveTextContent('They stopped themselves, because Microsoft gave no usable answers.')
    expect(bare).not.toHaveTextContent('on Sat')
  })

  it('shows nothing while both stored switches are off, even switched on in the form', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { microsoft_mail_lane: STOPPED }))
    const { user } = await open({ integration: stored() })
    await user.click(hotmailSwitch())
    await user.click(othersSwitch())
    await screen.findByText('5400 people are waiting for their check.')
    expect(screen.queryByTestId('mail-server-stopped')).not.toBeInTheDocument()
  })

  it('shows nothing while an older server sends no microsoft_mail_lane', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }))
    await open({ integration: stored(both) })
    await screen.findByText('5400 people are waiting for their check.')
    expect(screen.queryByTestId('mail-server-stopped')).not.toBeInTheDocument()
  })

  it('keeps the web page lane its own notice: only the one that stopped is said', async () => {
    // Only the mail server lane stopped.
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { microsoft_mail_lane: STOPPED }))
    await open({ integration: stored(both) })
    await screen.findByTestId('mail-server-stopped')
    expect(screen.queryByTestId('providers-stopped')).not.toBeInTheDocument()
    cleanup()

    // Only the web page lane stopped.
    statusCall.mockResolvedValue(
      status({ microsoft: 5400 }, { microsoft_lane: { stopped: true, since: '2026-12-12T09:52:00Z' } })
    )
    await open({ integration: stored(both) })
    await screen.findByTestId('providers-stopped')
    expect(screen.queryByTestId('mail-server-stopped')).not.toBeInTheDocument()
    cleanup()

    // Both stopped: both notices, each once.
    statusCall.mockResolvedValue(
      status({ microsoft: 5400 }, { microsoft_lane: { stopped: true, since: '2026-12-12T09:52:00Z' }, microsoft_mail_lane: STOPPED })
    )
    await open({ integration: stored(both) })
    expect(await screen.findAllByTestId('providers-stopped')).toHaveLength(1)
    expect(await screen.findAllByTestId('mail-server-stopped')).toHaveLength(1)
  })

  it('keeps the line of the waiting people, once, with both stored switches on and the mail server lane stopped', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { microsoft_mail_lane: STOPPED }))
    await open({ integration: stored(both) })

    await screen.findByTestId('mail-server-stopped')
    expect(screen.getAllByText('5400 people are waiting for their check.')).toHaveLength(1)
  })
})

describe('Microsoft by its mail server: a member', () => {
  it('changes nothing: the switches, Advanced and its fields are disabled, and Save says why it does nothing', async () => {
    const { user, save } = await open({
      integration: stored({ hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'abc' }),
      isOwner: false
    })

    expect(hotmailSwitch()).toBeDisabled()
    expect(othersSwitch()).toBeDisabled()
    expect(advancedButton()).toBeDisabled()

    await act(async () => {
      advancedButton().click()
    })
    expect(screen.queryByLabelText(CHECKS)).not.toBeInTheDocument()

    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Only workspace owners can modify integrations'))
    expect(save).not.toHaveBeenCalled()
  })
})

const LANE = 'Checks a minute in all'
const FIRST = 'First rest, in hours'
const LONGEST = 'Longest rest, in hours'
const SECOND = 'Second try after, in hours'
const ASK_AGAIN = 'Ask a person again after a "no such mailbox", in hours'
const REFUSALS = 'Rest after this many refusals in a row'
const CONTROL = 'Checks between two tests with an invented address'
const UNCONFIRMED = "People refused twice while Microsoft's answers were in doubt"
const REST_GROUP = 'When Microsoft stops answering'

const RANGE_FIELDS = [
  { label: FIRST, key: 'first_rest_hours', min: 1, max: 48, ok: '24' },
  { label: LONGEST, key: 'longest_rest_hours', min: 12, max: 168, ok: '100' },
  { label: SECOND, key: 'second_try_hours', min: 1, max: 48, ok: '24' },
  { label: ASK_AGAIN, key: 'ask_again_hours', min: 12, max: 48, ok: '24' },
  { label: REFUSALS, key: 'refusals_in_a_row', min: 3, max: 20, ok: '10' },
  { label: CONTROL, key: 'control_every', min: 10, max: 200, ok: '100' }
] as const

const rangeError = (min: number, max: number) => `Enter a whole number from ${min} to ${max}`
const restGroup = () => screen.getByRole('group', { name: REST_GROUP })
const unconfirmedGroup = () => screen.getByRole('radiogroup', { name: UNCONFIRMED })
const laneField = () => screen.getByLabelText(LANE)
const typeNumber = async (user: ReturnType<typeof userEvent.setup>, label: string, text: string) => {
  const input = screen.getByLabelText(label)
  await user.clear(input)
  await user.type(input, text)
}

/** The mail_lane_per_minute of the one save, or undefined when the save carried none. */
const savedLane = (save: ReturnType<typeof renderForm>['save']) => {
  expect(save).toHaveBeenCalledTimes(1)
  const settings = save.mock.calls[0][0].email_validation_settings
  return settings && 'mail_lane_per_minute' in settings ? settings.mail_lane_per_minute : undefined
}

describe('The checks a minute in all', () => {
  it('replaces the pace per minute: its label, its help, the number in force, and the stored pace is not on the form', async () => {
    await open({ integration: stored() })
    expect(screen.queryByLabelText('Pace per minute')).not.toBeInTheDocument()
    expect(screen.queryByText(/Probes started per minute/)).not.toBeInTheDocument()
    expect(laneField()).toHaveDisplayValue('4')
    expect(
      screen.getByText("All providers together, Gmail included. 4 for each checker server; with more than one, 4 times their number. Microsoft's web page has its own pace. 1 to 16")
    ).toBeInTheDocument()
  })

  it('shows what is stored, and the default for a stored number that is missing, 0 or out of range', async () => {
    await open({ integration: stored(undefined, undefined, { mail_lane_per_minute: 2 }) })
    expect(laneField()).toHaveDisplayValue('2')
    cleanup()
    for (const bad of [undefined, 0, 17, 2.5]) {
      await open({ integration: stored(undefined, undefined, { mail_lane_per_minute: bad }) })
      expect(laneField()).toHaveDisplayValue('4')
      cleanup()
    }
  })

  it('sends none of the new fields when a form is opened and saved, and keeps the stored pace as it is', async () => {
    const { user, save } = await open({
      integration: stored({ hotmail: true, first_rest_hours: 24, longest_rest_hours: 100 }, undefined, { mail_lane_per_minute: 3, pace_per_minute: 9 })
    })
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    const settings = save.mock.calls[0][0].email_validation_settings!
    expect(settings).not.toHaveProperty('mail_lane_per_minute')
    expect(settings).not.toHaveProperty('microsoft_mail_server')
    expect(settings.pace_per_minute).toBe(9)
  })

  it('sends a changed number, and the default itself to go back to it', async () => {
    const first = await open({ integration: stored(undefined, undefined, { mail_lane_per_minute: 3 }) })
    await typeNumber(first.user, LANE, '2')
    await first.user.click(saveButton())
    await waitFor(() => expect(first.save).toHaveBeenCalledTimes(1))
    expect(savedLane(first.save)).toBe(2)
    cleanup()

    const back = await open({ integration: stored(undefined, undefined, { mail_lane_per_minute: 3 }) })
    await typeNumber(back.user, LANE, '4')
    await back.user.click(saveButton())
    await waitFor(() => expect(back.save).toHaveBeenCalledTimes(1))
    expect(savedLane(back.save)).toBe(4)
  })

  it('sends nothing for the default when the stored one is missing or reads as the default', async () => {
    const { user, save } = await open({ integration: stored(undefined, undefined, { mail_lane_per_minute: 0 }) })
    await typeNumber(user, LANE, '4')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedLane(save)).toBeUndefined()
  })

  it('is sent with the mail server part untouched: the two go apart', async () => {
    const { user, save } = await open({ integration: stored({ hotmail: true }) })
    await typeNumber(user, LANE, '1')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedLane(save)).toBe(1)
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('microsoft_mail_server')
  })

  it('stays inside 1 to 16 like its neighbours, and says what is missing when emptied', async () => {
    const { user, save } = await open({ integration: stored(undefined, undefined, { mail_lane_per_minute: 3 }) })
    await typeNumber(user, LANE, '17')
    await user.tab()
    expect(laneField()).toHaveDisplayValue('16')
    // Emptied and sent with Enter before the field was left: nothing has put a number back yet.
    await user.clear(laneField())
    await user.keyboard('{Enter}')
    expect(await screen.findByText('Please enter a number')).toBeInTheDocument()
    expect(save).not.toHaveBeenCalled()
  })

  it('goes back to the stored number when emptied and left, and to 4 for a new integration', async () => {
    const { user, save } = await open({ integration: stored(undefined, undefined, { mail_lane_per_minute: 2 }) })
    await user.clear(laneField())
    expect(laneField()).toHaveDisplayValue('')
    await user.tab()
    expect(laneField()).toHaveDisplayValue('2')
    // Nothing changed: the save carries no number.
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedLane(save)).toBeUndefined()
    cleanup()

    for (const bad of [undefined, 0, 60]) {
      const other = await open({ integration: stored(undefined, undefined, { mail_lane_per_minute: bad }) })
      await other.user.clear(laneField())
      await other.user.tab()
      expect(laneField()).toHaveDisplayValue('4')
      cleanup()
    }
    // A new integration has no stored number.
    const fresh = renderForm({})
    await waitFor(() => expect(screen.getByLabelText('Integration Name')).toHaveValue('Email validation'))
    await fresh.user.clear(laneField())
    await fresh.user.tab()
    expect(laneField()).toHaveDisplayValue('4')
  })

  it('is disabled for a member, and a save sends nothing', async () => {
    const { user, save } = await open({ integration: stored(), isOwner: false })
    expect(laneField()).toBeDisabled()
    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Only workspace owners can modify integrations'))
    expect(save).not.toHaveBeenCalled()
  })
})

describe('The checks a minute in all: what the line under Advanced says', () => {
  const LINE = (n: string) => `All mail servers together get at most ${n}, Gmail included.`

  it('says 4 by default, the stored number, and a correct singular', async () => {
    await openAdvanced({ integration: stored() })
    expect(part()).toHaveTextContent(LINE('4 checks a minute'))
    cleanup()
    await openAdvanced({ integration: stored(undefined, undefined, { mail_lane_per_minute: 2 }) })
    expect(part()).toHaveTextContent(LINE('2 checks a minute'))
    cleanup()
    await openAdvanced({ integration: stored(undefined, undefined, { mail_lane_per_minute: 1 }) })
    expect(part()).toHaveTextContent(LINE('1 check a minute'))
  })

  it('follows the field while somebody types, and says the default while it is empty', async () => {
    const { user } = await openAdvanced({ integration: stored(undefined, undefined, { mail_lane_per_minute: 2 }) })
    await typeNumber(user, LANE, '3')
    expect(part()).toHaveTextContent(LINE('3 checks a minute'))
    await typeNumber(user, LANE, '1')
    expect(part()).toHaveTextContent(LINE('1 check a minute'))
    await user.clear(laneField())
    expect(part()).toHaveTextContent(LINE('2 checks a minute'))
    expect(part()).not.toHaveTextContent('at most 2 checks a minute, Gmail included.Gmail')
  })

  it('says the number in force while the field is empty: the stored one, and 4 when there is none', async () => {
    const { user } = await openAdvanced({ integration: stored(undefined, undefined, { mail_lane_per_minute: 3 }) })
    await user.clear(laneField())
    expect(part()).toHaveTextContent(LINE('3 checks a minute'))
    cleanup()
    const fresh = await openAdvanced({ integration: stored() })
    await fresh.user.clear(laneField())
    expect(part()).toHaveTextContent(LINE('4 checks a minute'))
  })

  it('says the stored number while the typed number is wrong', async () => {
    const { user } = await openAdvanced({ integration: stored(undefined, undefined, { mail_lane_per_minute: 2 }) })
    await typeNumber(user, LANE, '0')
    expect(part()).toHaveTextContent(LINE('2 checks a minute'))
  })
})

describe('When Microsoft stops answering: the group', () => {
  it('is in Advanced, under the checks and the text, with its title and its six numbers', async () => {
    const { user } = await openAdvanced({ integration: stored() })
    await user.click(othersSwitch())
    const group = within(restGroup())
    expect(group.getByRole('heading', { name: REST_GROUP })).toBeInTheDocument()
    for (const { label } of RANGE_FIELDS) expect(group.getByLabelText(label)).toBeInTheDocument()
    expect(group.getByRole('radio', { name: 'Leave them out' })).toBeChecked()
    expect(group.getByRole('radio', { name: 'Add them without a check' })).not.toBeChecked()
    // Under what was there.
    expect(textField().compareDocumentPosition(restGroup()) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(checksField().compareDocumentPosition(restGroup()) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('is not there while Advanced is closed or both switches are off', async () => {
    const { user } = await open({ integration: stored() })
    expect(screen.queryByTestId('mail-server-rest')).not.toBeInTheDocument()
    await user.click(hotmailSwitch())
    expect(screen.queryByTestId('mail-server-rest')).not.toBeInTheDocument()
    await user.click(advancedButton())
    expect(restGroup()).toBeInTheDocument()
    await user.click(hotmailSwitch())
    expect(screen.queryByTestId('mail-server-rest')).not.toBeInTheDocument()
  })

  it('shows the defaults for a stored object without them, and what is stored when it is in range', async () => {
    await openAdvanced({ integration: stored({ hotmail: true }) })
    expect(screen.getByLabelText(FIRST)).toHaveValue('12')
    expect(screen.getByLabelText(LONGEST)).toHaveValue('48')
    expect(screen.getByLabelText(SECOND)).toHaveValue('12')
    expect(screen.getByLabelText(ASK_AGAIN)).toHaveValue('12')
    expect(screen.getByLabelText(REFUSALS)).toHaveValue('6')
    expect(screen.getByLabelText(CONTROL)).toHaveValue('50')
    cleanup()

    await openAdvanced({
      integration: stored({
        hotmail: true,
        first_rest_hours: 24,
        longest_rest_hours: 100,
        second_try_hours: 3,
        ask_again_hours: 17,
        refusals_in_a_row: 20,
        control_every: 10,
        unconfirmed: 'add_unchecked'
      })
    })
    expect(screen.getByLabelText(FIRST)).toHaveValue('24')
    expect(screen.getByLabelText(LONGEST)).toHaveValue('100')
    expect(screen.getByLabelText(SECOND)).toHaveValue('3')
    expect(screen.getByLabelText(ASK_AGAIN)).toHaveValue('17')
    expect(screen.getByLabelText(REFUSALS)).toHaveValue('20')
    expect(screen.getByLabelText(CONTROL)).toHaveValue('10')
    expect(screen.getByRole('radio', { name: 'Add them without a check' })).toBeChecked()
  })

  it('shows the default for a stored number that is 0 or out of range', async () => {
    await openAdvanced({
      integration: stored({
        hotmail: true,
        first_rest_hours: 0,
        longest_rest_hours: 500,
        second_try_hours: 49,
        ask_again_hours: 0,
        refusals_in_a_row: 2,
        control_every: 201
      })
    })
    expect(screen.getByLabelText(FIRST)).toHaveValue('12')
    expect(screen.getByLabelText(LONGEST)).toHaveValue('48')
    expect(screen.getByLabelText(SECOND)).toHaveValue('12')
    expect(screen.getByLabelText(ASK_AGAIN)).toHaveValue('12')
    expect(screen.getByLabelText(REFUSALS)).toHaveValue('6')
    expect(screen.getByLabelText(CONTROL)).toHaveValue('50')
  })

  it('shows the default longest rest when the stored one is below the stored first rest', async () => {
    await openAdvanced({ integration: stored({ hotmail: true, first_rest_hours: 30, longest_rest_hours: 20 }) })
    expect(screen.getByLabelText(FIRST)).toHaveValue('30')
    expect(screen.getByLabelText(LONGEST)).toHaveValue('48')
  })

  it('says what each field is for, and shows the help of the second choice only while it is chosen', async () => {
    const { user } = await openAdvanced({ integration: stored() })
    expect(part()).toHaveTextContent('After the checks stopped themselves. Each next rest is twice as long.')
    expect(part()).toHaveTextContent('For a person whose first check got no answer.')
    expect(part()).toHaveTextContent('Nobody is left out after one such answer. They are asked once more after this time.')
    expect(part()).toHaveTextContent(
      'They count for nobody: so many in a row usually means Microsoft refuses us, not that the people are gone.'
    )
    expect(part()).toHaveTextContent('Shows that Microsoft still answers honestly.')
    expect(part()).not.toHaveTextContent('Some of these addresses may bounce.')

    await user.click(within(unconfirmedGroup()).getByRole('radio', { name: 'Add them without a check' }))
    expect(part()).toHaveTextContent('Some of these addresses may bounce.')
    expect(within(unconfirmedGroup()).getByRole('radio', { name: 'Add them without a check' })).toHaveAccessibleDescription(
      'Some of these addresses may bounce.'
    )
    await user.click(within(unconfirmedGroup()).getByRole('radio', { name: 'Leave them out' }))
    expect(part()).not.toHaveTextContent('Some of these addresses may bounce.')
  })

  it('is a column of fields: every field has its label above it and nothing sits beside it', async () => {
    await openAdvanced({ integration: stored() })
    for (const { label } of RANGE_FIELDS) {
      const input = screen.getByLabelText(label)
      expect(input.closest('label')).toBeNull()
      expect(document.querySelector(`label[for="${input.id}"]`)).toHaveTextContent(label)
    }
  })
})

describe.each(RANGE_FIELDS)('When Microsoft stops answering: $label', ({ label, min, max, ok }) => {
  it('takes the bounds and refuses one step beyond them, with its own range under it', async () => {
    const { user } = await openAdvanced({ integration: stored() })
    for (const typed of [String(min), String(max), ok]) {
      await typeNumber(user, label, typed)
      expect(screen.queryByText(/^Enter a whole number from/)).not.toBeInTheDocument()
    }
    for (const typed of [String(min - 1), String(max + 1), '2.5']) {
      await typeNumber(user, label, typed)
      expect(screen.getByText(rangeError(min, max))).toBeInTheDocument()
      expect(screen.getByLabelText(label)).toBeInvalid()
    }
    await typeNumber(user, label, ok)
    expect(screen.queryByText(/^Enter a whole number from/)).not.toBeInTheDocument()
  })

  it('stops Save with the same words, opens Advanced on the field and gives it the focus', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await typeNumber(user, label, String(max + 1))
    await user.click(advancedButton())
    expect(advancedButton()).toHaveAttribute('aria-expanded', 'false')

    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith(rangeError(min, max)))
    expect(save).not.toHaveBeenCalled()
    expect(advancedButton()).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByLabelText(label)).toHaveFocus()
  })

  it('goes back to the stored number when emptied and left, else to the default', async () => {
    const { user } = await openAdvanced({ integration: stored({ hotmail: true }) })
    await user.clear(screen.getByLabelText(label))
    expect(screen.getByLabelText(label)).toHaveValue('')
    await user.tab()
    expect(screen.getByLabelText(label)).not.toHaveValue('')
    const defaults: Record<string, string> = { [FIRST]: '12', [LONGEST]: '48', [SECOND]: '12', [ASK_AGAIN]: '12', [REFUSALS]: '6', [CONTROL]: '50' }
    expect(screen.getByLabelText(label)).toHaveValue(defaults[label])
    cleanup()

    const stored2 = { hotmail: true, [RANGE_FIELDS.find((f) => f.label === label)!.key]: Number(ok) }
    const second = await openAdvanced({ integration: stored(stored2) })
    await second.user.clear(screen.getByLabelText(label))
    await second.user.tab()
    expect(screen.getByLabelText(label)).toHaveValue(ok)
  })

  it('is sent alone, with the switch openAdvanced turned on, when it is the only one changed, and never when it is not shown', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await typeNumber(user, label, ok)
    await user.tab()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    const key = RANGE_FIELDS.find((f) => f.label === label)!.key
    expect(savedMailServer(save)).toEqual({ hotmail: true, [key]: Number(ok) })
    cleanup()
    vi.clearAllMocks()
    statusCall.mockResolvedValue(status({ microsoft: 5400 }))

    // Typed, then the switch is turned off: the field is not shown, so it is not sent (and the part has nothing else changed).
    const hidden = await openAdvanced({ integration: stored() })
    await typeNumber(hidden.user, label, ok)
    await hidden.user.click(hotmailSwitch())
    await hidden.user.click(saveButton())
    await waitFor(() => expect(hidden.save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(hidden.save)).toBeUndefined()
  })

  it('never stops a save while it is not shown', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await typeNumber(user, label, String(max + 1))
    await user.click(hotmailSwitch())
    expect(screen.queryByText(rangeError(min, max))).not.toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toBeUndefined()
  })
})

describe('When Microsoft stops answering: asking a person again', () => {
  it('stands right after the second try', async () => {
    await openAdvanced({ integration: stored() })
    const second = screen.getByLabelText(SECOND)
    const again = screen.getByLabelText(ASK_AGAIN)
    const refusals = screen.getByLabelText(REFUSALS)
    expect(second.compareDocumentPosition(again) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(again.compareDocumentPosition(refusals) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('names own rest and test settings on the closed Advanced line when it is not 12', async () => {
    await open({ integration: stored({ hotmail: true, ask_again_hours: 16 }) })
    expect(advancedButton()).toHaveAccessibleName('Advanced: own rest and test settings')
  })

  it('goes back to 12 with its own wire name, and keeps the server\'s special_answer_on_since out of the save', async () => {
    const { user, save } = await openAdvanced({
      integration: stored({ hotmail: true, others: true, special_answer_exists: true, ask_again_hours: 16, special_answer_on_since: '2026-12-10T10:00:00Z' })
    })
    await typeNumber(user, ASK_AGAIN, '12')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    const sent = savedMailServer(save)!
    expect(sent).toMatchObject({ ask_again_hours: 12 })
    expect(sent).not.toHaveProperty('special_answer_on_since')
  })

  it('sends nothing when the only difference is the server\'s special_answer_on_since', async () => {
    const { user, save } = await open({
      integration: stored({ hotmail: true, others: true, special_answer_exists: true, special_answer_on_since: '2026-12-10T10:00:00Z' })
    })
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('microsoft_mail_server')
  })
})

describe('When Microsoft stops answering: the longest rest against the first', () => {
  it('is in error at once, with the first rest as its lower bound, when the first is typed above it', async () => {
    const { user } = await openAdvanced({ integration: stored() })
    await typeNumber(user, FIRST, '30')
    await typeNumber(user, LONGEST, '20')
    expect(screen.getByText('Enter a whole number from 30 to 168')).toBeInTheDocument()
    expect(screen.getByLabelText(LONGEST)).toBeInvalid()
    expect(screen.getByLabelText(FIRST)).not.toBeInvalid()
  })

  it('is the longest that is in error when the first rest is typed above the one that is there', async () => {
    const { user } = await openAdvanced({ integration: stored({ hotmail: true, first_rest_hours: 12, longest_rest_hours: 24 }) })
    await typeNumber(user, FIRST, '30')
    expect(screen.getByText('Enter a whole number from 30 to 168')).toBeInTheDocument()
    expect(screen.getByLabelText(LONGEST)).toBeInvalid()
    expect(screen.getByLabelText(FIRST)).not.toBeInvalid()

    // Raising the longest, or lowering the first again, clears it.
    await typeNumber(user, FIRST, '24')
    expect(screen.queryByText(/^Enter a whole number from/)).not.toBeInTheDocument()
  })

  it('stops Save on the longest and focuses it, and a first rest equal to the longest is fine', async () => {
    const { user, save } = await openAdvanced({ integration: stored({ hotmail: true, first_rest_hours: 12, longest_rest_hours: 24 }) })
    await typeNumber(user, FIRST, '30')
    await user.click(advancedButton())
    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter a whole number from 30 to 168'))
    expect(save).not.toHaveBeenCalled()
    expect(advancedButton()).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByLabelText(LONGEST)).toHaveFocus()

    await typeNumber(user, FIRST, '24')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toMatchObject({ first_rest_hours: 24 })
    expect(savedMailServer(save)).not.toHaveProperty('longest_rest_hours')
  })

  it('names the stored first rest as the bound while the first rest is wrong or empty', async () => {
    const { user } = await openAdvanced({ integration: stored({ hotmail: true, first_rest_hours: 24, longest_rest_hours: 100 }) })
    await typeNumber(user, LONGEST, '23')
    expect(screen.getByText('Enter a whole number from 24 to 168')).toBeInTheDocument()
    await typeNumber(user, FIRST, '99')
    expect(screen.getByText('Enter a whole number from 24 to 168')).toBeInTheDocument()
    expect(screen.getByText('Enter a whole number from 1 to 48')).toBeInTheDocument()
  })

  it('says both when two fields are wrong, the first in the order of the fields gets the focus', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await typeNumber(user, CONTROL, '5')
    await typeNumber(user, SECOND, '60')
    await user.click(advancedButton())
    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter a whole number from 1 to 48'))
    expect(save).not.toHaveBeenCalled()
    expect(screen.getByText('Enter a whole number from 10 to 200')).toBeInTheDocument()
    expect(screen.getByText('Enter a whole number from 1 to 48')).toBeInTheDocument()
    expect(screen.getByLabelText(SECOND)).toHaveFocus()
  })
})

describe('When Microsoft stops answering: the people refused twice', () => {
  it('sends the choice alone when it is the only change, and the way back', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.click(within(unconfirmedGroup()).getByRole('radio', { name: 'Add them without a check' }))
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toEqual({ hotmail: true, unconfirmed: 'add_unchecked' })
    cleanup()
    vi.clearAllMocks()
    statusCall.mockResolvedValue(status({ microsoft: 5400 }))

    const back = await openAdvanced({ integration: stored({ hotmail: true, unconfirmed: 'add_unchecked' }) })
    await back.user.click(within(unconfirmedGroup()).getByRole('radio', { name: 'Leave them out' }))
    await back.user.click(saveButton())
    await waitFor(() => expect(back.save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(back.save)).toEqual({ unconfirmed: 'leave_out' })
  })

  it('is sent with nothing else of the seven when two things changed', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.click(within(unconfirmedGroup()).getByRole('radio', { name: 'Add them without a check' }))
    await typeNumber(user, REFUSALS, '8')
    await user.tab()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toEqual({ hotmail: true, refusals_in_a_row: 8, unconfirmed: 'add_unchecked' })
  })

  it('is not sent with both switches off', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.click(within(unconfirmedGroup()).getByRole('radio', { name: 'Add them without a check' }))
    await user.click(hotmailSwitch())
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toBeUndefined()
  })
})

describe('When Microsoft stops answering: what a save sends', () => {
  it('sends none of them when a form with stored numbers is opened and saved', async () => {
    const { user, save } = await open({
      integration: stored({
        hotmail: true,
        first_rest_hours: 24,
        longest_rest_hours: 100,
        second_try_hours: 3,
        ask_again_hours: 17,
        refusals_in_a_row: 20,
        control_every: 10,
        unconfirmed: 'add_unchecked'
      })
    })
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('microsoft_mail_server')
  })

  it('sends only the switch that changed, and none of the seven, with Advanced never opened', async () => {
    const { user, save } = await open({ integration: stored({ hotmail: true, first_rest_hours: 24 }) })
    await user.click(othersSwitch())
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    // Only the special switch, as both halves: none of the seven, and not the hotmail switch that stayed as it was.
    expect(savedMailServer(save)).toEqual({ others: true, special_answer_exists: true })
  })

  it('sends the default itself to go back to it', async () => {
    const { user, save } = await openAdvanced({ integration: stored({ hotmail: true, first_rest_hours: 24 }) })
    await typeNumber(user, FIRST, '12')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toMatchObject({ first_rest_hours: 12 })
  })

  it('sends nothing with Pause or Off, whatever was typed', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await typeNumber(user, FIRST, '24')
    await user.click(radio('Pause'))
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('microsoft_mail_server')
  })
})

describe('When Microsoft stops answering: the closed Advanced line', () => {
  it('names own rest and test settings when any of the seven differs from its default, and not before', async () => {
    const { user } = await openAdvanced({ integration: stored() })
    await user.click(advancedButton())
    expect(advancedButton()).toHaveAccessibleName('Advanced')

    await user.click(advancedButton())
    await typeNumber(user, CONTROL, '60')
    await user.click(advancedButton())
    expect(advancedButton()).toHaveAccessibleName('Advanced: own rest and test settings')

    await user.click(advancedButton())
    await typeNumber(user, CONTROL, '50')
    await user.click(advancedButton())
    expect(advancedButton()).toHaveAccessibleName('Advanced')

    await user.click(advancedButton())
    await user.click(within(unconfirmedGroup()).getByRole('radio', { name: 'Add them without a check' }))
    await user.click(advancedButton())
    expect(advancedButton()).toHaveAccessibleName('Advanced: own rest and test settings')
  })

  it('comes after the checks and the own text, and names a stored number that is not the default', async () => {
    await open({ integration: stored({ hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'my words and more', checks_per_minute: 3, second_try_hours: 24 }) })
    expect(advancedButton()).toHaveAccessibleName('Advanced: 3 checks a minute, own text for the special reply, own rest and test settings')
  })

  it('does not name a stored number that is out of range: it reads as the default', async () => {
    await open({ integration: stored({ hotmail: true, first_rest_hours: 99, control_every: 0 }) })
    expect(advancedButton()).toHaveAccessibleName('Advanced')
  })
})
