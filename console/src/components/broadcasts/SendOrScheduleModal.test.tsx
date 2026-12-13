import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, cleanup, within } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { browserIsIn } from '../../__tests__/browserTimezone'
import type { Broadcast } from '../../services/api/broadcast'
import type { Workspace } from '../../services/api/types'

// Scheduling a broadcast asks for a wall-clock time, so it needs a zone to read it in. The
// "browser" is in Malta; the workspace is in Brisbane, and that is what the form starts on.
browserIsIn('Europe/Malta')

const state = vi.hoisted(() => ({
  workspaces: [] as Array<{ id: string; settings: Record<string, unknown> }>,
  schedule: vi.fn(),
  recipients: vi.fn(),
  domains: vi.fn(),
  rules: undefined as undefined | { sending_rules: { sending_day_reset_utc: string } }
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: state.workspaces })
}))
vi.mock('../../services/api/broadcast', () => ({
  broadcastApi: {
    schedule: (...args: unknown[]) => state.schedule(...args),
    recipients: (...args: unknown[]) => state.recipients(...args)
  }
}))
vi.mock('../../services/api/senderDomains', () => ({
  senderDomainService: { list: (...args: unknown[]) => state.domains(...args) }
}))
vi.mock('../../hooks/useSendingRules', () => ({
  useSendingRules: () => ({ data: state.rules, isPending: false })
}))
vi.mock('../../lib/timezones', () => ({
  TIMEZONE_OPTIONS: [
    { value: 'Australia/Brisbane', label: 'Australia/Brisbane' },
    { value: 'Europe/Malta', label: 'Europe/Malta' },
    { value: 'UTC', label: 'UTC' }
  ]
}))

import { SendOrScheduleModal } from './SendOrScheduleModal'

const broadcast = {
  id: 'b1',
  name: 'December offers',
  // A zone stored on the broadcast from an earlier schedule must not decide the default
  schedule: { is_scheduled: false, timezone: 'UTC', use_recipient_timezone: false },
  audience: { list: 'vip', segments: [] },
  test_settings: { enabled: false, variations: [{ template_id: 't1', sender_id: 's1' }] }
} as unknown as Broadcast

function renderModal(sent: Broadcast = broadcast) {
  return render(
    <QueryClientProvider client={new QueryClient()}>
    <ConfigProvider>
      <App>
        <SendOrScheduleModal
          broadcast={sent}
          listName="VIP players"
          visible
          onClose={() => {}}
          workspaceId="ws1"
          workspace={state.workspaces[0] as unknown as Workspace}
          onSuccess={() => {}}
        />
      </App>
    </ConfigProvider>
    </QueryClientProvider>
  )
}

// The modal resets its form when it has finished opening, and it moves the focus into itself
// in the same step: wait for that, or the reset lands on whatever the test has set up by then.
const waitUntilOpened = () =>
  waitFor(() => {
    const dialog = screen.getByRole('dialog')
    expect(dialog).toContainElement(document.activeElement as HTMLElement)
  })

const turnScheduleOn = async () => {
  await waitUntilOpened()
  fireEvent.click(screen.getByRole('switch'))
}

const integrations = [
  {
    id: 'int-1',
    type: 'email',
    name: 'UniOne',
    email_provider: { kind: 'smtp', senders: [{ id: 's1', email: 'hello@news.example.com', name: 'Kanga', is_default: true }, { id: 's2', email: 'hello@promo.example.com', name: 'Kanga' }] }
  }
]
const domain = (name: string, more: object = {}) => ({ domain: name, binding_limit: 'domain_cap', pace_per_day: 1000, sent_today: 0, ...more })
const reset = () => {
  state.rules = { sending_rules: { sending_day_reset_utc: '22:00' } }
  state.schedule.mockReset().mockResolvedValue({})
  state.recipients.mockReset().mockResolvedValue({ recipients: 4210 })
  state.domains.mockReset().mockResolvedValue({ sender_domains: [domain('news.example.com'), domain('promo.example.com')] })
  state.workspaces = [
    { id: 'ws1', integrations, settings: { timezone: 'Australia/Brisbane', marketing_email_provider_id: 'int-1' } } as never
  ]
}

describe('SendOrScheduleModal: the question before a send', () => {
  beforeEach(reset)
  afterEach(() => cleanup())

  it('says how many people, from which sender and until when, and the button repeats the number', async () => {
    renderModal()
    expect(await screen.findByTestId('send-people')).toHaveTextContent('4,210 people')
    expect(screen.getByText(/on the list VIP players/)).toBeInTheDocument()
    expect(screen.getByText('hello@news.example.com')).toBeInTheDocument()
    expect(await screen.findByText(/spread over 5 sending days/)).toBeInTheDocument()
    expect(screen.getByTestId('send-done')).toHaveTextContent(/^Probably on \w+day \d+ \w+$/)

    await waitUntilOpened()
    fireEvent.click(screen.getByRole('button', { name: 'Send to 4,210 people' }))
    await waitFor(() => expect(state.schedule).toHaveBeenCalledWith({ workspace_id: 'ws1', id: 'b1', send_now: true }))
  })

  it('does not offer a send that reaches nobody', async () => {
    state.recipients.mockResolvedValue({ recipients: 0 })
    renderModal()
    expect(await screen.findByText('Nobody would get this broadcast. Check its list and segments.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Send Now' })).toBeDisabled()
  })

  it('says that the emails wait when the sender is stopped', async () => {
    state.domains.mockResolvedValue({ sender_domains: [domain('news.example.com', { binding_limit: 'held', pace_per_day: 0 })] })
    renderModal()
    expect(await screen.findByText(/news\.example\.com is not sending now/)).toBeInTheDocument()
    expect(screen.getByTestId('send-done')).toHaveTextContent('Not before the sender is released')
  })

  it('promises no day while all marketing is paused, and one again under a night pause', async () => {
    const pausedBy = (source: string) =>
      ({ ...broadcast, night_pause_in_force: { mode: 'hours', from: '01:00', to: '08:00', source, paused_now: true } }) as unknown as Broadcast
    const { unmount } = renderModal(pausedBy('all'))
    expect(await screen.findByText('All marketing is paused. The emails wait until somebody resumes it.')).toBeInTheDocument()
    expect(screen.getByTestId('send-done')).toHaveTextContent('Not before marketing is resumed')
    expect(await screen.findByRole('button', { name: 'Send to 4,210 people' })).toBeEnabled()
    unmount()

    renderModal(pausedBy('workspace'))
    await waitFor(() => expect(screen.getByTestId('send-done')).toHaveTextContent(/^Probably/))
  })

  it('still sends when the people could not be counted, and says so', async () => {
    state.recipients.mockRejectedValue(new Error('down'))
    renderModal()
    expect(await screen.findByText(/could not be counted/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Send Now' })).toBeEnabled()
  })

  it('names no day when the turn of the sending day is not known', async () => {
    state.rules = undefined
    renderModal()
    expect(await screen.findByTestId('send-done')).toHaveTextContent('Not known')
  })

  it('names no day and no limits when there is no sender', async () => {
    renderModal({ ...broadcast, test_settings: { enabled: false, variations: [{ template_id: 't1', sender_id: 'gone' }] } } as unknown as Broadcast)
    expect(await screen.findByText('No sender: choose one in the broadcast or its template.')).toBeInTheDocument()
    await screen.findByTestId('send-people')
    expect(screen.queryByTestId('send-done')).not.toBeInTheDocument()
  })

  it('counts the A/B test on its part of the people', async () => {
    const fast = { pace_per_day: 10_000_000 }
    state.domains.mockResolvedValue({ sender_domains: [domain('news.example.com', fast), domain('promo.example.com', fast)] })
    renderModal({ ...broadcast, test_settings: { enabled: true, sample_percentage: 10, variations: [{ template_id: 'a', sender_id: 's1' }, { template_id: 'b', sender_id: 's2' }] } } as unknown as Broadcast)
    expect(await screen.findByText(/First the A\/B test, to 421 of them/)).toBeInTheDocument()
    expect(await screen.findByText('Probably today')).toBeInTheDocument()
  })
})

describe('SendOrScheduleModal timezone', () => {
  beforeEach(reset)

  afterEach(() => cleanup())

  it('starts on the workspace timezone and names it next to the time', async () => {
    renderModal()
    await turnScheduleOn()

    expect(await screen.findByText('Time (Australia/Brisbane)')).toBeInTheDocument()
    await waitFor(() => {
      const zoneSelect = screen.getByText('Timezone').closest('.ant-form-item') as HTMLElement
      expect(zoneSelect).toHaveTextContent('Australia/Brisbane')
    })
    expect(screen.queryByText(/Europe\/Malta/)).not.toBeInTheDocument()
  })

  it("falls back to the browser's zone for a workspace with no timezone", async () => {
    state.workspaces = [{ id: 'ws1', settings: { marketing_email_provider_id: 'int-1' } }]

    renderModal()
    await turnScheduleOn()

    expect(await screen.findByText('Time (Europe/Malta)')).toBeInTheDocument()
    await waitFor(() => {
      const zoneSelect = screen.getByText('Timezone').closest('.ant-form-item') as HTMLElement
      expect(zoneSelect).toHaveTextContent('Europe/Malta')
    })
  })

  it('names the zone the user switches to', async () => {
    renderModal()
    await turnScheduleOn()
    await screen.findByText('Time (Australia/Brisbane)')

    const zoneSelect = screen.getByText('Timezone').closest('.ant-form-item') as HTMLElement
    fireEvent.mouseDown(within(zoneSelect).getByRole('combobox'))
    fireEvent.click(await screen.findByText('UTC', { selector: '.ant-select-item-option-content' }))

    expect(await screen.findByText('Time (UTC)')).toBeInTheDocument()
  })
})
