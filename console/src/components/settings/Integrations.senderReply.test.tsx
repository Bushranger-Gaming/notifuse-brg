import { describe, it, expect, vi, beforeEach } from 'vitest'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Integrations } from './Integrations'
import { workspaceService } from '../../services/api/workspace'
import { emailService } from '../../services/api/email'
import type { EmailProvider, Integration, Sender, Workspace } from '../../services/api/types'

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

const SUPPORT = 'support@example.com'

// Two senders: the first has a reply address, the second has none.
const senders = (): Sender[] => [
  { id: 'sender_1', email: 'hello@example.com', name: 'Acme', is_default: true, reply_to: SUPPORT },
  { id: 'sender_2', email: 'news@example.com', name: 'News', is_default: false }
]

// A SendGrid integration can be saved as it stands, so the tests only touch the senders.
const integrationWith = (list: Sender[] = senders()): Integration =>
  ({
    id: 'int_a',
    name: 'Cold sends',
    type: 'email',
    email_provider: {
      kind: 'sendgrid',
      sendgrid: {},
      senders: list,
      rate_limit_per_minute: 25
    } as EmailProvider,
    created_at: '2026-08-01T10:00:00Z',
    updated_at: '2026-08-01T10:00:00Z'
  }) as unknown as Integration

const makeWorkspace = (integrations: Integration[]) =>
  ({ id: 'ws1', name: 'Acme', settings: { integrations: [] }, integrations }) as unknown as Workspace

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

const openEdit = async (list?: Sender[], isOwner = true) => {
  const user = userEvent.setup()
  const utils = renderIntegrations([integrationWith(list)], isOwner)
  await user.click(
    await screen.findByRole('button', { name: isOwner ? 'Edit Cold sends' : 'Details of Cold sends' })
  )
  await screen.findByText('Throttle settings')
  return { user, ...utils }
}

const drawer = () => document.querySelector('.ant-drawer') as HTMLElement
// The test setup gives every dialog's title the same id, so the sender form is found by its class.
const senderModal = () => document.querySelector('.ant-modal') as HTMLElement

const rowOf = (email: string) => within(drawer()).getByText(email).closest('tr') as HTMLElement

const openSender = async (user: User, email: string) => {
  await user.click(
    rowOf(email).querySelector('[data-icon="pen-to-square"]')?.closest('button') as HTMLElement
  )
  await screen.findByText('Edit Sender')
  return within(senderModal())
}

const replyField = () => within(senderModal()).getByLabelText('Replies go to')

const saveSender = (user: User) =>
  user.click(within(senderModal()).getByRole('button', { name: 'Save' }))
// The modal stays in the page, hidden, once it is closed.
const closedSender = () => waitFor(() => expect(senderModal().style.display).toBe('none'))
const nameField = () => within(senderModal()).getByPlaceholderText('Sender Name')
const emailField = () => within(senderModal()).getByPlaceholderText('sender@example.com')

const saveDrawer = (user: User) =>
  user.click(
    within(document.querySelector('.ant-drawer-footer') as HTMLElement).getByRole('button', {
      name: 'Save'
    })
  )

const savedSenders = async (): Promise<Sender[]> => {
  await waitFor(() => expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1))
  const request = vi.mocked(workspaceService.updateIntegration).mock.calls[0][0]
  return (request.provider as EmailProvider).senders
}
const byId = (list: Sender[], id: string) => list.find((sender) => sender.id === id) as Sender

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(workspaceService.get).mockResolvedValue({
    workspace: makeWorkspace([])
  } as unknown as Awaited<ReturnType<typeof workspaceService.get>>)
  vi.mocked(workspaceService.updateIntegration).mockResolvedValue({ status: 'success' })
  vi.mocked(workspaceService.createIntegration).mockResolvedValue({ integration_id: 'new' })
  vi.mocked(workspaceService.getSendingRules).mockRejectedValue(new Error('not needed'))
})

describe('Sender form: the reply address', () => {
  it('shows a stored one in the table and in the form, with its help', async () => {
    const { user } = await openEdit()

    expect(within(rowOf('hello@example.com')).getByText(`Replies go to: ${SUPPORT}`)).toBeInTheDocument()
    expect(within(rowOf('news@example.com')).queryByText(/Replies go to/)).not.toBeInTheDocument()

    const modal = await openSender(user, 'hello@example.com')
    const labels = Array.from(senderModal().querySelectorAll('label')).map((l) => l.textContent)
    // Right after the name.
    expect(labels.indexOf('Replies go to')).toBe(labels.indexOf('Name') + 1)
    expect(replyField()).toHaveValue(SUPPORT)
    expect(replyField()).toHaveAttribute('placeholder', 'name@example.com')
    expect(replyField()).toHaveAttribute('type', 'text')
    expect(
      modal.getByText(
        'Replies to flows and broadcasts go to this address, also for emails already waiting. Somebody has to read that mailbox.'
      )
    ).toBeInTheDocument()
    expect(
      modal.getByText(
        'Empty means the reply address of the template. Transactional emails and flows that stop when someone replies always use that one.'
      )
    ).toBeInTheDocument()
  })

  it('sends a typed one, trimmed, with the id of its sender, and nothing for the other', async () => {
    const { user } = await openEdit()

    await openSender(user, 'news@example.com')
    await user.type(replyField(), '  sales@example.com ')
    await saveSender(user)
    await closedSender()
    // The table shows what is in the form.
    expect(within(rowOf('news@example.com')).getByText('Replies go to: sales@example.com')).toBeInTheDocument()
    await saveDrawer(user)

    const sent = await savedSenders()
    expect(byId(sent, 'sender_2')).toEqual({
      id: 'sender_2',
      email: 'news@example.com',
      name: 'News',
      is_default: false,
      reply_to: 'sales@example.com'
    })
    expect(byId(sent, 'sender_1')).not.toHaveProperty('reply_to')
  })

  it('sends "" for one that was emptied, and drops its line from the table', async () => {
    const { user } = await openEdit()

    await openSender(user, 'hello@example.com')
    await user.clear(replyField())
    await saveSender(user)
    await closedSender()
    expect(within(rowOf('hello@example.com')).queryByText(/Replies go to/)).not.toBeInTheDocument()
    await saveDrawer(user)

    const sent = await savedSenders()
    expect(byId(sent, 'sender_1').reply_to).toBe('')
    expect(byId(sent, 'sender_2')).not.toHaveProperty('reply_to')
  })

  it('sends no reply_to key for anybody when only the name of another sender was changed', async () => {
    const { user } = await openEdit()

    await openSender(user, 'news@example.com')
    await user.type(nameField(), ' Weekly')
    await saveSender(user)
    await closedSender()
    await saveDrawer(user)

    const sent = await savedSenders()
    expect(byId(sent, 'sender_2').name).toBe('News Weekly')
    for (const sender of sent) expect(sender).not.toHaveProperty('reply_to')
  })

  it('does not put the old address back when another owner changed it while the form was open', async () => {
    const { user, changeWorkspace } = await openEdit()

    // Another owner changes the address of the first sender; this form still holds the old one.
    changeWorkspace([
      integrationWith([{ ...senders()[0], reply_to: 'new-owner@example.com' }, senders()[1]])
    ])
    await openSender(user, 'news@example.com')
    await user.type(nameField(), ' Weekly')
    await saveSender(user)
    await closedSender()
    await saveDrawer(user)

    for (const sender of await savedSenders()) expect(sender).not.toHaveProperty('reply_to')
  })

  it('keeps the address in the table, and out of the request, when the name or the address of its sender changed', async () => {
    const { user } = await openEdit()

    await openSender(user, 'hello@example.com')
    const name = nameField()
    await user.clear(name)
    await user.type(name, 'Acme Inc')
    const email = emailField()
    await user.clear(email)
    await user.type(email, 'hi@example.com')
    await saveSender(user)
    await closedSender()

    expect(within(rowOf('hi@example.com')).getByText(`Replies go to: ${SUPPORT}`)).toBeInTheDocument()
    await saveDrawer(user)

    const first = byId(await savedSenders(), 'sender_1')
    expect(first).toMatchObject({ name: 'Acme Inc', email: 'hi@example.com' })
    expect(first).not.toHaveProperty('reply_to')
  })

  it('refuses a wrong one in the form, with the error, and saves nothing', async () => {
    const { user } = await openEdit()

    await openSender(user, 'news@example.com')
    for (const wrong of ['Sales <sales@example.com>', 'a@example.com, b@example.com', 'sälès@example.com', 'sales@']) {
      await user.clear(replyField())
      await user.type(replyField(), wrong)
      await saveSender(user)
      expect(
        await within(senderModal()).findByText('Enter one email address, like name@example.com')
      ).toBeInTheDocument()
      // The form stays open, and the table is as it was.
      expect(screen.getByText('Edit Sender')).toBeInTheDocument()
      expect(within(rowOf('news@example.com')).queryByText(/Replies go to/)).not.toBeInTheDocument()
    }
    expect(workspaceService.updateIntegration).not.toHaveBeenCalled()

    // A right one goes through, with the error gone.
    await user.clear(replyField())
    await user.type(replyField(), 'sales@example.com')
    await saveSender(user)
    await closedSender()
    expect(within(rowOf('news@example.com')).getByText('Replies go to: sales@example.com')).toBeInTheDocument()
  })

  it('shows the form of each sender as it is, when two are edited one after the other', async () => {
    const { user } = await openEdit()

    await openSender(user, 'hello@example.com')
    expect(replyField()).toHaveValue(SUPPORT)
    await saveSender(user)
    await closedSender()

    // The second has none: the field must not show the first one's.
    await openSender(user, 'news@example.com')
    expect(replyField()).toHaveValue('')
    await user.type(replyField(), 'sales@example.com')
    await saveSender(user)
    await closedSender()

    // And back: the first one has its own again.
    await openSender(user, 'hello@example.com')
    expect(replyField()).toHaveValue(SUPPORT)
    await user.click(within(senderModal()).getByRole('button', { name: 'Cancel' }))
    await closedSender()

    await saveDrawer(user)
    const sent = await savedSenders()
    expect(byId(sent, 'sender_1')).not.toHaveProperty('reply_to')
    expect(byId(sent, 'sender_2').reply_to).toBe('sales@example.com')
  })

  it('shows the field empty for a sender added after one that has an address', async () => {
    const { user } = await openEdit()

    await openSender(user, 'hello@example.com')
    await user.click(within(senderModal()).getByRole('button', { name: 'Cancel' }))
    await closedSender()
    await user.click(within(drawer()).getByRole('button', { name: 'Add Sender' }))
    await screen.findByText('Add Sender', { selector: '.ant-modal-title' })
    expect(replyField()).toHaveValue('')
  })

  it('sends the address of a new sender when there is one, and no key when there is none', async () => {
    const { user } = await openEdit()

    const addSender = async (email: string, name: string, replyTo?: string) => {
      await user.click(within(drawer()).getByRole('button', { name: 'Add Sender' }))
      await screen.findByText('Add Sender', { selector: '.ant-modal-title' })
      await user.type(emailField(), email)
      await user.type(nameField(), name)
      if (replyTo) await user.type(replyField(), replyTo)
      await saveSender(user)
      await closedSender()
    }
    await addSender('a@example.com', 'A', ' a-replies@example.com')
    await addSender('b@example.com', 'B')
    await saveDrawer(user)

    const sent = await savedSenders()
    expect(sent).toHaveLength(4)
    expect(sent.find((s) => s.email === 'a@example.com')?.reply_to).toBe('a-replies@example.com')
    expect(sent.find((s) => s.email === 'b@example.com')).not.toHaveProperty('reply_to')
    expect(byId(sent, 'sender_1')).not.toHaveProperty('reply_to')
  })

  it('sends the address of a sender of a new integration', async () => {
    const user = userEvent.setup()
    renderIntegrations([])
    await user.click(await screen.findByText('SendGrid'))
    await screen.findByText('Throttle settings')
    await user.type(screen.getByLabelText('API Key'), 'SG.testkey')
    await user.click(screen.getByRole('button', { name: 'Add Sender' }))
    await user.type(await screen.findByPlaceholderText('sender@example.com'), 'hello@example.com')
    await user.type(screen.getByPlaceholderText('Sender Name'), 'Acme')
    await user.type(screen.getByPlaceholderText('name@example.com'), SUPPORT)
    await saveSender(user)
    await closedSender()
    await saveDrawer(user)

    await waitFor(() => expect(workspaceService.createIntegration).toHaveBeenCalledTimes(1))
    const { provider } = vi.mocked(workspaceService.createIntegration).mock.calls[0][0]
    expect(provider?.senders[0]).toMatchObject({ email: 'hello@example.com', reply_to: SUPPORT })
  })

  it('sends the provider whole with "Test Integration"', async () => {
    vi.mocked(emailService.testProvider).mockResolvedValue({ success: true })
    const { user } = await openEdit()

    await openSender(user, 'news@example.com')
    await user.type(replyField(), 'sales@example.com')
    await saveSender(user)
    await closedSender()
    await user.click(
      within(document.querySelector('.ant-drawer-footer') as HTMLElement).getByRole('button', {
        name: 'Test Integration'
      })
    )
    const modal = (await screen.findByText('Send Test Email', { exact: false })).closest(
      '.ant-modal'
    ) as HTMLElement
    await user.type(within(modal).getByRole('textbox'), 'me@example.com')
    await user.click(within(modal).getByRole('button', { name: /send test/i }))

    await waitFor(() => expect(emailService.testProvider).toHaveBeenCalledTimes(1))
    const sent = vi.mocked(emailService.testProvider).mock.calls[0][1] as EmailProvider
    expect(byId(sent.senders, 'sender_1').reply_to).toBe(SUPPORT)
    expect(byId(sent.senders, 'sender_2').reply_to).toBe('sales@example.com')
    expect(workspaceService.updateIntegration).not.toHaveBeenCalled()
  })

  it('gives a member the line in the table and nothing to edit it with', async () => {
    await openEdit(undefined, false)

    expect(within(rowOf('hello@example.com')).getByText(`Replies go to: ${SUPPORT}`)).toBeInTheDocument()
    // The form cannot be opened: no pencil, and the Add Sender button is disabled. The field itself
    // is disabled for a member like its neighbours.
    expect(drawer().querySelector('[data-icon="pen-to-square"]')).toBeNull()
    expect(within(drawer()).getByRole('button', { name: 'Add Sender' })).toBeDisabled()
  })
})
