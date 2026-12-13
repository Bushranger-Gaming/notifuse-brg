import '../../__tests__/resizeObserverMock'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App } from 'antd'
import { marketingPauseApi, type MarketingPause } from '../../services/api/marketingPause'
import { MarketingPauseBar } from './MarketingPauseBar'
import { PauseAllCard } from './PauseAllCard'

vi.mock('../../services/api/marketingPause', () => ({
  MARKETING_PAUSE_REASON_MAX: 200,
  marketingPauseApi: { get: vi.fn(), set: vi.fn() }
}))
vi.mock('../../services/api/auth', () => ({ isRootUser: () => false }))
vi.mock('../../services/api/workspace', () => ({
  workspaceService: { getMembers: vi.fn(async () => ({ members: [{ user_id: 'u1', role: state.role }] })) }
}))
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ user: { id: 'u1', email: 'tony@example.test' }, workspaces: [{ id: 'kanga', settings: { timezone: 'Australia/Brisbane' } }] })
}))

const state = vi.hoisted(() => ({ role: 'owner' }))

const running: MarketingPause = { on: false, by: '', by_name: '', reason: '' }
const paused = (more: Partial<MarketingPause> = {}): MarketingPause => ({
  on: true,
  since: '2026-12-01T04:10:00Z',
  by: 'tony@example.test',
  by_name: 'Tony',
  reason: 'wrong price',
  ...more
})

const page = (client = new QueryClient({ defaultOptions: { queries: { retry: false } } })) => {
  render(
    <QueryClientProvider client={client}>
      <App>
        <MarketingPauseBar workspaceId="kanga" />
        <PauseAllCard workspaceId="kanga" />
      </App>
    </QueryClientProvider>
  )
  return client
}

beforeEach(() => {
  vi.mocked(marketingPauseApi.get).mockReset().mockResolvedValue(running)
  vi.mocked(marketingPauseApi.set).mockReset()
  state.role = 'owner'
})

describe('pause all marketing', () => {
  it('asks first, sends the reason, and the red line shows at once', async () => {
    vi.mocked(marketingPauseApi.set).mockResolvedValue(paused({ waiting: 3 }))
    page()
    await userEvent.click(await screen.findByRole('button', { name: 'Pause all marketing' }))
    expect(marketingPauseApi.set).not.toHaveBeenCalled()
    expect(screen.queryByTestId('marketing-pause-bar')).not.toBeInTheDocument()

    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent('Sign-up codes and other transactional emails still go out')
    await userEvent.type(within(dialog).getByRole('textbox'), ' wrong price ')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Pause all marketing' }))

    const bar = await screen.findByTestId('marketing-pause-bar')
    expect(marketingPauseApi.set).toHaveBeenCalledExactlyOnceWith('kanga', true, 'wrong price')
    // 04:10 UTC is 14:10 in Brisbane, and the day is named because it is not today
    expect(bar).toHaveTextContent('All marketing is paused. Since 1 December, 14:10 by Tony: wrong price')
    expect(within(screen.getByTestId('card-pause-all')).getByRole('button', { name: 'Resume marketing' })).toBeInTheDocument()
  })

  it('says why it could not be paused, and stays open', async () => {
    vi.mocked(marketingPauseApi.set).mockRejectedValue(new Error('server is down'))
    page()
    await userEvent.click(await screen.findByRole('button', { name: 'Pause all marketing' }))
    const dialog = await screen.findByRole('dialog')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Pause all marketing' }))
    expect(await within(dialog).findByText('It could not be paused: server is down')).toBeInTheDocument()
    expect(screen.queryByTestId('marketing-pause-bar')).not.toBeInTheDocument()
  })

  it('resumes from the red line, after saying how many emails wait', async () => {
    vi.mocked(marketingPauseApi.get).mockImplementation(async (_, count) => paused(count ? { waiting: 312 } : {}))
    vi.mocked(marketingPauseApi.set).mockResolvedValue({ ...running, by: 'tony@example.test' })
    page()
    const bar = await screen.findByTestId('marketing-pause-bar')
    await userEvent.click(await within(bar).findByRole('button', { name: 'Resume' }))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText('312 emails wait.')).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Resume marketing' }))
    await waitFor(() => expect(screen.queryByTestId('marketing-pause-bar')).not.toBeInTheDocument())
    expect(marketingPauseApi.set).toHaveBeenCalledExactlyOnceWith('kanga', false, undefined)
  })

  it('shows everybody the line, and the switch to owners only', async () => {
    state.role = 'member'
    vi.mocked(marketingPauseApi.get).mockResolvedValue(paused())
    page()
    const bar = await screen.findByTestId('marketing-pause-bar')
    expect(bar).toHaveTextContent('by Tony')
    expect(screen.queryByRole('button', { name: /Resume|Pause/ })).not.toBeInTheDocument()
  })

  it('keeps asking what was asked when somebody else switches meanwhile', async () => {
    const client = page()
    await userEvent.click(await screen.findByRole('button', { name: 'Pause all marketing' }))
    await userEvent.type(within(await screen.findByRole('dialog')).getByRole('textbox'), 'mine')

    vi.mocked(marketingPauseApi.get).mockResolvedValue(paused())
    await client.refetchQueries({ queryKey: ['marketing-pause', 'kanga'] })
    expect(await screen.findByTestId('marketing-pause-bar')).toBeInTheDocument()
    const dialog = screen.getByRole('dialog')
    expect(dialog).toHaveTextContent('Pause all marketing?')
    expect(within(dialog).getByRole('textbox')).toHaveValue('mine')
  })

  it('never claims that marketing runs when it could not ask', async () => {
    vi.mocked(marketingPauseApi.get).mockRejectedValue(new Error('down'))
    page()
    expect(await screen.findByText('Whether marketing is paused could not be read.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Pause all marketing' })).not.toBeInTheDocument()
  })
})
