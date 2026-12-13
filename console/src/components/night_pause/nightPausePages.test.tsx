import '../../__tests__/resizeObserverMock'
import type { ReactNode } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App, Button, Form } from 'antd'
import { nightPauseApi, type NightPauseInForce, type NightPauseItem, type NightPauseRule, type NightPauseSetting } from '../../services/api/nightPause'
import { BroadcastNightPause } from './BroadcastNightPause'
import { NightPauseDrawer } from './NightPauseDrawer'
import { NightPausePanel } from './NightPausePanel'

vi.mock('../../services/api/nightPause', () => ({ nightPauseApi: { list: vi.fn(), set: vi.fn() } }))

const rule: NightPauseRule = { mode: 'hours', from: '01:00', to: '08:00', time_zone: 'Australia/Brisbane' }
const open: NightPauseInForce = { mode: 'hours', from: '01:00', to: '08:00', source: 'workspace', paused_now: false }
const night: NightPauseInForce = { ...open, paused_now: true, resumes_at: '2026-12-12T22:00:00Z' }
const senderWithOwn: NightPauseItem = {
  type: 'sender', id: 'send.example.com', name: 'send.example.com', night_pause: { mode: 'hours', from: '00:00', to: '07:00' }
}

const answer = (items: NightPauseItem[] = [], own: NightPauseRule = rule) =>
  vi.mocked(nightPauseApi.list).mockResolvedValue({ workspace: { rule: own, in_force: open }, items })

const Wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
    <App>{children}</App>
  </QueryClientProvider>
)

const effect = () => screen.getByTestId('night-pause-effect')
const setTime = (label: string, time: string) => {
  const input = screen.getByRole('textbox', { name: label })
  fireEvent.mouseDown(input)
  fireEvent.change(input, { target: { value: time } })
  fireEvent.keyDown(input, { key: 'Enter', code: 'Enter' })
  fireEvent.blur(input)
}

beforeEach(() => {
  vi.mocked(nightPauseApi.list).mockReset()
  vi.mocked(nightPauseApi.set).mockReset()
  vi.mocked(nightPauseApi.set).mockResolvedValue({ night_pause: { mode: 'never' }, night_pause_in_force: open })
  answer()
})

describe('the night pause of a flow', () => {
  const flow = (night_pause: NightPauseSetting, night_pause_in_force: NightPauseInForce = open) => ({ id: 'f1', name: 'Welcome series', night_pause, night_pause_in_force })
  const openFlow = async (automation: ReturnType<typeof flow>, canWrite = true) => {
    const onClose = vi.fn()
    render(<NightPauseDrawer workspaceId="ws1" automation={automation} canWrite={canWrite} onClose={onClose} />, { wrapper: Wrapper })
    await screen.findByTestId('night-pause-drawer')
    return { onClose, user: userEvent.setup() }
  }

  it('says what is in force and where it comes from', async () => {
    await openFlow(flow({ mode: 'follow' }))
    expect(screen.getByText('Night pause of Welcome series')).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Follow the sender' })).toBeChecked()
    expect(screen.getByTestId('follow-detail')).toHaveTextContent('Pauses 01:00 to 08:00')
    expect(effect()).toHaveTextContent('In force now')
    expect(effect()).toHaveTextContent('Pauses 01:00 to 08:00, from Sending rules.')
    expect(effect()).not.toHaveTextContent('It is night now')
    expect(screen.getByRole('textbox', { name: 'Pause starts at' })).toBeDisabled()
  })

  it('says that emails wait now, on the clock of the pause', async () => {
    await openFlow(flow({ mode: 'follow' }, night))
    expect(effect()).toHaveTextContent('It is night now: emails wait until 08:00.')
  })

  it('names the senders with their own setting while it follows, and not any more once it has its own', async () => {
    answer([senderWithOwn])
    const { user } = await openFlow(flow({ mode: 'follow' }))
    expect(effect()).toHaveTextContent('send.example.com has its own setting: Pauses 00:00 to 07:00. Emails sent from it follow that.')
    await user.click(screen.getByRole('radio', { name: 'Never pause' }))
    expect(effect()).toHaveTextContent('After saving')
    expect(effect()).toHaveTextContent('Never pauses, set on this flow.')
    expect(effect()).toHaveTextContent('Its emails go on at night, within the daily limit and the 5% stop of the sender.')
    expect(effect()).not.toHaveTextContent('send.example.com')
  })

  it('saves never without hours, and closes', async () => {
    const { user, onClose } = await openFlow(flow({ mode: 'follow' }))
    await user.click(screen.getByRole('radio', { name: 'Never pause' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(nightPauseApi.set).toHaveBeenCalledWith({ workspace_id: 'ws1', kind: 'automation', id: 'f1', mode: 'never' })
  })

  it('saves its own hours, starting from the ones of the workspace', async () => {
    const { user, onClose } = await openFlow(flow({ mode: 'never' }))
    await user.click(screen.getByRole('radio', { name: 'Pause from' }))
    setTime('Pause starts at', '22:30')
    await waitFor(() => expect(effect()).toHaveTextContent('Pauses 22:30 to 08:00, set on this flow.'))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(nightPauseApi.set).toHaveBeenCalledWith({ workspace_id: 'ws1', kind: 'automation', id: 'f1', mode: 'hours', from: '22:30', to: '08:00' })
  })

  it('saves nothing for hours that end when they start, and says why', async () => {
    const { user, onClose } = await openFlow(flow({ mode: 'hours', from: '01:00', to: '08:00' }))
    setTime('Pause starts at', '08:00')
    expect(await screen.findByRole('alert')).toHaveTextContent('The pause must end at another time than it starts.')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(nightPauseApi.set).not.toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('writes nothing when nothing changed, and goes back to following with follow', async () => {
    const { user, onClose } = await openFlow(flow({ mode: 'never' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(nightPauseApi.set).not.toHaveBeenCalled()
    await user.click(screen.getByRole('radio', { name: 'Follow the sender' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(nightPauseApi.set).toHaveBeenCalledWith({ workspace_id: 'ws1', kind: 'automation', id: 'f1', mode: 'follow' }))
  })

  it('stays open with the reason when the server refuses', async () => {
    vi.mocked(nightPauseApi.set).mockRejectedValue(new Error('no such flow'))
    const { user, onClose } = await openFlow(flow({ mode: 'follow' }))
    await user.click(screen.getByRole('radio', { name: 'Never pause' }))
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('no such flow')).toBeInTheDocument()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('can be read, and not changed, without write access', async () => {
    await openFlow(flow({ mode: 'never' }), false)
    expect(screen.getByRole('radio', { name: 'Follow the sender' })).toBeDisabled()
    expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument()
  })

  it('offers to try again when the rule cannot be read', async () => {
    vi.mocked(nightPauseApi.list).mockRejectedValueOnce(new Error('down'))
    render(<NightPauseDrawer workspaceId="ws1" automation={flow({ mode: 'follow' })} canWrite onClose={vi.fn()} />, { wrapper: Wrapper })
    await userEvent.click(await screen.findByRole('button', { name: 'Try again' }))
    expect(await screen.findByTestId('night-pause-drawer')).toBeInTheDocument()
  })
})

describe('the night pause in the form of a broadcast', () => {
  const renderForm = (broadcast?: { night_pause?: NightPauseSetting; night_pause_in_force?: NightPauseInForce }) => {
    const onFinish = vi.fn()
    render(
      <Form onFinish={onFinish}>
        <BroadcastNightPause workspaceId="ws1" broadcast={broadcast} />
        <Button htmlType="submit">Send it</Button>
      </Form>,
      { wrapper: Wrapper }
    )
    return { onFinish, user: userEvent.setup() }
  }

  it('follows for a new broadcast, and says what waits until when', async () => {
    const { onFinish, user } = renderForm()
    const block = await screen.findByTestId('broadcast-night-pause')
    expect(within(block).getByRole('radio', { name: 'Follow the sender' })).toBeChecked()
    expect(block).toHaveTextContent('Emails that are not out by 01:00 wait and go on at 08:00.')
    await user.click(screen.getByRole('button', { name: 'Send it' }))
    await waitFor(() => expect(onFinish).toHaveBeenCalledWith(expect.objectContaining({ night_pause: { mode: 'follow' } })))
  })

  it('shows its own hours, and holds the form back while they make no sense', async () => {
    const { onFinish, user } = renderForm({ night_pause: { mode: 'hours', from: '22:00', to: '09:00' }, night_pause_in_force: { ...open, from: '22:00', to: '09:00', source: 'campaign' } })
    const block = await screen.findByTestId('broadcast-night-pause')
    expect(effect()).toHaveTextContent('Pauses 22:00 to 09:00, set on this broadcast.')
    setTime('Pause ends at', '22:00')
    expect(await within(block).findByRole('alert')).toHaveTextContent('The pause must end at another time than it starts.')
    await user.click(screen.getByRole('button', { name: 'Send it' }))
    await new Promise((resolve) => setTimeout(resolve, 100))
    expect(onFinish).not.toHaveBeenCalled()
  })

  it('is not there for a server without the night pause', async () => {
    vi.mocked(nightPauseApi.list).mockRejectedValue(new Error('404'))
    const { onFinish, user } = renderForm()
    await waitFor(() => expect(nightPauseApi.list).toHaveBeenCalled())
    await user.click(screen.getByRole('button', { name: 'Send it' }))
    await waitFor(() => expect(onFinish).toHaveBeenCalled())
    expect(onFinish.mock.calls[0][0]).not.toHaveProperty('night_pause')
    expect(screen.queryByTestId('broadcast-night-pause')).not.toBeInTheDocument()
  })
})

describe('the night pause in the drawer of a sender', () => {
  const renderPanel = () =>
    render(
      <NightPausePanel workspaceId="ws1" saved={{ mode: 'follow' }} value={{ mode: 'follow' }} onChange={vi.fn()} canManage />,
      { wrapper: Wrapper }
    )

  it('says so when the pause could not be read, and that nothing has changed', async () => {
    vi.mocked(nightPauseApi.list).mockRejectedValue(new Error('down'))
    renderPanel()
    const block = await screen.findByTestId('sender-night-pause-error')
    expect(within(block).getByRole('heading', { name: 'Night pause' })).toBeInTheDocument()
    expect(within(block).getByRole('alert')).toHaveTextContent('The night pause could not be loaded.')
    expect(block).toHaveTextContent('Nothing has changed. The pause that was set still applies.')
    expect(within(block).getByRole('button', { name: 'Try again' })).toBeInTheDocument()
    expect(screen.queryByTestId('sender-night-pause')).not.toBeInTheDocument()
  })

  it('asks again, shows that it is busy, and then shows the pause', async () => {
    vi.mocked(nightPauseApi.list).mockRejectedValueOnce(new Error('down'))
    let release: () => void = () => undefined
    vi.mocked(nightPauseApi.list).mockImplementationOnce(
      () => new Promise((resolve) => { release = () => resolve({ workspace: { rule, in_force: open }, items: [] }) })
    )
    renderPanel()
    const retry = await screen.findByRole('button', { name: 'Try again' })
    await userEvent.click(retry)
    await waitFor(() => expect(nightPauseApi.list).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(screen.getByRole('button', { name: /Try again/ })).toHaveClass('ant-btn-loading'))
    expect(screen.getByRole('alert')).toBeInTheDocument()
    release()
    expect(await screen.findByTestId('sender-night-pause')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.queryByTestId('sender-night-pause-error')).not.toBeInTheDocument()
  })

  it('shows no error while it is still loading', async () => {
    vi.mocked(nightPauseApi.list).mockImplementation(() => new Promise(() => undefined))
    renderPanel()
    await waitFor(() => expect(nightPauseApi.list).toHaveBeenCalled())
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.queryByText(/could not be loaded/)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Try again' })).not.toBeInTheDocument()
    expect(screen.queryByTestId('sender-night-pause')).not.toBeInTheDocument()
  })
})
