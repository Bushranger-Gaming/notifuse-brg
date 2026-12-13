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
import type { EmailValidationLaneStop } from '../../services/api/emailValidationJob'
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

const status = (
  waiting: Record<string, number> | null | undefined,
  lane?: EmailValidationLaneStop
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
  microsoft_lane: lane
})

const STOPPED: EmailValidationLaneStop = { stopped: true, since: '2026-12-12T09:52:00Z' }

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
const group = (provider: string) => screen.getByRole('radiogroup', { name: provider })
const radio = (provider: string, choice: string) => within(group(provider)).getByRole('radio', { name: choice })
const choiceOf = (provider: string) =>
  ['Check', 'Pause', 'Off'].filter((choice) => (radio(provider, choice) as HTMLInputElement).checked)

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
  statusCall.mockResolvedValue(status({ microsoft: 5400 }))
})

describe('Providers: the card', () => {
  it('sits under Enabled with the head, both providers and what each does', async () => {
    await open({ integration: stored({ microsoft: { method: 'browser' }, yahoo: { method: 'off' } }) })

    const card = screen.getByTestId('providers-card')
    expect(within(card).getByRole('heading', { name: 'Providers' })).toBeInTheDocument()
    expect(card).toHaveTextContent('What happens to Microsoft and Yahoo addresses in an upload. The other providers are always checked.')
    expect(card).toHaveTextContent('Outlook, Hotmail, Live, MSN and other domains with Microsoft mail')
    expect(card).toHaveTextContent('Yahoo, Ymail, Rocketmail and other domains with Yahoo mail')
    expect(card).not.toHaveTextContent('Only workspace owners can change this.')
    // Under Enabled, before the pace.
    const enabled = screen.getByRole('switch', { name: 'Enabled' })
    const pace = screen.getByLabelText('Checks a minute in all')
    expect(enabled.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(card.compareDocumentPosition(pace) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    // Microsoft is checked, with the number of people who wait for their check; Yahoo is off.
    expect(within(screen.getByTestId('provider-microsoft')).getByText('Addresses are checked before anyone is added.')).toBeInTheDocument()
    expect(await screen.findByText('5400 people are waiting for their check.')).toBeInTheDocument()
    expect(within(screen.getByTestId('provider-yahoo')).getByText('People are added without a check, and are not checked later.')).toBeInTheDocument()
  })

  it('reads the stored choices: paused is Pause, off and no method are Off, a checking method of Microsoft is Check, an old one of Yahoo is Off', async () => {
    await open({ integration: stored({ microsoft: { method: 'smtp' }, yahoo: { method: 'smtp' } }) })
    expect(choiceOf('Microsoft')).toEqual(['Check'])
    expect(choiceOf('Yahoo')).toEqual(['Off'])
  })

  it('reads paused above the method', async () => {
    await open({ integration: stored({ microsoft: { method: 'browser', paused: true }, yahoo: { method: 'off', paused: true } }) })
    expect(choiceOf('Microsoft')).toEqual(['Pause'])
    expect(choiceOf('Yahoo')).toEqual(['Pause'])
    expect(screen.getByText('Nobody is checked and nobody is added.')).toBeInTheDocument()
    expect(screen.getByText('Nobody is checked and nobody is added. They wait until you choose Off.')).toBeInTheDocument()
    expect(await screen.findByText('5400 people are waiting. Choose Check and they are checked in the order of the file.')).toBeInTheDocument()
  })

  it('reads an integration with no groups at all as Off for both', async () => {
    await open({ integration: stored() })
    expect(choiceOf('Microsoft')).toEqual(['Off'])
    expect(choiceOf('Yahoo')).toEqual(['Off'])
  })

  it('gives each provider a real radio group with its name, and the arrow keys move the choice', async () => {
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })

    expect(within(group('Microsoft')).getAllByRole('radio')).toHaveLength(3)
    radio('Microsoft', 'Check').focus()
    await user.keyboard('{ArrowRight}')
    expect(choiceOf('Microsoft')).toEqual(['Pause'])
    await user.keyboard('{ArrowRight}')
    expect(choiceOf('Microsoft')).toEqual(['Off'])
    // Yahoo's choice is its own.
    expect(choiceOf('Yahoo')).toEqual(['Off'])
  })

  it('has no Check for Yahoo, announced as not available with its reason', async () => {
    const { user } = await open({ integration: stored({ yahoo: { paused: true } }) })

    const check = radio('Yahoo', 'Check')
    expect(check).toBeDisabled()
    expect(check).toHaveAccessibleDescription('Yahoo says yes to every address, so a check tells us nothing.')
    expect(screen.getByText('Yahoo says yes to every address, so a check tells us nothing.')).toBeInTheDocument()
    // It cannot be chosen, by click or by key.
    await user.click(check)
    expect(choiceOf('Yahoo')).toEqual(['Pause'])
    radio('Yahoo', 'Pause').focus()
    await user.keyboard('{ArrowLeft}')
    expect(choiceOf('Yahoo')).not.toContain('Check')
    // Microsoft keeps its Check.
    expect(radio('Microsoft', 'Check')).toBeEnabled()
  })

  it('says no number while it loads', async () => {
    statusCall.mockReturnValue(new Promise(() => {}))
    await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    expect(screen.getByText('Addresses are checked before anyone is added.')).toBeInTheDocument()
    expect(screen.queryByText(/waiting for their check/)).not.toBeInTheDocument()
  })

  it('says no number when nobody waits, or when it cannot be read', async () => {
    statusCall.mockResolvedValue(status({}))
    await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    expect(screen.queryByText(/waiting for their check/)).not.toBeInTheDocument()
    cleanup()

    statusCall.mockRejectedValue(new Error('Failed to fetch'))
    await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    expect(screen.getByText('Addresses are checked before anyone is added.')).toBeInTheDocument()
    expect(screen.queryByText(/waiting for their check/)).not.toBeInTheDocument()
  })

  it('shows the people of the Microsoft stop: when, where, how many wait, and that an owner restarts them on the import page', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, STOPPED))
    await open({ integration: stored({ microsoft: { method: 'browser' } }) })

    const notice = await screen.findByTestId('providers-stopped')
    expect(notice).toHaveTextContent('The Microsoft checks stopped')
    expect(notice).toHaveTextContent(
      'They stopped themselves on Sat 12 Dec, 19:52 (Australia/Brisbane), because too many checks got no answer. 5400 people are waiting.'
    )
    expect(notice).toHaveTextContent('A workspace owner can start them again on the page of the import.')
    // The notice carries the number: there is no second line for the same people.
    expect(screen.queryByText(/waiting for their check/)).not.toBeInTheDocument()
    // Shown only, and the choice stays on Check; there is no button to restart it here.
    expect(within(notice).queryByRole('button')).not.toBeInTheDocument()
    expect(choiceOf('Microsoft')).toEqual(['Check'])
  })

  it('shows no stop while Microsoft is paused or off, or when the checks run', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, STOPPED))
    await open({ integration: stored({ microsoft: { method: 'browser', paused: true } }) })
    expect(screen.queryByTestId('providers-stopped')).not.toBeInTheDocument()
  })

  it('shows no stop when the checks run', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400 }, { stopped: false }))
    await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await screen.findByText('5400 people are waiting for their check.')
    expect(screen.queryByTestId('providers-stopped')).not.toBeInTheDocument()
  })

  it('is read-only for a member, who is told why', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }), isOwner: false })

    expect(screen.getByText('Only workspace owners can change this.')).toBeInTheDocument()
    for (const provider of ['Microsoft', 'Yahoo']) {
      for (const choice of ['Check', 'Pause', 'Off']) expect(radio(provider, choice)).toBeDisabled()
    }
    await user.click(saveButton())
    expect(save).not.toHaveBeenCalled()
  })
})

describe('Providers: the warning in the card', () => {
  it('shows nothing until Off is chosen, and says how many are added, how, and what to do instead', async () => {
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    expect(screen.queryByTestId('providers-warning')).not.toBeInTheDocument()

    await user.click(radio('Microsoft', 'Off'))

    const warning = await screen.findByTestId('providers-warning')
    expect(warning).toHaveTextContent('Switching Microsoft off adds 5400 waiting people without a check')
    expect(warning).toHaveTextContent('They are added about five minutes after you save, and are not checked later. People in a paused upload are added once you resume it.')
    expect(warning).toHaveTextContent('Choose Pause if you only want to stop asking Microsoft. Then everybody waits.')
    expect(within(warning).queryByRole('button', { name: 'Try again' })).not.toBeInTheDocument()
    expect(within(screen.getByTestId('provider-microsoft')).getByText('People are added without a check, and are not checked later.')).toBeInTheDocument()
  })

  it('says one person in the singular', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 1 }))
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    expect(await screen.findByText('Switching Microsoft off adds 1 waiting person without a check')).toBeInTheDocument()
  })

  it('says Yahoo\'s way out without "asking", since Yahoo is never asked', async () => {
    statusCall.mockResolvedValue(status({ yahoo: 40 }))
    const { user } = await open({ integration: stored({ yahoo: { paused: true } }) })
    await user.click(radio('Yahoo', 'Off'))

    const warning = await screen.findByTestId('providers-warning')
    expect(warning).toHaveTextContent('Switching Yahoo off adds 40 waiting people without a check')
    expect(warning).toHaveTextContent('Choose Pause if they should wait instead. Then nobody is added.')
    expect(warning).not.toHaveTextContent('asking')
  })

  it('has Pause instead, which only sets the choice to Pause and saves nothing', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))

    await user.click(within(await screen.findByTestId('providers-warning')).getByRole('button', { name: 'Pause instead' }))

    expect(choiceOf('Microsoft')).toEqual(['Pause'])
    expect(screen.queryByTestId('providers-warning')).not.toBeInTheDocument()
    expect(save).not.toHaveBeenCalled()
  })

  it('counts while the number loads, and does not guess it', async () => {
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    const answer = deferred<EmailValidationStatusBlock>()
    statusCall.mockReturnValueOnce(answer.promise)

    await user.click(radio('Microsoft', 'Off'))

    const warning = await screen.findByTestId('providers-warning')
    expect(warning).toHaveTextContent('Switching Microsoft off adds the waiting people without a check')
    expect(warning).toHaveTextContent('Counting the waiting people…')
    expect(warning).not.toHaveTextContent('5400')
    expect(within(warning).getByRole('button', { name: 'Pause instead' })).toBeInTheDocument()

    await act(async () => answer.resolve(status({ microsoft: 7 })))
    expect(await screen.findByText('Switching Microsoft off adds 7 waiting people without a check')).toBeInTheDocument()
  })

  it('says so when the number cannot be read, and Try again reads it again', async () => {
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    statusCall.mockRejectedValueOnce(new Error('Failed to fetch'))
    await user.click(radio('Microsoft', 'Off'))

    const warning = await screen.findByTestId('providers-warning')
    await waitFor(() => expect(warning).toHaveTextContent("We couldn't read how many people are waiting, so we can't show the number."))
    expect(warning).toHaveTextContent('Switching Microsoft off adds the waiting people without a check')
    expect(warning).toHaveTextContent('Choose Pause if you only want to stop asking Microsoft. Then everybody waits.')
    expect(warning).not.toHaveTextContent('They are added about five minutes')

    await user.click(within(warning).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('Switching Microsoft off adds 5400 waiting people without a check')).toBeInTheDocument()
  })

  it('takes a status without the map of waiting people for an unreadable number, never for none', async () => {
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    statusCall.mockResolvedValueOnce(status(undefined))
    await user.click(radio('Microsoft', 'Off'))
    expect(await screen.findByText("We couldn't read how many people are waiting, so we can't show the number.")).toBeInTheDocument()
  })

  it('shows no warning with nobody waiting', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 0 }))
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await waitFor(() => expect(statusCall).toHaveBeenCalledTimes(2))
    expect(screen.queryByTestId('providers-warning')).not.toBeInTheDocument()
  })

  it('does not warn for a provider that was Off when the form opened', async () => {
    await open({ integration: stored({ microsoft: { method: 'off' } }) })
    expect(screen.queryByTestId('providers-warning')).not.toBeInTheDocument()
  })
})

describe('Providers: what Save sends', () => {
  it('sends no groups when no choice was made, however many groups the integration holds', async () => {
    const { user, save } = await open({
      integration: stored({
        microsoft: { method: 'smtp', pace_per_minute: 3, seconds_between_checks: 180 },
        yahoo: { method: 'smtp' },
        gmail: { method: 'smtp', pace_per_minute: 20 }
      })
    })

    await user.click(saveButton())

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('groups')
  })

  it('sends Pause for Microsoft as paused alone, and nothing for Yahoo, which was not touched', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' }, yahoo: { method: 'off' } }) })
    await user.click(radio('Microsoft', 'Pause'))

    await user.click(saveButton())

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ microsoft: { paused: true } })
  })

  it('sends Check without a method when Microsoft already has a checking one: a stored smtp is left alone', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'smtp', paused: true } }) })
    await user.click(radio('Microsoft', 'Check'))
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ microsoft: { paused: false } })
  })

  it('sends Check with the browser method for Microsoft that was Off', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'off' } }) })
    await user.click(radio('Microsoft', 'Check'))
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ microsoft: { method: 'browser', paused: false } })
  })

  it('sends Pause for Yahoo, which was Off', async () => {
    const { user, save } = await open({ integration: stored({ yahoo: { method: 'off' } }) })
    await user.click(radio('Yahoo', 'Pause'))
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ yahoo: { paused: true } })
  })

  it('lets a workspace with an old stored Yahoo method save, sending nothing for Yahoo', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' }, yahoo: { method: 'smtp' } }) })
    await user.click(radio('Microsoft', 'Pause'))
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ microsoft: { paused: true } })
  })

  it('sends the other changes of the form with the choice', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Pause'))
    await user.click(screen.getByRole('switch', { name: 'Typo suggestions' }))
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).toMatchObject({
      typo_suggestions: true,
      groups: { microsoft: { paused: true } }
    })
  })

  it('sends nothing new for a new integration unless a choice was made, and does not read any number', async () => {
    const { user, save } = renderForm()
    await user.type(screen.getByLabelText('Endpoint URL'), ENDPOINT)
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('groups')
    expect(statusCall).not.toHaveBeenCalled()
  })

  it('sends the choice made for a new integration', async () => {
    const { user, save } = renderForm()
    await user.type(screen.getByLabelText('Endpoint URL'), ENDPOINT)
    expect(choiceOf('Microsoft')).toEqual(['Off'])
    await user.click(radio('Microsoft', 'Check'))
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ microsoft: { method: 'browser', paused: false } })
  })
})

describe('Providers: the question Save asks', () => {
  it('opens when Off is newly chosen and people wait, names the number, and saves nothing yet', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))

    await user.click(saveButton())

    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })
    await waitFor(() =>
      expect(dialog).toHaveTextContent(
        '5400 waiting people are added without a check, starting about five minutes after you switch it off. People in a paused upload are added once you resume it. Nobody is checked later, so emails to some of them can bounce.'
      )
    )
    expect(dialog).toHaveTextContent('If you only want to stop asking Microsoft, pause it. Then everybody waits and nobody is added.')
    expect(dialog).toHaveTextContent('Set back to Check within five minutes, and the people still waiting are checked after all.')
    for (const name of ['Cancel', 'Switch Microsoft off', 'Pause instead']) {
      expect(within(dialog).getByRole('button', { name })).toBeInTheDocument()
    }
    expect(save).not.toHaveBeenCalled()
  })

  it('tells a Yahoo question the way back is Pause, not Check', async () => {
    statusCall.mockResolvedValue(status({ yahoo: 40 }))
    const { user } = await open({ integration: stored({ yahoo: { paused: true } }) })
    await user.click(radio('Yahoo', 'Off'))
    await user.click(saveButton())

    const dialog = await screen.findByRole('dialog', { name: 'Switch Yahoo off?' })
    await waitFor(() => expect(dialog).toHaveTextContent('40 waiting people are added without a check'))
    expect(dialog).toHaveTextContent('Set back to Pause within five minutes, and the people still waiting are not added.')
    expect(dialog).not.toHaveTextContent('checked after all')
    // Yahoo is never asked: the way out is said without "asking".
    expect(dialog).toHaveTextContent('If they should wait instead, pause Yahoo. Then everybody waits and nobody is added.')
    expect(dialog).not.toHaveTextContent('asking')
  })

  it('says one person in the singular', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 1 }))
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await user.click(saveButton())
    expect(await screen.findByText(/^1 waiting person is added without a check/)).toBeInTheDocument()
  })

  it('does not open for nobody waiting: it saves at once with Off', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 0 }))
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))

    await user.click(saveButton())

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(savedGroups(save)).toEqual({ microsoft: { method: 'off', paused: false } })
  })

  it('does not open for a provider that was Off already, even with people waiting', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'off' }, yahoo: { method: 'off' } }) })
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('does not open for Pause or Check, which add nobody', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'off' } }) })
    await user.click(radio('Microsoft', 'Pause'))
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('reads the number afresh when Off is chosen and again when Save is pressed, and asks with the fresh one', async () => {
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    expect(statusCall).toHaveBeenCalledTimes(1)

    await user.click(radio('Microsoft', 'Off'))
    await waitFor(() => expect(statusCall).toHaveBeenCalledTimes(2))
    await screen.findByText('Switching Microsoft off adds 5400 waiting people without a check')

    statusCall.mockResolvedValueOnce(status({ microsoft: 5382 }))
    await user.click(saveButton())

    expect(statusCall).toHaveBeenCalledTimes(3)
    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })
    await waitFor(() => expect(dialog).toHaveTextContent('5382 waiting people are added'))
    expect(dialog).not.toHaveTextContent('5400')
  })

  it('saves without asking when the number read at Save is zero, though the card showed people', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await screen.findByTestId('providers-warning')
    statusCall.mockResolvedValueOnce(status({ microsoft: 0 }))

    await user.click(saveButton())

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('asks when somebody turned up between the card and Save, though the card showed nobody', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 0 }))
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await waitFor(() => expect(statusCall).toHaveBeenCalledTimes(2))
    statusCall.mockResolvedValueOnce(status({ microsoft: 12 }))

    await user.click(saveButton())

    expect(await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })).toBeInTheDocument()
    expect(save).not.toHaveBeenCalled()
  })

  it('waits with Switch off while the number loads, and never guesses it', async () => {
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await screen.findByTestId('providers-warning')
    const answer = deferred<EmailValidationStatusBlock>()
    statusCall.mockReturnValueOnce(answer.promise)

    await user.click(saveButton())

    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })
    expect(dialog).toHaveTextContent('Counting the waiting people…')
    expect(dialog).not.toHaveTextContent('5400')
    expect(within(dialog).getByRole('button', { name: 'Switch Microsoft off' })).toBeDisabled()
    expect(within(dialog).getByRole('button', { name: 'Pause instead' })).toBeEnabled()
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeEnabled()

    await act(async () => answer.resolve(status({ microsoft: 5000 })))

    await waitFor(() => expect(dialog).toHaveTextContent('5000 waiting people are added'))
    expect(within(dialog).getByRole('button', { name: 'Switch Microsoft off' })).toBeEnabled()
  })

  it('leaves the number out when it cannot be read, and still lets Off be chosen', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await screen.findByTestId('providers-warning')
    statusCall.mockRejectedValueOnce(new Error('Failed to fetch'))

    await user.click(saveButton())

    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })
    await waitFor(() =>
      expect(dialog).toHaveTextContent(
        "We couldn't read how many people are waiting. All of them are added without a check, starting about five minutes after you switch it off."
      )
    )
    expect(dialog).not.toHaveTextContent(/\d+ waiting people/)
    await user.click(within(dialog).getByRole('button', { name: 'Switch Microsoft off' }))
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ microsoft: { method: 'off', paused: false } })
  })

  it('Cancel goes back to the form with nothing saved, the choice kept, and the focus on Save', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await user.click(saveButton())
    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })
    await waitFor(() => expect(dialog).toHaveTextContent('5400 waiting people'))

    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(save).not.toHaveBeenCalled()
    expect(choiceOf('Microsoft')).toEqual(['Off'])
    await waitFor(() => expect(saveButton()).toHaveFocus())

    // Save asks again, and a later answer saves once.
    await user.click(saveButton())
    await user.click(await screen.findByRole('button', { name: 'Switch Microsoft off' }))
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
  })

  it('Escape is Cancel', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await user.click(saveButton())
    await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })

    await user.keyboard('{Escape}')

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(save).not.toHaveBeenCalled()
  })

  it('Cancel while the number loads is respected: the number that comes later does not bring the question back', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await screen.findByTestId('providers-warning')
    const answer = deferred<EmailValidationStatusBlock>()
    statusCall.mockReturnValueOnce(answer.promise)
    await user.click(saveButton())
    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })

    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await act(async () => answer.resolve(status({ microsoft: 5000 })))

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(save).not.toHaveBeenCalled()
  })

  it('is a modal dialog with a title, and the focus moves into it', async () => {
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await user.click(saveButton())

    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })
    expect(dialog).toHaveAttribute('aria-modal', 'true')
    await waitFor(() => expect(dialog).toContainElement(document.activeElement as HTMLElement))
  })

  it('keeps Tab and Shift+Tab inside the question, round and round', async () => {
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await user.click(saveButton())
    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })
    await waitFor(() => expect(dialog).toHaveTextContent('5400 waiting people'))
    const cancel = within(dialog).getByRole('button', { name: 'Cancel' })
    const pause = within(dialog).getByRole('button', { name: 'Pause instead' })

    pause.focus()
    await user.tab()
    expect(cancel).toHaveFocus()
    await user.tab({ shift: true })
    expect(pause).toHaveFocus()
    // From the dialog itself, which is where the focus starts, either way in.
    dialog.focus()
    await user.tab()
    expect(cancel).toHaveFocus()
    dialog.focus()
    await user.tab({ shift: true })
    expect(pause).toHaveFocus()
  })

  it('Pause instead saves Pause, with the form\'s other changes', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await user.click(screen.getByRole('switch', { name: 'Typo suggestions' }))
    await user.click(saveButton())
    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })

    await user.click(within(dialog).getByRole('button', { name: 'Pause instead' }))

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).toMatchObject({
      typo_suggestions: true,
      groups: { microsoft: { paused: true } }
    })
    expect(savedGroups(save)).not.toHaveProperty('microsoft.method')
    expect(choiceOf('Microsoft')).toEqual(['Pause'])
  })

  it('Switch off saves Off: method off and not paused', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser', paused: true } }) })
    await user.click(radio('Microsoft', 'Off'))
    await user.click(saveButton())

    await user.click(await screen.findByRole('button', { name: 'Switch Microsoft off' }))

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ microsoft: { method: 'off', paused: false } })
  })

  it('names both providers in one question, each with its own number, and Pause instead pauses both', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400, yahoo: 120 }))
    const { user, save } = await open({
      integration: stored({ microsoft: { method: 'browser' }, yahoo: { method: 'off', paused: true } })
    })
    await user.click(radio('Microsoft', 'Off'))
    await user.click(radio('Yahoo', 'Off'))
    await user.click(saveButton())

    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft and Yahoo off?' })
    await waitFor(() => expect(dialog).toHaveTextContent('5400 waiting people are added'))
    expect(dialog).toHaveTextContent('120 waiting people are added')
    expect(dialog).toHaveTextContent('Set back to Check within five minutes')
    expect(dialog).toHaveTextContent('Set back to Pause within five minutes')
    // One way out for both, once, with both names.
    expect(dialog).toHaveTextContent('If they should wait instead, pause Microsoft and Yahoo. Then everybody waits and nobody is added.')
    expect(dialog.textContent?.match(/If they should wait instead/g)).toHaveLength(1)
    expect(dialog).not.toHaveTextContent('asking')
    expect(within(dialog).getByRole('button', { name: 'Switch Microsoft and Yahoo off' })).toBeInTheDocument()

    await user.click(within(dialog).getByRole('button', { name: 'Pause instead' }))

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    // Yahoo was paused already: it is not named again.
    expect(savedGroups(save)).toEqual({ microsoft: { paused: true } })
  })

  it('leaves a provider with nobody waiting out of the question', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 5400, yahoo: 0 }))
    const { user, save } = await open({
      integration: stored({ microsoft: { method: 'browser' }, yahoo: { paused: true } })
    })
    await user.click(radio('Microsoft', 'Off'))
    await user.click(radio('Yahoo', 'Off'))
    await user.click(saveButton())

    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })
    expect(dialog).not.toHaveTextContent('Yahoo')
    await user.click(within(dialog).getByRole('button', { name: 'Switch Microsoft off' }))

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({
      microsoft: { method: 'off', paused: false },
      yahoo: { method: 'off', paused: false }
    })
  })
})

describe('Providers: one save, and a failed one', () => {
  it('never saves twice on a double click of Save', async () => {
    const answer = deferred<void>()
    const { user, save } = await open({
      integration: stored({ microsoft: { method: 'browser' } }),
      onSave: () => answer.promise
    })
    await user.click(radio('Microsoft', 'Pause'))

    await user.dblClick(saveButton())
    await act(async () => answer.resolve())

    expect(save).toHaveBeenCalledTimes(1)
  })

  it('never saves twice on a double click of the answer, and Save pressed again while the question is open does nothing', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'browser' } }) })
    await user.click(radio('Microsoft', 'Off'))
    await user.click(saveButton())
    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })
    await waitFor(() => expect(dialog).toHaveTextContent('5400 waiting people'))
    const reads = statusCall.mock.calls.length
    await user.click(saveButton())
    expect(statusCall).toHaveBeenCalledTimes(reads)

    await user.dblClick(within(dialog).getByRole('button', { name: 'Switch Microsoft off' }))

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save).toHaveBeenCalledTimes(1)
  })

  it('keeps the form and the choice when the save fails, shows the failure, and saves again when asked', async () => {
    const { user, save } = await open({
      integration: stored({ microsoft: { method: 'browser' } }),
      onSave: () => Promise.reject(new ApiError('workspace is read only', 500))
    })
    await user.click(radio('Microsoft', 'Pause'))
    await user.click(screen.getByRole('switch', { name: 'Typo suggestions' }))

    await user.click(saveButton())

    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Failed to save integration'))
    expect(choiceOf('Microsoft')).toEqual(['Pause'])
    expect(screen.getByRole('switch', { name: 'Typo suggestions' })).toBeChecked()

    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(2))
  })

  it('keeps the choice when Pause instead fails to save', async () => {
    const { user } = await open({
      integration: stored({ microsoft: { method: 'browser' } }),
      onSave: () => Promise.reject(new Error('boom'))
    })
    await user.click(radio('Microsoft', 'Off'))
    await user.click(saveButton())
    const dialog = await screen.findByRole('dialog', { name: 'Switch Microsoft off?' })
    await user.click(within(dialog).getByRole('button', { name: 'Pause instead' }))

    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Failed to save integration'))
    expect(choiceOf('Microsoft')).toEqual(['Pause'])
  })

  it('shows the owner sentence for a 403', async () => {
    const { user } = await open({
      integration: stored({ microsoft: { method: 'browser' } }),
      onSave: () => Promise.reject(new ApiError('forbidden', 403))
    })
    await user.click(radio('Microsoft', 'Pause'))

    await user.click(saveButton())

    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Only workspace owners can change this.'))
    expect(choiceOf('Microsoft')).toEqual(['Pause'])
  })
})

describe('Providers: the pace of Microsoft', () => {
  const PACE = 'Minutes between two checks at Microsoft'
  const field = () => screen.getByLabelText(PACE)
  const withPace = (seconds: number | undefined, extra: EmailValidationGroupSettings = {}) =>
    stored({ microsoft: { method: 'browser', ...(seconds === undefined ? {} : { seconds_between_checks: seconds }), ...extra } })

  it('shows "1 check every [3] minutes" under Check for a stored 180 seconds, and 1.5 for 90', async () => {
    await open({ integration: withPace(180) })
    expect(field()).toHaveValue('3')
    expect(screen.queryByTestId('microsoft-no-pace')).not.toBeInTheDocument()
    cleanup()

    await open({ integration: withPace(90) })
    expect(field()).toHaveValue('1.5')
  })

  it('is empty when nothing is stored, and says what applies: the group pace, else the server default of two a minute', async () => {
    await open({ integration: withPace(undefined) })
    expect(field()).toHaveValue('')
    expect(screen.getByTestId('microsoft-no-pace')).toHaveTextContent('No own pace: up to 2 checks a minute.')
    cleanup()

    await open({ integration: withPace(0, { pace_per_minute: 5 }) })
    expect(field()).toHaveValue('')
    expect(screen.getByTestId('microsoft-no-pace')).toHaveTextContent('No own pace: up to 5 checks a minute.')
    cleanup()

    await open({ integration: withPace(undefined, { pace_per_minute: 1 }) })
    expect(screen.getByTestId('microsoft-no-pace')).toHaveTextContent('No own pace: up to 1 check a minute.')
  })

  it('says what the pace means for the people waiting, in the units of the history', async () => {
    await open({ integration: withPace(180) })
    // 5,400 people, one check every 3 minutes: 972,000 seconds.
    expect(await screen.findByTestId('microsoft-pace-takes')).toHaveTextContent('5400 waiting people take about 11 d 6 h at this pace.')
    // The number stands once: the second line of the design is left out while this one is said.
    expect(screen.queryByText(/waiting for their check/)).not.toBeInTheDocument()
  })

  it('says nothing about the time without a pace of its own, and the design\'s line of the waiting people stays', async () => {
    await open({ integration: withPace(undefined) })
    expect(await screen.findByText('5400 people are waiting for their check.')).toBeInTheDocument()
    expect(screen.queryByTestId('microsoft-pace-takes')).not.toBeInTheDocument()
  })

  it('says one person in the singular', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 1 }))
    await open({ integration: withPace(180) })
    expect(await screen.findByTestId('microsoft-pace-takes')).toHaveTextContent('1 waiting person takes about 3 min at this pace.')
    expect(screen.queryByText(/waiting for their check/)).not.toBeInTheDocument()
  })

  it('says nothing about the time when nobody waits, or the number is not known', async () => {
    statusCall.mockResolvedValue(status({ microsoft: 0 }))
    await open({ integration: withPace(180) })
    await waitFor(() => expect(statusCall).toHaveBeenCalled())
    expect(screen.queryByTestId('microsoft-pace-takes')).not.toBeInTheDocument()
    // Nobody waits: neither line.
    expect(screen.queryByText(/waiting for their check/)).not.toBeInTheDocument()
    cleanup()

    statusCall.mockReturnValue(new Promise(() => {}))
    await open({ integration: withPace(180) })
    expect(screen.queryByTestId('microsoft-pace-takes')).not.toBeInTheDocument()
    cleanup()

    statusCall.mockRejectedValue(new Error('Failed to fetch'))
    await open({ integration: withPace(180) })
    expect(screen.queryByTestId('microsoft-pace-takes')).not.toBeInTheDocument()
  })

  it('follows the field: another pace, another time', async () => {
    const { user } = await open({ integration: withPace(180) })
    await screen.findByTestId('microsoft-pace-takes')

    await user.clear(field())
    await user.type(field(), '2')

    // 5,400 people, one check every 2 minutes: 648,000 seconds.
    expect(screen.getByTestId('microsoft-pace-takes')).toHaveTextContent('about 7 d 12 h')
    expect(screen.queryByText(/waiting for their check/)).not.toBeInTheDocument()

    // While it is empty the time is not said, the line of the design is back, and nothing claims another pace.
    await user.clear(field())
    expect(screen.queryByTestId('microsoft-pace-takes')).not.toBeInTheDocument()
    expect(screen.getByText('5400 people are waiting for their check.')).toBeInTheDocument()
    expect(screen.queryByTestId('microsoft-no-pace')).not.toBeInTheDocument()
  })

  it('is under Microsoft only, and only while Check is chosen', async () => {
    const { user } = await open({ integration: stored({ microsoft: { method: 'browser', seconds_between_checks: 180 }, yahoo: { method: 'off' } }) })
    expect(screen.getAllByLabelText(PACE)).toHaveLength(1)
    expect(within(screen.getByTestId('provider-yahoo')).queryByLabelText(PACE)).not.toBeInTheDocument()

    await user.click(radio('Microsoft', 'Pause'))
    expect(screen.queryByLabelText(PACE)).not.toBeInTheDocument()
    expect(screen.queryByTestId('microsoft-pace-takes')).not.toBeInTheDocument()
    await user.click(radio('Microsoft', 'Off'))
    expect(screen.queryByLabelText(PACE)).not.toBeInTheDocument()
    await user.click(radio('Microsoft', 'Check'))
    expect(field()).toHaveValue('3')
  })

  it('is a sentence for a member, with no field', async () => {
    await open({ integration: withPace(180), isOwner: false })
    expect(screen.queryByLabelText(PACE)).not.toBeInTheDocument()
    expect(screen.getByTestId('microsoft-pace')).toHaveTextContent('1 check every 3 minutes')
    cleanup()

    await open({ integration: withPace(undefined), isOwner: false })
    expect(screen.queryByTestId('microsoft-pace')).not.toBeInTheDocument()
    expect(screen.getByTestId('microsoft-no-pace')).toHaveTextContent('No own pace: up to 2 checks a minute.')
  })

  it.each([[180], [100], [90]])('sends nothing about it when the form is opened and saved with a stored %s seconds', async (seconds) => {
    const { user, save } = await open({ integration: withPace(seconds, { pace_per_minute: 3 }) })
    await user.click(screen.getByRole('switch', { name: 'Typo suggestions' }))
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('groups')
  })

  it('sends the changed pace in seconds and nothing else of the group', async () => {
    const { user, save } = await open({ integration: withPace(180, { pace_per_minute: 3, unknown_policy: 'not_checked' }) })
    await user.clear(field())
    await user.type(field(), '2')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ microsoft: { seconds_between_checks: 120 } })
  })

  it('sends half minutes as seconds, rounds anything between, and keeps it inside 1 to 60 minutes', async () => {
    const run = async (typed: string, expected: number) => {
      const { user, save } = await open({ integration: withPace(180) })
      await user.clear(field())
      await user.type(field(), typed)
      await user.tab()
      await user.click(saveButton())
      await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
      expect(savedGroups(save)).toEqual({ microsoft: { seconds_between_checks: expected } })
      cleanup()
    }
    await run('1.5', 90)
    await run('1.3', 90)
    await run('0.2', 60)
    await run('100', 3600)
  })

  it('goes back to the saved number when the emptied field is left, and a save sends nothing about it', async () => {
    const { user, save } = await open({ integration: withPace(180) })
    await user.clear(field())
    expect(field()).toHaveValue('')
    await user.tab()
    expect(field()).toHaveValue('3')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('groups')
  })

  it('keeps the saved pace when the form is sent with Enter from the empty field', async () => {
    const { user, save } = await open({ integration: withPace(180) })
    await user.clear(field())
    await user.keyboard('{Enter}')
    if (save.mock.calls.length === 0) await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).not.toHaveProperty('groups')
  })

  it('says what happened at a faster pace, only while the typed pace is faster than the saved one', async () => {
    const FASTER = 'Microsoft stopped answering at a faster pace on 12 December.'
    const { user } = await open({ integration: withPace(180) })
    expect(screen.queryByText(FASTER)).not.toBeInTheDocument()
    for (const [typed, said] of [['2', true], ['2.5', true], ['3', false], ['5', false]] as const) {
      await user.clear(field())
      expect(screen.queryByText(FASTER)).not.toBeInTheDocument()
      await user.type(field(), typed)
      await user.tab()
      expect(Boolean(screen.queryByText(FASTER)), typed).toBe(said)
    }
    cleanup()

    // No saved pace: nothing to be faster than.
    const none = await open({ integration: withPace(undefined) })
    await none.user.type(field(), '2')
    expect(screen.queryByText(FASTER)).not.toBeInTheDocument()
  })

  it('is not sent with Pause: what was typed is dropped from the save and the stored pace is kept', async () => {
    const { user, save } = await open({ integration: withPace(180) })
    await user.clear(field())
    await user.type(field(), '5')
    await user.click(radio('Microsoft', 'Pause'))
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ microsoft: { paused: true } })
  })

  it('goes with the choice: Off to Check with a pace is one group of method, paused and seconds', async () => {
    const { user, save } = await open({ integration: stored({ microsoft: { method: 'off' } }) })
    await user.click(radio('Microsoft', 'Check'))
    await user.type(field(), '4')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(savedGroups(save)).toEqual({ microsoft: { method: 'browser', paused: false, seconds_between_checks: 240 } })
  })
})

