import { useRef } from 'react'
import type React from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Button, message } from 'antd'
import { EmailValidationIntegration } from './EmailValidationIntegration'
import {
  getEmailValidationStatus,
  type EmailValidationStatusBlock
} from '../../services/api/emailValidation'
import { ApiError } from '../../services/api/errors'
import type { Integration, Workspace } from '../../services/api/types'
import type { EmailValidationGroupSettings, EmailValidationSettings } from '../../services/api/workspace'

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

type Groups = Record<string, EmailValidationGroupSettings>

const stored = (groups?: Groups, overrides: Partial<EmailValidationSettings> = {}): Integration => ({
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
    ...(groups ? { groups } : {}),
    ...overrides
  },
  credential_hints: { 'email_validation.access_client_secret': 'wxyz' },
  created_at: '2026-08-01T10:00:00Z',
  updated_at: '2026-08-02T10:00:00Z'
})

// The validator's status names every group there is; an unknown one shows up here the day the
// checker learns it.
const status = (waiting: Record<string, number> | null | undefined): EmailValidationStatusBlock => ({
  configured: true,
  on: true,
  dnsbl: [],
  probes_today: 0,
  daily_capacity: 5000,
  pace_per_minute: 4,
  daily_cap: null,
  timezone: 'Australia/Brisbane',
  waiting_by_group: waiting,
  microsoft_lane: { stopped: false }
})

const ALL_WAITING = { gmail: 0, apple: 0, microsoft: 3, yahoo: 0, other: 7 }

/** An answer a test holds back until it lets it go. */
const deferred = <T,>() => {
  let resolve: (value: T) => void = () => {}
  let reject: (reason: unknown) => void = () => {}
  const promise = new Promise<T>((ok, fail) => {
    resolve = ok
    reject = fail
  })
  return { promise, resolve, reject }
}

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
const pace = (group: string) => screen.getByTestId(`pace-${group}`)
const fieldOf = (label: string) => screen.getByLabelText(label)

/** The rows of the form in the order they are shown, as their group names. */
const rowGroups = (): string[] =>
  Array.from(screen.getByTestId('provider-pace').querySelectorAll(':scope > [data-testid^="pace-"]')).map(
    (node) => node.getAttribute('data-testid')!.slice('pace-'.length)
  )

/** What the one save carried in groups, or undefined when it carried none. */
const savedGroups = (save: ReturnType<typeof renderForm>['save']) => {
  expect(save).toHaveBeenCalledTimes(1)
  return save.mock.calls[0][0].email_validation_settings?.groups
}

/** The form, loaded with the stored values and the first read of the people waiting. */
const open = async (options: RenderOptions) => {
  const view = renderForm(options)
  await waitFor(() => expect(screen.getByLabelText('Integration Name')).toHaveValue('Probe'))
  await waitFor(() => expect(statusCall).toHaveBeenCalled())
  return view
}

beforeEach(() => {
  vi.clearAllMocks()
  statusCall.mockResolvedValue(status(ALL_WAITING))
})

describe('The checks a minute for each provider: the rows', () => {
  it('sits right under the checks a minute in all, one row per group the status names', async () => {
    await open({ integration: stored() })

    const card = screen.getByTestId('provider-pace')
    expect(within(card).getByText('Checks a minute for each provider')).toBeInTheDocument()
    expect(card).toHaveTextContent(
      '2 for each checker server; with more than one, 2 times their number. All together never more than the checks a minute in all.'
    )
    expect(rowGroups()).toEqual(['gmail', 'apple', 'microsoft', 'other'])
    // Microsoft is the one line, Yahoo is left out, and every other group has a field.
    expect(pace('microsoft')).toHaveTextContent('Microsoft has its own pace, above under Providers.')
    expect(pace('microsoft').querySelector('input')).toBeNull()
    expect(card.querySelector('[data-testid="pace-yahoo"]')).toBeNull()
    for (const group of ['gmail', 'apple', 'other']) {
      expect(pace(group).querySelector('input')).not.toBeNull()
    }
    // Under the checks a minute in all, above the daily cap.
    const lane = fieldOf('Checks a minute in all')
    const cap = fieldOf('Daily cap')
    expect(lane.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(card.compareDocumentPosition(cap) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('shows the stored number of each group, and 2 for a missing, zero or out-of-range one', async () => {
    await open({
      integration: stored({ gmail: { pace_per_minute: 5 }, other: { pace_per_minute: 0 } })
    })

    expect(fieldOf('Gmail')).toHaveValue('5')
    expect(fieldOf('Apple')).toHaveValue('2')
    expect(fieldOf('Other providers')).toHaveValue('2')
    cleanup()

    await open({ integration: stored({ gmail: { pace_per_minute: 99 }, apple: { pace_per_minute: 2.5 } }) })
    expect(fieldOf('Gmail')).toHaveValue('2')
    expect(fieldOf('Apple')).toHaveValue('2')
  })

  it('gives a group this console does not know a row of its own, and saves it under its name', async () => {
    statusCall.mockResolvedValue(status({ ...ALL_WAITING, proton_mail: 2 }))
    const { user, save } = await open({ integration: stored() })

    expect(rowGroups()).toEqual(['gmail', 'apple', 'microsoft', 'proton_mail', 'other'])
    await user.clear(fieldOf('proton mail'))
    await user.type(fieldOf('proton mail'), '3')
    await user.click(saveButton())

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ proton_mail: { pace_per_minute: 3 } })
  })

  it('stands in with Gmail, Apple and other while the status loads, and when it cannot be read', async () => {
    statusCall.mockReturnValue(new Promise(() => {}))
    await open({ integration: stored() })
    expect(rowGroups()).toEqual(['gmail', 'apple', 'microsoft', 'other'])
    cleanup()

    statusCall.mockRejectedValue(new Error('Failed to fetch'))
    await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    expect(rowGroups()).toEqual(['gmail', 'apple', 'microsoft', 'other'])
    // A stored group is a row beside the stand-ins.
    expect(pace('microsoft')).toBeInTheDocument()
  })

  it('keeps what was typed in a field when the status arrives', async () => {
    const answer = deferred<EmailValidationStatusBlock>()
    statusCall.mockReturnValueOnce(answer.promise)
    const { user } = await open({ integration: stored({ gmail: { pace_per_minute: 2 } }) })

    await user.clear(fieldOf('Gmail'))
    await user.type(fieldOf('Gmail'), '4')
    await act(async () => {
      await answer.resolve(status(ALL_WAITING))
    })

    expect(fieldOf('Gmail')).toHaveValue('4')
    // The stand-ins gave way to the status's groups; what was not typed shows the number in force.
    expect(rowGroups()).toEqual(['gmail', 'apple', 'microsoft', 'other'])
    expect(fieldOf('Apple')).toHaveValue('2')
  })
})

describe('The checks a minute for each provider: the fields', () => {
  it('takes a whole number from 1 to 60; 0, 61 and 2.5 stop Save with the words under the field and the focus on it', async () => {
    for (const typed of ['0', '61', '2.5']) {
      const { user, save } = await open({ integration: stored({ gmail: { pace_per_minute: 2 } }) })
      await user.clear(fieldOf('Gmail'))
      await user.type(fieldOf('Gmail'), typed)
      expect(await screen.findByText('Enter a whole number from 1 to 60')).toBeInTheDocument()

      await user.click(saveButton())

      expect(save).not.toHaveBeenCalled()
      await waitFor(() => expect(fieldOf('Gmail')).toHaveFocus())
      cleanup()
    }
  })

  it('goes back to the number in force when an emptied field is left, and saves nothing for it', async () => {
    const { user, save } = await open({ integration: stored({ gmail: { pace_per_minute: 5 } }) })
    await user.clear(fieldOf('Gmail'))
    expect(fieldOf('Gmail')).toHaveValue('')
    await user.tab()

    expect(fieldOf('Gmail')).toHaveValue('5')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('groups')
  })

  it('allows a number above the checks a minute in all, and says quietly how many really start', async () => {
    const { user, save } = await open({ integration: stored({ gmail: { pace_per_minute: 2 } }) })

    await user.clear(fieldOf('Gmail'))
    await user.type(fieldOf('Gmail'), '8')

    expect(pace('gmail')).toHaveTextContent('Only 4 a minute can start: the checks a minute in all.')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ gmail: { pace_per_minute: 8 } })
    cleanup()

    // The total as typed there: one is said in the singular.
    const singular = await open({ integration: stored({ gmail: { pace_per_minute: 2 } }) })
    await singular.user.clear(fieldOf('Checks a minute in all'))
    await singular.user.type(fieldOf('Checks a minute in all'), '1')
    await singular.user.clear(fieldOf('Gmail'))
    await singular.user.type(fieldOf('Gmail'), '2')
    expect(pace('gmail')).toHaveTextContent('Only 1 a minute can start: the checks a minute in all.')
  })

  it('says the quiet line for the number in force as well, not only for a typed one', async () => {
    await open({ integration: stored({ gmail: { pace_per_minute: 9 } }) })
    expect(pace('gmail')).toHaveTextContent('Only 4 a minute can start: the checks a minute in all.')
    expect(pace('apple')).not.toHaveTextContent(/a minute can start/)
  })

  it('shows the server\'s refusal under the group\'s field, and typing clears it', async () => {
    const errorToast = vi.spyOn(message, 'error')
    const { user } = await open({
      integration: stored({ gmail: { pace_per_minute: 2 } }),
      onSave: () =>
        Promise.reject(
          new ApiError('invalid email validation settings: the pace of provider group gmail must be between 0 and 60', 400)
        )
    })

    await user.clear(fieldOf('Gmail'))
    await user.type(fieldOf('Gmail'), '4')
    await user.click(saveButton())

    expect(
      await screen.findByText('the pace of provider group gmail must be between 0 and 60')
    ).toBeInTheDocument()
    // Said under the field only, not twice over as a toast.
    expect(errorToast).not.toHaveBeenCalled()
    expect(fieldOf('Gmail')).toHaveValue('4')

    await user.type(fieldOf('Gmail'), '5')
    expect(screen.queryByText('the pace of provider group gmail must be between 0 and 60')).not.toBeInTheDocument()
  })

  it('forgets an old refusal when the next save fails for another reason', async () => {
    vi.spyOn(message, 'error')
    const onSave = vi
      .fn()
      .mockRejectedValueOnce(new ApiError('the pace of provider group gmail must be between 0 and 60', 400))
      .mockRejectedValueOnce(new Error('offline'))
    const { user } = await open({ integration: stored({ gmail: { pace_per_minute: 2 } }), onSave })

    await user.clear(fieldOf('Gmail'))
    await user.type(fieldOf('Gmail'), '4')
    await user.click(saveButton())
    expect(await screen.findByText('the pace of provider group gmail must be between 0 and 60')).toBeInTheDocument()
    expect(fieldOf('Gmail')).toHaveAttribute('aria-invalid', 'true')

    await user.click(saveButton())
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(2))
    await waitFor(() =>
      expect(screen.queryByText('the pace of provider group gmail must be between 0 and 60')).not.toBeInTheDocument()
    )
  })

  it('is read-only for a member, like its neighbours', async () => {
    await open({ integration: stored({ gmail: { pace_per_minute: 2 } }), isOwner: false })

    for (const label of ['Gmail', 'Apple', 'Other providers']) {
      expect(fieldOf(label)).toBeDisabled()
    }
    expect(screen.queryByText('Microsoft has its own pace, above under Providers.')).toBeInTheDocument()
  })
})

describe('The checks a minute for each provider: what Save sends', () => {
  it('sends Gmail from 2 to 4 as exactly one group with only its pace', async () => {
    const { user, save } = await open({ integration: stored({ gmail: { pace_per_minute: 2 } }) })

    await user.clear(fieldOf('Gmail'))
    await user.type(fieldOf('Gmail'), '4')
    await user.click(saveButton())

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ gmail: { pace_per_minute: 4 } })
  })

  it('sends the pace together with a changed Microsoft choice, both in one groups key', async () => {
    const { user, save } = await open({
      integration: stored({ gmail: { pace_per_minute: 2 }, microsoft: { method: 'browser' } })
    })

    await user.clear(fieldOf('Gmail'))
    await user.type(fieldOf('Gmail'), '4')
    await user.click(within(screen.getByTestId('provider-microsoft')).getByRole('radio', { name: 'Pause' }))
    await user.click(saveButton())

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({
      gmail: { pace_per_minute: 4 },
      microsoft: { paused: true }
    })
  })

  it('sends no groups at all when the form is opened and saved, however much is stored', async () => {
    const { user, save } = await open({
      integration: stored({
        gmail: { pace_per_minute: 5 },
        apple: { pace_per_minute: 3 },
        other: { pace_per_minute: 0 },
        microsoft: { method: 'browser' }
      })
    })

    await user.click(saveButton())

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('groups')
  })
})
