import { describe, it, expect, vi, beforeEach } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App, message } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Integrations } from './Integrations'
import { workspaceService } from '../../services/api/workspace'
import { emailService } from '../../services/api/email'
import { ApiError } from '../../services/api/errors'
import type { EmailProvider, Integration, Workspace } from '../../services/api/types'

i18n.loadAndActivate({ locale: 'en', messages: {} })

vi.mock('../../services/api/list', () => ({
  listsApi: { list: vi.fn().mockResolvedValue({ lists: [] }) }
}))
vi.mock('./useSESDiscovery', () => ({
  useSESDiscovery: () => ({
    tenantOptions: [],
    configurationSetOptions: [],
    denied: false,
    loading: false
  })
}))
vi.mock('../../services/api/webhook_registration', () => ({
  getWebhookStatus: vi.fn().mockResolvedValue({ status: { endpoints: [] } }),
  registerWebhook: vi.fn(),
  WebhookRegistrationStatus: {}
}))
vi.mock('../../services/api/senderDomains', () => ({
  senderDomainService: { list: vi.fn().mockResolvedValue({ sender_domains: [] }), update: vi.fn() }
}))
// The test email goes through emailService; no mail service API is ever called from here.
vi.mock('../../services/api/email', () => ({
  emailService: { testProvider: vi.fn() }
}))
vi.mock('../../services/api/workspace', () => ({
  workspaceService: {
    integrationHealth: vi.fn(async () => {
      const { ApiError } = await import('../../services/api/errors')
      throw new ApiError('Not found', 404)
    }),
    get: vi.fn(),
    createIntegration: vi.fn(),
    updateIntegration: vi.fn(),
    deleteIntegration: vi.fn(),
    clearDestinationSlowdown: vi.fn(),
    getSendingRules: vi.fn(),
    update: vi.fn()
  }
}))

const SENDER = { id: 'sender_1', email: 'hello@example.com', name: 'Acme', is_default: true }

// An SMTP integration that can be saved as it stands: host, port and a sender are all it asks for.
const smtpIntegration = (
  id: string,
  name: string,
  provider: Partial<EmailProvider> = {},
  patch: Partial<Integration> = {}
): Integration =>
  ({
    id,
    name,
    type: 'email',
    email_provider: {
      kind: 'smtp',
      smtp: { host: 'smtp.example.com', port: 587, use_tls: true, auth_type: 'basic' },
      senders: [SENDER],
      rate_limit_per_minute: 25,
      ...provider
    },
    created_at: '2026-08-01T10:00:00Z',
    updated_at: '2026-08-01T10:00:00Z',
    ...patch
  }) as unknown as Integration

const sendgridIntegration = (): Integration =>
  ({
    id: 'int_sg',
    name: 'Sendgrid one',
    type: 'email',
    email_provider: {
      kind: 'sendgrid',
      sendgrid: {},
      senders: [SENDER],
      rate_limit_per_minute: 25
    },
    created_at: '2026-08-01T10:00:00Z',
    updated_at: '2026-08-01T10:00:00Z'
  }) as unknown as Integration

const makeWorkspace = (integrations: Integration[]) =>
  ({
    id: 'ws1',
    name: 'Acme',
    settings: { integrations: [] },
    integrations
  }) as unknown as Workspace

const renderIntegrations = (integrations: Integration[], isOwner = true) => {
  let rerender: (ui: React.ReactElement) => void = () => {}
  const tree = (workspace: Workspace) => (
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <I18nProvider i18n={i18n}>
        <App>
          <Integrations
            workspace={workspace}
            onSave={onSave}
            loading={false}
            isOwner={isOwner}
            members={[]}
          />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
  const onSave = vi.fn(async (workspace: Workspace) => rerender(tree(workspace)))
  const utils = render(tree(makeWorkspace(integrations)))
  rerender = utils.rerender
  // Somebody else changes the workspace while the form is open.
  const changeWorkspace = (changed: Integration[]) =>
    act(() => rerender(tree(makeWorkspace(changed))))
  return { ...utils, onSave, changeWorkspace }
}

type User = ReturnType<typeof userEvent.setup>

const openEdit = async (integrations: Integration[], name: string, isOwner = true) => {
  const user = userEvent.setup()
  const utils = renderIntegrations(integrations, isOwner)
  // A member reads in the same drawer, through the details button.
  await user.click(
    await screen.findByRole('button', { name: isOwner ? `Edit ${name}` : `Details of ${name}` })
  )
  await screen.findByText('Throttle settings')
  return { user, ...utils }
}

const formItem = (label: string) =>
  screen.getByText(label, { selector: 'label' }).closest('.ant-form-item') as HTMLElement
const queryFormItem = (label: string) =>
  screen.queryByText(label, { selector: 'label' })?.closest('.ant-form-item') ?? null
const MAIL_SERVICE = 'Mail service'
const TRACKING = 'Links and opens tracked by the mail service'

// What a select shows right now.
const shown = (label: string) =>
  formItem(label).querySelector('.ant-select-content')?.textContent

// The option of the dropdown that is open. Its title is also on the shown value of a select, so
// the title alone would find that one.
const optionOf = async (option: string): Promise<HTMLElement> =>
  waitFor(() => {
    const found = Array.from(document.querySelectorAll('.ant-select-item-option')).find(
      (item) => item.getAttribute('title') === option
    )
    if (!found) throw new Error(`no option ${option}`)
    return found as HTMLElement
  })

const choose = async (user: User, label: string, option: string) => {
  await user.click(within(formItem(label)).getByRole('combobox'))
  await user.click(await optionOf(option))
}

const footerButton = (name: string) =>
  within(document.querySelector('.ant-drawer-footer') as HTMLElement).getByRole('button', { name })

const save = async (user: User) => user.click(footerButton('Save'))

const updatedProvider = async (): Promise<EmailProvider> => {
  await waitFor(() => expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1))
  return vi.mocked(workspaceService.updateIntegration).mock.calls[0][0].provider as EmailProvider
}

// The test setup gives every dialog's title the same id, so the title can be found twice.
const QUESTION = 'Change the mail service?'
const question = async (): Promise<HTMLElement> => {
  const [title] = await screen.findAllByText(QUESTION)
  return title.closest('.ant-modal-confirm') as HTMLElement
}
// An update that answers when the test says so.
const holdUpdate = () => {
  const held: { finish: (value: { status: string }) => void; fail: (error: Error) => void } = {
    finish: () => {},
    fail: () => {}
  }
  vi.mocked(workspaceService.updateIntegration).mockReturnValue(
    new Promise<{ status: string }>((resolve, reject) => {
      held.finish = resolve
      held.fail = reject
    }) as unknown as ReturnType<typeof workspaceService.updateIntegration>
  )
  return held
}

const dialogs = () => Array.from(document.querySelectorAll('.ant-modal-confirm'))
const questionGone = () => waitFor(() => expect(screen.queryAllByText(QUESTION)).toHaveLength(0))

// The component reports through antd's static `message`, which renders outside this tree.
let showError: ReturnType<typeof vi.spyOn>

beforeEach(() => {
  vi.clearAllMocks()
  showError = vi.spyOn(message, 'error').mockImplementation(() => vi.fn() as never)
  vi.mocked(workspaceService.get).mockResolvedValue({
    workspace: makeWorkspace([])
  } as unknown as Awaited<ReturnType<typeof workspaceService.get>>)
  vi.mocked(workspaceService.updateIntegration).mockResolvedValue({ status: 'success' })
  vi.mocked(workspaceService.createIntegration).mockResolvedValue({ integration_id: 'new' })
  vi.mocked(workspaceService.getSendingRules).mockRejectedValue(new Error('not needed'))
})

describe('Mail service: the two fields', () => {
  it('asks for the mail service below EHLO Hostname, with its help text and four choices', async () => {
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    const labels = Array.from(document.querySelectorAll('.ant-drawer-body label')).map(
      (label) => label.textContent
    )
    expect(labels.indexOf(MAIL_SERVICE)).toBe(labels.indexOf('EHLO Hostname') + 1)
    expect(
      within(formItem(MAIL_SERVICE)).getByText(
        'The company or server that delivers the emails of this integration.'
      )
    ).toBeInTheDocument()
    expect(shown(MAIL_SERVICE)).toBe('None')

    await user.click(within(formItem(MAIL_SERVICE)).getByRole('combobox'))
    for (const option of ['None', 'UniOne', 'Maileroo', 'Postal']) {
      expect(await optionOf(option)).toBeInTheDocument()
    }
  })

  it('does not ask for it on another kind of provider', async () => {
    await openEdit([sendgridIntegration()], 'Sendgrid one')

    expect(queryFormItem(MAIL_SERVICE)).toBeNull()
    expect(queryFormItem(TRACKING)).toBeNull()
  })

  it('shows the stored mail service and tracking', async () => {
    await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'maileroo', provider_tracking: 'off' })],
      'Relay'
    )

    expect(shown(MAIL_SERVICE)).toBe('Maileroo')
    expect(shown(TRACKING)).toBe('Off')
  })

  it.each([
    ['None', undefined],
    ['Postal', 'postal']
  ])('has no tracking field with %s', async (_name, platform) => {
    await openEdit([smtpIntegration('int_a', 'Relay', { platform })], 'Relay')

    expect(queryFormItem(TRACKING)).toBeNull()
  })

  it('has the tracking field with UniOne and Maileroo, and the sentence about support only with UniOne', async () => {
    const sentence = "This only works after UniOne's support has allowed it for our account."
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    await choose(user, MAIL_SERVICE, 'UniOne')
    expect(shown(TRACKING)).toBe('As set in its account')
    // Always there, not only once "Off" is chosen.
    expect(within(formItem(TRACKING)).getByText(sentence)).toBeInTheDocument()

    await choose(user, MAIL_SERVICE, 'Maileroo')
    expect(shown(TRACKING)).toBe('As set in its account')
    expect(screen.queryByText(sentence)).not.toBeInTheDocument()

    await choose(user, MAIL_SERVICE, 'Postal')
    expect(queryFormItem(TRACKING)).toBeNull()
  })

  it('keeps a stored word the form does not know visible, and saves it unchanged', async () => {
    const { user } = await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'sendpulse' })],
      'Relay'
    )

    expect(shown(MAIL_SERVICE)).toBe('sendpulse')
    expect(queryFormItem(TRACKING)).toBeNull()
    await save(user)

    // Nothing about the mail service changed, so the request names neither field and the server
    // keeps the word it does not know.
    const provider = await updatedProvider()
    expect(provider).not.toHaveProperty('platform')
    expect(provider).not.toHaveProperty('provider_tracking')
    // Nothing changed, so nothing is asked.
    expect(screen.queryAllByText(QUESTION)).toHaveLength(0)
  })

  it('disables both fields for somebody who is not an owner', async () => {
    await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'unione', provider_tracking: 'off' })],
      'Relay',
      false
    )

    expect(within(formItem(MAIL_SERVICE)).getByRole('combobox')).toBeDisabled()
    expect(within(formItem(TRACKING)).getByRole('combobox')).toBeDisabled()
  })

  it('does not show the values of the integration opened before', async () => {
    const user = userEvent.setup()
    renderIntegrations([
      smtpIntegration('int_a', 'First', { platform: 'unione', provider_tracking: 'off' }),
      smtpIntegration('int_b', 'Second')
    ])

    await user.click(await screen.findByRole('button', { name: 'Edit First' }))
    await screen.findByText('Throttle settings')
    expect(shown(MAIL_SERVICE)).toBe('UniOne')
    await user.click(footerButton('Cancel'))
    await waitFor(() => expect(screen.queryByText('Throttle settings')).not.toBeInTheDocument())

    await user.click(screen.getByRole('button', { name: 'Edit Second' }))
    await screen.findByText('Throttle settings')
    expect(shown(MAIL_SERVICE)).toBe('None')
    expect(queryFormItem(TRACKING)).toBeNull()
  })
})

describe('Mail service: what is saved', () => {
  it('sends the tracking alone when only the tracking changed', async () => {
    const { user } = await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'unione' }, { enabled: false })],
      'Relay'
    )

    await choose(user, TRACKING, 'Off')
    await save(user)

    expect(vi.mocked(workspaceService.updateIntegration).mock.calls[0][0]).toEqual({
      workspace_id: 'ws1',
      integration_id: 'int_a',
      name: 'Relay',
      provider: {
        kind: 'smtp',
        smtp: { host: 'smtp.example.com', port: 587, use_tls: true, auth_type: 'basic' },
        senders: [SENDER],
        rate_limit_per_minute: 25,
        provider_tracking: 'off'
      }
    })
    expect(vi.mocked(workspaceService.updateIntegration).mock.calls[0][0].provider).not.toHaveProperty(
      'platform'
    )
  })

  it('sends neither field when the mail service and the tracking are as they were', async () => {
    const { user } = await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'unione', provider_tracking: 'off' })],
      'Relay'
    )

    await user.type(within(formItem('SMTP Host')).getByRole('textbox'), '.eu')
    await save(user)

    const provider = await updatedProvider()
    expect(provider).not.toHaveProperty('platform')
    expect(provider).not.toHaveProperty('provider_tracking')
  })

  it('sends neither field for a form opened with no mail service, a missing tracking included', async () => {
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    await save(user)

    const provider = await updatedProvider()
    expect(provider).not.toHaveProperty('platform')
    expect(provider).not.toHaveProperty('provider_tracking')
  })

  it('sends neither field when "" is stored for the tracking and nothing changed', async () => {
    const { user } = await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'maileroo', provider_tracking: '' })],
      'Relay'
    )

    await save(user)

    const provider = await updatedProvider()
    expect(provider).not.toHaveProperty('platform')
    expect(provider).not.toHaveProperty('provider_tracking')
  })

  it('sends neither field for another kind of provider', async () => {
    const { user } = await openEdit([sendgridIntegration()], 'Sendgrid one')

    await save(user)

    const provider = await updatedProvider()
    expect(provider).not.toHaveProperty('platform')
    expect(provider).not.toHaveProperty('provider_tracking')
  })

  it('sends nothing of the mail service when a form opened with None is saved after somebody set UniOne', async () => {
    const { user, changeWorkspace } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    // Meanwhile somebody else sets UniOne with the tracking off.
    changeWorkspace([
      smtpIntegration('int_a', 'Relay', { platform: 'unione', provider_tracking: 'off' })
    ])
    const name = within(formItem('Integration Name')).getByRole('textbox')
    await user.clear(name)
    await user.type(name, 'Renamed')
    await save(user)

    const provider = await updatedProvider()
    expect(vi.mocked(workspaceService.updateIntegration).mock.calls[0][0].name).toBe('Renamed')
    expect(provider).not.toHaveProperty('platform')
    expect(provider).not.toHaveProperty('provider_tracking')
    // The form did not change the mail service, so nothing is asked about it.
    expect(dialogs()).toHaveLength(0)
  })

  it('asks from the mail service the form was opened with, not the one it is by then', async () => {
    const { user, changeWorkspace } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    changeWorkspace([smtpIntegration('int_a', 'Relay', { platform: 'unione' })])
    await choose(user, MAIL_SERVICE, 'UniOne')
    await save(user)

    // UniOne was chosen, and None is what the form showed: it is a change for the person.
    const dialog = within(await question())
    expect(
      dialog.getByText('The mail service of Relay changes from None to UniOne.')
    ).toBeInTheDocument()
  })

  it('edits a stored word the form does not know again, with the name alone', async () => {
    const { user } = await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'sendpulse', provider_tracking: 'whatever' })],
      'Relay'
    )

    const name = within(formItem('Integration Name')).getByRole('textbox')
    await user.clear(name)
    await user.type(name, 'Renamed')
    await save(user)

    const provider = await updatedProvider()
    expect(provider).not.toHaveProperty('platform')
    expect(provider).not.toHaveProperty('provider_tracking')
    expect(dialogs()).toHaveLength(0)
  })

  it('sends the tracking "" alone when "As set in its account" is chosen over "Off"', async () => {
    const { user } = await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'unione', provider_tracking: 'off' })],
      'Relay'
    )

    await choose(user, TRACKING, 'As set in its account')
    await save(user)

    const provider = await updatedProvider()
    expect(provider).not.toHaveProperty('platform')
    expect(provider).toHaveProperty('provider_tracking', '')
  })

  it.each([
    ['None', 'UniOne', 'platform', ''],
    ['UniOne', 'Postal', 'platform', 'unione']
  ])(
    'sends nothing when %s is changed to %s and back',
    async (first, other, _field, stored) => {
      const { user } = await openEdit(
        [smtpIntegration('int_a', 'Relay', stored ? { platform: stored } : {})],
        'Relay'
      )

      await choose(user, MAIL_SERVICE, other)
      await choose(user, MAIL_SERVICE, first)
      await save(user)

      const provider = await updatedProvider()
      expect(provider).not.toHaveProperty('platform')
      expect(provider).not.toHaveProperty('provider_tracking')
      expect(dialogs()).toHaveLength(0)
    }
  )

  it('counts UniOne with "Off", then Maileroo, then UniOne again as a change of the tracking', async () => {
    const { user } = await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'unione', provider_tracking: 'off' })],
      'Relay'
    )

    await choose(user, MAIL_SERVICE, 'Maileroo')
    await choose(user, MAIL_SERVICE, 'UniOne')
    // The tracking started over on the way.
    expect(shown(TRACKING)).toBe('As set in its account')
    await save(user)

    const provider = await updatedProvider()
    expect(provider).not.toHaveProperty('platform')
    expect(provider).toHaveProperty('provider_tracking', '')
    // The mail service is the one it was, so nothing is asked.
    expect(dialogs()).toHaveLength(0)
  })

  it.each([
    ['None', 'platform', ''],
    ['Postal', 'platform', 'postal']
  ])('sends tracking "" with %s, whatever was chosen before', async (option, _field, word) => {
    const { user } = await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'unione', provider_tracking: 'off' })],
      'Relay'
    )

    await choose(user, MAIL_SERVICE, option)
    await save(user)
    await user.click(await within(await question()).findByRole('button', { name: 'Change and save' }))

    const provider = await updatedProvider()
    expect(provider.platform).toBe(word)
    expect(provider.provider_tracking).toBe('')
  })

  it('does not carry "Off" over from UniOne to Maileroo: the field shows what is saved', async () => {
    const { user } = await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'unione', provider_tracking: 'off' })],
      'Relay'
    )
    expect(shown(TRACKING)).toBe('Off')

    await choose(user, MAIL_SERVICE, 'Maileroo')
    expect(shown(TRACKING)).toBe('As set in its account')
    await save(user)
    await user.click(await within(await question()).findByRole('button', { name: 'Change and save' }))

    const provider = await updatedProvider()
    expect(provider.platform).toBe('maileroo')
    expect(provider.provider_tracking).toBe('')
  })

  it('sends both fields when a new SMTP integration is added, and shows them in the form', async () => {
    const user = userEvent.setup()
    renderIntegrations([])
    await user.click((await screen.findAllByText('SMTP'))[0])
    await screen.findByText('Throttle settings')

    expect(shown(MAIL_SERVICE)).toBe('None')
    await user.type(screen.getByLabelText('SMTP Host'), 'smtp.unione.example')
    await user.type(screen.getByLabelText('SMTP Port'), '587')
    await user.click(screen.getByRole('button', { name: 'Add Sender' }))
    await user.type(await screen.findByPlaceholderText('sender@example.com'), 'hello@example.com')
    await user.type(screen.getByPlaceholderText('Sender Name'), 'Acme')
    const modal = screen.getByPlaceholderText('Sender Name').closest('.ant-modal') as HTMLElement
    await user.click(within(modal).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(screen.getByText('hello@example.com')).toBeInTheDocument())

    await choose(user, MAIL_SERVICE, 'UniOne')
    await choose(user, TRACKING, 'Off')
    await save(user)

    await waitFor(() => expect(workspaceService.createIntegration).toHaveBeenCalledTimes(1))
    const request = vi.mocked(workspaceService.createIntegration).mock.calls[0][0]
    expect(request.provider).toMatchObject({
      kind: 'smtp',
      platform: 'unione',
      provider_tracking: 'off'
    })
    // A new integration is not asked about.
    expect(screen.queryAllByText(QUESTION)).toHaveLength(0)
  })

  it('sends both fields as "" for a new integration that has no mail service', async () => {
    const user = userEvent.setup()
    renderIntegrations([])
    await user.click((await screen.findAllByText('SMTP'))[0])
    await screen.findByText('Throttle settings')
    await user.type(screen.getByLabelText('SMTP Host'), 'smtp.example.com')
    await user.type(screen.getByLabelText('SMTP Port'), '587')
    await user.click(screen.getByRole('button', { name: 'Add Sender' }))
    await user.type(await screen.findByPlaceholderText('sender@example.com'), 'hello@example.com')
    await user.type(screen.getByPlaceholderText('Sender Name'), 'Acme')
    const modal = screen.getByPlaceholderText('Sender Name').closest('.ant-modal') as HTMLElement
    await user.click(within(modal).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(screen.getByText('hello@example.com')).toBeInTheDocument())
    await save(user)

    await waitFor(() => expect(workspaceService.createIntegration).toHaveBeenCalledTimes(1))
    const { provider } = vi.mocked(workspaceService.createIntegration).mock.calls[0][0]
    expect(provider).toHaveProperty('platform', '')
    expect(provider).toHaveProperty('provider_tracking', '')
  })

  it('builds the provider of "Test Integration" from the same form', async () => {
    vi.mocked(emailService.testProvider).mockResolvedValue({ success: true })
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    await choose(user, MAIL_SERVICE, 'Maileroo')
    await choose(user, TRACKING, 'Off')
    await user.click(footerButton('Test Integration'))
    const modal = (await screen.findByText('Send Test Email', { exact: false })).closest(
      '.ant-modal'
    ) as HTMLElement
    await user.type(within(modal).getByRole('textbox'), 'me@example.com')
    await user.click(within(modal).getByRole('button', { name: /send test/i }))

    await waitFor(() => expect(emailService.testProvider).toHaveBeenCalledTimes(1))
    const sent = vi.mocked(emailService.testProvider).mock.calls[0][1]
    expect(sent).toMatchObject({ kind: 'smtp', platform: 'maileroo', provider_tracking: 'off' })
    expect(workspaceService.updateIntegration).not.toHaveBeenCalled()
  })

  it('sends both fields with "Test Integration" even when they are as they were', async () => {
    vi.mocked(emailService.testProvider).mockResolvedValue({ success: true })
    const { user } = await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'unione', provider_tracking: 'off' })],
      'Relay'
    )

    await user.click(footerButton('Test Integration'))
    const modal = (await screen.findByText('Send Test Email', { exact: false })).closest(
      '.ant-modal'
    ) as HTMLElement
    await user.type(within(modal).getByRole('textbox'), 'me@example.com')
    await user.click(within(modal).getByRole('button', { name: /send test/i }))

    await waitFor(() => expect(emailService.testProvider).toHaveBeenCalledTimes(1))
    expect(vi.mocked(emailService.testProvider).mock.calls[0][1]).toMatchObject({
      platform: 'unione',
      provider_tracking: 'off'
    })
  })
})

describe('Mail service: the answer of the server', () => {
  it('shows the sentence of the server when an update is refused', async () => {
    vi.mocked(workspaceService.updateIntegration).mockRejectedValue(
      new ApiError('provider_tracking "off" needs the platform unione or maileroo', 400)
    )
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    await user.type(within(formItem('SMTP Host')).getByRole('textbox'), '.eu')
    await save(user)

    await waitFor(() =>
      expect(showError).toHaveBeenCalledWith(
        'provider_tracking "off" needs the platform unione or maileroo'
      )
    )
    expect(showError).toHaveBeenCalledTimes(1)
    // The form stays open with what was typed.
    expect(within(formItem('SMTP Host')).getByRole('textbox')).toHaveValue('smtp.example.com.eu')
  })

  it('shows the sentence of the server without "invalid provider configuration: " when creating', async () => {
    vi.mocked(workspaceService.createIntegration).mockRejectedValue(
      new ApiError('invalid provider configuration: smtp: host is not allowed', 400)
    )
    const user = userEvent.setup()
    renderIntegrations([])
    await user.click((await screen.findAllByText('SMTP'))[0])
    await screen.findByText('Throttle settings')
    await user.type(screen.getByLabelText('SMTP Host'), 'smtp.example.com')
    await user.type(screen.getByLabelText('SMTP Port'), '587')
    await user.click(screen.getByRole('button', { name: 'Add Sender' }))
    await user.type(await screen.findByPlaceholderText('sender@example.com'), 'hello@example.com')
    await user.type(screen.getByPlaceholderText('Sender Name'), 'Acme')
    const modal = screen.getByPlaceholderText('Sender Name').closest('.ant-modal') as HTMLElement
    await user.click(within(modal).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(screen.getByText('hello@example.com')).toBeInTheDocument())
    await save(user)

    await waitFor(() => expect(showError).toHaveBeenCalledWith('smtp: host is not allowed'))
    expect(showError).toHaveBeenCalledTimes(1)
    expect(screen.getByLabelText('SMTP Host')).toHaveValue('smtp.example.com')
  })

  it.each([
    ['an error that is not the server\'s answer', new Error('Failed to fetch')],
    ['an answer without a sentence', new ApiError('An error occurred', 500)]
  ])('keeps the old text for %s', async (_name, error) => {
    vi.mocked(workspaceService.updateIntegration).mockRejectedValue(error)
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    await save(user)

    await waitFor(() => expect(showError).toHaveBeenCalledWith('Failed to save integration'))
    expect(showError).toHaveBeenCalledTimes(1)
  })
})

describe('Mail service: the question', () => {
  const changeToUniOne = async (user: User) => {
    await choose(user, MAIL_SERVICE, 'UniOne')
    await save(user)
    return question()
  }

  it.each([
    ['enabled is absent', {}],
    ['enabled is true', { enabled: true }]
  ])('asks once when %s and the mail service changes', async (_name, patch) => {
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay', {}, patch)], 'Relay')

    const dialog = await changeToUniOne(user)

    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Change and save' })).toBeInTheDocument()
    expect(workspaceService.updateIntegration).not.toHaveBeenCalled()
    // One dialog, counted: the title can be found twice, the dialog cannot.
    expect(dialogs()).toHaveLength(1)

    await user.click(within(dialog).getByRole('button', { name: 'Change and save' }))
    await questionGone()
    // The save is done and no second question has opened.
    await waitFor(() => expect(workspaceService.get).toHaveBeenCalled())
    expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1)
    expect(dialogs()).toHaveLength(0)
  })

  it('does not ask for an integration that is switched off', async () => {
    const { user } = await openEdit(
      [smtpIntegration('int_a', 'Relay', {}, { enabled: false })],
      'Relay'
    )

    await choose(user, MAIL_SERVICE, 'UniOne')
    await save(user)

    expect((await updatedProvider()).platform).toBe('unione')
    expect(screen.queryAllByText(QUESTION)).toHaveLength(0)
  })

  it('does not ask when only the tracking or something else changed', async () => {
    const { user } = await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'unione' })],
      'Relay'
    )

    await choose(user, TRACKING, 'Off')
    await user.type(within(formItem('SMTP Host')).getByRole('textbox'), '.eu')
    await user.clear(within(formItem('Integration Name')).getByRole('textbox'))
    await user.type(within(formItem('Integration Name')).getByRole('textbox'), 'Renamed')
    await save(user)

    const provider = await updatedProvider()
    expect(provider.provider_tracking).toBe('off')
    expect(screen.queryAllByText(QUESTION)).toHaveLength(0)
  })

  it('names the integration, as it is named in the form', async () => {
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    await choose(user, MAIL_SERVICE, 'UniOne')
    await save(user)

    expect(
      within(await question()).getByText('The mail service of Relay changes from None to UniOne.')
    ).toBeInTheDocument()
  })

  it('Cancel saves nothing, keeps the form as it is and puts the focus back in it', async () => {
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')
    await user.type(within(formItem('SMTP Host')).getByRole('textbox'), '.eu')

    const dialog = await changeToUniOne(user)
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))

    await questionGone()
    expect(workspaceService.updateIntegration).not.toHaveBeenCalled()
    expect(shown(MAIL_SERVICE)).toBe('UniOne')
    expect(within(formItem('SMTP Host')).getByRole('textbox')).toHaveValue('smtp.example.com.eu')
    await waitFor(() =>
      expect(document.activeElement?.closest('.ant-drawer-body form')).not.toBeNull()
    )
  })

  it('treats Escape as Cancel', async () => {
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    const dialog = await changeToUniOne(user)
    fireEvent.keyDown(dialog.closest('.ant-modal-wrap') as HTMLElement, {
      key: 'Escape',
      keyCode: 27
    })

    await questionGone()
    expect(workspaceService.updateIntegration).not.toHaveBeenCalled()
    expect(shown(MAIL_SERVICE)).toBe('UniOne')
  })

  it('treats the close button as Cancel', async () => {
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    const dialog = await changeToUniOne(user)
    await user.click(within(dialog.closest('.ant-modal') as HTMLElement).getByRole('button', { name: 'Close' }))

    await questionGone()
    expect(workspaceService.updateIntegration).not.toHaveBeenCalled()
  })

  it('saves once, however often the button is clicked while the request runs', async () => {
    let finish: (value: { status: string }) => void = () => {}
    vi.mocked(workspaceService.updateIntegration).mockReturnValue(
      new Promise<{ status: string }>((resolve) => {
        finish = resolve
      }) as unknown as ReturnType<typeof workspaceService.updateIntegration>
    )
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    const dialog = await changeToUniOne(user)
    const button = within(dialog).getByRole('button', { name: 'Change and save' })
    await user.click(button)
    await user.click(button)
    await user.click(button)

    expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1)
    // The question stays, with its button at work, until the request is answered: nothing else
    // can be clicked, the drawer's own Save included.
    expect(screen.queryAllByText(QUESTION).length).toBeGreaterThan(0)
    expect(button).toHaveClass('ant-btn-loading')
    finish({ status: 'success' })
    await waitFor(() => expect(workspaceService.get).toHaveBeenCalled())
    expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1)
  })

  describe('while "Change and save" runs', () => {
    const closers: [string, (dialog: HTMLElement) => Promise<void> | void][] = [
      [
        'the Cancel button',
        async (dialog) => {
          const cancel = within(dialog).getByRole('button', { name: 'Cancel' })
          expect(cancel).toBeDisabled()
          await userEvent.setup().click(cancel)
        }
      ],
      [
        'the cross',
        async (dialog) => {
          await userEvent
            .setup()
            .click(within(dialog.closest('.ant-modal') as HTMLElement).getByRole('button', { name: 'Close' }))
        }
      ],
      [
        'Escape',
        (dialog) => {
          fireEvent.keyDown(dialog.closest('.ant-modal-wrap') as HTMLElement, {
            key: 'Escape',
            keyCode: 27
          })
        }
      ],
      [
        'a click beside the question',
        async (dialog) => {
          await userEvent.setup().click(dialog.closest('.ant-modal-wrap') as HTMLElement)
        }
      ]
    ]

    it.each(closers)('%s does not close the question, and the form takes no other Save', async (_name, close) => {
      const held = holdUpdate()
      const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')
      const dialog = await changeToUniOne(user)
      await user.click(within(dialog).getByRole('button', { name: 'Change and save' }))
      expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1)

      await close(dialog)
      await user.click(footerButton('Save'))
      // Give a wrongly closing question the time it takes to go.
      await new Promise((resolve) => setTimeout(resolve, 400))

      expect(screen.queryAllByText(QUESTION).length).toBeGreaterThan(0)
      expect(dialogs()).toHaveLength(1)
      expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1)
      expect(shown(MAIL_SERVICE)).toBe('UniOne')

      held.finish({ status: 'success' })
      await questionGone()
      expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1)
    })

    it('work again when the server has refused: the question closes, the form stays and takes a Save', async () => {
      const held = holdUpdate()
      const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')
      const dialog = await changeToUniOne(user)
      await user.click(within(dialog).getByRole('button', { name: 'Change and save' }))

      held.fail(new ApiError('No.', 400))
      await waitFor(() => expect(showError).toHaveBeenCalledWith('No.'))
      await questionGone()
      expect(shown(MAIL_SERVICE)).toBe('UniOne')

      // A new Save asks again, and its Cancel works.
      await save(user)
      const again = await question()
      expect(dialogs()).toHaveLength(1)
      await user.click(within(again).getByRole('button', { name: 'Cancel' }))
      await questionGone()
      expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1)
    })
  })

  it('"Change and save" sends the form once, with the new mail service', async () => {
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    const dialog = await changeToUniOne(user)
    await user.click(within(dialog).getByRole('button', { name: 'Change and save' }))

    const provider = await updatedProvider()
    expect(provider.platform).toBe('unione')
    expect(provider.provider_tracking).toBe('')
  })

  it('stays on the form with what was typed when the server refuses the change', async () => {
    vi.mocked(workspaceService.updateIntegration).mockRejectedValue(new ApiError('No.', 400))
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')

    const dialog = await changeToUniOne(user)
    await user.click(within(dialog).getByRole('button', { name: 'Change and save' }))

    await waitFor(() => expect(showError).toHaveBeenCalledWith('No.'))
    await questionGone()
    expect(shown(MAIL_SERVICE)).toBe('UniOne')
  })

  const UNIONE_ON =
    "Emails sent from now on, the ones already waiting included, carry our message id in a header, so UniOne's results can be matched to the exact email."
  const UNIONE_OFF =
    "UniOne no longer gets our message id, so its results can't be matched to the exact email any more. This also counts for emails already waiting."
  const MAILEROO = "Nothing starts by itself. You can now switch off Maileroo's own tracking of links and opens in this form."
  const MAILEROO_TOLD = 'Maileroo is told with every email not to track links and opens.'
  const UNIONE_TOLD =
    'UniOne is told with every email not to track links and opens, once its support has allowed that for our account.'
  const TRACKING_ENDS = "The mail service's own tracking of links and opens is no longer switched off."
  const TO_POSTAL =
    "This only matters if your sending rules leave Postal's mail out of the 5% stop: then the emails of this integration no longer count for it."
  const FROM_POSTAL =
    "This only matters if your sending rules leave Postal's mail out of the 5% stop: then the emails of this integration count for it again."
  const ALL = [UNIONE_ON, UNIONE_OFF, MAILEROO, MAILEROO_TOLD, UNIONE_TOLD, TRACKING_ENDS, TO_POSTAL, FROM_POSTAL]

  interface Case {
    name: string
    stored: Partial<EmailProvider>
    to: string
    tracking?: 'Off'
    says: string[]
  }
  const cases: Case[] = [
    { name: 'None to UniOne', stored: {}, to: 'UniOne', says: [UNIONE_ON] },
    { name: 'None to UniOne with tracking off', stored: {}, to: 'UniOne', tracking: 'Off', says: [UNIONE_ON, UNIONE_TOLD] },
    { name: 'UniOne to None', stored: { platform: 'unione' }, to: 'None', says: [UNIONE_OFF] },
    { name: 'UniOne to Maileroo', stored: { platform: 'unione' }, to: 'Maileroo', says: [UNIONE_OFF, MAILEROO] },
    { name: 'None to Maileroo', stored: {}, to: 'Maileroo', says: [MAILEROO] },
    { name: 'None to Maileroo with tracking off', stored: {}, to: 'Maileroo', tracking: 'Off', says: [MAILEROO_TOLD] },
    { name: 'Maileroo to Postal', stored: { platform: 'maileroo' }, to: 'Postal', says: [TO_POSTAL] },
    { name: 'UniOne with tracking off to None', stored: { platform: 'unione', provider_tracking: 'off' }, to: 'None', says: [UNIONE_OFF, TRACKING_ENDS] },
    { name: 'Maileroo with tracking off to Postal', stored: { platform: 'maileroo', provider_tracking: 'off' }, to: 'Postal', says: [TRACKING_ENDS, TO_POSTAL] },
    { name: 'UniOne with tracking off to Maileroo, where it starts over', stored: { platform: 'unione', provider_tracking: 'off' }, to: 'Maileroo', says: [UNIONE_OFF, MAILEROO, TRACKING_ENDS] },
    { name: 'Maileroo with tracking off to None', stored: { platform: 'maileroo', provider_tracking: 'off' }, to: 'None', says: [TRACKING_ENDS] },
    { name: 'Postal to None', stored: { platform: 'postal' }, to: 'None', says: [FROM_POSTAL] },
    { name: 'Postal to UniOne', stored: { platform: 'postal' }, to: 'UniOne', says: [UNIONE_ON, FROM_POSTAL] },
    { name: 'a word the form does not know to Postal', stored: { platform: 'sendpulse' }, to: 'Postal', says: [TO_POSTAL] }
  ]

  it.each(cases)('says what happens: $name', async ({ stored, to, tracking, says }) => {
    const { user } = await openEdit([smtpIntegration('int_a', 'Relay', stored)], 'Relay')

    await choose(user, MAIL_SERVICE, to)
    if (tracking) await choose(user, TRACKING, tracking)
    await save(user)

    const dialog = within(await question())
    for (const sentence of ALL) {
      if (says.includes(sentence)) expect(dialog.getByText(sentence)).toBeInTheDocument()
      else expect(dialog.queryByText(sentence)).not.toBeInTheDocument()
    }
  })
})

describe('Mail service: the details of the integration', () => {
  // The rows of the Details block under the form, as [label, value].
  const detailRows = (): [string | null, string | null][] =>
    Array.from(
      (screen.getByTestId('drawer-section-details') as HTMLElement).querySelectorAll(
        '.ant-descriptions-row'
      )
    ).map((row) => [
      row.querySelector('.ant-descriptions-item-label')?.textContent ?? null,
      row.querySelector('.ant-descriptions-item-content')?.textContent ?? null
    ])

  it('has a row for the mail service when one is stored, and one for tracking when it is off', async () => {
    await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'unione', provider_tracking: 'off' })],
      'Relay'
    )

    const rows = detailRows()
    expect(rows).toContainEqual([MAIL_SERVICE, 'UniOne'])
    expect(rows).toContainEqual([TRACKING, 'Off'])
  })

  it('names a stored word the form does not know as it is', async () => {
    await openEdit([smtpIntegration('int_a', 'Relay', { platform: 'sendpulse' })], 'Relay')

    expect(detailRows()).toContainEqual([MAIL_SERVICE, 'sendpulse'])
  })

  it('has neither row when there is no mail service, and no tracking row when it is not off', async () => {
    await openEdit([smtpIntegration('int_a', 'Relay')], 'Relay')
    expect(detailRows().map(([label]) => label)).not.toContain(MAIL_SERVICE)
    expect(detailRows().map(([label]) => label)).not.toContain(TRACKING)
  })

  it('has no tracking row while the tracking is as set in the account', async () => {
    await openEdit(
      [smtpIntegration('int_a', 'Relay', { platform: 'maileroo', provider_tracking: 'unheard-of' })],
      'Relay'
    )

    const labels = detailRows().map(([label]) => label)
    expect(labels).toContain(MAIL_SERVICE)
    expect(labels).not.toContain(TRACKING)
  })
})
