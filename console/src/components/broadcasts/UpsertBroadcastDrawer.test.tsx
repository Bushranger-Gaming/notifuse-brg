import { describe, it, expect, vi, beforeEach, type Mock } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App as AntApp } from 'antd'
import type { ReactElement } from 'react'
import { UpsertBroadcastDrawer } from './UpsertBroadcastDrawer'
import { nightPauseApi } from '../../services/api/nightPause'
import { broadcastApi, Broadcast } from '../../services/api/broadcast'
import type { Workspace } from '../../services/api/types'
import type { List } from '../../services/api/list'

// The template selector pulls in template list queries; replace it with a bare
// input so the required template_id field can be filled without network calls.
vi.mock('../templates/TemplateSelectorInput', () => ({
  default: ({
    value,
    onChange,
    placeholder
  }: {
    value?: string
    onChange?: (value: string) => void
    placeholder?: string
  }) => (
    <input
      data-testid="template-selector"
      placeholder={placeholder}
      value={value ?? ''}
      onChange={(e) => onChange?.(e.target.value)}
    />
  )
}))

// The drawer's global-feed settings read the workspace list for their timezone; no auth
// flows are under test here.
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [] })
}))

vi.mock('../../services/api/broadcast', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api/broadcast')>()
  return {
    ...actual,
    broadcastApi: {
      list: vi.fn(),
      get: vi.fn(),
      create: vi.fn(),
      update: vi.fn(),
      delete: vi.fn(),
      schedule: vi.fn(),
      refreshGlobalFeed: vi.fn(),
      testRecipientFeed: vi.fn()
    }
  }
})

vi.mock('../../services/api/nightPause', () => ({ nightPauseApi: { list: vi.fn(), set: vi.fn() } }))

const workspace = {
  id: 'ws1',
  settings: {
    website_url: 'https://example.com',
    email_tracking_enabled: true
  }
} as unknown as Workspace

const lists = [{ id: 'list1', name: 'Newsletter' }] as unknown as List[]

const makeBroadcast = (overrides: Partial<Broadcast> = {}): Broadcast =>
  ({
    id: 'bc1',
    workspace_id: 'ws1',
    name: 'Weekly Newsletter',
    channel_type: 'email',
    status: 'draft',
    audience: { list: 'list1', segments: [], exclude_unsubscribed: true },
    schedule: { is_scheduled: false, use_recipient_timezone: false },
    test_settings: {
      enabled: false,
      sample_percentage: 50,
      auto_send_winner: false,
      variations: [{ variation_name: 'default', template_id: 'tmpl1' }]
    },
    data_feed: {
      global_feed: { enabled: true, url: 'https://api.example.com/global', headers: [] },
      recipient_feed: { enabled: true, url: 'https://api.example.com/recipient', headers: [] }
    },
    test_phase_recipient_count: 0,
    winner_phase_recipient_count: 0,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...overrides
  }) as unknown as Broadcast

function renderDrawer(ui: ReactElement) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <AntApp>{ui}</AntApp>
    </QueryClientProvider>
  )
}

const openEditDrawer = async (broadcast: Broadcast, drawerWorkspace: Workspace = workspace) => {
  renderDrawer(
    <UpsertBroadcastDrawer workspace={drawerWorkspace} broadcast={broadcast} lists={lists} />
  )
  await userEvent.click(screen.getByRole('button', { name: /Edit Broadcast/i }))
}

// The two feed switches carry no accessible name of their own; each sits in the
// heading row next to its title.
const feedSwitch = (title: string) =>
  within(screen.getByText(title).closest('div') as HTMLElement).getByRole('switch')

// Switching forward validates the tab being left first (handleTabChange awaits
// form.validateFields), so the new tab and the footer that goes with it land after the click
// has resolved, not with it. The lookups wait for them.
//
// Ant Design adds screen-reader text ("Tab 4 of 4") in front of the label on the selected,
// focused tab, so its accessible name is no longer exactly the label: match on the end of
// the name. A tab that is already selected is left alone.
const escapeRegExp = (text: string) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

const goToTab = async (label: string) => {
  const tab = await screen.findByRole('tab', { name: new RegExp(`${escapeRegExp(label)}$`) })
  if (tab.getAttribute('aria-selected') === 'true') return
  await userEvent.click(tab)
}

const save = async () => {
  await goToTab('4. Content')
  await userEvent.click(await screen.findByRole('button', { name: 'Save' }))
}

const updatePayload = () =>
  (broadcastApi.update as Mock).mock.calls[0][0]

describe('UpsertBroadcastDrawer data feeds', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    ;(broadcastApi.update as Mock).mockResolvedValue({ broadcast: {} })
    ;(broadcastApi.create as Mock).mockResolvedValue({ broadcast: {} })
  })

  it('turns a stored feed off when the user unchecks both toggles', async () => {
    // An absent data_feed - and an absent sub-feed inside it - means "keep what is
    // stored" on the server, so the payload has to spell out that both feeds are off
    // or the broadcast keeps calling the feed URLs on every send.
    await openEditDrawer(makeBroadcast())

    await goToTab('3. Data Feeds')
    await userEvent.click(feedSwitch('Global Data Feed'))
    await userEvent.click(feedSwitch('Per-Recipient Data Feed'))

    await save()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    const payload = updatePayload()
    expect(payload.data_feed).toBeDefined()
    expect(payload.data_feed.global_feed).toBeDefined()
    expect(payload.data_feed.global_feed.enabled).toBe(false)
    expect(payload.data_feed.recipient_feed).toBeDefined()
    expect(payload.data_feed.recipient_feed.enabled).toBe(false)
  })

  it('records both feeds as off on a broadcast created without any feed', async () => {
    renderDrawer(<UpsertBroadcastDrawer workspace={workspace} lists={lists} />)
    await userEvent.click(screen.getByRole('button', { name: /Create Broadcast/i }))

    await userEvent.type(
      screen.getByPlaceholderText('E.g. Weekly Newsletter - May 2023'),
      'Weekly Newsletter'
    )
    await userEvent.click(screen.getByRole('combobox', { name: 'List' }))
    await userEvent.click(await screen.findByText('Newsletter'))

    await goToTab('4. Content')
    await userEvent.type(screen.getByTestId('template-selector'), 'tmpl1')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(broadcastApi.create).toHaveBeenCalled())
    const payload = (broadcastApi.create as Mock).mock.calls[0][0]
    expect(payload.data_feed.global_feed.enabled).toBe(false)
    expect(payload.data_feed.recipient_feed.enabled).toBe(false)
  })

  it('keeps the feed the user left on while turning the other one off', async () => {
    await openEditDrawer(makeBroadcast())

    await goToTab('3. Data Feeds')
    await userEvent.click(feedSwitch('Per-Recipient Data Feed'))

    await save()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    const payload = updatePayload()
    expect(payload.data_feed.global_feed).toEqual({
      enabled: true,
      url: 'https://api.example.com/global',
      headers: []
    })
    expect(payload.data_feed.recipient_feed.enabled).toBe(false)
  })
})

// The drawer edits the audience, the templates and the UTM tags; the send date is owned by
// the send-or-schedule modal and broadcasts.schedule. The pencil is offered on a scheduled
// broadcast too, so a typo fix must not be able to move the date it is already booked for.
describe('UpsertBroadcastDrawer schedule', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    ;(broadcastApi.update as Mock).mockResolvedValue({ broadcast: {} })
    ;(broadcastApi.create as Mock).mockResolvedValue({ broadcast: {} })
  })

  it('sends no schedule when a scheduled broadcast is edited', async () => {
    await openEditDrawer(
      makeBroadcast({
        status: 'scheduled',
        schedule: {
          is_scheduled: true,
          scheduled_date: '2026-09-01',
          scheduled_time: '09:00',
          timezone: 'Europe/Paris',
          use_recipient_timezone: false
        }
      })
    )

    await save()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    // An absent schedule is the server's "leave the stored one alone". Sending the drawer's
    // empty default instead clears is_scheduled, and a later resume reads that as "send now".
    expect('schedule' in updatePayload()).toBe(false)
  })

  it('sends no schedule when a draft broadcast is edited', async () => {
    await openEditDrawer(makeBroadcast())

    await save()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect('schedule' in updatePayload()).toBe(false)
  })

  it('creates a new broadcast unscheduled', async () => {
    renderDrawer(<UpsertBroadcastDrawer workspace={workspace} lists={lists} />)
    await userEvent.click(screen.getByRole('button', { name: /Create Broadcast/i }))

    await userEvent.type(
      screen.getByPlaceholderText('E.g. Weekly Newsletter - May 2023'),
      'Weekly Newsletter'
    )
    await userEvent.click(screen.getByRole('combobox', { name: 'List' }))
    await userEvent.click(await screen.findByText('Newsletter'))

    await goToTab('4. Content')
    await userEvent.type(screen.getByTestId('template-selector'), 'tmpl1')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(broadcastApi.create).toHaveBeenCalled())
    const payload = (broadcastApi.create as Mock).mock.calls[0][0]
    expect(payload.schedule).toEqual({ is_scheduled: false, use_recipient_timezone: false })
  })

  it('creates a new broadcast tracked, with the "Don\'t track" box unchecked', async () => {
    renderDrawer(<UpsertBroadcastDrawer workspace={workspace} lists={lists} />)
    await userEvent.click(screen.getByRole('button', { name: /Create Broadcast/i }))

    await userEvent.type(
      screen.getByPlaceholderText('E.g. Weekly Newsletter - May 2023'),
      'Weekly Newsletter'
    )
    await userEvent.click(screen.getByRole('combobox', { name: 'List' }))
    await userEvent.click(await screen.findByText('Newsletter'))

    await goToTab('2. Web Analytics')
    expect(screen.getByRole('checkbox', { name: /Don't track opens and clicks/i })).not.toBeChecked()

    await goToTab('4. Content')
    await userEvent.type(screen.getByTestId('template-selector'), 'tmpl1')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => expect(broadcastApi.create).toHaveBeenCalled())
    expect((broadcastApi.create as Mock).mock.calls[0][0].tracking_mode).toBe('inherit')
  })
})

describe('UpsertBroadcastDrawer tracking', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    ;(broadcastApi.update as Mock).mockResolvedValue({ broadcast: {} })
    ;(broadcastApi.create as Mock).mockResolvedValue({ broadcast: {} })
  })

  const noTrackingCheckbox = () =>
    screen.getByRole('checkbox', { name: /Don't track opens and clicks/i })

  it('follows the workspace and each contact by default', async () => {
    await openEditDrawer(makeBroadcast())

    await save()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(updatePayload().tracking_mode).toBe('inherit')
  })

  it('sends no_tracking when the user turns tracking off for the broadcast', async () => {
    await openEditDrawer(makeBroadcast())

    await goToTab('2. Web Analytics')
    await userEvent.click(noTrackingCheckbox())
    await save()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(updatePayload().tracking_mode).toBe('no_tracking')
  })

  it('shows the stored no_tracking mode checked and turns it back on', async () => {
    await openEditDrawer(makeBroadcast({ tracking_mode: 'no_tracking' }))

    await goToTab('2. Web Analytics')
    expect(noTrackingCheckbox()).toBeChecked()
    await userEvent.click(noTrackingCheckbox())
    await save()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(updatePayload().tracking_mode).toBe('inherit')
  })

  it('turns off and locks the automatic winner when the broadcast is not tracked', async () => {
    await openEditDrawer(
      makeBroadcast({
        test_settings: {
          enabled: true,
          sample_percentage: 50,
          auto_send_winner: true,
          auto_send_winner_metric: 'open_rate',
          test_duration_hours: 2,
          variations: [
            { variation_name: 'A', template_id: 'tmpl1' },
            { variation_name: 'B', template_id: 'tmpl2' }
          ]
        }
      } as Partial<Broadcast>)
    )

    await goToTab('2. Web Analytics')
    await userEvent.click(noTrackingCheckbox())
    await goToTab('4. Content')

    const autoWinner = within(
      screen.getByText('Automatically send winner').closest('.ant-form-item') as HTMLElement
    ).getByRole('switch')
    expect(autoWinner).not.toBeChecked()
    expect(autoWinner).toBeDisabled()

    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(updatePayload().test_settings.auto_send_winner).toBe(false)
    expect(updatePayload().tracking_mode).toBe('no_tracking')
  })

  it('warns that only consenting contacts count when unknown contacts are not tracked', async () => {
    const strictWorkspace = {
      ...workspace,
      settings: {
        ...workspace.settings,
        email_tracking: { opens_enabled: true, clicks_enabled: true, unknown_consent: 'no_track' }
      }
    } as unknown as Workspace
    renderDrawer(
      <UpsertBroadcastDrawer
        workspace={strictWorkspace}
        broadcast={makeBroadcast({
          test_settings: {
            enabled: true,
            sample_percentage: 50,
            auto_send_winner: false,
            variations: [
              { variation_name: 'A', template_id: 'tmpl1' },
              { variation_name: 'B', template_id: 'tmpl2' }
            ]
          }
        } as Partial<Broadcast>)}
        lists={lists}
      />
    )
    await userEvent.click(screen.getByRole('button', { name: /Edit Broadcast/i }))
    await goToTab('4. Content')

    expect(
      screen.getByText(/only recipients who agreed to tracking count in the test results/i)
    ).toBeInTheDocument()
  })

  it('says nothing about consent when unknown contacts are tracked', async () => {
    await openEditDrawer(
      makeBroadcast({
        test_settings: {
          enabled: true,
          sample_percentage: 50,
          auto_send_winner: false,
          variations: [
            { variation_name: 'A', template_id: 'tmpl1' },
            { variation_name: 'B', template_id: 'tmpl2' }
          ]
        }
      } as Partial<Broadcast>)
    )
    await goToTab('4. Content')

    expect(
      screen.queryByText(/only recipients who agreed to tracking count in the test results/i)
    ).not.toBeInTheDocument()
  })
})

// Switching the exclusion off is how a notice every member must receive is sent (issue #484);
// the switch says what else it changes: the emails carry no List-Unsubscribe header.
describe('UpsertBroadcastDrawer unsubscribed recipients', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('explains that including unsubscribed contacts drops the List-Unsubscribe header', async () => {
    await openEditDrawer(makeBroadcast())

    expect(screen.getByText('Exclude unsubscribed recipients')).toBeInTheDocument()
    expect(
      screen.getByText(/carry no List-Unsubscribe header, so mail clients show no Unsubscribe button/)
    ).toBeInTheDocument()
  })
})

// A variation can send from another sender than the one its template names. The broadcast goes
// out through the workspace's marketing provider, so only that provider's senders are offered.
const senderWorkspace = {
  ...workspace,
  settings: { ...workspace.settings, marketing_email_provider_id: 'int-marketing' },
  integrations: [
    {
      id: 'int-transactional',
      name: 'Transactional',
      type: 'email',
      email_provider: {
        kind: 'smtp',
        rate_limit_per_minute: 25,
        senders: [{ id: 'sender-alerts', email: 'alerts@example.com', name: 'Alerts', is_default: true }]
      }
    },
    {
      id: 'int-marketing',
      name: 'Marketing',
      type: 'email',
      email_provider: {
        kind: 'ses',
        rate_limit_per_minute: 25,
        senders: [
          { id: 'sender-hello', email: 'hello@example.com', name: 'Hello', is_default: true },
          { id: 'sender-support', email: 'support@example.com', name: 'Support', is_default: false }
        ]
      }
    }
  ]
} as unknown as Workspace

const HELLO = 'Hello <hello@example.com>'
const SUPPORT = 'Support <support@example.com>'

const singleVariation = (senderId?: string) =>
  makeBroadcast({
    test_settings: {
      enabled: false,
      sample_percentage: 50,
      auto_send_winner: false,
      variations: [{ variation_name: 'default', template_id: 'tmpl1', sender_id: senderId }]
    }
  } as Partial<Broadcast>)

const abTest = (variations: { template_id: string; sender_id?: string }[]) =>
  makeBroadcast({
    test_settings: {
      enabled: true,
      sample_percentage: 50,
      auto_send_winner: false,
      variations: variations.map((variation, i) => ({
        variation_name: String.fromCharCode(65 + i),
        ...variation
      }))
    }
  } as Partial<Broadcast>)

// The sender select of a variation, found through its label: "Sender", numbered once A/B testing
// lists several variations.
const senderSelect = (index = 0) => {
  const label = screen.getAllByText(/^Sender/, { selector: 'label' })[index]
  return within(label.closest('.ant-form-item') as HTMLElement).getByRole('combobox')
}

const optionContents = () =>
  Array.from(document.querySelectorAll<HTMLElement>('.ant-select-item-option-content'))

// Opens the sender select and returns its options in the order they are listed. Only one select
// is opened per test, so the options in the page are the ones of that select.
const openSenderOptions = async (index = 0) => {
  await userEvent.click(senderSelect(index))
  await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
  return optionContents()
}

const chooseSender = async (option: string, index = 0) => {
  const options = await openSenderOptions(index)
  await userEvent.click(options.find((o) => o.textContent === option) as HTMLElement)
}

const variationsSent = () => updatePayload().test_settings.variations

describe('UpsertBroadcastDrawer sender', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    ;(broadcastApi.update as Mock).mockResolvedValue({ broadcast: {} })
  })

  it('lists the template sender first, then the senders of every integration a marketing send can use', async () => {
    await openEditDrawer(singleVariation(), senderWorkspace)
    await goToTab('4. Content')

    const options = await openSenderOptions()

    // The senders of the marketing provider first, then those of the other usable
    // integration, grouped by the integration they send through.
    expect(options.map((option) => option.textContent)).toEqual([
      'Template sender',
      HELLO,
      SUPPORT,
      'Alerts <alerts@example.com>'
    ])
    const groups = Array.from(document.querySelectorAll<HTMLElement>('.ant-select-item-group'))
    expect(groups.map((group) => group.textContent)).toEqual(['Marketing', 'Transactional'])
  })

  it('offers only the template sender when the workspace has no marketing provider senders', async () => {
    await openEditDrawer(singleVariation())
    await goToTab('4. Content')

    const options = await openSenderOptions()

    expect(options.map((option) => option.textContent)).toEqual(['Template sender'])
  })

  it('shows "Template sender" while the variation has no sender of its own', async () => {
    await openEditDrawer(singleVariation(), senderWorkspace)
    await goToTab('4. Content')

    const select = senderSelect().closest('.ant-select') as HTMLElement
    expect(within(select).getByText('Template sender')).toBeInTheDocument()
  })

  it('saves the sender chosen for the variation', async () => {
    await openEditDrawer(singleVariation(), senderWorkspace)
    await goToTab('4. Content')

    await chooseSender(SUPPORT)
    await save()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(variationsSent()[0].sender_id).toBe('sender-support')
  })

  it('shows the sender stored on a broadcast and sends it back when the broadcast is saved', async () => {
    await openEditDrawer(singleVariation('sender-hello'), senderWorkspace)
    await goToTab('4. Content')

    const select = senderSelect().closest('.ant-select') as HTMLElement
    expect(within(select).getByText(HELLO)).toBeInTheDocument()

    await save()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(variationsSent()[0].sender_id).toBe('sender-hello')
  })

  it('sends no sender once the user goes back to "Template sender"', async () => {
    await openEditDrawer(singleVariation('sender-hello'), senderWorkspace)
    await goToTab('4. Content')

    await chooseSender('Template sender')
    await save()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(variationsSent()[0].sender_id).toBeUndefined()
  })

  it('offers a sender select on every A/B variation and saves the choice of each', async () => {
    await openEditDrawer(
      abTest([{ template_id: 'tmpl1' }, { template_id: 'tmpl2' }]),
      senderWorkspace
    )
    await goToTab('4. Content')

    expect(screen.getAllByText(/^Sender/, { selector: 'label' })).toHaveLength(2)

    await chooseSender(SUPPORT, 1)
    await save()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(variationsSent()[0].sender_id).toBeUndefined()
    expect(variationsSent()[1].sender_id).toBe('sender-support')
  })

  it('numbers the senders of the A/B variations from 1', async () => {
    await openEditDrawer(
      abTest([{ template_id: 'tmpl1' }, { template_id: 'tmpl2' }]),
      senderWorkspace
    )
    await goToTab('4. Content')

    expect(screen.getByText('Sender 1', { selector: 'label' })).toBeInTheDocument()
    expect(screen.getByText('Sender 2', { selector: 'label' })).toBeInTheDocument()
  })

  // A row keeps the key it was given when an earlier one is removed, so numbering by the key
  // left "Sender 2" and "Template 2" on the first row of what remained.
  it('numbers the senders and templates by their row once a variation is removed', async () => {
    await openEditDrawer(
      abTest([{ template_id: 'tmpl1' }, { template_id: 'tmpl2' }, { template_id: 'tmpl3' }]),
      senderWorkspace
    )
    await goToTab('4. Content')

    await userEvent.click(screen.getAllByRole('button', { name: /delete/i })[0])
    await userEvent.click(await screen.findByRole('button', { name: 'Yes' }))

    await waitFor(() =>
      expect(screen.getAllByText(/^Sender/, { selector: 'label' })).toHaveLength(2)
    )
    // The first variation is the one that went
    expect(
      screen.getAllByTestId('template-selector').map((input) => (input as HTMLInputElement).value)
    ).toEqual(['tmpl2', 'tmpl3'])
    expect(screen.getByText('Sender 1', { selector: 'label' })).toBeInTheDocument()
    expect(screen.getByText('Sender 2', { selector: 'label' })).toBeInTheDocument()
    expect(screen.queryByText('Sender 3', { selector: 'label' })).not.toBeInTheDocument()
    expect(screen.getByText('Template 1', { selector: 'label' })).toBeInTheDocument()
    expect(screen.getByText('Template 2', { selector: 'label' })).toBeInTheDocument()
    expect(screen.queryByText('Template 3', { selector: 'label' })).not.toBeInTheDocument()
  })

  // The marketing provider is the one a send resolves to before its sender routes it;
  // when it cannot be found there is nothing to send through, so the select holds only
  // "Template sender" — the workspace keeps other integrations with senders, but a send
  // would fail before routing. A marketing provider that resolves but lists no senders
  // still routes a chosen sender to the integration that owns it, so those are offered.
  it.each([
    [
      'is not set',
      {
        settings: { ...senderWorkspace.settings, marketing_email_provider_id: undefined },
        integrations: senderWorkspace.integrations
      },
      ['Template sender']
    ],
    [
      'is not among the integrations of the workspace',
      {
        settings: { ...senderWorkspace.settings, marketing_email_provider_id: 'int-gone' },
        integrations: senderWorkspace.integrations
      },
      ['Template sender']
    ],
    [
      'has no email provider',
      {
        settings: senderWorkspace.settings,
        integrations: [
          ...(senderWorkspace.integrations ?? []).slice(0, 1),
          { id: 'int-marketing', name: 'Marketing', type: 'supabase' }
        ]
      },
      ['Template sender']
    ],
    [
      'lists no senders',
      {
        settings: senderWorkspace.settings,
        integrations: [
          ...(senderWorkspace.integrations ?? []).slice(0, 1),
          {
            id: 'int-marketing',
            name: 'Marketing',
            type: 'email',
            email_provider: { kind: 'ses', rate_limit_per_minute: 25 }
          }
        ]
      },
      ['Template sender', 'Alerts <alerts@example.com>']
    ]
  ])('offers the senders a send can use when the marketing provider %s', async (_, patch, want) => {
    const drawerWorkspace = { ...senderWorkspace, ...patch } as unknown as Workspace
    await openEditDrawer(singleVariation(), drawerWorkspace)
    await goToTab('4. Content')

    const options = await openSenderOptions()

    expect(options.map((option) => option.textContent)).toEqual(want)
  })

  it('offers the senders of a marketing provider the workspace gained after the drawer first rendered', async () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const broadcast = singleVariation()
    const drawerFor = (drawerWorkspace: Workspace) => (
      <QueryClientProvider client={queryClient}>
        <AntApp>
          <UpsertBroadcastDrawer workspace={drawerWorkspace} broadcast={broadcast} lists={lists} />
        </AntApp>
      </QueryClientProvider>
    )
    const { rerender } = render(drawerFor(workspace))
    rerender(drawerFor(senderWorkspace))
    await userEvent.click(screen.getByRole('button', { name: /Edit Broadcast/i }))
    await goToTab('4. Content')

    const options = await openSenderOptions()

    expect(options.map((option) => option.textContent)).toEqual([
      'Template sender',
      HELLO,
      SUPPORT,
      'Alerts <alerts@example.com>'
    ])
  })
})

describe('UpsertBroadcastDrawer single template', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    ;(broadcastApi.update as Mock).mockResolvedValue({ broadcast: {} })
  })

  const withoutTemplate = () =>
    makeBroadcast({
      test_settings: {
        enabled: false,
        sample_percentage: 50,
        auto_send_winner: false,
        variations: [{ variation_name: 'default', template_id: '' }]
      }
    } as Partial<Broadcast>)

  it('labels the template field and prompts to select a template', async () => {
    await openEditDrawer(singleVariation(), senderWorkspace)
    await goToTab('4. Content')

    expect(screen.getByText('Template', { selector: 'label' })).toBeInTheDocument()
    expect(screen.getByPlaceholderText('Select template')).toBeInTheDocument()
  })

  it('refuses to save without a template and marks the template field as required', async () => {
    await openEditDrawer(withoutTemplate(), senderWorkspace)

    await save()

    const field = screen
      .getByText('Template', { selector: 'label' })
      .closest('.ant-form-item') as HTMLElement
    // antd renders the message itself through a motion wrapper that jsdom never runs (the
    // ant-form-item-additional box stays empty), so the field's error state is the assertion.
    await waitFor(() => expect(field).toHaveClass('ant-form-item-has-error'))
    expect(broadcastApi.update).not.toHaveBeenCalled()
  })
})

describe('UpsertBroadcastDrawer duplicate template', () => {
  const duplicateMessage = 'This template is already used in another variation'

  beforeEach(() => {
    vi.clearAllMocks()
    ;(broadcastApi.update as Mock).mockResolvedValue({ broadcast: {} })
  })

  it('rejects the same template in two variations, whatever their senders', async () => {
    await openEditDrawer(
      abTest([
        { template_id: 'tmpl1', sender_id: 'sender-hello' },
        { template_id: 'tmpl1', sender_id: 'sender-support' }
      ]),
      senderWorkspace
    )

    await save()

    expect((await screen.findAllByText(duplicateMessage)).length).toBeGreaterThan(0)
    expect(broadcastApi.update).not.toHaveBeenCalled()
  })
})

// The classification fields: seeded from the stored broadcast, always sent (an
// explicit empty tag list is how the tags are cleared).
describe('UpsertBroadcastDrawer classification', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    ;(broadcastApi.update as Mock).mockResolvedValue({ broadcast: {} })
    ;(broadcastApi.create as Mock).mockResolvedValue({ broadcast: {} })
  })

  it('sends the stored category and tags through an edit that never touched them', async () => {
    await openEditDrawer(
      makeBroadcast({ category: 'promo', tags: ['q4', 'vip'] })
    )
    await save()

    expect(updatePayload().category).toBe('promo')
    expect(updatePayload().tags).toEqual(['q4', 'vip'])
  })

  // The server keeps the stored category when an update names none, so clearing the
  // field has to say so: an undefined value is dropped from the JSON and the category
  // the operator just cleared would come back.
  it('sends an empty category when the operator clears it on an edit', async () => {
    await openEditDrawer(makeBroadcast({ category: 'promo', tags: ['q4'] }))

    // The clear icon makes the field undefined (typing the text away makes it '').
    await userEvent.click(document.querySelector('.ant-select-clear') as HTMLElement)
    await save()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(updatePayload().category).toBe('')
    expect(updatePayload().tags).toEqual(['q4'])
  })

  it('explains the tags field and holds category and tags to the server limits', async () => {
    renderDrawer(<UpsertBroadcastDrawer workspace={workspace} lists={lists} tagSuggestions={['q4']} />)
    await userEvent.click(screen.getByRole('button', { name: /Create Broadcast/i }))

    expect(await screen.findByTestId('tags-hint')).toHaveTextContent(
      'Press Enter, comma or space to add a tag. Tags are saved in lowercase.'
    )
    expect(document.querySelector('input[maxlength="64"]')).not.toBeNull()
    expect(screen.queryByPlaceholderText('Category')).not.toBeInTheDocument()
    expect(screen.queryByPlaceholderText('Tags')).not.toBeInTheDocument()
  })

  it('creates a broadcast without a classification', async () => {
    renderDrawer(<UpsertBroadcastDrawer workspace={workspace} lists={lists} />)
    await userEvent.click(screen.getByRole('button', { name: /Create Broadcast/i }))

    await userEvent.type(
      screen.getByPlaceholderText('E.g. Weekly Newsletter - May 2023'),
      'New one'
    )
    await userEvent.click(screen.getByRole('combobox', { name: 'List' }))
    await userEvent.click(await screen.findByText('Newsletter'))

    // A new broadcast starts without a template, which the Content tab requires: until it is
    // filled the form refuses to submit and create is never reached.
    await goToTab('4. Content')
    await userEvent.type(await screen.findByPlaceholderText('Select template'), 'tmpl1')
    await userEvent.click(await screen.findByRole('button', { name: 'Save' }))

    await waitFor(() => expect(broadcastApi.create).toHaveBeenCalledTimes(1))
    const payload = (broadcastApi.create as Mock).mock.calls[0][0]
    expect(payload.category).toBeUndefined()
    expect(payload.tags).toEqual([])
  })

  it('offers the workspace categories as suggestions', async () => {
    renderDrawer(
      <UpsertBroadcastDrawer
        workspace={workspace}
        broadcast={makeBroadcast({ category: 'promo' })}
        lists={lists}
        categories={['promo', 'welcome']}
      />
    )
    await userEvent.click(screen.getByRole('button', { name: /Edit Broadcast/i }))

    // The stored category seeds the field, and the suggestions are offered.
    const categoryInput = screen.getByRole('combobox', { name: 'Category' })
    expect(categoryInput).toHaveValue('promo')
    await userEvent.click(categoryInput)
    // Ant Design renders each option twice (visible item and screen-reader list), so a
    // singular query would be ambiguous.
    expect((await screen.findAllByText('welcome')).length).toBeGreaterThan(0)
  })
})

// A variation can spread its recipients across several senders: the pool is saved in the
// variation next to sender_id, as the server reads it, and the save is refused while the pool is
// not one the server accepts
describe('UpsertBroadcastDrawer sender pool', () => {
  const ALERTS = 'Alerts <alerts@example.com>'
  const STICKY =
    'Sticky per player - each player always gets the same sender; best for reputation'

  beforeEach(() => {
    vi.clearAllMocks()
    ;(broadcastApi.update as Mock).mockResolvedValue({ broadcast: {} })
  })

  const pooled = (
    mode: 'sequential' | 'random' | 'sticky',
    senders: [string, number][],
    extra: Record<string, unknown> = {}
  ) => ({
    variation_name: 'default',
    template_id: 'tmpl1',
    sender_pool: { mode, senders: senders.map(([sender_id, weight]) => ({ sender_id, weight })) },
    ...extra
  })

  const withVariations = (variations: unknown[], enabled = false) =>
    makeBroadcast({
      test_settings: {
        enabled,
        sample_percentage: 50,
        auto_send_winner: false,
        variations
      }
    } as Partial<Broadcast>)

  // Opens the select named `name` (Ant gives each of the pool's selects an accessible name) and
  // clicks the option with this text. The control of the first variation is the one found.
  const pickFrom = async (name: string, option: string, index = 0) => {
    await userEvent.click(screen.getAllByRole('combobox', { name })[index])
    await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
    await userEvent.click(optionContents().find((o) => o.textContent === option) as HTMLElement)
  }

  const sendersChoice = (name: string, index = 0) => screen.getAllByRole('radio', { name })[index]

  const setWeight = async (sender: string, weight: number, index = 0) => {
    const input = screen.getAllByRole('spinbutton', { name: `Weight of ${sender}` })[index]
    await userEvent.clear(input)
    await userEvent.type(input, String(weight))
    await userEvent.tab()
  }

  const clickSave = async () => {
    await goToTab('4. Content')
    await userEvent.click(await screen.findByRole('button', { name: 'Save' }))
  }

  it('saves the pool in the variation as the server reads it, with no sender_id next to it', async () => {
    await openEditDrawer(singleVariation('sender-hello'), senderWorkspace)
    await goToTab('4. Content')

    await userEvent.click(sendersChoice('Sender pool'))
    await pickFrom('Add a sender to the pool', SUPPORT)
    await pickFrom('Pool mode', STICKY)
    await clickSave()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(variationsSent()).toHaveLength(1)
    expect(variationsSent()[0].sender_pool).toEqual({
      mode: 'sticky',
      senders: [
        { sender_id: 'sender-hello', weight: 50 },
        { sender_id: 'sender-support', weight: 50 }
      ]
    })
    expect(variationsSent()[0].sender_id).toBeUndefined()
    expect(JSON.parse(JSON.stringify(variationsSent()[0]))).not.toHaveProperty('sender_id')
  })

  it('splits three senders 34/33/33 and saves exactly that', async () => {
    await openEditDrawer(singleVariation(), senderWorkspace)
    await goToTab('4. Content')

    await userEvent.click(sendersChoice('Sender pool'))
    await pickFrom('Add a sender to the pool', HELLO)
    await pickFrom('Add a sender to the pool', SUPPORT)
    await pickFrom('Add a sender to the pool', ALERTS)
    await clickSave()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(variationsSent()[0].sender_pool).toEqual({
      mode: 'sequential',
      senders: [
        { sender_id: 'sender-hello', weight: 34 },
        { sender_id: 'sender-support', weight: 33 },
        { sender_id: 'sender-alerts', weight: 33 }
      ]
    })
  })

  it('shows a stored pool in its mode and weights, and saves it back as it was', async () => {
    const stored = pooled('random', [
      ['sender-hello', 30],
      ['sender-support', 70]
    ])
    await openEditDrawer(withVariations([stored]), senderWorkspace)
    await goToTab('4. Content')

    expect(sendersChoice('Sender pool')).toBeChecked()
    expect(screen.getByRole('spinbutton', { name: `Weight of ${HELLO}` })).toHaveValue('30%')
    expect(screen.getByRole('spinbutton', { name: `Weight of ${SUPPORT}` })).toHaveValue('70%')
    await clickSave()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(variationsSent()[0]).toMatchObject({
      template_id: 'tmpl1',
      sender_pool: stored.sender_pool
    })
  })

  it('does not save while the weights do not add up to 100, and says what they add up to', async () => {
    await openEditDrawer(
      withVariations([
        pooled('sequential', [
          ['sender-hello', 50],
          ['sender-support', 50]
        ])
      ]),
      senderWorkspace
    )
    await goToTab('4. Content')

    await setWeight(HELLO, 40)
    await clickSave()

    expect(await screen.findByText('Total: 90%. The weights must add up to 100%.')).toBeInTheDocument()
    await waitFor(() => expect(screen.getAllByText('Please check the form for errors.').length).toBeGreaterThan(0))
    expect(broadcastApi.update).not.toHaveBeenCalled()

    await setWeight(SUPPORT, 60)
    await clickSave()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalledTimes(1))
    expect(variationsSent()[0].sender_pool.senders).toEqual([
      { sender_id: 'sender-hello', weight: 40 },
      { sender_id: 'sender-support', weight: 60 }
    ])
  })

  it('does not save a pool of fewer than two senders', async () => {
    await openEditDrawer(singleVariation('sender-hello'), senderWorkspace)
    await goToTab('4. Content')

    await userEvent.click(sendersChoice('Sender pool'))
    expect(screen.getByText('A sender pool needs at least 2 senders')).toBeInTheDocument()
    await clickSave()

    await waitFor(() => expect(screen.getAllByText('Please check the form for errors.').length).toBeGreaterThan(0))
    expect(broadcastApi.update).not.toHaveBeenCalled()
  })

  it('saves a variation that went back to one sender with that sender and no pool', async () => {
    await openEditDrawer(
      withVariations([
        pooled('random', [
          ['sender-hello', 50],
          ['sender-support', 50]
        ])
      ]),
      senderWorkspace
    )
    await goToTab('4. Content')

    await userEvent.click(sendersChoice('One sender'))
    await chooseSender(SUPPORT)
    await clickSave()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(variationsSent()[0].sender_id).toBe('sender-support')
    expect(variationsSent()[0].sender_pool).toBeUndefined()
  })

  // A pool takes precedence over the sender of its variation: a variation that was stored with
  // both is not sent back with both, edited or not
  it('saves a variation stored with a pool and a sender_id without the sender_id', async () => {
    await openEditDrawer(
      withVariations([
        pooled(
          'sequential',
          [
            ['sender-hello', 50],
            ['sender-support', 50]
          ],
          { sender_id: 'sender-alerts' }
        )
      ]),
      senderWorkspace
    )
    await goToTab('4. Content')

    expect(sendersChoice('Sender pool')).toBeChecked()
    await clickSave()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(variationsSent()[0].sender_pool.senders).toHaveLength(2)
    expect(JSON.parse(JSON.stringify(variationsSent()[0]))).not.toHaveProperty('sender_id')
  })

  it('saves every A/B variation that has a pool without a sender_id, and keeps the sender_id of the others', async () => {
    await openEditDrawer(
      withVariations(
        [
          { variation_name: 'A', template_id: 'tmpl1', sender_id: 'sender-hello' },
          pooled(
            'random',
            [
              ['sender-hello', 50],
              ['sender-support', 50]
            ],
            { variation_name: 'B', template_id: 'tmpl2', sender_id: 'sender-alerts' }
          )
        ],
        true
      ),
      senderWorkspace
    )
    await goToTab('4. Content')

    await clickSave()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(variationsSent()[0].sender_id).toBe('sender-hello')
    expect(JSON.parse(JSON.stringify(variationsSent()[1]))).not.toHaveProperty('sender_id')
  })

  it('keeps the sender the variation had while the user tries a pool and goes back', async () => {
    await openEditDrawer(singleVariation('sender-support'), senderWorkspace)
    await goToTab('4. Content')

    await userEvent.click(sendersChoice('Sender pool'))
    await userEvent.click(sendersChoice('One sender'))
    await clickSave()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(variationsSent()[0].sender_id).toBe('sender-support')
    expect(variationsSent()[0].sender_pool).toBeUndefined()
  })

  it('gives each A/B variation its own choice: a pool on one, a sender on the other', async () => {
    await openEditDrawer(
      withVariations(
        [
          { variation_name: 'A', template_id: 'tmpl1', sender_id: 'sender-hello' },
          pooled('sticky', [
            ['sender-hello', 25],
            ['sender-support', 75]
          ], { variation_name: 'B', template_id: 'tmpl2' })
        ],
        true
      ),
      senderWorkspace
    )
    await goToTab('4. Content')

    expect(screen.getAllByRole('radio', { name: 'Sender pool' })).toHaveLength(2)
    expect(sendersChoice('One sender', 0)).toBeChecked()
    expect(sendersChoice('Sender pool', 1)).toBeChecked()
    await clickSave()

    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(variationsSent()[0].sender_id).toBe('sender-hello')
    expect(variationsSent()[0].sender_pool).toBeUndefined()
    expect(variationsSent()[1].sender_pool).toEqual({
      mode: 'sticky',
      senders: [
        { sender_id: 'sender-hello', weight: 25 },
        { sender_id: 'sender-support', weight: 75 }
      ]
    })
    expect(variationsSent()[1].sender_id).toBeUndefined()
  })

  it('refuses the save when a pool on any A/B variation is not one the server accepts', async () => {
    await openEditDrawer(
      withVariations(
        [
          pooled('random', [
            ['sender-hello', 50],
            ['sender-support', 50]
          ]),
          pooled('random', [
            ['sender-hello', 50],
            ['sender-support', 30]
          ], { variation_name: 'B', template_id: 'tmpl2' })
        ],
        true
      ),
      senderWorkspace
    )
    await goToTab('4. Content')

    await clickSave()

    expect(await screen.findByText(/^Total: 80%/)).toBeInTheDocument()
    await waitFor(() => expect(screen.getAllByText('Please check the form for errors.').length).toBeGreaterThan(0))
    expect(broadcastApi.update).not.toHaveBeenCalled()
  })

  it('counts the pool as an unsaved change', async () => {
    await openEditDrawer(singleVariation('sender-hello'), senderWorkspace)
    await goToTab('4. Content')

    await userEvent.click(sendersChoice('Sender pool'))
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))

    expect(await screen.findByText('You have unsaved changes. Are you sure you want to close this drawer?')).toBeInTheDocument()
  })
})

describe('UpsertBroadcastDrawer night pause', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    ;(broadcastApi.update as Mock).mockResolvedValue({ broadcast: {} })
    vi.mocked(nightPauseApi.list).mockResolvedValue({
      workspace: {
        rule: { mode: 'hours', from: '01:00', to: '08:00', time_zone: 'Australia/Brisbane' },
        in_force: { mode: 'hours', from: '01:00', to: '08:00', source: 'workspace', paused_now: false }
      },
      items: []
    })
  })

  it('does not name a pause nobody changed, so the stored one stays', async () => {
    await openEditDrawer(makeBroadcast({ night_pause: { mode: 'hours', from: '22:00', to: '09:00' } }))
    await goToTab('2. Web Analytics')
    expect(await screen.findByTestId('broadcast-night-pause')).toHaveTextContent('Pauses 22:00 to 09:00, set on this broadcast.')
    await save()
    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(updatePayload()).not.toHaveProperty('night_pause')
  })

  it('saves a changed pause with the broadcast, and follow to remove it', async () => {
    await openEditDrawer(makeBroadcast({ night_pause: { mode: 'never' } }))
    await goToTab('2. Web Analytics')
    await userEvent.click(await screen.findByRole('radio', { name: 'Follow the sender' }))
    await save()
    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(updatePayload().night_pause).toEqual({ mode: 'follow' })
    // Read once for the form, and again after the save: what every page knows of the pauses was out of date.
    await waitFor(() => expect(nightPauseApi.list).toHaveBeenCalledTimes(2))
  })

  it('sends nothing of it to a server that has none', async () => {
    vi.mocked(nightPauseApi.list).mockRejectedValue(new Error('404'))
    await openEditDrawer(makeBroadcast())
    await save()
    await waitFor(() => expect(broadcastApi.update).toHaveBeenCalled())
    expect(updatePayload()).not.toHaveProperty('night_pause')
  })
})
