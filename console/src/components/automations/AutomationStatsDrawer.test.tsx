import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import userEvent from '@testing-library/user-event'
import { render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App } from 'antd'
import { AutomationStatsDrawer } from './AutomationStatsDrawer'
import type { Automation } from '../../services/api/automation'
import { getAutomationLinkStats, getAutomationStats } from '../../services/api/messages_history'

const state = vi.hoisted(() => ({
  statsResult: {} as Record<string, unknown>,
  statsError: null as Error | null,
  linkResult: { link_stats: [] as Record<string, unknown>[] }
}))

vi.mock('../../services/api/messages_history', () => ({
  getAutomationStats: vi.fn(() =>
    state.statsError ? Promise.reject(state.statsError) : Promise.resolve(state.statsResult)
  ),
  getAutomationLinkStats: vi.fn(() => Promise.resolve(state.linkResult))
}))

const automation = {
  id: 'auto-1',
  workspace_id: 'ws-1',
  name: 'Welcome flow',
  status: 'live',
  list_id: 'list-1',
  root_node_id: 'node-1',
  nodes: [],
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z'
} as unknown as Automation

const sum = (over: Record<string, number> = {}) => ({
  total_sent: 0,
  total_delivered: 0,
  total_opened: 0,
  total_clicked: 0,
  total_failed: 0,
  total_bounced: 0,
  total_complained: 0,
  total_unsubscribed: 0,
  ...over
})

const renderDrawer = (range?: { from: string; to: string; label: string }) => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <App>
        <AutomationStatsDrawer
          open
          onClose={() => {}}
          workspaceId="ws-1"
          automation={automation}
          range={range}
        />
      </App>
    </QueryClientProvider>
  )
}

// One stat tile by its label: the label that sits inside an .ant-statistic, unlike
// the step-table column that can share the name.
const tileStatistic = (name: string) => {
  const label = screen
    .getAllByText(name)
    .find((el) => el.closest('.ant-statistic')) as HTMLElement
  return label.closest('.ant-statistic') as HTMLElement
}

describe('AutomationStatsDrawer', () => {
  beforeEach(() => {
    state.statsError = null
    vi.mocked(getAutomationStats).mockClear()
    vi.mocked(getAutomationLinkStats).mockClear()
  })

  it('renders the same tiles as the broadcast view and one row per email step', async () => {
    state.statsResult = {
      automation_id: 'auto-1',
      stats: sum({
        total_sent: 180,
        total_delivered: 170,
        total_opened: 70,
        total_opens_tracked: 160,
        total_unsubscribed: 2
      }),
      steps: [
        {
          template_id: 'tpl-welcome',
          template_name: 'Welcome email',
          template_subject: 'Welcome aboard',
          stats: sum({
            total_sent: 100,
            total_opened: 40,
            total_opens_tracked: 100,
            total_unsubscribed: 2
          })
        },
        {
          template_id: 'tpl-day3',
          template_name: 'Day 3 nudge',
          template_subject: 'Still interested?',
          stats: sum({ total_sent: 80, total_opened: 30, total_opens_tracked: 60 })
        }
      ]
    }
    renderDrawer()

    // Tiles: 70/160 opens = 43.75%, at-or-above 10% rounds to an integer like the
    // broadcast view; 2/180 unsubscribed = 1.1% keeps its decimal.
    await waitFor(() => expect(screen.getByText('44%')).toBeInTheDocument())
    // 'Sent' and 'Unsub.' also name step-table columns, so the tiles are two of each.
    expect(screen.getAllByText('Sent').length).toBeGreaterThan(1)
    expect(screen.getAllByText('Unsub.').length).toBeGreaterThan(1)
    expect(screen.getByText('1.1%')).toBeInTheDocument()

    // Step rows, in first-send order from the API.
    expect(screen.getByText('Welcome email')).toBeInTheDocument()
    expect(screen.getByText('Welcome aboard')).toBeInTheDocument()
    expect(screen.getByText('Day 3 nudge')).toBeInTheDocument()
    // The name says which email it is; its id is for developers
    expect(screen.queryByText('tpl-welcome')).not.toBeInTheDocument()

    // Step rates are shares of each step's tracked emails: 40/100 = 40%, 30/60 = 50%, in the
    // same rounding as the tiles above.
    expect(screen.getByText('40%')).toBeInTheDocument()
    expect(screen.getByText('50%')).toBeInTheDocument()
    // The second step is only partially tracked, so its base is spelled out.
    expect(screen.getByText('of 60 tracked')).toBeInTheDocument()
  })

  // One drawer used to show 13% on the tile and 12.5% on the same flow's table row
  it('shows a step whose stats did not arrive, instead of crashing the drawer', async () => {
    state.statsResult = {
      automation_id: 'auto-1',
      stats: sum({ total_sent: 5 }),
      steps: [{ template_id: 'tpl-lost', template_name: 'Lost stats' }]
    }
    renderDrawer()

    expect(await screen.findByText('Lost stats')).toBeInTheDocument()
    const row = screen.getByText('Lost stats').closest('tr') as HTMLElement
    expect(within(row).getAllByText('–').length).toBeGreaterThan(0)
  })

  it('names the drawer after the automation, in the words of the rest of the console', async () => {
    state.statsResult = { automation_id: 'auto-1', stats: sum({ total_sent: 1 }), steps: [] }
    renderDrawer()

    expect(await screen.findByText('Stats for Welcome flow')).toBeInTheDocument()
    expect(screen.queryByText(/Stats —/)).not.toBeInTheDocument()
  })

  it('rounds a step rate the way the tiles do', async () => {
    state.statsResult = {
      automation_id: 'auto-1',
      stats: sum({ total_sent: 840, total_delivered: 800, total_opened: 105, total_opens_tracked: 840 }),
      steps: [
        {
          template_id: 'tpl-welcome',
          template_name: 'Welcome email',
          stats: sum({ total_sent: 840, total_delivered: 800, total_opened: 105, total_opens_tracked: 840 })
        }
      ]
    }
    renderDrawer()

    await waitFor(() => expect(screen.getByText('Welcome email')).toBeInTheDocument())
    // 105 / 840 = 12.5%: the tile and the row both say 13%
    expect(within(tileStatistic('Opens')).getByText('13%')).toBeInTheDocument()
    const row = screen.getByText('Welcome email').closest('tr') as HTMLElement
    expect(within(row).getByText('13%')).toBeInTheDocument()
    expect(within(row).queryByText('12.5%')).not.toBeInTheDocument()
  })

  it('shows the empty state for a flow that has sent nothing', async () => {
    state.statsResult = { automation_id: 'auto-1', stats: sum(), steps: [] }
    renderDrawer()

    await waitFor(() =>
      expect(screen.getByText('This automation has not sent any messages yet')).toBeInTheDocument()
    )
  })

  it('shows every feedback tile as a number when only delivered is recorded', async () => {
    // The round-2 rule checked each metric on its own and used the workspace default:
    // 10 delivered, 0 bounced, 0 complained showed 100% / - / -. Feedback in scope
    // means every feedback tile is a number.
    state.statsResult = {
      automation_id: 'auto-1',
      stats: sum({ total_sent: 10, total_delivered: 10 }),
      steps: [{ template_id: 'tpl-welcome', stats: sum({ total_sent: 10, total_delivered: 10 }) }]
    }
    renderDrawer()

    await waitFor(() => expect(screen.getAllByText('tpl-welcome').length).toBeGreaterThan(0))
    for (const tile of ['Delivered', 'Bounced', 'Complaints']) {
      expect(within(tileStatistic(tile)).queryByText('Not reported')).not.toBeInTheDocument()
    }
  })

  it("says Not reported in the provider-feedback tiles when no message has any feedback", async () => {
    state.statsResult = {
      automation_id: 'auto-1',
      stats: sum({ total_sent: 10 }),
      steps: [{ template_id: 'tpl-welcome', stats: sum({ total_sent: 10 }) }]
    }
    renderDrawer()

    // Wait for the data itself: the section header renders while loading too. The
    // template id shows twice (name fallback and the id line) when no name resolved.
    await waitFor(() => expect(screen.getAllByText('tpl-welcome').length).toBeGreaterThan(0))
    for (const tile of ['Delivered', 'Bounced', 'Complaints']) {
      // 'Bounced' also names a step-table column; the tile is the one in a Statistic.
      const label = screen
        .getAllByText(tile)
        .find((el) => el.closest('.ant-statistic')) as HTMLElement
      const statistic = label.closest('.ant-statistic') as HTMLElement
      expect(within(statistic).getByText('Not reported')).toBeInTheDocument()
    }
  })

  it("shows an error instead of the empty state when the stats request fails", async () => {
    state.statsError = new Error('Request failed with status code 403')
    renderDrawer()

    await waitFor(() =>
      expect(screen.getByText('Could not load the stats for this automation')).toBeInTheDocument()
    )
    expect(screen.getByText('Request failed with status code 403')).toBeInTheDocument()
    // Not a successful empty answer, so no empty state and no zeroed tiles.
    expect(screen.queryByText('This automation has not sent any messages yet')).not.toBeInTheDocument()
    expect(screen.queryByText('Sent')).not.toBeInTheDocument()
  })

  it('offers Retry on a failed stats request, and shows the stats when it succeeds', async () => {
    state.statsError = new Error('Request failed with status code 500')
    renderDrawer()

    const retry = await screen.findByRole('button', { name: /retry/i })
    expect(screen.getByRole('alert')).toHaveTextContent('Request failed with status code 500')

    state.statsError = null
    state.statsResult = {
      automation_id: 'auto-1',
      stats: sum({ total_sent: 10, total_delivered: 9 }),
      steps: []
    }
    await userEvent.click(retry)

    await waitFor(() => expect(screen.queryByRole('alert')).not.toBeInTheDocument())
    expect(screen.getAllByText('Sent').length).toBeGreaterThan(0)
  })

  it('shows the eight tiles as two rows of four in the drawer', async () => {
    state.statsResult = {
      automation_id: 'auto-1',
      stats: sum({ total_sent: 10, total_delivered: 9 }),
      steps: []
    }
    renderDrawer()

    await waitFor(() => expect(screen.getAllByText('Sent').length).toBeGreaterThan(0))
    const columns = document.querySelectorAll('.ant-statistic')
    expect(columns).toHaveLength(8)
    columns.forEach((statistic) => {
      expect(statistic.closest('.ant-col')).toHaveClass('ant-col-6')
    })
  })

  it('shows feedback numbers the data proves, even when the workspace default is SMTP', async () => {
    // A step can send through another integration than the workspace default, so a
    // recorded bounce shows however the default provider is configured.
    state.statsResult = {
      automation_id: 'auto-1',
      stats: sum({ total_sent: 10, total_bounced: 2 }),
      steps: [
        {
          template_id: 'tpl-welcome',
          template_name: 'Welcome email',
          stats: sum({ total_sent: 10, total_bounced: 2 })
        },
        {
          template_id: 'tpl-day3',
          template_name: 'Day 3 nudge',
          stats: sum({ total_sent: 10 })
        }
      ]
    }
    renderDrawer()

    await waitFor(() => expect(screen.getByText('Welcome email')).toBeInTheDocument())

    // Tiles: feedback exists in scope (a bounce), so all three show numbers: Bounced
    // its rate (2/10), and Delivered / Complaints a real zero, not the no-data dash.
    expect(within(tileStatistic('Bounced')).getByText('20%')).toBeInTheDocument()
    expect(within(tileStatistic('Delivered')).queryByText('Not reported')).not.toBeInTheDocument()
    expect(within(tileStatistic('Complaints')).queryByText('Not reported')).not.toBeInTheDocument()

    // Per step the same rule on that step's own messages: the bounced step shows
    // its count, the quiet one says it was not reported.
    const bouncedRow = screen.getByText('Welcome email').closest('tr') as HTMLElement
    const quietRow = screen.getByText('Day 3 nudge').closest('tr') as HTMLElement
    expect(within(bouncedRow).getByText('2')).toBeInTheDocument()
    expect(within(quietRow).getByText('Not reported')).toBeInTheDocument()
  })

  it('counts every send and shows no period when opened without a range', async () => {
    state.statsResult = { automation_id: 'auto-1', stats: sum(), steps: [] }
    renderDrawer()

    await waitFor(() =>
      expect(screen.getByText('This automation has not sent any messages yet')).toBeInTheDocument()
    )
    expect(getAutomationStats).toHaveBeenCalledWith('ws-1', 'auto-1', undefined, undefined)
    expect(screen.queryByText(/^Period:/)).not.toBeInTheDocument()
  })

  it('says "in this period" when a flow has sent nothing in the given period', async () => {
    // A flow that has sent before but not within the period is not "yet" empty.
    state.statsResult = { automation_id: 'auto-1', stats: sum(), steps: [] }
    renderDrawer({
      from: '2026-12-02T00:00:00.000Z',
      to: '2026-12-17T00:00:00.000Z',
      label: 'Dec 2, 2026 - Dec 16, 2026'
    })

    await waitFor(() =>
      expect(screen.getByText('No messages sent for this automation in this period')).toBeInTheDocument()
    )
    expect(screen.queryByText('This automation has not sent any messages yet')).not.toBeInTheDocument()
  })

  it('counts only the given period, and says which one it is', async () => {
    state.statsResult = {
      automation_id: 'auto-1',
      stats: sum({ total_sent: 10, total_clicked: 4, total_clicks_tracked: 10 }),
      steps: [
        {
          template_id: 'tpl-welcome',
          template_name: 'Welcome email',
          stats: sum({ total_sent: 10, total_clicked: 4, total_clicks_tracked: 10 })
        }
      ]
    }
    state.linkResult = {
      link_stats: [{ url: 'https://example.com/promo', total_clicks: 9, unique_clicks: 3 }]
    }
    renderDrawer({
      from: '2026-12-02T00:00:00.000Z',
      to: '2026-12-15T23:59:59.999Z',
      label: 'Dec 2, 2026 – Dec 15, 2026'
    })

    await waitFor(() => expect(screen.getByText('Welcome email')).toBeInTheDocument())
    expect(getAutomationStats).toHaveBeenCalledWith(
      'ws-1',
      'auto-1',
      '2026-12-02T00:00:00.000Z',
      '2026-12-15T23:59:59.999Z'
    )
    expect(screen.getByText('Period: Dec 2, 2026 – Dec 15, 2026')).toBeInTheDocument()

    // The per-link counts of a step follow the same period as the step rows.
    await userEvent.click(screen.getByRole('button', { name: 'Expand row' }))
    await waitFor(() => expect(screen.getByText('https://example.com/promo')).toBeInTheDocument())
    expect(getAutomationLinkStats).toHaveBeenCalledWith(
      'ws-1',
      'auto-1',
      'tpl-welcome',
      '2026-12-02T00:00:00.000Z',
      '2026-12-15T23:59:59.999Z'
    )
  })

  it('loads the per-link click table when a step row is expanded', async () => {
    state.statsResult = {
      automation_id: 'auto-1',
      stats: sum({ total_sent: 10, total_clicked: 4, total_clicks_tracked: 10 }),
      steps: [
        {
          template_id: 'tpl-welcome',
          template_name: 'Welcome email',
          stats: sum({ total_sent: 10, total_clicked: 4, total_clicks_tracked: 10 })
        }
      ]
    }
    state.linkResult = {
      link_stats: [{ url: 'https://example.com/promo', total_clicks: 9, unique_clicks: 3 }]
    }
    renderDrawer()

    await waitFor(() => expect(screen.getByText('Welcome email')).toBeInTheDocument())
    await userEvent.click(screen.getByRole('button', { name: 'Expand row' }))

    await waitFor(() => expect(screen.getByText('https://example.com/promo')).toBeInTheDocument())
    // 3 of the 10 tracked recipients clicked the top link.
    expect(screen.getByText('30%')).toBeInTheDocument()
  })
})
