import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, cleanup, within } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import { browserIsIn } from '../../__tests__/browserTimezone'
import type { Broadcast } from '../../services/api/broadcast'
import type { Workspace } from '../../services/api/types'

// Scheduling a broadcast asks for a wall-clock time, so it needs a zone to read it in. The
// "browser" is in Malta; the workspace is in Brisbane, and that is what the form starts on.
browserIsIn('Europe/Malta')

const state = vi.hoisted(() => ({
  workspaces: [] as Array<{ id: string; settings: Record<string, unknown> }>,
  schedule: vi.fn()
}))

vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: state.workspaces })
}))
vi.mock('../../services/api/broadcast', () => ({
  broadcastApi: { schedule: (...args: unknown[]) => state.schedule(...args) }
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
  schedule: { is_scheduled: false, timezone: 'UTC', use_recipient_timezone: false }
} as unknown as Broadcast

function renderModal() {
  return render(
    <ConfigProvider>
      <App>
        <SendOrScheduleModal
          broadcast={broadcast}
          visible
          onClose={() => {}}
          workspaceId="ws1"
          workspace={state.workspaces[0] as unknown as Workspace}
          onSuccess={() => {}}
        />
      </App>
    </ConfigProvider>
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

describe('SendOrScheduleModal timezone', () => {
  beforeEach(() => {
    state.schedule.mockReset().mockResolvedValue({})
    state.workspaces = [
      {
        id: 'ws1',
        settings: { timezone: 'Australia/Brisbane', marketing_email_provider_id: 'int-1' }
      }
    ]
  })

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
