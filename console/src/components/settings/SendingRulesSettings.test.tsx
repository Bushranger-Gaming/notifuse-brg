import '../../__tests__/resizeObserverMock'
import type { ReactNode } from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App } from 'antd'
import { SendingRulesSettings } from './SendingRulesSettings'
import { DEFAULT_SENDING_RULES } from '../../hooks/useSendingRules'
import { workspaceService } from '../../services/api/workspace'
import { nightPauseApi } from '../../services/api/nightPause'
import type { GetSendingRulesResponse, SendingRules, Workspace } from '../../services/api/types'

vi.mock('../../services/api/workspace', () => ({
  workspaceService: {
    getSendingRules: vi.fn(),
    updateSendingRules: vi.fn(),
    applyDefaultThrottle: vi.fn(),
    get: vi.fn()
  }
}))

vi.mock('../../services/api/nightPause', () => ({ nightPauseApi: { list: vi.fn(), set: vi.fn() } }))
// The switch above the form has its own tests (components/marketing_pause)
vi.mock('../marketing_pause/PauseAllCard', () => ({ PauseAllCard: () => <div data-testid="card-pause-all" /> }))

const clone = <T,>(value: T): T => JSON.parse(JSON.stringify(value))

// The rules in force differ from the defaults in every section, so a form that loaded the
// defaults, or kept one of its own, would show a different number than the server's.
const savedRules = (): SendingRules => ({
  deliverability_thresholds: {
    complaint_amber_pct: 0.2,
    complaint_red_pct: 0.4,
    hard_bounce_amber_pct: 3,
    hard_bounce_red_pct: 6
  },
  bounce_alert: { enabled: true, rate_pct: 4, min_sent: 300 },
  soft_bounce_rule: { enabled: false, count: 5, window_days: 14 },
  signup_alert: { enabled: false },
  auto_slowdown: { enabled: true, trigger_421_pct: 5, factor: 0.5, duration_minutes: 30 },
  default_integration_throttle: {
    rate_limit_per_minute: 10,
    throttle: {
      enabled: true,
      per_destination: true,
      max_per_window: 80,
      window_seconds: 900,
      spread_randomly: false,
      group_limits: { gmail: 12, yahoo: 8 }
    }
  },
  night_pause: { mode: 'hours', from: '00:00', to: '07:00', time_zone: 'Australia/Brisbane' }
})

const response = (rules: SendingRules = savedRules()): GetSendingRulesResponse => ({
  sending_rules: clone(rules),
  defaults: clone(DEFAULT_SENDING_RULES)
})

const emailIntegration = (id: string) => ({
  id,
  name: `Mail ${id}`,
  type: 'email',
  email_provider: { kind: 'smtp', senders: [], rate_limit_per_minute: 25 }
})

const makeWorkspace = (
  integrations: unknown[] = [emailIntegration('a'), emailIntegration('b')],
  id = 'ws1'
) => ({ id, name: 'Acme', settings: {}, integrations }) as unknown as Workspace

const Wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
    <App>{children}</App>
  </QueryClientProvider>
)

interface RenderOptions {
  isOwner?: boolean
  workspace?: Workspace
  rules?: SendingRules
}

const renderPage = async ({ isOwner = true, workspace = makeWorkspace(), rules }: RenderOptions = {}) => {
  vi.mocked(workspaceService.getSendingRules).mockResolvedValue(response(rules))
  vi.mocked(nightPauseApi.list).mockResolvedValue({
    workspace: {
      rule: { mode: 'hours', from: '00:00', to: '07:00', time_zone: 'Australia/Brisbane' },
      in_force: { mode: 'hours', from: '00:00', to: '07:00', source: 'workspace', paused_now: false }
    },
    items: [
      { type: 'sender', id: 'send.example.com', name: 'send.example.com', night_pause: { mode: 'hours', from: '22:00', to: '09:00' } },
      { type: 'automation', id: 'f1', name: 'Welcome series', night_pause: { mode: 'never' } }
    ]
  })
  const onWorkspaceUpdate = vi.fn()
  const user = userEvent.setup()
  render(
    <SendingRulesSettings workspace={workspace} isOwner={isOwner} onWorkspaceUpdate={onWorkspaceUpdate} />,
    { wrapper: Wrapper }
  )
  // The form is filled from the server's answer: wait for one of its numbers.
  await waitFor(() => expect(field('Alert at a bounce rate of')).toHaveValue('4'))
  return { user, onWorkspaceUpdate }
}

// The form item of the field labelled `label`.
const item = (label: string) =>
  screen.getByText(label, { selector: 'label' }).closest('.ant-form-item') as HTMLElement
const field = (label: string) => within(item(label)).getByRole('spinbutton')
const toggle = (label: string) => within(item(label)).getByRole('switch')

const typeInto = async (user: ReturnType<typeof userEvent.setup>, label: string, value: string) => {
  const input = field(label)
  await user.clear(input)
  await user.type(input, value)
}

// What the page handed to updateSendingRules on Save.
const savedDocument = async (): Promise<SendingRules> => {
  await waitFor(() => expect(workspaceService.updateSendingRules).toHaveBeenCalledTimes(1))
  const request = vi.mocked(workspaceService.updateSendingRules).mock.calls[0][0]
  expect(request.workspace_id).toBe('ws1')
  return request.sending_rules
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(workspaceService.updateSendingRules).mockImplementation(async ({ sending_rules }) => ({
    status: 'success',
    sending_rules
  }))
})

describe('SendingRulesSettings — what is shown', () => {
  it('groups the fields into the five cards and loads the values the server holds', async () => {
    await renderPage()

    for (const id of [
      'card-deliverability',
      'card-bounce-handling',
      'card-alerts',
      'card-auto-slowdown',
      'card-default-integration'
    ]) {
      expect(screen.getByTestId(id)).toBeInTheDocument()
    }
    expect(screen.getByText('Deliverability page colours')).toBeInTheDocument()
    expect(screen.getByText('Bounce handling')).toBeInTheDocument()
    expect(screen.getByText('Alerts')).toBeInTheDocument()
    expect(screen.getByText('Automatic slowdown')).toBeInTheDocument()
    expect(screen.getByText('Default for new integrations')).toBeInTheDocument()

    expect(field('Complaint rate: amber from')).toHaveValue('0.2')
    expect(field('Complaint rate: red from')).toHaveValue('0.4')
    expect(field('Hard bounce rate: amber from')).toHaveValue('3')
    expect(field('Hard bounce rate: red from')).toHaveValue('6')
    expect(field('Alert at a bounce rate of')).toHaveValue('4')
    expect(field('Only after this many emails sent')).toHaveValue('300')
    expect(toggle('Treat repeated soft bounces as a bounce')).not.toBeChecked()
    expect(field('Soft bounces')).toHaveValue('5')
    expect(toggle('Sign-up alert')).not.toBeChecked()
    expect(field('Slow down at a refusal rate of')).toHaveValue('5')
    expect(field('Keep this share of the limit')).toHaveValue('0.5')
    expect(field('Slowdown lasts (minutes)')).toHaveValue('30')
    expect(field('Rate limit (emails per minute)')).toHaveValue('10')
    expect(toggle('Enable throttling')).toBeChecked()
    expect(field('Maximum emails per window')).toHaveValue('80')
    expect(field('Gmail')).toHaveValue('12')
    expect(field('Microsoft')).toHaveValue('')
    expect(field('Yahoo')).toHaveValue('8')
  })

  it('says which component acts on each rule', async () => {
    await renderPage()

    expect(screen.getByText(/Read by the Deliverability page/)).toBeInTheDocument()
    expect(screen.getAllByText(/Read by the CRM sync every run/).length).toBeGreaterThanOrEqual(4)
    expect(screen.getByText(/Read by Notifuse when the integration is created/)).toBeInTheDocument()
  })

  it('loads the rules of the workspace it is shown for', async () => {
    await renderPage()
    expect(workspaceService.getSendingRules).toHaveBeenCalledWith('ws1')
  })

})

describe('SendingRulesSettings — saving', () => {
  it('saves the whole document, with what was edited changed and nothing else', async () => {
    const { user } = await renderPage()

    await typeInto(user, 'Alert at a bounce rate of', '6.5')
    await user.click(toggle('Sign-up alert'))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    const document = await savedDocument()
    const expected = savedRules()
    expected.bounce_alert.rate_pct = 6.5
    expected.signup_alert.enabled = true
    expect(document).toEqual(expected)
    await waitFor(() => expect(screen.getByText('Sending rules saved')).toBeInTheDocument())
  })

  it('sends the destination limits that have a number and leaves out the empty ones', async () => {
    const { user } = await renderPage()

    await typeInto(user, 'Microsoft', '20')
    await user.clear(field('Gmail'))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    const throttle = (await savedDocument()).default_integration_throttle.throttle
    expect(throttle.group_limits).toEqual({ microsoft: 20, yahoo: 8 })
    expect(throttle.window_seconds).toBe(900)
    expect(throttle.max_per_window).toBe(80)
  })

  it('keeps the limits of the destinations while per destination is off, hidden but not lost', async () => {
    const { user } = await renderPage()

    await user.click(toggle('Per destination'))
    // Hidden by style and not unmounted, which is what keeps them in what the form submits; the
    // test environment does not compute styles, so it is the style that is read.
    await waitFor(() =>
      expect(screen.getByTestId('default-throttle-group-limits').style.display).toBe('none')
    )
    await user.click(screen.getByRole('button', { name: 'Save' }))

    const throttle = (await savedDocument()).default_integration_throttle.throttle
    expect(throttle.per_destination).toBe(false)
    expect(throttle.group_limits).toEqual({ gmail: 12, yahoo: 8 })
  })

  it('saves a throttle that is switched off without asking for its numbers', async () => {
    const { user } = await renderPage()

    await user.clear(field('Maximum emails per window'))
    await user.click(toggle('Enable throttling'))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    const throttle = (await savedDocument()).default_integration_throttle.throttle
    expect(throttle.enabled).toBe(false)
    // The server reads nothing from a disabled block, and takes a number it can read back.
    expect(throttle.max_per_window).toBe(DEFAULT_SENDING_RULES.default_integration_throttle.throttle.max_per_window)
  })


  it('shows the server\'s refusal and keeps the edits', async () => {
    vi.mocked(workspaceService.updateSendingRules).mockRejectedValue(
      new Error('Only workspace owners can change the sending rules')
    )
    const { user } = await renderPage()

    await typeInto(user, 'Alert at a bounce rate of', '9')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(await screen.findByText('Only workspace owners can change the sending rules')).toBeInTheDocument()
    expect(field('Alert at a bounce rate of')).toHaveValue('9')
  })
})

describe('SendingRulesSettings — validation', () => {
  it('refuses a red number that does not clear the amber one, and saves nothing', async () => {
    const { user } = await renderPage()

    await typeInto(user, 'Complaint rate: red from', '0.1')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(await screen.findByText('Enter a number above the amber one, at most 100')).toBeInTheDocument()
    expect(workspaceService.updateSendingRules).not.toHaveBeenCalled()
  })

  it('takes 100 as the top of the range for a red number', async () => {
    const { user } = await renderPage()

    await typeInto(user, 'Hard bounce rate: red from', '100')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect((await savedDocument()).deliverability_thresholds.hard_bounce_red_pct).toBe(100)
  })

  it('refuses an amber number of zero', async () => {
    const { user } = await renderPage()

    await typeInto(user, 'Hard bounce rate: amber from', '0')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(await screen.findByText('Enter a number above 0')).toBeInTheDocument()
    expect(workspaceService.updateSendingRules).not.toHaveBeenCalled()
  })

  it('refuses a bounce alert rate of zero and an empty minimum', async () => {
    const { user } = await renderPage()

    await typeInto(user, 'Alert at a bounce rate of', '0')
    await user.clear(field('Only after this many emails sent'))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(await screen.findByText('Enter a number above 0, at most 100')).toBeInTheDocument()
    expect(await screen.findByText('Enter a whole number from 1 to 10,000,000')).toBeInTheDocument()
    expect(workspaceService.updateSendingRules).not.toHaveBeenCalled()
  })

  it('never sends a slowdown factor below what the slowdown API takes', async () => {
    const { user } = await renderPage()

    await typeInto(user, 'Keep this share of the limit', '0.01')
    await user.click(screen.getByRole('button', { name: 'Save' }))

    // The input holds its own minimum, so the number that reaches the document is the bound.
    expect((await savedDocument()).auto_slowdown.factor).toBe(0.05)
  })

  it('asks for a whole number of at least 1 for the default throttle while it is on', async () => {
    const { user } = await renderPage()

    await user.clear(field('Maximum emails per window'))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(await screen.findByText('Enter a whole number of at least 1')).toBeInTheDocument()
    expect(workspaceService.updateSendingRules).not.toHaveBeenCalled()
  })
})

describe('SendingRulesSettings — reset to defaults', () => {
  it('puts the server\'s defaults in the form and waits for Save', async () => {
    const { user } = await renderPage()

    await user.click(screen.getByRole('button', { name: 'Reset to defaults' }))

    await waitFor(() => expect(field('Alert at a bounce rate of')).toHaveValue('3'))
    expect(field('Complaint rate: amber from')).toHaveValue('0.1')
    expect(field('Rate limit (emails per minute)')).toHaveValue('6')
    expect(toggle('Sign-up alert')).toBeChecked()
    expect(field('Microsoft')).toHaveValue('20')
    expect(field('Gmail')).toHaveValue('15')
    expect(workspaceService.updateSendingRules).not.toHaveBeenCalled()

    await user.click(screen.getByRole('button', { name: 'Save' }))
    // The page saves the rules it shows. The two of the 5% stop are not on it: the save leaves them
    // out, and the server keeps what is stored.
    const shown: Partial<SendingRules> = clone(DEFAULT_SENDING_RULES)
    delete shown.bounce_stop_scope
    delete shown.bounce_stop_skip_platforms
    const saved = await savedDocument()
    expect(saved).toEqual(shown)
    expect(Object.keys(saved)).not.toContain('bounce_stop_scope')
    expect(Object.keys(saved)).not.toContain('bounce_stop_skip_platforms')
  })

  it('drops the limits of a destination the defaults give none', async () => {
    const withoutOther = clone(DEFAULT_SENDING_RULES)
    delete withoutOther.default_integration_throttle.throttle.group_limits?.other
    vi.mocked(workspaceService.getSendingRules).mockResolvedValue({
      sending_rules: savedRules(),
      defaults: withoutOther
    })
    const user = userEvent.setup()
    render(<SendingRulesSettings workspace={makeWorkspace()} isOwner onWorkspaceUpdate={vi.fn()} />, {
      wrapper: Wrapper
    })
    await waitFor(() => expect(field('Alert at a bounce rate of')).toHaveValue('4'))
    await typeInto(user, 'Other', '40')

    await user.click(screen.getByRole('button', { name: 'Reset to defaults' }))
    await waitFor(() => expect(field('Gmail')).toHaveValue('15'))

    expect(field('Other')).toHaveValue('')
  })
})

describe('SendingRulesSettings — not an owner', () => {
  it('shows what is in force, read-only, with a note and no way to change it', async () => {
    await renderPage({ isOwner: false })

    expect(
      screen.getByText('Only workspace owners can change the sending rules. You can see what is in force.')
    ).toBeInTheDocument()
    expect(field('Alert at a bounce rate of')).toHaveValue('4')
    for (const label of ['Complaint rate: amber from', 'Alert at a bounce rate of', 'Soft bounces', 'Maximum emails per window', 'Gmail']) {
      expect(field(label)).toBeDisabled()
    }
    for (const label of ['Sign-up alert', 'Daily bounce rate alert', 'Enable throttling', 'Per destination']) {
      expect(toggle(label)).toBeDisabled()
    }
    expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Reset to defaults' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Apply to all email integrations' })).not.toBeInTheDocument()
  })

  it('does not offer a switched-off rule\'s numbers for editing to an owner either', async () => {
    await renderPage()

    // Soft bounce rule is off in the saved rules: its numbers are readable and locked.
    expect(field('Soft bounces')).toBeDisabled()
    expect(field('Window (days)')).toBeDisabled()
    expect(field('Alert at a bounce rate of')).toBeEnabled()
  })
})

describe('SendingRulesSettings — apply to all email integrations', () => {
  const applyButton = () => screen.getByRole('button', { name: 'Apply to all email integrations' })

  it('lists how many integrations change in a confirm dialog, and writes only when confirmed', async () => {
    vi.mocked(workspaceService.applyDefaultThrottle).mockResolvedValue({
      status: 'success',
      email_integrations: 2,
      updated: 1,
      integration_ids: ['a']
    })
    vi.mocked(workspaceService.get).mockResolvedValue({ workspace: makeWorkspace() })
    const { user, onWorkspaceUpdate } = await renderPage()

    await user.click(applyButton())

    expect(await screen.findByText('Apply to all email integrations?')).toBeInTheDocument()
    expect(
      screen.getByText(/This sets the rate limit and throttle of 2 email integrations to the values saved above/)
    ).toBeInTheDocument()
    expect(workspaceService.applyDefaultThrottle).not.toHaveBeenCalled()

    await user.click(screen.getByRole('button', { name: 'Apply' }))

    await waitFor(() => expect(workspaceService.applyDefaultThrottle).toHaveBeenCalledWith('ws1'))
    expect(await screen.findByText('Updated 1 of 2 email integrations')).toBeInTheDocument()
    // The integrations changed on the server, so the workspace the settings page holds is read again.
    await waitFor(() => expect(onWorkspaceUpdate).toHaveBeenCalledTimes(1))
    expect(workspaceService.get).toHaveBeenCalledWith('ws1')
  })

  it('writes nothing when the dialog is cancelled', async () => {
    const { user } = await renderPage()

    await user.click(applyButton())
    await user.click(await screen.findByRole('button', { name: 'Cancel' }))

    expect(workspaceService.applyDefaultThrottle).not.toHaveBeenCalled()
  })

  it('names one integration in the singular', async () => {
    const { user } = await renderPage({ workspace: makeWorkspace([emailIntegration('a'), { id: 'llm', name: 'LLM', type: 'llm' }]) })

    await user.click(applyButton())

    expect(
      await screen.findByText(/This sets the rate limit and throttle of 1 email integration to the values saved above/)
    ).toBeInTheDocument()
  })

  it('applies what is saved, so it waits while the form has edits that are not', async () => {
    const { user } = await renderPage()

    await user.click(toggle('Sign-up alert'))

    await waitFor(() => expect(applyButton()).toBeDisabled())
    expect(screen.getByText('Save your changes first: this applies what is saved.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(applyButton()).toBeEnabled())
  })

  it('is not offered where there is no email integration to apply it to', async () => {
    await renderPage({ workspace: makeWorkspace([{ id: 'llm', name: 'LLM', type: 'llm' }]) })

    expect(applyButton()).toBeDisabled()
    expect(screen.getByText('This workspace has no email integrations yet.')).toBeInTheDocument()
  })

  it('shows the server\'s refusal and does not refresh the workspace', async () => {
    vi.mocked(workspaceService.applyDefaultThrottle).mockRejectedValue(new Error('Only workspace owners can apply the default throttle'))
    const { user, onWorkspaceUpdate } = await renderPage()

    await user.click(applyButton())
    await user.click(await screen.findByRole('button', { name: 'Apply' }))

    expect(await screen.findByText('Only workspace owners can apply the default throttle')).toBeInTheDocument()
    expect(onWorkspaceUpdate).not.toHaveBeenCalled()
  })
})

// Edits belong to the workspace they were made in. The settings page can be moved to another
// workspace with the form dirty, and the form must then show that workspace's rules and write
// to it only what was loaded for it.
describe('SendingRulesSettings — another workspace', () => {
  const secondRules = (): SendingRules => {
    const rules = savedRules()
    rules.bounce_alert.rate_pct = 8
    return rules
  }

  const renderTwoWorkspaces = async () => {
    vi.mocked(workspaceService.getSendingRules).mockImplementation(async (id: string) =>
      response(id === 'ws2' ? secondRules() : savedRules())
    )
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>
        <App>{children}</App>
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    const view = (workspaceId: string) => (
      <SendingRulesSettings workspace={makeWorkspace(undefined, workspaceId)} isOwner onWorkspaceUpdate={vi.fn()} />
    )
    const { rerender } = render(view('ws1'), { wrapper })
    await waitFor(() => expect(field('Alert at a bounce rate of')).toHaveValue('4'))
    return { user, switchTo: (id: string) => rerender(view(id)) }
  }

  it('shows the new workspace\'s rules and drops the edits made in the first', async () => {
    const { user, switchTo } = await renderTwoWorkspaces()
    await typeInto(user, 'Alert at a bounce rate of', '9')

    switchTo('ws2')

    await waitFor(() => expect(field('Alert at a bounce rate of')).toHaveValue('8'))
    expect(workspaceService.getSendingRules).toHaveBeenCalledWith('ws2')
    expect(screen.getByRole('button', { name: 'Apply to all email integrations' })).toBeEnabled()
  })

  it('writes to the workspace on screen what was loaded for it, never the first one\'s edits', async () => {
    const { user, switchTo } = await renderTwoWorkspaces()
    await typeInto(user, 'Alert at a bounce rate of', '9')
    switchTo('ws2')
    await waitFor(() => expect(field('Alert at a bounce rate of')).toHaveValue('8'))

    await user.click(screen.getByRole('button', { name: 'Save' }))

    const request = vi.mocked(workspaceService.updateSendingRules).mock.calls[0][0]
    expect(request.workspace_id).toBe('ws2')
    expect(request.sending_rules.bounce_alert.rate_pct).toBe(8)
  })

  it('does not put a save that finishes late into the form of the workspace moved to', async () => {
    const { user, switchTo } = await renderTwoWorkspaces()
    let finish: (value: { status: string; sending_rules: SendingRules }) => void = () => {}
    vi.mocked(workspaceService.updateSendingRules).mockReturnValue(
      new Promise((resolve) => {
        finish = resolve
      })
    )
    await typeInto(user, 'Alert at a bounce rate of', '9')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(workspaceService.updateSendingRules).toHaveBeenCalledTimes(1))

    switchTo('ws2')
    await waitFor(() => expect(field('Alert at a bounce rate of')).toHaveValue('8'))
    const saved = savedRules()
    saved.bounce_alert.rate_pct = 9
    finish({ status: 'success', sending_rules: saved })
    await screen.findByText('Sending rules saved')

    expect(field('Alert at a bounce rate of')).toHaveValue('8')
  })
})

describe('SendingRulesSettings — what the server will refuse', () => {
  const windowSelect = () => within(item('Window size')).getByRole('combobox')

  it('asks for a window size while the throttle is on and the saved one is not one it offers, and sends the one chosen', async () => {
    const rules = savedRules()
    rules.default_integration_throttle.throttle.window_seconds = 0 as never
    const { user } = await renderPage({ rules })

    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(await screen.findByText('Choose a window size')).toBeInTheDocument()
    expect(workspaceService.updateSendingRules).not.toHaveBeenCalled()

    await user.click(windowSelect())
    await user.click(await screen.findByTitle('5 minutes'))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect((await savedDocument()).default_integration_throttle.throttle.window_seconds).toBe(300)
  })

  it('never sends a window of 0 while the throttle is off either: the window of the defaults goes instead', async () => {
    const rules = savedRules()
    rules.default_integration_throttle.throttle.window_seconds = 0 as never
    rules.default_integration_throttle.throttle.enabled = false
    const { user } = await renderPage({ rules })

    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect((await savedDocument()).default_integration_throttle.throttle.window_seconds).toBe(
      DEFAULT_SENDING_RULES.default_integration_throttle.throttle.window_seconds
    )
    expect(screen.queryByText('Choose a window size')).not.toBeInTheDocument()
  })

  it('does not stop a save over a destination limit nobody can see, and leaves it out', async () => {
    const rules = savedRules()
    rules.default_integration_throttle.throttle.per_destination = false
    rules.default_integration_throttle.throttle.group_limits = { gmail: 0 as never, yahoo: 8 }
    const { user } = await renderPage({ rules })

    await user.click(screen.getByRole('button', { name: 'Save' }))

    const throttle = (await savedDocument()).default_integration_throttle.throttle
    expect(throttle.per_destination).toBe(false)
    expect(throttle.group_limits).toEqual({ yahoo: 8 })
    expect(screen.queryByText('Fix the highlighted fields before saving')).not.toBeInTheDocument()
  })

  it('still refuses that limit while the destination limits are on screen', async () => {
    const rules = savedRules()
    rules.default_integration_throttle.throttle.group_limits = { gmail: 0 as never, yahoo: 8 }
    const { user } = await renderPage({ rules })

    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(await screen.findAllByText('Enter a whole number of at least 1')).not.toHaveLength(0)
    expect(workspaceService.updateSendingRules).not.toHaveBeenCalled()
  })

  it('sends an empty group_limits when every destination limit was cleared', async () => {
    const { user } = await renderPage()

    await user.clear(field('Gmail'))
    await user.clear(field('Yahoo'))
    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect((await savedDocument()).default_integration_throttle.throttle.group_limits).toEqual({})
  })
})

// The page used to be one long column of cards touching each other, each switch under its own label
// with its help text a line further down, two help styles, and Save at the very bottom of three screens.
// The geometry itself is drawn by src/index.css (checked in the browser); these pin the structure the
// stylesheet hangs off.
describe('SendingRulesSettings — layout', () => {
  const SWITCHES = [
    'Treat repeated soft bounces as a bounce',
    'Daily bounce rate alert',
    'Sign-up alert',
    'Slow a provider down automatically',
    'Enable throttling',
    'Per destination',
    'Spread randomly'
  ]

  it('stacks the cards in a form that spaces them 16px apart', async () => {
    await renderPage()

    const form = screen.getByTestId('card-deliverability').closest('form') as HTMLElement
    expect(form).toHaveClass('sending-rules', 'flex', 'flex-col', 'gap-4')
    const cards = Array.from(form.children).filter((child) => child.classList.contains('ant-card'))
    expect(cards).toHaveLength(6)
  })

  it('puts every switch on the label row, with its help text under the pair', async () => {
    await renderPage()

    for (const label of SWITCHES) {
      expect(item(label), label).toHaveClass('sr-switch-row')
      expect(toggle(label), label).toBeInTheDocument()
    }
    // Help text is the form item's own `extra` slot, which the stylesheet lays under label and switch.
    expect(item('Daily bounce rate alert').querySelector('.ant-form-item-extra')).not.toBeNull()
  })

  it('gives the help text one style', async () => {
    await renderPage()

    // The card intros used to be a small dark-grey line and the field help a lighter one.
    expect(document.querySelector('.text-xs.text-gray-600')).toBeNull()
    expect(screen.getByText(/Read by the Deliverability page/)).toHaveClass('sr-help')
    expect(screen.getByText(/Read by Notifuse when the integration is created/)).toHaveClass('sr-help')
  })

  it('keeps Save in a sticky bar the owner can reach from any card', async () => {
    await renderPage()

    const bar = screen.getByTestId('sending-rules-save-bar')
    expect(bar).toHaveClass('sticky', 'bottom-4')
    expect(within(bar).getByRole('button', { name: 'Save' })).toBeInTheDocument()
    expect(within(bar).getByRole('button', { name: 'Reset to defaults' })).toBeInTheDocument()
  })

  it('has no save bar for a member, who only reads', async () => {
    await renderPage({ isOwner: false })

    expect(screen.queryByTestId('sending-rules-save-bar')).not.toBeInTheDocument()
  })
})

describe('SendingRulesSettings: the night pause', () => {
  const card = () => screen.getByTestId('card-night-pause')
  const effect = () => within(card()).getByTestId('night-pause-effect')

  it('says what is in force, in both clocks, and that the sending day does not move with it', async () => {
    await renderPage()
    expect(within(card()).getByRole('radio', { name: 'Pause from' })).toBeChecked()
    expect(within(card()).queryByRole('radio', { name: /Follow/ })).not.toBeInTheDocument()
    expect(effect()).toHaveTextContent('In force now')
    expect(effect()).toHaveTextContent('Pauses 00:00 to 07:00 Brisbane time (14:00 to 21:00 UTC).')
    expect(screen.getByTestId('pause-sending-day')).toHaveTextContent('The sending day starts at 08:00, whatever the pause is')
    expect(screen.getByTestId('pause-sending-day')).toHaveTextContent('At 08:00 Brisbane time (22:00 UTC) every sender gets its new daily limit')
  })

  it('lists what does something else, flows first', async () => {
    await renderPage()
    const rows = within(await screen.findByTestId('night-pause-own')).getAllByRole('listitem')
    expect(rows.map((row) => row.textContent)).toEqual(['Welcome seriesFlowNever pauses', 'send.example.comSenderPauses 22:00 to 09:00'])
  })

  it('saves never with the other rules, and keeps the zone', async () => {
    const { user } = await renderPage()
    await user.click(within(card()).getByRole('radio', { name: 'Never pause' }))
    expect(effect()).toHaveTextContent('After saving')
    expect(effect()).toHaveTextContent('Never pauses.')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    const saved = await savedDocument()
    expect(saved.night_pause).toMatchObject({ mode: 'never', time_zone: 'Australia/Brisbane' })
    expect(saved.bounce_alert.rate_pct).toBe(4)
  })

  it('can be read by somebody who is not an owner', async () => {
    await renderPage({ isOwner: false })
    expect(within(card()).getByRole('radio', { name: 'Never pause' })).toBeDisabled()
  })

  it('is not there for a server without it, and a save does not name it', async () => {
    const { night_pause: gone, ...older } = savedRules()
    void gone
    const { user } = await renderPage({ rules: older })
    expect(screen.queryByTestId('card-night-pause')).not.toBeInTheDocument()
    await typeInto(user, 'Alert at a bounce rate of', '5')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(await savedDocument()).not.toHaveProperty('night_pause')
  })
})

describe('SendingRulesSettings — a save whose switches could not be read back', () => {
  it('shows the server\'s note to reload and not the plain "saved", and keeps what was saved in the form', async () => {
    const { user } = await renderPage()
    const saved = savedRules()
    saved.bounce_alert.rate_pct = 9
    vi.mocked(workspaceService.updateSendingRules).mockResolvedValue({
      status: 'success',
      read_back: false,
      message: 'The sending rules are saved, but the pause and the comparison switches could not be read back: reload to see them',
      sending_rules: saved
    })
    await typeInto(user, 'Alert at a bounce rate of', '9')

    await user.click(screen.getByRole('button', { name: 'Save' }))

    expect(await screen.findByText(/The sending rules are saved, but the pause and the comparison switches/)).toBeInTheDocument()
    expect(screen.queryByText('Sending rules saved')).not.toBeInTheDocument()
    expect(field('Alert at a bounce rate of')).toHaveValue('9')
  })
})
