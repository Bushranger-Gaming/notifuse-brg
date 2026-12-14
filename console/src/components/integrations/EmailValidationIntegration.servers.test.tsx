import { useRef } from 'react'
import type React from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Button, message } from 'antd'
import { EmailValidationIntegration } from './EmailValidationIntegration'
import {
  getEmailValidationStatus,
  testEmailValidationConnection,
  type EmailValidationStatusBlock
} from '../../services/api/emailValidation'
import { ApiError } from '../../services/api/errors'
import type { Integration, Workspace } from '../../services/api/types'
import type { EmailValidationServer, EmailValidationSettings } from '../../services/api/workspace'

vi.mock('../../services/api/emailValidation', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../services/api/emailValidation')>()),
  getEmailValidationStatus: vi.fn(),
  testEmailValidationConnection: vi.fn()
}))

const workspace = {
  id: 'ws1',
  name: 'Acme',
  settings: { timezone: 'Australia/Brisbane' },
  integrations: []
} as unknown as Workspace

/** The three made-up servers the tests work with: never a real one, so nobody is ever asked. */
const SERVER_A: EmailValidationServer = {
  id: 1, name: 'Main', endpoint_url: 'https://checker-a.example.test', access_client_id: 'cf-a',
  probe_ip: '203.0.113.10', enabled: true, checks_per_minute: 4
}
const SERVER_B: EmailValidationServer = {
  id: 2, endpoint_url: 'https://checker-b.example.test',
  probe_ip: '203.0.113.11', enabled: true, checks_per_minute: 4
}
const SERVER_C: EmailValidationServer = {
  id: 3, endpoint_url: 'https://checker-c.example.test',
  probe_ip: '203.0.113.12', enabled: false, checks_per_minute: 2
}

const stored = (overrides: Partial<EmailValidationSettings> = {}): Integration => ({
  id: 'int_ev_1',
  name: 'Probe',
  type: 'email_validation',
  email_validation_settings: {
    provider: 'reacher',
    endpoint_url: SERVER_A.endpoint_url,
    access_client_id: SERVER_A.access_client_id,
    enabled: true,
    pace_per_minute: 6,
    daily_cap: 0,
    unknown_retry_minutes: 60,
    typo_suggestions: false,
    disposable_check: false,
    ...overrides
  },
  credential_hints: {
    'email_validation.access_client_secret': 'wxyz',
    'email_validation.servers.2.access_client_secret': 'abcd'
  },
  created_at: '2026-08-01T10:00:00Z',
  updated_at: '2026-08-02T10:00:00Z'
})

const status = (): EmailValidationStatusBlock => ({
  configured: true,
  on: true,
  dnsbl: [],
  probes_today: 0,
  daily_capacity: 5000,
  pace_per_minute: 4,
  daily_cap: null,
  timezone: 'Australia/Brisbane',
  waiting_by_group: { gmail: 0, apple: 0, microsoft: 0, yahoo: 0, other: 0 },
  microsoft_lane: { stopped: false }
})

const statusCall = vi.mocked(getEmailValidationStatus)
const testCall = vi.mocked(testEmailValidationConnection)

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
const row = (key: string) => screen.getByTestId(`server-row-${key}`)
const fieldOf = (label: string) => screen.getByLabelText(label)

/** The form, loaded with the stored values and the first read of the people waiting. */
const open = async (options: RenderOptions) => {
  const view = renderForm(options)
  await waitFor(() => expect(screen.getByTestId('servers-card')).toBeInTheDocument())
  await waitFor(() => expect(statusCall).toHaveBeenCalled())
  return view
}

const threeServers = (): Partial<EmailValidationSettings> => ({ servers: [SERVER_A, SERVER_B, SERVER_C] })

beforeEach(() => {
  vi.clearAllMocks()
  statusCall.mockResolvedValue(status())
  testCall.mockResolvedValue({
    reachable: true, status: 'safe', test_address: 'emilyypondd@gmail.com', duration_ms: 5
  })
})

describe('the servers card: what is shown', () => {
  it('shows one row per server, in the server\'s order, with its switch, its numbers and Test and Edit', async () => {
    await open({ integration: stored(threeServers()) })

    const card = screen.getByTestId('servers-card')
    expect(within(card).getByText('Servers')).toBeInTheDocument()
    expect(card).toHaveTextContent('The people of every mail provider are split evenly over the servers that are on.')
    const keys = card.querySelectorAll('[data-testid^="server-row-"]')
    expect(Array.from(keys).map((node) => node.getAttribute('data-testid'))).toEqual([
      'server-row-s1', 'server-row-s2', 'server-row-s3'
    ])
    // A name is shown as itself; a server without one shows the host of its address.
    expect(within(row('s1')).getByText('Main')).toBeInTheDocument()
    expect(within(row('s2')).getByText('checker-b.example.test')).toBeInTheDocument()
    expect(row('s2')).toHaveTextContent('checks from 203.0.113.11')
    expect(row('s2')).toHaveTextContent('4 checks a minute')
    for (const key of ['s1', 's2', 's3']) {
      expect(within(row(key)).getByRole('switch')).toBeInTheDocument()
      expect(within(row(key)).getByRole('button', { name: 'Test' })).toBeInTheDocument()
      expect(within(row(key)).getByRole('button', { name: 'Edit' })).toBeInTheDocument()
    }
    // Two of the three are on: 4 and 4 checks a minute together.
    expect(screen.getByTestId('servers-foot')).toHaveTextContent('2 of 3 servers are on: 8 checks a minute together.')
  })

  it('says under a saved server what the checker says of it, and in the question how many wait for its second check', async () => {
    const said = (id: number, patch = {}) => ({
      id, on: true, can_ask: true, checks_today: 0, checks_per_minute: 4, noes_today: 0, waiting_for_second_check: 0, ...patch
    })
    statusCall.mockResolvedValue({
      ...status(),
      servers: [said(1), said(2, { waiting_for_second_check: 4, last_success_at: '2026-12-14T04:21:00Z' }), said(3, { on: false, can_ask: false, why_not: 'switched off' })]
    })
    const { user } = await open({ integration: stored(threeServers()) })
    await waitFor(() => expect(screen.getByTestId('server-s1-state')).toHaveTextContent('On. No answer yet.'))
    expect(screen.getByTestId('server-s2-state')).toHaveTextContent(/^Working\. Last answer Mon 14 Dec, \d\d:21\.$/)
    expect(screen.getByTestId('server-s3-state')).toHaveTextContent('Off. It gets no new people.')

    await user.click(within(row('s2')).getByRole('button', { name: 'Edit' }))
    await user.click(within(row('s2')).getByRole('button', { name: 'Remove server' }))
    expect(screen.getByTestId('remove-server-question')).toHaveTextContent(
      '4 people wait for a second check by this server: another server asks them.'
    )
  })

  it('opens the server\'s fields in its row, with Close instead of Edit, and Remove server where it is allowed', async () => {
    const { user } = await open({ integration: stored(threeServers()) })

    await user.click(within(row('s3')).getByRole('button', { name: 'Edit' }))
    const edit = within(row('s3')).getByTestId('server-s3-edit')
    for (const label of ['Name', 'Address', 'Checks from', 'Cloudflare Access client id', 'Cloudflare Access client secret', 'Checks a minute']) {
      expect(within(edit).getByLabelText(label)).toBeInTheDocument()
    }
    expect(within(edit).getByText("The server's own address on the internet. Mail providers see this one.")).toBeInTheDocument()
    expect(within(row('s3')).getByRole('button', { name: 'Close' })).toBeInTheDocument()
    expect(within(edit).getByRole('button', { name: 'Remove server' })).toBeInTheDocument()

    // Server 1 cannot be removed.
    await user.click(within(row('s1')).getByRole('button', { name: 'Edit' }))
    expect(within(row('s1')).getByTestId('server-s1-edit')).toBeInTheDocument()
    expect(within(row('s1')).queryByRole('button', { name: 'Remove server' })).not.toBeInTheDocument()
  })
})

describe('the servers card: what Save sends', () => {
  it('sends neither key when the form is opened and saved', async () => {
    const { user, save } = await open({ integration: stored(threeServers()) })
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    const settings = save.mock.calls[0][0].email_validation_settings!
    expect(settings).not.toHaveProperty('servers')
    expect(settings).not.toHaveProperty('remove_servers')
    // Server 1's fields of today neither: as this form opened with them they would put back what another owner changed.
    for (const key of ['endpoint_url', 'access_client_id', 'access_client_secret', 'mail_lane_per_minute', 'daily_cap']) {
      expect(settings).not.toHaveProperty(key)
    }
  })

  it('sends one changed field of the third server as exactly that server and that field', async () => {
    const { user, save } = await open({ integration: stored(threeServers()) })
    await user.click(within(row('s3')).getByRole('button', { name: 'Edit' }))
    await user.clear(fieldOf('Name'))
    await user.type(fieldOf('Name'), 'Gamma')
    await user.click(saveButton())

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    const settings = save.mock.calls[0][0].email_validation_settings!
    expect(settings.servers).toEqual([{ id: 3, name: 'Gamma' }])
    expect(settings).not.toHaveProperty('remove_servers')
    // Server 1 is not named: its fields of today stay out of the save.
    expect(settings).not.toHaveProperty('mail_lane_per_minute')
    expect(settings).not.toHaveProperty('access_client_id')
    expect(settings).not.toHaveProperty('access_client_secret')
  })

  it('sends server 1 through its entry only, never through the fields of today', async () => {
    const { user, save } = await open({ integration: stored(threeServers()) })
    await user.click(within(row('s1')).getByRole('button', { name: 'Edit' }))
    await user.clear(fieldOf('Name'))
    await user.type(fieldOf('Name'), 'Renamed')
    await user.click(saveButton())

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    const settings = save.mock.calls[0][0].email_validation_settings!
    expect(settings.servers).toEqual([{ id: 1, name: 'Renamed' }])
    expect(settings).not.toHaveProperty('endpoint_url')
    expect(settings).not.toHaveProperty('mail_lane_per_minute')
  })

  it('sends the secret only when it was typed', async () => {
    const { user, save } = await open({ integration: stored(threeServers()) })
    await user.click(within(row('s1')).getByRole('button', { name: 'Edit' }))
    await user.clear(fieldOf('Name'))
    await user.type(fieldOf('Name'), 'Renamed')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings!.servers).toEqual([{ id: 1, name: 'Renamed' }])
    cleanup()

    // The same change with the secret typed: it goes with the entry, and nowhere else.
    const again = await open({ integration: stored(threeServers()) })
    await again.user.click(within(row('s1')).getByRole('button', { name: 'Edit' }))
    await again.user.type(fieldOf('Cloudflare Access client secret'), 'typed-secret')
    await again.user.click(saveButton())
    await waitFor(() => expect(again.save).toHaveBeenCalledTimes(1))
    const settings = again.save.mock.calls[0][0].email_validation_settings!
    expect(settings.servers).toEqual([{ id: 1, access_client_secret: 'typed-secret' }])
    expect(settings).not.toHaveProperty('access_client_secret')
  })

  it('adds a server: an empty row with Cancel and its own words, sent without an id', async () => {
    const { user, save } = await open({ integration: stored(threeServers()) })
    await user.click(screen.getByTestId('servers-add'))

    const fresh = row('new1')
    expect(within(fresh).getByTestId('server-new1-edit')).toBeInTheDocument()
    expect(within(fresh).getByText('It starts with your next Save. New people are split over all servers that are on.')).toBeInTheDocument()
    expect(within(fresh).getByRole('button', { name: 'Cancel' })).toBeInTheDocument()
    await user.type(fieldOf('Name'), 'Fourth')
    await user.type(fieldOf('Address'), 'https://checker-d.example.test')
    await user.type(fieldOf('Checks from'), '203.0.113.13')
    await user.click(saveButton())

    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    const settings = save.mock.calls[0][0].email_validation_settings!
    expect(settings.servers).toEqual([
      { name: 'Fourth', endpoint_url: 'https://checker-d.example.test', probe_ip: '203.0.113.13' }
    ])
  })

  it('stops the save that adds a server while server 1 still does more than 4, and takes it once that is lowered', async () => {
    const { user, save } = await open({ integration: stored({ servers: [{ ...SERVER_A, checks_per_minute: 8 }] }) })
    await user.click(screen.getByTestId('servers-add'))
    await user.type(fieldOf('Address'), 'https://checker-d.example.test')
    await user.type(fieldOf('Checks from'), '203.0.113.13')
    await user.click(saveButton())

    expect(await screen.findByTestId('server-s1-checks-error')).toHaveTextContent('Enter a whole number from 1 to 4')
    expect(save).not.toHaveBeenCalled()

    await user.clear(fieldOf('Checks a minute'))
    await user.type(fieldOf('Checks a minute'), '4')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings!.servers).toEqual([
      { id: 1, checks_per_minute: 4 },
      { endpoint_url: 'https://checker-d.example.test', probe_ip: '203.0.113.13' }
    ])
  })

  it('stops a save with no server on, when the new one that was counted on is cancelled', async () => {
    const { user, save } = await open({ integration: stored({ servers: [SERVER_A] }) })
    await user.click(screen.getByTestId('servers-add'))
    await user.click(within(row('s1')).getByRole('switch'))
    expect(within(row('s1')).getByRole('switch')).not.toBeChecked()
    await user.click(within(row('new1')).getByRole('button', { name: 'Cancel' }))
    await user.click(saveButton())

    expect(await screen.findByTestId('servers-list-message')).toHaveTextContent('At least one server must stay on.')
    expect(save).not.toHaveBeenCalled()
  })

  it('keeps a new row in sight while another row is edited, and opens it again', async () => {
    const { user, save } = await open({ integration: stored(threeServers()) })
    await user.click(screen.getByTestId('servers-add'))
    await user.type(fieldOf('Address'), 'https://checker-d.example.test')
    await user.type(fieldOf('Checks from'), '203.0.113.13')

    // Another row's Edit is pressed: the new row stays where it is, with its own buttons.
    await user.click(within(row('s1')).getByRole('button', { name: 'Edit' }))
    expect(within(row('new1')).getByText('checker-d.example.test')).toBeInTheDocument()
    await user.click(within(row('new1')).getByRole('button', { name: 'Edit' }))
    expect(within(row('new1')).getByTestId('server-new1-edit')).toBeInTheDocument()

    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings!.servers).toEqual([
      { endpoint_url: 'https://checker-d.example.test', probe_ip: '203.0.113.13' }
    ])
  })

  it('removes a server from Save, keeps the row marked with Undo until then, and Undo takes it back', async () => {
    const { user, save } = await open({ integration: stored(threeServers()) })
    await user.click(within(row('s2')).getByRole('button', { name: 'Edit' }))
    await user.click(within(row('s2')).getByRole('button', { name: 'Remove server' }))

    const question = screen.getByRole('dialog')
    expect(within(question).getByText('Remove checker-b.example.test?')).toBeInTheDocument()
    expect(within(question).getByText('The other servers do its checks from now on. Nobody is skipped, and nobody is added without a check.')).toBeInTheDocument()
    expect(within(question).getByText('Its results so far stay. Its access id and secret are deleted.')).toBeInTheDocument()
    await user.click(within(question).getByRole('button', { name: 'Remove server' }))

    // Marked, not gone: the row stays, the foot counts from Save.
    expect(within(row('s2')).getByTestId('server-s2-removed')).toHaveTextContent('Removed with your next Save')
    expect(screen.getByTestId('servers-foot')).toHaveTextContent('1 of 2 servers is on: 4 checks a minute together.')
    await user.click(saveButton())
    await waitFor(() => expect(save).toHaveBeenCalledTimes(1))
    expect(save.mock.calls[0][0].email_validation_settings).toMatchObject({ remove_servers: [2] })

    // Undo before Save: nothing is sent about the servers at all.
    cleanup()
    const undone = await open({ integration: stored(threeServers()) })
    await undone.user.click(within(row('s2')).getByRole('button', { name: 'Edit' }))
    await undone.user.click(within(row('s2')).getByRole('button', { name: 'Remove server' }))
    await undone.user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Remove server' }))
    await undone.user.click(within(row('s2')).getByRole('button', { name: 'Undo' }))
    await undone.user.click(saveButton())
    await waitFor(() => expect(undone.save).toHaveBeenCalledTimes(1))
    const settings = undone.save.mock.calls[0][0].email_validation_settings!
    expect(settings).not.toHaveProperty('servers')
    expect(settings).not.toHaveProperty('remove_servers')
  })
})

describe('the servers card: what stops a save', () => {
  it('stops a changed address without its secret, with the words under the secret field', async () => {
    const { user, save } = await open({ integration: stored(threeServers()) })
    await user.click(within(row('s1')).getByRole('button', { name: 'Edit' }))
    await user.clear(fieldOf('Address'))
    await user.type(fieldOf('Address'), 'https://checker-z.example.test')
    await user.click(saveButton())

    expect(save).not.toHaveBeenCalled()
    expect(await screen.findByText('The address changed: enter the access secret again')).toBeInTheDocument()
    // Said at the field that has to be filled in, which is in focus.
    const secret = fieldOf('Cloudflare Access client secret')
    expect(secret).toHaveAttribute('aria-invalid', 'true')
    expect(secret).toHaveAccessibleDescription(/^The address changed: enter the access secret again/)
    await waitFor(() => expect(secret).toHaveFocus())
    // The edit form is open on it.
    expect(within(row('s1')).getByTestId('server-s1-edit')).toBeInTheDocument()
  })

  it('stops the last server that is on from being switched off, at once', async () => {
    const { user, save } = await open({ integration: stored({ servers: [SERVER_A] }) })
    const toggle = within(row('s1')).getByRole('switch')
    expect(toggle).toHaveAttribute('aria-checked', 'true')
    await user.click(toggle)

    expect(screen.getByTestId('servers-list-message')).toHaveTextContent(
      'At least one server must stay on. To stop all checks, switch Enabled off instead.'
    )
    expect(toggle).toHaveAttribute('aria-checked', 'true')
    // The message is no second sentence on top: it stands alone above the list.
    expect(within(row('s1')).queryByTestId('server-s1-address-error')).not.toBeInTheDocument()
    void save
  })

  it('stops 5 checks a minute with three servers, and takes it with one', async () => {
    const { user, save } = await open({ integration: stored(threeServers()) })
    await user.click(within(row('s2')).getByRole('button', { name: 'Edit' }))
    await user.clear(fieldOf('Checks a minute'))
    await user.type(fieldOf('Checks a minute'), '5')
    await user.click(saveButton())

    expect(save).not.toHaveBeenCalled()
    expect(await screen.findByText('Enter a whole number from 1 to 4')).toBeInTheDocument()
    expect(within(row('s2')).getByText('With more than one server each may do at most 4 checks a minute')).toBeInTheDocument()
    cleanup()

    const alone = await open({ integration: stored({ servers: [SERVER_A] }) })
    await alone.user.click(within(row('s1')).getByRole('button', { name: 'Edit' }))
    await alone.user.clear(fieldOf('Checks a minute'))
    await alone.user.type(fieldOf('Checks a minute'), '5')
    await alone.user.click(saveButton())
    await waitFor(() => expect(alone.save).toHaveBeenCalledTimes(1))
    expect(alone.save.mock.calls[0][0].email_validation_settings!.servers).toEqual([{ id: 1, checks_per_minute: 5 }])
  })
})

describe('the numbers of the providers over the servers', () => {
  const oneServer = (): Partial<EmailValidationSettings> => ({
    servers: [SERVER_A],
    groups: { gmail: { pace_per_minute: 4 } }
  })

  it('says "For all checks together." with one server, and the notice with the sum for each line with more', async () => {
    await open({ integration: stored(oneServer()) })
    expect(screen.getByTestId('pace-gmail')).toHaveTextContent('For all checks together.')
    expect(screen.queryByTestId('servers-notice')).not.toBeInTheDocument()
    cleanup()

    // One stored server, two rows added: three in the list, and Gmail's 4 a minute is 12 in all.
    const grown = await open({ integration: stored(oneServer()) })
    for (let i = 0; i < 2; i++) {
      await grown.user.click(screen.getByTestId('servers-add'))
      await grown.user.type(fieldOf('Address'), `https://checker-${String.fromCharCode(98 + i)}.example.test`)
      await grown.user.type(fieldOf('Checks from'), `203.0.113.2${i}`)
    }
    const notice = screen.getByTestId('servers-notice')
    expect(notice).toHaveTextContent('These numbers now count for each server')
    const lines = within(notice).getAllByTestId('servers-notice-line')
    expect(lines[0]).toHaveTextContent('Gmail: 4 a minute on each, 12 in all.')
    // One that is off asks nobody.
    await grown.user.click(within(row('s1')).getByRole('switch'))
    expect(within(notice).getAllByTestId('servers-notice-line')[0]).toHaveTextContent('Gmail: 4 a minute on each, 8 in all.')
    await grown.user.click(within(row('s1')).getByRole('switch'))
    expect(notice).toHaveTextContent('Lower them under Providers if that is too much for one server.')
    expect(screen.getByTestId('pace-gmail')).toHaveTextContent('For each checker server.')
  })

  it('says "These numbers now count for all checks together." when the list goes back to one', async () => {
    const { user } = await open({
      integration: stored({ servers: [SERVER_A, SERVER_B], groups: { gmail: { pace_per_minute: 4 } } })
    })
    expect(screen.getByTestId('pace-gmail')).toHaveTextContent('For each checker server.')
    // One of the two marked removed: from Save there is one, and the numbers count for all again.
    await user.click(within(row('s2')).getByRole('button', { name: 'Edit' }))
    await user.click(within(row('s2')).getByRole('button', { name: 'Remove server' }))
    await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Remove server' }))

    expect(screen.getByTestId('servers-notice')).toHaveTextContent('These numbers now count for all checks together.')
    expect(screen.getByTestId('pace-gmail')).toHaveTextContent('For all checks together.')
  })
})

describe('an older server', () => {
  it('answers no servers, so the fields of today stay as they are', async () => {
    const view = renderForm({ integration: stored() })
    await waitFor(() => expect(screen.getByLabelText('Endpoint URL')).toHaveValue('https://checker-a.example.test'))
    await waitFor(() => expect(statusCall).toHaveBeenCalled())
    expect(screen.queryByTestId('servers-card')).not.toBeInTheDocument()
    expect(screen.getByLabelText('Cloudflare Access client id')).toBeInTheDocument()
    expect(screen.getByLabelText('Checks a minute in all')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Test connection' })).toBeInTheDocument()
    void view
  })
})

describe('the refusals of the server', () => {
  it('stands in the row it is about, under the field its words tell, and typing clears it', async () => {
    const errorToast = vi.spyOn(message, 'error')
    const { user, save } = await open({
      integration: stored(threeServers()),
      onSave: () =>
        Promise.reject(
          new ApiError('invalid email validation settings: server 3: checks_per_minute must be between 1 and 4', 400)
        )
    })
    await user.click(within(row('s3')).getByRole('button', { name: 'Edit' }))
    await user.clear(fieldOf('Name'))
    await user.type(fieldOf('Name'), 'Gamma')
    await user.click(saveButton())

    expect(await within(row('s3')).findByText('server 3: checks_per_minute must be between 1 and 4')).toBeInTheDocument()
    expect(errorToast).not.toHaveBeenCalled()
    // The edit form opened on the field it was refused for.
    expect(within(row('s3')).getByTestId('server-s3-edit')).toBeInTheDocument()

    await user.type(fieldOf('Name'), '!')
    expect(within(row('s3')).queryByText('server 3: checks_per_minute must be between 1 and 4')).not.toBeInTheDocument()
    void save
  })

  it('stands above the list when no row can be told, with no toast beside it', async () => {
    const errorToast = vi.spyOn(message, 'error')
    const { user } = await open({
      integration: stored(threeServers()),
      onSave: () => Promise.reject(new ApiError('invalid email validation settings: there is no server 9', 400))
    })
    await user.click(saveButton())

    expect(await screen.findByText('there is no server 9')).toBeInTheDocument()
    expect(screen.getByTestId('servers-list-message')).toBeInTheDocument()
    expect(errorToast).not.toHaveBeenCalled()
  })
})

describe('the test of a row', () => {
  it('throws a result away once the address it was about is changed, also one still on its way', async () => {
    let answer: (result: Awaited<ReturnType<typeof testEmailValidationConnection>>) => void = () => {}
    testCall.mockImplementation(() => new Promise((resolve) => { answer = resolve }))
    const { user } = await open({ integration: stored(threeServers()) })
    await user.click(within(row('s3')).getByRole('button', { name: 'Edit' }))
    await user.click(within(row('s3')).getAllByRole('button', { name: /Test$/ })[0])
    await waitFor(() => expect(testCall).toHaveBeenCalledTimes(1))
    await user.type(fieldOf('Address'), '/x')
    await act(async () => answer({ reachable: true, status: 'safe', test_address: 'qa@example.test', duration_ms: 5 }))
    expect(within(row('s3')).queryByText(/Reachable/)).not.toBeInTheDocument()
  })

  it('asks for a saved server with its id, and a new one with the flag and without an id', async () => {
    const { user } = await open({ integration: stored(threeServers()) })
    await user.click(within(row('s2')).getByRole('button', { name: 'Test' }))
    await waitFor(() => expect(testCall).toHaveBeenCalledTimes(1))
    expect(testCall.mock.calls[0][0]).toEqual({
      workspace_id: 'ws1',
      integration_id: 'int_ev_1',
      server_id: 2
    })
    // The answer stands in the row it belongs to.
    expect(await within(row('s2')).findByText(/Reachable/)).toBeInTheDocument()
    cleanup()

    const fresh = await open({ integration: stored(threeServers()) })
    await fresh.user.click(screen.getByTestId('servers-add'))
    await fresh.user.type(fieldOf('Address'), 'https://checker-d.example.test')
    await fresh.user.type(fieldOf('Checks from'), '203.0.113.13')
    await act(async () => {
      await fresh.user.click(within(row('new1')).getByRole('button', { name: 'Test' }))
    })
    await waitFor(() => expect(testCall).toHaveBeenCalledTimes(2))
    expect(testCall.mock.calls[1][0]).toEqual({
      workspace_id: 'ws1',
      new_server: true,
      endpoint_url: 'https://checker-d.example.test'
    })
    expect(testCall.mock.calls[1][0]).not.toHaveProperty('server_id')
  })
})

describe('not an owner', () => {
  it('shows everything disabled, with no Add and no Remove', async () => {
    await open({ integration: stored(threeServers()), isOwner: false })

    expect(screen.queryByTestId('servers-add')).not.toBeInTheDocument()
    for (const key of ['s1', 's2', 's3']) {
      expect(within(row(key)).getByRole('switch')).toBeDisabled()
      expect(within(row(key)).getByRole('button', { name: 'Edit' })).toBeDisabled()
      expect(within(row(key)).getByRole('button', { name: 'Test' })).toBeDisabled()
    }
    expect(within(screen.getByTestId('servers-card')).getByText('Only workspace owners can change this.')).toBeInTheDocument()
  })
})
