import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import userEvent from '@testing-library/user-event'
import { render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App } from 'antd'
import { LiveFlowsTable } from './LiveFlowsTable'
import { liveFlowsPeriod } from './liveFlowsPeriod'
import { ApiError } from '../../services/api/errors'
import { automationApi } from '../../services/api/automation'
import {
  getAutomationsSummary,
  getAutomationStats,
  getAutomationLinkStats
} from '../../services/api/messages_history'
import type { Workspace } from '../../services/api/types'

vi.mock('../../services/api/automation', () => ({
  automationApi: { list: vi.fn() }
}))

vi.mock('../../services/api/messages_history', () => ({
  getAutomationsSummary: vi.fn(),
  getAutomationStats: vi.fn(),
  getAutomationLinkStats: vi.fn()
}))

const workspace = { id: 'ws-1', settings: { timezone: 'UTC' } } as unknown as Workspace
const TIME_RANGE: [string, string] = ['2026-12-02', '2026-12-16']
const FROM = '2026-12-02T00:00:00.000Z'
const TO = '2026-12-17T00:00:00.000Z'

const flow = (
  id: string,
  name: string,
  extra: Record<string, unknown> = {}
): Record<string, unknown> => ({
  id,
  workspace_id: 'ws-1',
  name,
  status: 'live',
  list_id: 'list-1',
  root_node_id: 'node-1',
  nodes: [],
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z',
  ...extra
})

const sum = (over: Record<string, number> = {}) => ({
  total_sent: 0,
  total_delivered: 0,
  total_bounced: 0,
  total_complained: 0,
  total_failed: 0,
  total_opened: 0,
  total_clicked: 0,
  total_unsubscribed: 0,
  total_opens_tracked: 0,
  total_clicks_tracked: 0,
  ...over
})

// Four live flows. The numbers are chosen so the percentages and the total row can be
// worked out by hand:
//   Welcome flow : 12,345 sent; 4,000 of 12,000 tracked opens; 600 of 12,000 tracked clicks
//   Winback      : 1,000 sent; 100 of 500 tracked opens; 10 of 1,000 tracked clicks
//   No feedback  : 200 sent; nothing delivered, bounced or complained
//   Quiet        : no messages in the period (absent from the summary)
const FLOWS = [
  flow('auto-w', 'Welcome flow', {
    category: 'Onboarding',
    tags: ['vip'],
    stats: { enrolled: 12000, completed: 8000, exited: 1000, failed: 500 }
  }),
  flow('auto-b', 'Winback', {
    stats: { enrolled: 400, completed: 100, exited: 50, failed: 10 }
  }),
  flow('auto-n', 'No feedback', {
    stats: { enrolled: 50, completed: 10, exited: 0, failed: 0 }
  }),
  flow('auto-q', 'Quiet', { stats: { enrolled: 0, completed: 0, exited: 0, failed: 0 } })
]

const SUMMARY = {
  automations: [
    {
      automation_id: 'auto-w',
      stats: sum({
        total_sent: 12345,
        total_delivered: 11000,
        total_bounced: 120,
        total_complained: 7,
        total_failed: 33,
        total_opened: 4000,
        total_clicked: 600,
        total_unsubscribed: 62,
        total_opens_tracked: 12000,
        total_clicks_tracked: 12000
      })
    },
    {
      automation_id: 'auto-b',
      stats: sum({
        total_sent: 1000,
        total_delivered: 900,
        total_opened: 100,
        total_clicked: 10,
        total_unsubscribed: 5,
        total_opens_tracked: 500,
        total_clicks_tracked: 1000
      })
    },
    {
      automation_id: 'auto-n',
      stats: sum({
        total_sent: 200,
        total_opened: 20,
        total_clicked: 5,
        total_opens_tracked: 200,
        total_clicks_tracked: 200
      })
    }
  ]
}

const renderTable = (
  props: { timezone?: string; queryClient?: QueryClient } = {}
) => {
  const queryClient =
    props.queryClient ?? new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <App>
        <LiveFlowsTable workspace={workspace} timeRange={TIME_RANGE} timezone={props.timezone ?? 'UTC'} />
      </App>
    </QueryClientProvider>
  )
}

const mockLoaded = () => {
  vi.mocked(automationApi.list).mockResolvedValue({
    automations: FLOWS,
    total: FLOWS.length,
    categories: [],
    tags: []
  } as never)
  vi.mocked(getAutomationsSummary).mockResolvedValue(SUMMARY)
}

// The names of the flow rows, top to bottom.
const rowNames = (container: HTMLElement): string[] =>
  Array.from(container.querySelectorAll('tbody tr.ant-table-row')).map(
    (row) => within(row as HTMLElement).getAllByRole('button')[0].textContent ?? ''
  )

const rowOf = (name: string): HTMLElement =>
  screen.getByRole('button', { name }).closest('tr') as HTMLElement

// The cells of a row, in column order: Flow, Enrolled, Active, Sent, Opens %, Clicks %,
// Bounced, Complaints, Unsub. %, Failed.
const cellTexts = (row: HTMLElement): string[] =>
  Array.from(row.querySelectorAll('td')).map((cell) => cell.textContent ?? '')

const clickHeader = async (title: string) => {
  const header = Array.from(document.querySelectorAll('thead th')).find(
    (th) => th.textContent?.trim() === title
  ) as HTMLElement
  expect(header, `column header ${title}`).toBeTruthy()
  await userEvent.click(header)
}

describe('LiveFlowsTable', () => {
  afterEach(() => {
    vi.useRealTimers()
  })

  beforeEach(() => {
    vi.clearAllMocks()
    // Only the clock is faked: 15:00 UTC on 15 December, so the period's label is stable.
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-15T15:00:00Z'))
    mockLoaded()
    vi.mocked(getAutomationStats).mockResolvedValue({
      automation_id: 'auto-w',
      stats: SUMMARY.automations[0].stats,
      steps: []
    })
    vi.mocked(getAutomationLinkStats).mockResolvedValue({ link_stats: [] })
  })

  it('shows one row per live flow with its counts, rates and chips', async () => {
    renderTable()
    await screen.findByText('Welcome flow')

    // Welcome flow: enrolled 12,000; active 12,000 - 8,000 - 1,000 - 500 = 2,500;
    // opens 4,000 / 12,000 = 33.3% and clicks 600 / 12,000 = 5.0%, both over 12,000 tracked
    // of the 12,345 sent, so the base is spelled out; unsub 62 / 12,345 = 0.5%.
    expect(cellTexts(rowOf('Welcome flow'))).toEqual([
      'Welcome flowOnboardingvip',
      '12,000',
      '2,500',
      '12,345',
      '33.3%of 12,000 tracked',
      '5.0%of 12,000 tracked',
      '120',
      '7',
      '0.5%',
      '33'
    ])
    const welcome = rowOf('Welcome flow')
    expect(within(welcome).getByText('Onboarding')).toBeInTheDocument()
    expect(within(welcome).getByText('vip')).toBeInTheDocument()

    // Winback: 100 of 500 tracked opens, so the base is spelled out; the flow has delivery
    // feedback (900 delivered), so its zero bounces and complaints are real zeros.
    expect(cellTexts(rowOf('Winback'))).toEqual([
      'Winback',
      '400',
      '240',
      '1,000',
      '20.0%of 500 tracked',
      '1.0%',
      '0',
      '0',
      '0.5%',
      '0'
    ])
  })

  it("says Not reported for bounces and complaints when nothing came back, and '-' for rates with nothing sent", async () => {
    renderTable()
    await screen.findByText('No feedback')

    // 200 sent, nothing delivered, bounced or complained: Bounced and Complaints are not reported
    // while opens, clicks and unsubscribes are plain numbers.
    expect(cellTexts(rowOf('No feedback'))).toEqual([
      'No feedback',
      '50',
      '40',
      '200',
      '10.0%',
      '2.5%',
      'Not reported',
      'Not reported',
      '0.0%',
      '0'
    ])

    // A flow with no message at all: every rate and the feedback counts are "-", the
    // counts are zero.
    expect(cellTexts(rowOf('Quiet'))).toEqual(['Quiet', '0', '0', '0', '-', '-', '-', '-', '-', '0'])
  })

  it('adds a total row computed from the sums, not from the rows percentages', async () => {
    renderTable()
    await screen.findByText('Welcome flow')

    const total = screen.getByTestId('live-flows-total')
    // enrolled 12,000 + 400 + 50; active 2,500 + 240 + 40; sent 12,345 + 1,000 + 200.
    // Opens (4,000 + 100 + 20) / (12,000 + 500 + 200) = 32.4%, over 12,700 tracked of 13,545
    // sent; clicks (600 + 10 + 5) / (12,000 + 1,000 + 200) = 4.7%; unsubscribes 67 / 13,545.
    // The totals have feedback (11,900 delivered, 120 bounced, 7 complained).
    expect(cellTexts(total)).toEqual([
      'Total',
      '12,450',
      '2,780',
      '13,545',
      '32.4%of 12,700 tracked',
      '4.7%of 13,200 tracked',
      '120',
      '7',
      '0.5%',
      '33'
    ])
  })

  it('sorts by Sent descending first, and every column sorts', async () => {
    const { container } = renderTable()
    await screen.findByText('Welcome flow')

    expect(rowNames(container)).toEqual(['Welcome flow', 'Winback', 'No feedback', 'Quiet'])

    await clickHeader('Sent') // descending was the default, so the next click reverses it
    expect(rowNames(container)).toEqual(['Quiet', 'No feedback', 'Winback', 'Welcome flow'])

    await clickHeader('Flow')
    expect(rowNames(container)).toEqual(['No feedback', 'Quiet', 'Welcome flow', 'Winback'])

    // Opens %: 33.3, 20.0, 10.0, then the flow with no rate last.
    await clickHeader('Opens %')
    expect(rowNames(container)).toEqual(['Welcome flow', 'Winback', 'No feedback', 'Quiet'])

    // Enrolled descending: 12,000, 400, 50, 0.
    await clickHeader('Enrolled')
    expect(rowNames(container)).toEqual(['Welcome flow', 'Winback', 'No feedback', 'Quiet'])
    await clickHeader('Enrolled')
    expect(rowNames(container)).toEqual(['Quiet', 'No feedback', 'Winback', 'Welcome flow'])

    // Bounced: the flow with 120 first, then the real zero, then the two "-" rows.
    await clickHeader('Bounced')
    expect(rowNames(container)[0]).toBe('Welcome flow')
    expect(rowNames(container)[1]).toBe('Winback')

    // The total row is the table's footer: it stays below the rows whatever the order, and
    // sorting never folds it in among them.
    const total = screen.getByTestId('live-flows-total')
    expect(total.closest('tfoot')).not.toBeNull()
    expect(container.querySelectorAll('tbody tr.ant-table-row')).toHaveLength(4)
  })

  it('asks for every live flow and its totals once, for the dashboard period', async () => {
    renderTable()
    await screen.findByText('Welcome flow')

    // One request for the totals of all flows (never one per flow), over the chart's
    // period in its timezone; the drawer's per-flow stats are not requested.
    expect(getAutomationsSummary).toHaveBeenCalledTimes(1)
    expect(getAutomationsSummary).toHaveBeenCalledWith('ws-1', FROM, TO)
    expect(getAutomationStats).not.toHaveBeenCalled()
    expect(automationApi.list).toHaveBeenCalledWith(
      expect.objectContaining({ workspace_id: 'ws-1', status: ['live'] })
    )
  })

  it('shows "No live flows" when the workspace has none', async () => {
    vi.mocked(automationApi.list).mockResolvedValue({
      automations: [],
      total: 0,
      categories: [],
      tags: []
    } as never)
    vi.mocked(getAutomationsSummary).mockResolvedValue({ automations: [] })
    renderTable()

    expect(await screen.findByText('No live flows')).toBeInTheDocument()
    expect(screen.queryByTestId('live-flows-total')).not.toBeInTheDocument()
  })

  it('shows a skeleton while loading, not an empty state', async () => {
    vi.mocked(automationApi.list).mockReturnValue(new Promise(() => {}))
    vi.mocked(getAutomationsSummary).mockReturnValue(new Promise(() => {}))
    renderTable()

    expect(await screen.findByTestId('live-flows-skeleton')).toBeInTheDocument()
    expect(screen.queryByText('No live flows')).not.toBeInTheDocument()
    expect(screen.queryByText('Welcome flow')).not.toBeInTheDocument()
  })

  it('shows an error with a Retry that reloads both requests', async () => {
    vi.mocked(getAutomationsSummary).mockRejectedValueOnce(new Error('Request failed with status code 500'))
    renderTable()

    expect(await screen.findByText('Could not load the live flows')).toBeInTheDocument()
    expect(screen.getByText('Request failed with status code 500')).toBeInTheDocument()
    // A failed load is an error, not "no live flows".
    expect(screen.queryByText('No live flows')).not.toBeInTheDocument()
    expect(screen.queryByText('Welcome flow')).not.toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))

    expect(await screen.findByText('Welcome flow')).toBeInTheDocument()
    expect(screen.queryByText('Could not load the live flows')).not.toBeInTheDocument()
    expect(getAutomationsSummary).toHaveBeenCalledTimes(2)
  })

  it("shows an error when the flows list fails even though the totals loaded", async () => {
    vi.mocked(automationApi.list).mockRejectedValue(new Error('Forbidden'))
    renderTable()

    expect(await screen.findByText('Could not load the live flows')).toBeInTheDocument()
    expect(screen.getByText('Forbidden')).toBeInTheDocument()
  })

  it('opens the flow stats drawer for the dashboard period from the flow name', async () => {
    renderTable()
    await screen.findByText('Welcome flow')

    await userEvent.click(screen.getByRole('button', { name: 'Welcome flow' }))

    expect(await screen.findByText('Stats for Welcome flow')).toBeInTheDocument()
    expect(getAutomationStats).toHaveBeenCalledWith('ws-1', 'auto-w', FROM, TO)
    // The drawer says which period its numbers cover, since they match the row's.
    expect(screen.getByText('Period: Dec 2, 2026 – Dec 15, 2026')).toBeInTheDocument()
  })

  it('treats a live flow missing from the totals as having sent nothing', async () => {
    vi.mocked(getAutomationsSummary).mockResolvedValue({ automations: [SUMMARY.automations[1]] })
    renderTable()
    await screen.findByText('Welcome flow')

    expect(cellTexts(rowOf('Welcome flow')).slice(3)).toEqual(['0', '-', '-', '-', '-', '-', '0'])
  })

  it('is not shown when the server refuses the flows with a 403, and fetches no member list', async () => {
    vi.mocked(automationApi.list).mockRejectedValue(new ApiError('Forbidden', 403))
    const { container } = renderTable()

    await waitFor(() => expect(container.querySelector('.ant-card')).toBeNull())
    expect(screen.queryByText('Live flows')).not.toBeInTheDocument()
    expect(screen.queryByText('Could not load the live flows')).not.toBeInTheDocument()
  })

  it('is not shown when the server refuses the totals with a 403', async () => {
    vi.mocked(getAutomationsSummary).mockRejectedValue(new ApiError('Forbidden', 403))
    const { container } = renderTable()

    await waitFor(() => expect(container.querySelector('.ant-card')).toBeNull())
    expect(screen.queryByText('Could not load the live flows')).not.toBeInTheDocument()
  })

  it('still shows an error for any other failure', async () => {
    vi.mocked(getAutomationsSummary).mockRejectedValue(new ApiError('Server error', 500))
    renderTable()

    expect(await screen.findByText('Could not load the live flows')).toBeInTheDocument()
  })

  it('does not retry a failed totals request on its own', async () => {
    // A client that would retry everything: the table's own retry: false must win.
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: 3, retryDelay: 1 } } })
    vi.mocked(getAutomationsSummary).mockRejectedValue(new Error('timeout'))
    renderTable({ queryClient })

    expect(await screen.findByText('Could not load the live flows')).toBeInTheDocument()
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(getAutomationsSummary).toHaveBeenCalledTimes(1)
  })

  it('keeps the totals for a minute: coming back to the dashboard does not recount', async () => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const first = renderTable({ queryClient })
    await screen.findByText('Welcome flow')
    expect(getAutomationsSummary).toHaveBeenCalledTimes(1)

    first.unmount()
    renderTable({ queryClient })
    await screen.findByText('Welcome flow')

    expect(getAutomationsSummary).toHaveBeenCalledTimes(1)
  })
})

describe('liveFlowsPeriod', () => {
  it('runs from the start of the first day to the start of the day after the last, as the chart does', () => {
    expect(
      liveFlowsPeriod(['2026-12-02', '2026-12-16'], 'UTC', new Date('2026-12-15T15:00:00Z'))
    ).toEqual({
      from: '2026-12-02T00:00:00.000Z',
      // exclusive: the whole of 16 December is in
      to: '2026-12-17T00:00:00.000Z',
      label: 'Dec 2, 2026 \u2013 Dec 15, 2026'
    })
  })

  it("reads the dates in the chart's timezone", () => {
    // Sydney is UTC+11 in December: its 2 December starts on 1 December 13:00 UTC, and the
    // day after 16 December starts on 16 December 13:00 UTC.
    const period = liveFlowsPeriod(['2026-12-02', '2026-12-16'], 'Australia/Sydney', new Date('2026-12-15T15:00:00Z'))
    expect(period.from).toBe('2026-12-01T13:00:00.000Z')
    expect(period.to).toBe('2026-12-16T13:00:00.000Z')
  })

  it('does not drop the last hours when the selected timezone is ahead of the browser', () => {
    // 15:00 UTC on 15 December is 02:00 on 16 December in Sydney. A browser in UTC builds the
    // range [2 Dec, 16 Dec]; the chart reads 16 December as a whole Sydney day. The old
    // reading ended the period on 15 December 12:59 UTC, two hours in the past.
    const now = new Date('2026-12-15T15:00:00Z')
    const period = liveFlowsPeriod(['2026-12-02', '2026-12-16'], 'Australia/Sydney', now)
    expect(new Date(period.to).getTime()).toBeGreaterThan(now.getTime())
    // A send at 14:30 UTC (01:30 on the 16th in Sydney) is inside [from, to).
    const send = new Date('2026-12-15T14:30:00Z').getTime()
    expect(send).toBeGreaterThanOrEqual(new Date(period.from).getTime())
    expect(send).toBeLessThan(new Date(period.to).getTime())
    // The label stops at today in the selected timezone, the 16th there.
    expect(period.label).toBe('Dec 2, 2026 \u2013 Dec 16, 2026')
  })

  it('does not drop the first hours of the day when a New York browser after 19:00 views UTC', () => {
    // 19:30 on 15 December in New York is 00:30 on 16 December UTC. The browser builds
    // [2 Dec, 16 Dec] (tomorrow, for it); the chart reads 16 December as a whole UTC day.
    const now = new Date('2026-12-16T00:30:00Z')
    const period = liveFlowsPeriod(['2026-12-02', '2026-12-16'], 'UTC', now)
    expect(period.to).toBe('2026-12-17T00:00:00.000Z')
    const send = new Date('2026-12-16T00:10:00Z').getTime()
    expect(send).toBeLessThan(new Date(period.to).getTime())
    expect(period.label).toBe('Dec 2, 2026 \u2013 Dec 16, 2026')
  })

  it('does the calendar arithmetic on the dates, across a daylight-saving change', () => {
    // Sydney moves its clocks forward on 4 October 2026: the day after 3 October starts at
    // 4 October 00:00 local (UTC+10 until 02:00), which is 3 October 14:00 UTC.
    const period = liveFlowsPeriod(['2026-09-30', '2026-10-03'], 'Australia/Sydney', new Date('2026-10-03T00:00:00Z'))
    expect(period.from).toBe('2026-09-29T14:00:00.000Z')
    expect(period.to).toBe('2026-10-03T14:00:00.000Z')
  })

  it('falls back to UTC for a timezone it does not know', () => {
    const period = liveFlowsPeriod(['2026-12-02', '2026-12-16'], 'Not/AZone', new Date('2026-12-15T15:00:00Z'))
    expect(period.from).toBe('2026-12-02T00:00:00.000Z')
    expect(period.to).toBe('2026-12-17T00:00:00.000Z')
  })

  it('never labels a period that ends before it starts', () => {
    const period = liveFlowsPeriod(['2026-12-20', '2026-12-21'], 'UTC', new Date('2026-12-15T15:00:00Z'))
    expect(period.label).toBe('Dec 20, 2026 \u2013 Dec 20, 2026')
  })
})
