import type React from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { message } from 'antd'
import { i18n } from '@lingui/core'
import { EmailValidationIntegration } from './EmailValidationIntegration'
import {
  testEmailValidationConnection,
  type TestEmailValidationResult
} from '../../services/api/emailValidation'
import type { Integration, Workspace } from '../../services/api/types'
import type { EmailValidationSettings } from '../../services/api/workspace'

vi.mock('../../services/api/emailValidation', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../services/api/emailValidation')>()),
  // The Providers card reads the people who wait; nobody does here (its own tests are in the providers file).
  getEmailValidationStatus: vi.fn().mockResolvedValue({ waiting_by_group: {} }),
  testEmailValidationConnection: vi.fn()
}))

// The test setup keys a message with placeholders on its template with {0}, {1}... in place of
// the values, and the catalogue is what interpolates them, so the three sentences that carry a
// value are loaded as themselves.
i18n.loadAndActivate({
  locale: 'en',
  messages: {
    'Reachable. Test address: {0} is {1}': 'Reachable. Test address: {0} is {1}',
    'Probe version: {0}': 'Probe version: {0}',
    'Test address: {0}': 'Test address: {0}'
  }
})

const ENDPOINT = 'https://validator-api.example.com'
const TEST_ADDRESS = 'qa-inbox@example.com'
const HINT_KEY = 'email_validation.access_client_secret'

const workspace = { id: 'ws1', name: 'Acme', settings: {}, integrations: [] } as unknown as Workspace

const storedSettings = (overrides: Partial<EmailValidationSettings> = {}): EmailValidationSettings => ({
  provider: 'reacher',
  endpoint_url: ENDPOINT,
  access_client_id: 'cf-client-1',
  enabled: true,
  pace_per_minute: 6,
  daily_cap: 0,
  unknown_retry_minutes: 60,
  typo_suggestions: false,
  disposable_check: false,
  ...overrides
})

// credentialHints is null for an integration whose server response carried none (no secret is
// stored); undefined would be taken for "use the default" by the parameter.
const storedIntegration = (
  overrides: Partial<EmailValidationSettings> = {},
  credentialHints: Record<string, string> | null = { [HINT_KEY]: 'wxyz' }
): Integration => ({
  id: 'int_ev_1',
  name: 'Probe',
  type: 'email_validation',
  email_validation_settings: storedSettings(overrides),
  credential_hints: credentialHints ?? undefined,
  created_at: '2026-08-01T10:00:00Z',
  updated_at: '2026-08-02T10:00:00Z'
})

const reached = (overrides: Partial<TestEmailValidationResult> = {}): TestEmailValidationResult => ({
  reachable: true,
  status: 'safe',
  reacher_version: '0.11.2',
  duration_ms: 1800,
  test_address: TEST_ADDRESS,
  ...overrides
})

const refused = (overrides: Partial<TestEmailValidationResult> = {}): TestEmailValidationResult => ({
  reachable: false,
  error_code: 'access_rejected',
  error: 'Access token rejected',
  http_status: 403,
  duration_ms: 90,
  test_address: TEST_ADDRESS,
  ...overrides
})

interface RenderOptions {
  integration?: Integration
  isOwner?: boolean
}

const renderForm = ({ integration, isOwner = true }: RenderOptions = {}) => {
  const onSave = vi.fn<(integration: Integration) => Promise<void>>().mockResolvedValue(undefined)
  const formRef: React.RefObject<{ submit: () => void } | null> = { current: null }
  const user = userEvent.setup()
  render(
    <EmailValidationIntegration
      integration={integration}
      workspace={workspace}
      onSave={onSave}
      isOwner={isOwner}
      formRef={formRef}
    />
  )
  // What the drawer's Save button does.
  const submit = async () => {
    await act(async () => {
      formRef.current?.submit()
    })
  }
  return { user, onSave, submit }
}

const field = (label: string) => screen.getByLabelText(label)
const testButton = () => screen.getByRole('button', { name: 'Test connection' })

/** The settings the one onSave call carried. */
const savedSettings = (onSave: ReturnType<typeof renderForm>['onSave']): EmailValidationSettings => {
  expect(onSave).toHaveBeenCalledTimes(1)
  const settings = onSave.mock.calls[0][0].email_validation_settings
  if (!settings) throw new Error('the saved integration carries no email_validation_settings')
  return settings
}

const typeInto = async (
  user: ReturnType<typeof userEvent.setup>,
  label: string,
  text: string
) => {
  const input = field(label)
  await user.clear(input)
  await user.type(input, text)
}

beforeEach(() => {
  vi.clearAllMocks()
})

describe('EmailValidationIntegration — a new integration', () => {
  it('starts with the defaults', async () => {
    renderForm()

    await waitFor(() => expect(field('Integration Name')).toHaveValue('Email validation'))
    expect(field('Endpoint URL')).toHaveValue('')
    expect(field('Endpoint URL')).toHaveAttribute('placeholder', 'https://validator-api.brgdesk.com')
    expect(field('Cloudflare Access client id')).toHaveValue('')
    expect(field('Cloudflare Access client secret')).toHaveValue('')
    expect(screen.getByRole('switch', { name: 'Enabled' })).toBeChecked()
    expect(field('Checks a minute in all')).toHaveDisplayValue('4')
    expect(screen.queryByLabelText('Pace per minute')).not.toBeInTheDocument()
    expect(field('Daily cap')).toHaveDisplayValue('5000')
    expect(field('Retry delay for unknown results, in minutes')).toHaveDisplayValue('30')
    expect(screen.getByRole('switch', { name: 'Typo suggestions' })).toBeChecked()
    expect(screen.getByRole('switch', { name: 'Disposable-domain check' })).toBeChecked()
  })

  it('masks the secret and says it is only needed behind Cloudflare Access', async () => {
    renderForm()

    expect(field('Cloudflare Access client secret')).toHaveAttribute('type', 'password')
    expect(
      await screen.findByText(/Leave the client id and the secret blank if the endpoint is not behind Cloudflare Access/)
    ).toBeInTheDocument()
  })

  it('explains what the integration does', async () => {
    renderForm()

    expect(await screen.findByText(/verified uploads wait and nothing is inserted unchecked/)).toBeInTheDocument()
  })

  it('saves what was typed with the defaults, and sends the secret that was typed', async () => {
    const { user, onSave, submit } = renderForm()

    await typeInto(user, 'Endpoint URL', ` ${ENDPOINT} `)
    await typeInto(user, 'Cloudflare Access client id', 'cf-client-9')
    await typeInto(user, 'Cloudflare Access client secret', 'cf-secret-9')
    await submit()

    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    const saved = onSave.mock.calls[0][0]
    expect(saved.type).toBe('email_validation')
    expect(saved.name).toBe('Email validation')
    expect(saved.email_validation_settings).toEqual({
      endpoint_url: ENDPOINT,
      access_client_id: 'cf-client-9',
      access_client_secret: 'cf-secret-9',
      enabled: true,
      pace_per_minute: 4,
      daily_cap: 5000,
      unknown_retry_minutes: 30,
      typo_suggestions: true,
      disposable_check: true
    })
  })

  it('sends the checks a minute in all only when it was changed, and the pace 4 that is no field any more', async () => {
    const { user, onSave, submit } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await typeInto(user, 'Checks a minute in all', '3')
    await submit()

    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(savedSettings(onSave)).toMatchObject({ mail_lane_per_minute: 3, pace_per_minute: 4 })
  })

  it('sends no credentials when the endpoint is not behind Cloudflare Access', async () => {
    const { user, onSave, submit } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await submit()

    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    const settings = savedSettings(onSave)
    expect(settings).not.toHaveProperty('access_client_id')
    expect(settings).not.toHaveProperty('access_client_secret')
  })

  it('saves the switches and numbers as they were changed', async () => {
    const { user, onSave, submit } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await user.click(screen.getByRole('switch', { name: 'Enabled' }))
    await user.click(screen.getByRole('switch', { name: 'Typo suggestions' }))
    await user.click(screen.getByRole('switch', { name: 'Disposable-domain check' }))
    await typeInto(user, 'Checks a minute in all', '2')
    await typeInto(user, 'Daily cap', '0')
    await typeInto(user, 'Retry delay for unknown results, in minutes', '90')
    await submit()

    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(savedSettings(onSave)).toMatchObject({
      enabled: false,
      mail_lane_per_minute: 2,
      pace_per_minute: 4,
      daily_cap: 0,
      unknown_retry_minutes: 90,
      typo_suggestions: false,
      disposable_check: false
    })
  })

  it('keeps the numbers inside the server limits', async () => {
    const { user, onSave, submit } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await typeInto(user, 'Checks a minute in all', '500')
    await typeInto(user, 'Retry delay for unknown results, in minutes', '5')
    await user.tab()
    await submit()

    // Left alone it is the default 4: nothing to send for it.
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(savedSettings(onSave)).toMatchObject({ unknown_retry_minutes: 30 })
    expect(savedSettings(onSave)).not.toHaveProperty('mail_lane_per_minute')
  })

  it('needs an endpoint and sends nothing without one', async () => {
    const { onSave, submit } = renderForm()

    await submit()

    expect(await screen.findByText('Please enter the endpoint URL')).toBeInTheDocument()
    expect(onSave).not.toHaveBeenCalled()
  })

  it('refuses an endpoint that is not an http or https URL', async () => {
    const { user, onSave, submit } = renderForm()

    await typeInto(user, 'Endpoint URL', 'ftp://validator-api.example.com')
    await submit()

    expect(
      await screen.findByText('The endpoint URL must start with http:// or https://')
    ).toBeInTheDocument()
    expect(onSave).not.toHaveBeenCalled()
  })

  it('asks for the secret that goes with a client id', async () => {
    const { user, onSave, submit } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await typeInto(user, 'Cloudflare Access client id', 'cf-client-9')
    await submit()

    expect(await screen.findByText('Enter the secret that goes with this client id')).toBeInTheDocument()
    expect(onSave).not.toHaveBeenCalled()
  })

  it('asks for the client id that goes with a secret', async () => {
    const { user, onSave, submit } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await typeInto(user, 'Cloudflare Access client secret', 'cf-secret-9')
    await submit()

    expect(await screen.findByText('Enter the client id that goes with this secret')).toBeInTheDocument()
    expect(onSave).not.toHaveBeenCalled()
  })
})

describe('EmailValidationIntegration — editing', () => {
  it('loads the stored values and shows the end of the stored secret', async () => {
    renderForm({ integration: storedIntegration() })

    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))
    expect(field('Endpoint URL')).toHaveValue(ENDPOINT)
    expect(field('Cloudflare Access client id')).toHaveValue('cf-client-1')
    expect(screen.getByRole('switch', { name: 'Enabled' })).toBeChecked()
    expect(screen.queryByLabelText('Pace per minute')).not.toBeInTheDocument()
    expect(field('Checks a minute in all')).toHaveDisplayValue('4')
    expect(field('Daily cap')).toHaveDisplayValue('0')
    expect(field('Retry delay for unknown results, in minutes')).toHaveDisplayValue('60')
    expect(screen.getByRole('switch', { name: 'Typo suggestions' })).not.toBeChecked()
    expect(screen.getByRole('switch', { name: 'Disposable-domain check' })).not.toBeChecked()

    // The server returns only the last characters of the secret, never the secret.
    const secret = field('Cloudflare Access client secret')
    expect(secret).toHaveValue('')
    expect(secret).toHaveAttribute('placeholder', '••••••••wxyz')
    expect(screen.getByText('Leave blank to keep the stored secret')).toBeInTheDocument()
  })

  it('sends enabled: false when the stored switch is on and it is switched off, and true for the way back', async () => {
    const off = renderForm({ integration: storedIntegration() })
    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))
    await off.user.click(screen.getByRole('switch', { name: 'Enabled' }))
    await off.submit()
    await waitFor(() => expect(off.onSave).toHaveBeenCalledTimes(1))
    expect(savedSettings(off.onSave)).toHaveProperty('enabled', false)
    cleanup()

    const back = renderForm({ integration: storedIntegration({ enabled: false }) })
    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))
    await back.user.click(screen.getByRole('switch', { name: 'Enabled' }))
    await back.submit()
    await waitFor(() => expect(back.onSave).toHaveBeenCalledTimes(1))
    expect(savedSettings(back.onSave)).toHaveProperty('enabled', true)
  })

  it('does not send enabled when a number is changed, whatever the stored switch is: another owner may have changed it meanwhile', async () => {
    for (const enabled of [true, false]) {
      const { user, onSave, submit } = renderForm({ integration: storedIntegration({ enabled }) })
      await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))
      await typeInto(user, 'Daily cap', '700')
      await submit()
      await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
      expect(savedSettings(onSave)).toMatchObject({ daily_cap: 700 })
      expect(savedSettings(onSave)).not.toHaveProperty('enabled')
      cleanup()
    }
  })

  it('reads a missing switch as on: shown on, and a save sends nothing for it, while switching it off sends false', async () => {
    const stored = renderForm({ integration: storedIntegration({ enabled: undefined }) })
    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))
    expect(screen.getByRole('switch', { name: 'Enabled' })).toBeChecked()
    await stored.submit()
    await waitFor(() => expect(stored.onSave).toHaveBeenCalledTimes(1))
    expect(savedSettings(stored.onSave)).not.toHaveProperty('enabled')
    cleanup()

    const off = renderForm({ integration: storedIntegration({ enabled: undefined }) })
    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))
    await off.user.click(screen.getByRole('switch', { name: 'Enabled' }))
    await off.submit()
    await waitFor(() => expect(off.onSave).toHaveBeenCalledTimes(1))
    expect(savedSettings(off.onSave)).toHaveProperty('enabled', false)
  })

  it('shows a disabled integration as disabled', async () => {
    renderForm({ integration: storedIntegration({ enabled: false }) })

    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))
    expect(screen.getByRole('switch', { name: 'Enabled' })).not.toBeChecked()
  })

  it('shows the checks a minute and the delay in force when the server stored the defaults as zero', async () => {
    renderForm({ integration: storedIntegration({ mail_lane_per_minute: 0, unknown_retry_minutes: 0 }) })

    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))
    expect(field('Checks a minute in all')).toHaveDisplayValue('4')
    expect(field('Retry delay for unknown results, in minutes')).toHaveDisplayValue('30')
  })

  it('reads the two checks as on when the server stored neither', async () => {
    renderForm({
      integration: storedIntegration({ typo_suggestions: undefined, disposable_check: undefined })
    })

    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))
    expect(screen.getByRole('switch', { name: 'Typo suggestions' })).toBeChecked()
    expect(screen.getByRole('switch', { name: 'Disposable-domain check' })).toBeChecked()
  })

  it('sends no secret when the field was left blank, and keeps what the server returned', async () => {
    const { onSave, submit } = renderForm({ integration: storedIntegration() })
    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))

    await submit()

    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    const saved = onSave.mock.calls[0][0]
    expect(saved.id).toBe('int_ev_1')
    expect(saved.name).toBe('Probe')
    expect(saved.created_at).toBe('2026-08-01T10:00:00Z')
    const settings = savedSettings(onSave)
    expect(settings).not.toHaveProperty('access_client_secret')
    expect(settings).not.toHaveProperty('encrypted_access_client_secret')
    // Opened and saved: no switch of the checker and no mail server part goes with it.
    expect(settings).not.toHaveProperty('enabled')
    expect(settings).not.toHaveProperty('microsoft_mail_server')
    expect(settings).toEqual({
      provider: 'reacher',
      endpoint_url: ENDPOINT,
      access_client_id: 'cf-client-1',
      pace_per_minute: 6,
      daily_cap: 0,
      unknown_retry_minutes: 60,
      typo_suggestions: false,
      disposable_check: false
    })
  })

  it('sends the secret when a new one was typed', async () => {
    const { user, onSave, submit } = renderForm({ integration: storedIntegration() })
    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))

    await typeInto(user, 'Cloudflare Access client secret', 'rotated-secret')
    await submit()

    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(savedSettings(onSave)).toMatchObject({
      access_client_id: 'cf-client-1',
      access_client_secret: 'rotated-secret'
    })
  })

  it('refuses a new client id with no secret, which would go out with the old token\'s secret', async () => {
    const { user, onSave, submit } = renderForm({ integration: storedIntegration() })
    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))

    await typeInto(user, 'Cloudflare Access client id', 'cf-client-2')
    await submit()

    expect(await screen.findByText('Enter the secret that goes with this client id')).toBeInTheDocument()
    expect(onSave).not.toHaveBeenCalled()
  })

  it('asks for the secret again when the endpoint address changed, before saving or testing', async () => {
    const { user, onSave, submit } = renderForm({ integration: storedIntegration() })
    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))

    await typeInto(user, 'Endpoint URL', 'https://validator-api.other.example.com')
    await submit()

    expect(await screen.findByText('The address changed: enter the access secret again')).toBeInTheDocument()
    expect(onSave).not.toHaveBeenCalled()
    // Test connection is held back by the same rule: no request may leave with the stored secret.
    await user.click(testButton())
    expect(testEmailValidationConnection).not.toHaveBeenCalled()

    // Typing the secret clears the way: the save goes through with it.
    await typeInto(user, 'Cloudflare Access client secret', 'the-secret-again')
    await submit()
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    expect(savedSettings(onSave)).toMatchObject({
      endpoint_url: 'https://validator-api.other.example.com',
      access_client_secret: 'the-secret-again'
    })
  })

  it('keeps the stored secret for an endpoint whose path alone changed', async () => {
    const { user, onSave, submit } = renderForm({ integration: storedIntegration() })
    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))

    await typeInto(user, 'Endpoint URL', `${ENDPOINT}/probe`)
    await submit()

    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    const settings = savedSettings(onSave)
    expect(settings.endpoint_url).toBe(`${ENDPOINT}/probe`)
    expect(settings).not.toHaveProperty('access_client_secret')
  })

  it('lets both be cleared, which moves the probe off Cloudflare Access', async () => {
    const { user, onSave, submit } = renderForm({ integration: storedIntegration() })
    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))

    await user.clear(field('Cloudflare Access client id'))
    await submit()

    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
    const settings = savedSettings(onSave)
    expect(settings).not.toHaveProperty('access_client_id')
    expect(settings).not.toHaveProperty('access_client_secret')
  })

  it('does not promise a stored secret when the integration has no client id', async () => {
    renderForm({
      integration: storedIntegration({ access_client_id: undefined }, null)
    })

    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))
    expect(screen.queryByText('Leave blank to keep the stored secret')).not.toBeInTheDocument()
    expect(field('Cloudflare Access client secret')).not.toHaveAttribute('placeholder')
  })

  it('does not save when a member submits', async () => {
    const errorToast = vi.spyOn(message, 'error')
    const { onSave, submit } = renderForm({ integration: storedIntegration(), isOwner: false })
    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))

    await submit()

    await waitFor(() =>
      expect(errorToast).toHaveBeenCalledWith('Only workspace owners can modify integrations')
    )
    expect(onSave).not.toHaveBeenCalled()
  })
})

describe('EmailValidationIntegration — Test connection', () => {
  it('tests what was typed in a new integration and shows the verdict, the address and the version', async () => {
    vi.mocked(testEmailValidationConnection).mockResolvedValue(reached())
    const { user } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await typeInto(user, 'Cloudflare Access client id', 'cf-client-9')
    await typeInto(user, 'Cloudflare Access client secret', 'cf-secret-9')
    await user.click(testButton())

    expect(await screen.findByText(`Reachable. Test address: ${TEST_ADDRESS} is safe`)).toBeInTheDocument()
    expect(screen.getByText('Probe version: 0.11.2')).toBeInTheDocument()
    // No integration yet, so nothing for the server to fall back to.
    expect(testEmailValidationConnection).toHaveBeenCalledTimes(1)
    expect(vi.mocked(testEmailValidationConnection).mock.calls[0][0]).toStrictEqual({
      workspace_id: 'ws1',
      endpoint_url: ENDPOINT,
      access_client_id: 'cf-client-9',
      access_client_secret: 'cf-secret-9'
    })
  })

  it('names the verdict in words when the address is not safe', async () => {
    vi.mocked(testEmailValidationConnection).mockResolvedValue(
      reached({ status: 'unknown', reacher_version: undefined })
    )
    const { user } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await user.click(testButton())

    expect(await screen.findByText(`Reachable. Test address: ${TEST_ADDRESS} is unknown`)).toBeInTheDocument()
    expect(screen.queryByText(/Probe version/)).not.toBeInTheDocument()
  })

  it('tests a saved integration by id and sends no secret when none was typed', async () => {
    vi.mocked(testEmailValidationConnection).mockResolvedValue(reached())
    const { user } = renderForm({ integration: storedIntegration() })
    await waitFor(() => expect(field('Endpoint URL')).toHaveValue(ENDPOINT))

    await user.click(testButton())

    await screen.findByText(`Reachable. Test address: ${TEST_ADDRESS} is safe`)
    expect(vi.mocked(testEmailValidationConnection).mock.calls[0][0]).toStrictEqual({
      workspace_id: 'ws1',
      integration_id: 'int_ev_1',
      endpoint_url: ENDPOINT,
      access_client_id: 'cf-client-1'
    })
  })

  it('sends a secret typed over a saved integration', async () => {
    vi.mocked(testEmailValidationConnection).mockResolvedValue(reached())
    const { user } = renderForm({ integration: storedIntegration() })
    await waitFor(() => expect(field('Endpoint URL')).toHaveValue(ENDPOINT))

    await typeInto(user, 'Cloudflare Access client secret', 'rotated-secret')
    await user.click(testButton())

    await screen.findByText(`Reachable. Test address: ${TEST_ADDRESS} is safe`)
    expect(vi.mocked(testEmailValidationConnection).mock.calls[0][0]).toMatchObject({
      integration_id: 'int_ev_1',
      access_client_secret: 'rotated-secret'
    })
  })

  it('says the token was rejected, in the server\'s words, and still shows the test address', async () => {
    vi.mocked(testEmailValidationConnection).mockResolvedValue(refused())
    const { user } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await user.click(testButton())

    expect(await screen.findByText('Access token rejected')).toBeInTheDocument()
    expect(screen.getByText(`Test address: ${TEST_ADDRESS}`)).toBeInTheDocument()
    expect(screen.queryByText(/Reachable/)).not.toBeInTheDocument()
  })

  it('shows the server\'s words when the endpoint cannot be reached', async () => {
    vi.mocked(testEmailValidationConnection).mockResolvedValue(
      refused({ error_code: 'unreachable', error: 'The endpoint did not answer in time', http_status: undefined })
    )
    const { user } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await user.click(testButton())

    expect(await screen.findByText('The endpoint did not answer in time')).toBeInTheDocument()
  })

  it('says something when a refusal carries no words', async () => {
    vi.mocked(testEmailValidationConnection).mockResolvedValue(refused({ error: undefined }))
    const { user } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await user.click(testButton())

    expect(await screen.findByText('The connection test failed')).toBeInTheDocument()
  })

  it('shows the error when the request itself fails', async () => {
    vi.mocked(testEmailValidationConnection).mockRejectedValue(new Error('Failed to fetch'))
    const { user } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await user.click(testButton())

    expect(await screen.findByText('Failed to fetch')).toBeInTheDocument()
    // The button is usable again for another try.
    expect(testButton()).toBeEnabled()
  })

  it('shows a loading state that says a probe can take up to 90 seconds, then clears it', async () => {
    let finish: (result: TestEmailValidationResult) => void = () => {}
    vi.mocked(testEmailValidationConnection).mockReturnValue(
      new Promise<TestEmailValidationResult>((resolve) => {
        finish = resolve
      })
    )
    const { user } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await user.click(testButton())

    const running = await screen.findByRole('button', { name: /90 seconds/ })
    expect(running).toHaveClass('ant-btn-loading')
    // A second click while a probe is running must not start a second probe. fireEvent, because
    // the button is pointer-events: none while it loads and a user-event click would refuse it.
    fireEvent.click(running)
    expect(testEmailValidationConnection).toHaveBeenCalledTimes(1)

    await act(async () => {
      finish(reached())
    })

    expect(await screen.findByText(`Reachable. Test address: ${TEST_ADDRESS} is safe`)).toBeInTheDocument()
    expect(testButton()).not.toHaveClass('ant-btn-loading')
    expect(screen.queryByRole('button', { name: /90 seconds/ })).not.toBeInTheDocument()
  })

  it('does not call the server for a new integration with no endpoint', async () => {
    const { user } = renderForm()

    await user.click(testButton())

    expect(await screen.findByText('Please enter the endpoint URL')).toBeInTheDocument()
    expect(testEmailValidationConnection).not.toHaveBeenCalled()
  })

  it('does not call the server for a new client id with no secret to go with it', async () => {
    const { user } = renderForm({ integration: storedIntegration() })
    await waitFor(() => expect(field('Endpoint URL')).toHaveValue(ENDPOINT))

    await typeInto(user, 'Cloudflare Access client id', 'cf-client-2')
    await user.click(testButton())

    expect(await screen.findByText('Enter the secret that goes with this client id')).toBeInTheDocument()
    expect(testEmailValidationConnection).not.toHaveBeenCalled()
  })

  it('drops an answer once the endpoint or the token it was about is changed', async () => {
    vi.mocked(testEmailValidationConnection).mockResolvedValue(reached())
    const { user } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await user.click(testButton())
    await screen.findByText(`Reachable. Test address: ${TEST_ADDRESS} is safe`)

    await user.type(field('Endpoint URL'), '/v2')

    expect(screen.queryByText(/Reachable/)).not.toBeInTheDocument()
  })

  it('keeps an answer when a setting that is not part of the test is changed', async () => {
    vi.mocked(testEmailValidationConnection).mockResolvedValue(reached())
    const { user } = renderForm()

    await typeInto(user, 'Endpoint URL', ENDPOINT)
    await user.click(testButton())
    await screen.findByText(`Reachable. Test address: ${TEST_ADDRESS} is safe`)

    await user.click(screen.getByRole('switch', { name: 'Typo suggestions' }))

    expect(screen.getByText(`Reachable. Test address: ${TEST_ADDRESS} is safe`)).toBeInTheDocument()
  })

  it('is offered to an owner only', async () => {
    renderForm({ integration: storedIntegration(), isOwner: false })
    await waitFor(() => expect(field('Integration Name')).toHaveValue('Probe'))

    expect(screen.queryByRole('button', { name: 'Test connection' })).not.toBeInTheDocument()
    // The form is read-only for a member as well.
    expect(field('Endpoint URL')).toBeDisabled()
    expect(field('Cloudflare Access client secret')).toBeDisabled()
    expect(screen.getByRole('switch', { name: 'Enabled' })).toBeDisabled()
  })
})
