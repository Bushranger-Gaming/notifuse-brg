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
  type EmailValidationSpecialAnswer
} from '../../services/api/emailValidation'
import type { EmailValidationLaneStop } from '../../services/api/emailValidationJob'
import type { Integration, Workspace } from '../../services/api/types'
import type { EmailValidationSettings, MicrosoftMailServerSettings } from '../../services/api/workspace'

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
  mail?: MicrosoftMailServerSettings,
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
  it('says it under the field and stops Save when the number is not a whole number from 1 to 4', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    for (const typed of ['9', '0', '2.5']) {
      await user.clear(checksField())
      await user.type(checksField(), typed)
      expect(screen.getByText('Enter a whole number from 1 to 4')).toBeInTheDocument()
      await user.click(saveButton())
      await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter a whole number from 1 to 4'))
      expect(save).not.toHaveBeenCalled()
    }

    // Typed back inside the bounds: the reason is gone and the save goes through.
    await user.clear(checksField())
    await user.type(checksField(), '3')
    await user.tab()
    expect(screen.queryByText('Enter a whole number from 1 to 4')).not.toBeInTheDocument()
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

  it('says it under the field and stops Save when the text is over the bound: the edges 201 and 200', { timeout: 20000 }, async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.click(othersSwitch())
    await user.type(textField(), 'a'.repeat(201))
    expect(screen.getByText('Enter 10 to 200 characters, or leave it empty')).toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter 10 to 200 characters, or leave it empty'))
    expect(save).not.toHaveBeenCalled()

    // The bound included.
    await user.clear(textField())
    await user.type(textField(), 'a'.repeat(200))
    expect(screen.queryByText('Enter 10 to 200 characters, or leave it empty')).not.toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toMatchObject({ special_answer_text: 'a'.repeat(200) })
  })

  it('shows a stored text outside the bounds as it is stored, and it stops nothing until the part is changed', async () => {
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

    // The part changed elsewhere: the save would send the stored text, so it is stopped with the field's words.
    const { user, save } = await open({ integration: outside })
    await user.click(advancedButton())
    await user.click(hotmailSwitch())
    expect(screen.getByText('Enter 10 to 200 characters, or leave it empty')).toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter 10 to 200 characters, or leave it empty'))
    expect(save).not.toHaveBeenCalled()
  })

  it('refuses only what is shown: with both switches off a bad number saves, and the stored number is kept', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.clear(checksField())
    await user.type(checksField(), '9')
    expect(screen.getByText('Enter a whole number from 1 to 4')).toBeInTheDocument()
    await user.click(hotmailSwitch())
    expect(screen.queryByText('Enter a whole number from 1 to 4')).not.toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toBeUndefined()
  })

  it('refuses a long text only while the special switch is on: switched off, the stored text is kept', async () => {
    const { user, save } = await openAdvanced({
      integration: stored({ others: true, special_answer_exists: true, special_answer_text: 'abc' })
    })
    await user.type(textField(), 'a'.repeat(201))
    expect(screen.getByText('Enter 10 to 200 characters, or leave it empty')).toBeInTheDocument()
    await user.click(othersSwitch())
    expect(screen.queryByText('Enter 10 to 200 characters, or leave it empty')).not.toBeInTheDocument()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toMatchObject({ others: false, special_answer_text: 'abc' })
  })
})

describe('Microsoft by its mail server: the pace its texts promise', () => {
  it('says the number under Advanced, 2 by default, and that both switches share it', async () => {
    await open({ integration: stored() })
    expect(hotmailRow()).toHaveTextContent(hotmailHelp(2))
  })

  it('follows the field while somebody types: 1 and 4 as typed, the fallback for an emptied field and for 9', async () => {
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
    await user.type(checksField(), '9')
    expect(screen.getByText('Enter a whole number from 1 to 4')).toBeInTheDocument()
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
      await user.type(checksField(), '9')
      await user.click(advancedButton())
      expect(advancedButton()).toHaveAttribute('aria-expanded', 'false')

      await user.click(saveButton())
      await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter a whole number from 1 to 4'))
      expect(save).not.toHaveBeenCalled()
      expect(advancedButton()).toHaveAttribute('aria-expanded', 'true')
      expect(checksField()).toHaveFocus()
      expect(scrollIntoView).toHaveBeenCalledWith({ block: 'center' })
      expect(screen.getByText('Enter a whole number from 1 to 4')).toBeInTheDocument()
    } finally {
      // What jsdom never had is taken away again, and what it had is put back.
      if (before === undefined) delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView
      else (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView = before
    }
  })

  it('forgets a refusal when the part is shown anew: Pause and Check again opens nothing and takes no focus', async () => {
    const { user } = await openAdvanced({ integration: stored() })
    await user.clear(checksField())
    await user.type(checksField(), '9')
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
    await user.type(checksField(), '9')
    await user.click(othersSwitch())
    await user.type(textField(), 'a'.repeat(9))
    await user.click(advancedButton())
    await user.click(saveButton())
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Enter a whole number from 1 to 4'))
    expect(save).not.toHaveBeenCalled()
    expect(advancedButton()).toHaveAttribute('aria-expanded', 'true')
    expect(checksField()).toHaveFocus()
  })

  it('opens it again on a second press after it was closed again', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.clear(checksField())
    await user.type(checksField(), '9')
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

  it('sends the whole object when one switch is switched on', async () => {
    const { user, save } = await open({ integration: stored() })
    await user.click(hotmailSwitch())
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toEqual({
      hotmail: true,
      others: false,
      special_answer_exists: false,
      special_answer_text: '',
      checks_per_minute: 2
    })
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
    expect(savedMailServer(save)).toMatchObject({ hotmail: true, others: false, special_answer_exists: false })
  })

  it('sends the whole object with a changed number and a changed text', async () => {
    const { user, save } = await openAdvanced({ integration: stored() })
    await user.clear(checksField())
    await user.type(checksField(), '4')
    await user.tab()
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedMailServer(save)).toEqual({
      hotmail: true,
      others: false,
      special_answer_exists: false,
      special_answer_text: '',
      checks_per_minute: 4
    })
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
