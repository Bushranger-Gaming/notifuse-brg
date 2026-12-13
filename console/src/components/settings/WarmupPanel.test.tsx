import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from 'antd'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { SenderDomainsSettings } from './SenderDomainsSettings'
import { senderDomainService } from '../../services/api/senderDomains'
import type {
  SenderDomainView,
  SenderHistoryDay,
  WarmupStep
} from '../../services/api/senderDomains'
import type { WorkspaceMember } from '../../services/api/workspace'

i18n.loadAndActivate({ locale: 'en', messages: {} })

vi.mock('../../services/api/senderDomains', () => ({
  senderDomainService: {
    list: vi.fn(),
    update: vi.fn()
  }
}))

// The sending rules say when the sending day turns; undefined is a read that failed or is still out.
const rules = vi.hoisted(() => ({ current: undefined as Record<string, unknown> | undefined }))
vi.mock('../../hooks/useSendingRules', () => ({
  useSendingRules: () => ({ data: rules.current && { sending_rules: rules.current } })
}))

// The workspace's clock, ahead of the test runner's UTC.
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' } }] })
}))

const DOMAIN = 'news.kangapokies2.com'

const STEPS: WarmupStep[] = [
  { until_day: 5, growth_pct: 25 },
  { until_day: 10, growth_pct: 15 },
  { until_day: 14, growth_pct: 10 },
  { until_day: null, growth_pct: 3 }
]

const setViewportNarrow = (narrow: boolean) => {
  vi.mocked(window.matchMedia).mockImplementation(
    (query: string) =>
      ({
        matches: narrow && query.includes('max-width'),
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn()
      }) as unknown as MediaQueryList
  )
}

/**
 * Days up to the 12th of December, newest first, with the sends given newest first. Today has
 * no verdict yet, as the server answers it.
 */
const historyOf = (
  sent: number[],
  overrides: Record<number, Partial<SenderHistoryDay>> = {}
): SenderHistoryDay[] =>
  sent.map((count, index) => ({
    date: new Date(Date.UTC(2026, 11, 12 - index)).toISOString().slice(0, 10),
    sent: count,
    bounced_pct: 0.5,
    limit: count === 0 ? undefined : count + 100,
    outcome: index === 0 ? ('' as const) : ('grew' as const),
    stopped: false,
    happened: index === 0 ? '' : 'grew',
    ...overrides[index]
  }))

const SENT_14 = [1640, 1500, 1400, 1300, 1200, 1100, 1000, 900, 800, 700, 600, 500, 0, 0]

const makeView = (overrides: Partial<SenderDomainView> = {}): SenderDomainView => ({
  domain: DOMAIN,
  daily_cap: 3000,
  state: 'active',
  has_record: true,
  updated_at: '2026-12-10T00:05:00Z',
  updated_by: 'migration',
  integrations: [
    { integration_id: 'unione', integration_name: 'UniOne', sender_addresses: ['a@news.kangapokies2.com'] }
  ],
  pools: [],
  last_24h: { sent: 1640, delivered: 1600, deferred: 2, bounced: 26 },
  warmup_enabled: true,
  warmup_day: 12,
  warmup_start_cap: 500,
  warmup_steps: STEPS,
  warmup_bad_day_cut_pct: 25,
  warmup_min_use_pct: 50,
  feedback_source: 'unione_events',
  bounce_stop_enabled: true,
  bounce_stop_threshold_pct: 5,
  todays_cap: 2971,
  tomorrows_cap_if_clean: 3268,
  tomorrows_cap_if_bad: 2228,
  hard_bounce_rate_today: 1.6,
  sent_today: 1640,
  hard_bounced_today: 26,
  history: historyOf(SENT_14),
  ...overrides
})

const renderPage = ({ canManage = true }: { canManage?: boolean } = {}) => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } }
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <App>
          <SenderDomainsSettings workspaceId="ws1" members={MEMBERS} canManage={canManage} />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
}

/** The one person who writes here: what the server stores is the id. */
const MEMBERS = [{ user_id: 'u-tony', email: 'tony@example.test' }] as unknown as WorkspaceMember[]

const openDrawer = async (view: SenderDomainView, options: { canManage?: boolean } = {}) => {
  vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [view] })
  vi.mocked(senderDomainService.update).mockResolvedValue({ sender_domain: view } as never)
  const user = userEvent.setup()
  const page = renderPage(options)
  await user.click(await screen.findByText(view.domain))
  await screen.findByTestId('sender-domain-hold-block')
  return { user, ...page }
}

const retype = async (user: ReturnType<typeof userEvent.setup>, label: string, value: string) => {
  const field = await screen.findByLabelText(label)
  await user.clear(field)
  await user.type(field, value)
}

/** A closed dialog may stay in the page, hidden, until its animation ends: closed is gone or not visible. */
const expectClosed = (text: string) => {
  for (const element of screen.queryAllByText(text)) expect(element).not.toBeVisible()
}

/** The dialog a question is asked in; the confirm of antd names its title twice. */
const dialogOf = async (title: string) =>
  (await screen.findAllByText(title))[0].closest('.ant-modal') as HTMLElement

const saved = () => vi.mocked(senderDomainService.update).mock.calls.map(([request]) => request)

beforeEach(() => {
  vi.clearAllMocks()
  setViewportNarrow(false)
  // 12:00 on the 12th of December in Brisbane; only the clock is faked, never the timers.
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-12T02:00:00Z'))
  rules.current = { sending_day_reset_utc: '00:00' }
})

afterEach(() => {
  vi.useRealTimers()
})

describe('the warm-up card: day 12 of 14', () => {
  it('says the day, the steps, the rules and the numbers as drawn', async () => {
    await openDrawer(makeView())
    const card = await screen.findByTestId('warmup-card')

    expect(within(card).getByText('Daily limit and warm-up')).toBeInTheDocument()
    expect(within(card).getByTestId('warmup-progress')).toHaveTextContent('Day 12 of 14')
    expect(within(card).getByLabelText('Start limit')).toHaveValue('500')
    expect(within(card).getByText('How the limit grows')).toBeInTheDocument()

    const steps = within(card).getAllByTestId('warmup-step')
    expect(steps).toHaveLength(4)
    expect(steps.map((step) => within(step).getByTestId('step-first-day').textContent)).toEqual([
      '2',
      '6',
      '11',
      '15'
    ])
    expect(within(card).getByLabelText('Last day of step 1')).toHaveValue('5')
    expect(within(card).getByLabelText('Last day of step 3')).toHaveValue('14')
    expect(within(card).getByLabelText('Growth of step 2')).toHaveValue('15')
    expect(within(card).getByLabelText('Growth of step 4')).toHaveValue('3')
    expect(steps[3]).toHaveTextContent('From day')
    expect(steps[3]).toHaveTextContent('% a day, with no end')
    expect(within(steps[0]).getByText('Days')).toBeInTheDocument()

    expect(within(card).getByLabelText('Cut after a bad day')).toHaveValue('25')
    expect(within(card).getByLabelText('Share of the limit used')).toHaveValue('50')
    expect(card).toHaveTextContent(
      'A bad day: the 5% stop was reached, or too many emails were delayed, blocked or marked as spam.'
    )
    expect(card).toHaveTextContent(
      'After a near miss, or with too few emails to judge, the limit stays the same.'
    )
    expect(card).toHaveTextContent("Changes here count from tomorrow. Today's limit stays as it is.")
    expect(within(card).getByTestId('sending-day')).toHaveTextContent(
      'A sending day starts at 10:00 Brisbane time (00:00 UTC) and ends at 10:00 the next day.'
    )
  })

  it('draws one segment per day of the scale, filled up to today', async () => {
    await openDrawer(makeView())
    const bar = await screen.findByRole('progressbar', { name: 'Warm-up progress' })
    const segments = Array.from(bar.children)
    expect(segments).toHaveLength(14)
    expect(segments.filter((segment) => segment.getAttribute('data-filled') === 'true')).toHaveLength(12)
  })

  it('shows the three numbers the server answered, and both limits of tomorrow', async () => {
    await openDrawer(makeView())
    const numbers = await screen.findByTestId('warmup-numbers')

    expect(numbers).toHaveTextContent("Today's limit")
    expect(numbers).toHaveTextContent('2,971')
    expect(numbers).toHaveTextContent('Sent so far today')
    expect(numbers).toHaveTextContent('1,640')
    expect(numbers).toHaveTextContent("Tomorrow's limit")
    expect(numbers).toHaveTextContent('3,268')
    expect(screen.getByTestId('tomorrow-note')).toHaveTextContent(
      'Tomorrow: 3,268 if today goes well, 2,228 after a bad day.'
    )
  })

  it('leaves out a number the server did not answer', async () => {
    await openDrawer(makeView({ sent_today: undefined, hard_bounced_today: undefined }))
    const numbers = await screen.findByTestId('warmup-numbers')
    expect(numbers).not.toHaveTextContent('Sent so far today')
    expect(numbers).toHaveTextContent("Today's limit")
  })

  it('works out the first day of a step from the last day typed above it', async () => {
    const { user } = await openDrawer(makeView())
    const last = await screen.findByLabelText('Last day of step 1')
    await user.clear(last)
    await user.type(last, '7')

    const firstDays = screen.getAllByTestId('step-first-day').map((box) => box.textContent)
    expect(firstDays).toEqual(['2', '8', '11', '15'])
  })
})

describe('the warm-up card: past the scale', () => {
  it('says day 23 and the endless growth, with no progress bar', async () => {
    await openDrawer(makeView({ warmup_day: 23, todays_cap: 4691, tomorrows_cap_if_clean: 4831, tomorrows_cap_if_bad: 3518 }))
    expect(await screen.findByTestId('warmup-progress')).toHaveTextContent('Day 23, growing 3% a day')
    expect(screen.queryByRole('progressbar', { name: 'Warm-up progress' })).not.toBeInTheDocument()
    expect(screen.getByTestId('tomorrow-note')).toHaveTextContent(
      'Tomorrow: 4,831 if today goes well, 3,518 after a bad day.'
    )
  })

  it('takes the 14 from the steps, not from a constant', async () => {
    await openDrawer(
      makeView({
        warmup_day: 3,
        warmup_steps: [
          { until_day: 7, growth_pct: 20 },
          { until_day: null, growth_pct: 5 }
        ]
      })
    )
    expect(await screen.findByTestId('warmup-progress')).toHaveTextContent('Day 3 of 7')
    const bar = screen.getByRole('progressbar', { name: 'Warm-up progress' })
    expect(bar.children).toHaveLength(7)
  })

  it('says nothing of the day for a server that does not answer it', async () => {
    await openDrawer(makeView({ warmup_day: undefined }))
    await screen.findByTestId('warmup-card')
    expect(screen.queryByTestId('warmup-progress')).not.toBeInTheDocument()
  })
})

describe('the warm-up card: off', () => {
  const off = () => makeView({ warmup_enabled: false, bounce_stop_enabled: false })

  it('greys the steps, says the domain cap applies and shows the cap field', async () => {
    await openDrawer(off())
    const card = await screen.findByTestId('warmup-card')

    expect(within(card).getByTestId('warmup-off')).toHaveTextContent(
      "Warm-up is off. The domain's own daily cap applies."
    )
    expect(within(card).getAllByTestId('warmup-step')).toHaveLength(4)
    expect(within(card).getByLabelText('Start limit')).toBeDisabled()
    expect(within(card).getByLabelText('Growth of step 1')).toBeDisabled()
    expect(within(card).getByLabelText('Cut after a bad day')).toBeDisabled()
    expect(within(card).getByLabelText('Cap per day')).toBeEnabled()
    expect(within(card).queryByTestId('warmup-numbers')).not.toBeInTheDocument()
    expect(within(card).getByLabelText('Cap per day')).toHaveValue('3000')
  })

  it('shows the cap field with its old and new line, only now', async () => {
    const { user } = await openDrawer(off())
    const cap = await screen.findByLabelText('Cap per day')
    await user.clear(cap)
    await user.type(cap, '4000')
    expect(await screen.findByTestId('cap-change')).toHaveTextContent(
      'Now 3,000 emails a day. After saving: 4,000.'
    )
  })

  it('says the domain keeps sending when its daily stop is off', async () => {
    await openDrawer(off())
    const status = await screen.findByTestId('bounce-status')
    expect(status).toHaveAttribute('data-status', 'no-stop')
    expect(status).toHaveTextContent('Sending, with no daily stop')
    expect(status).toHaveTextContent(
      'If many emails bounce, this domain keeps sending. Gmail and Microsoft can then block it.'
    )
  })

  it('shows no cap field while the warm-up is on', async () => {
    await openDrawer(makeView())
    await screen.findByTestId('warmup-card')
    expect(screen.queryByLabelText('Cap per day')).not.toBeInTheDocument()
  })
})

describe('the warm-up card: a domain that cannot be judged', () => {
  it('says so in amber when no delivery results arrive', async () => {
    await openDrawer(makeView({ feedback_missing: true }))
    expect(await screen.findByTestId('warmup-cannot-judge')).toHaveTextContent(
      "We don't receive delivery results for this domain yet, so its limit stays the same. Check the delivery webhook of its integration."
    )
  })

  it('says nothing when they arrive, whatever the source is called', async () => {
    await openDrawer(makeView({ feedback_source: undefined }))
    await screen.findByTestId('warmup-card')
    expect(screen.queryByTestId('warmup-cannot-judge')).not.toBeInTheDocument()
  })

  it('says nothing while the warm-up is off', async () => {
    await openDrawer(makeView({ warmup_enabled: false, feedback_missing: true }))
    await screen.findByTestId('warmup-card')
    expect(screen.queryByTestId('warmup-cannot-judge')).not.toBeInTheDocument()
  })
})

describe('the warm-up card: a limit held by hand', () => {
  it('says the limit does not grow', async () => {
    await openDrawer(makeView({ warmup_hold: true }))
    expect(await screen.findByTestId('warmup-held-by-hand')).toHaveTextContent(
      'Held by hand: the limit does not grow until the hold is taken off.'
    )
  })

  it('says tomorrow stays the same, and what it would have grown to', async () => {
    await openDrawer(
      makeView({
        warmup_hold: true,
        tomorrows_cap_if_clean: 625,
        tomorrows_cap_if_bad: 500,
        tomorrows_cap_without_hold: 781
      })
    )
    expect(await screen.findByTestId('tomorrow-note')).toHaveTextContent(
      'Tomorrow: stays at 625, because the warm-up is held by hand. Without the hold it would grow to 781 if today goes well. After a bad day: 500.'
    )
  })

  it('says nothing for a limit that moves', async () => {
    await openDrawer(makeView())
    await screen.findByTestId('warmup-card')
    expect(screen.queryByTestId('warmup-held-by-hand')).not.toBeInTheDocument()
  })
})

describe('the warm-up card: a day that stayed the same', () => {
  it('shows the reason of the held day in place of the tomorrow sentence', async () => {
    await openDrawer(
      makeView({
        warmup_day: 1,
        todays_cap: 500,
        tomorrows_cap_if_clean: 500,
        tomorrows_cap_if_bad: 500,
        history: historyOf([140, 28], {
          1: {
            outcome: 'held',
            happened: 'held at day 1'
          }
        }),
        last_reason: '28 of 500 sent; the limit grows once 50% of it is used'
      })
    )
    const note = await screen.findByTestId('tomorrow-note')
    expect(note).toHaveTextContent(
      'The limit stayed the same: 28 of 500 sent; the limit grows once 50% of it is used'
    )
    expect(note).toHaveTextContent('if today goes well')
    expect(screen.getByTestId('warmup-progress')).toHaveTextContent('Day 1 of 14')
  })
})

describe('the stop card', () => {
  it('says sending, with the counts, while the day is under the stop', async () => {
    await openDrawer(makeView())
    const card = await screen.findByTestId('bounce-card')

    expect(within(card).getByText('Stop for the day when bounces are high')).toBeInTheDocument()
    expect(within(card).getByLabelText('Stop at')).toHaveValue('5')
    expect(card).toHaveTextContent(
      '% of emails bounced today. This only counts once the domain has sent 100 emails that day.'
    )
    const status = within(card).getByTestId('bounce-status')
    expect(status).toHaveAttribute('data-status', 'sending')
    expect(status).toHaveTextContent('Sending')
    expect(status).toHaveTextContent(
      '1.6% bounced so far today (26 of 1,640). That is under the 5% stop.'
    )
  })

  it('says the stop is about to come when the share is over it and the engine has not looked yet', async () => {
    await openDrawer(makeView({ hard_bounce_rate_today: 6.2, hard_bounced_today: 80, sent_today: 1290 }))
    const status = await screen.findByTestId('bounce-status')
    expect(status).toHaveTextContent('That reaches the 5% stop: the domain stops at the next check, within minutes.')
    expect(status).not.toHaveTextContent('only counts once')
  })

  it('draws a bar to twice the threshold, green below it, with the threshold marked', async () => {
    await openDrawer(makeView())
    const card = await screen.findByTestId('bounce-card')
    const fill = within(card).getByTestId('bounce-fill')
    expect(fill).toHaveAttribute('data-over', 'false')
    expect(parseFloat(fill.style.width)).toBeCloseTo(16, 5)
    expect(fill.style.backgroundColor).toBe('rgb(82, 196, 26)')
    expect(within(card).getByText('0%')).toBeInTheDocument()
    expect(within(card).getByText('5% stop')).toBeInTheDocument()
    expect(within(card).getByText('10%')).toBeInTheDocument()
  })

  it('says there are no emails yet on a day with none, and leaves the counts out when it has none', async () => {
    await openDrawer(makeView({ hard_bounce_rate_today: undefined, sent_today: 0, hard_bounced_today: 0 }))
    expect(await screen.findByTestId('bounce-status')).toHaveTextContent('No emails sent yet today.')
  })

  it('leaves the counts out when the server did not answer them, and invents none', async () => {
    await openDrawer(makeView({ sent_today: undefined, hard_bounced_today: undefined }))
    const status = await screen.findByTestId('bounce-status')
    expect(status).toHaveTextContent('1.6% bounced so far today. That is under the 5% stop.')
    expect(status).not.toHaveTextContent('(')
  })

  describe('stopped', () => {
    const stopped = () =>
      makeView({
        domain: 'mail.kangapokies1.com',
        state: 'held_gate',
        state_since: '2026-12-12T01:12:00Z',
        state_resumes_at: '2026-12-13T00:00:00Z',
        bounce_stop_at: '2026-12-12T01:12:00Z',
        warmup_day: 3,
        todays_cap: 781,
        tomorrows_cap_if_clean: 977,
        tomorrows_cap_if_bad: 586,
        hard_bounce_rate_today: 6.2,
        sent_today: 764,
        hard_bounced_today: 47,
        history: historyOf([764, 500, 400], { 0: { stopped: true, bounced_pct: 6.2, happened: 'stopped at 11:12' } })
      })

    it('says until when, how much bounced and since when, on the workspace clock', async () => {
      await openDrawer(stopped())
      const status = await screen.findByTestId('bounce-status')
      expect(status).toHaveAttribute('data-status', 'stopped')
      expect(status).toHaveTextContent('Stopped until 10:00 tomorrow: 6.2% bounced, since 11:12')
      expect(status).toHaveTextContent('Starts again at 10:00 Brisbane (00:00 UTC).')
      expect(status).toHaveTextContent('47 of 764 emails bounced.')
    })

    it('fills the bar red, past the threshold mark', async () => {
      await openDrawer(stopped())
      const fill = await screen.findByTestId('bounce-fill')
      expect(fill).toHaveAttribute('data-over', 'true')
      expect(parseFloat(fill.style.width)).toBeCloseTo(62, 5)
      expect(fill.style.backgroundColor).toBe('rgb(255, 77, 79)')
    })

    it("shows tomorrow's limit after a bad day, with its own sentence", async () => {
      await openDrawer(stopped())
      const numbers = await screen.findByTestId('warmup-numbers')
      expect(numbers).toHaveTextContent("Tomorrow's limit")
      expect(numbers).toHaveTextContent('586')
      expect(numbers).not.toHaveTextContent('977')
      expect(screen.getByTestId('tomorrow-note')).toHaveTextContent(
        'Tomorrow: 586, because today was a bad day.'
      )
    })

    it('offers no way to end the stop early', async () => {
      await openDrawer(stopped())
      await screen.findByTestId('bounce-status')
      expect(screen.queryByRole('button', { name: /resume|end the stop|release/i })).not.toBeInTheDocument()
    })

    it('says the rate and the time only when the server gave them', async () => {
      await openDrawer(
        makeView({
          state: 'held_gate',
          state_resumes_at: '2026-12-13T00:00:00Z',
          hard_bounce_rate_today: undefined,
          bounce_stop_today_rate: undefined,
          bounce_stop_at: undefined,
          sent_today: undefined,
          hard_bounced_today: undefined
        })
      )
      const status = await screen.findByTestId('bounce-status')
      expect(status).toHaveTextContent('Stopped until 10:00 tomorrow')
      expect(status).not.toHaveTextContent('bounced')
      expect(status).not.toHaveTextContent('since')
    })
  })
})

describe('the last 14 days', () => {
  it('draws one bar a day, oldest left and today right, each with its words', async () => {
    await openDrawer(
      makeView({
        history: historyOf(SENT_14, {
          0: { limit: 2971, bounced_pct: 1.6 }
        })
      })
    )
    const card = await screen.findByTestId('history-card')
    const bars = within(card).getAllByTestId('history-bar')
    expect(bars).toHaveLength(14)

    const today = bars[13]
    expect(today).toHaveAccessibleName('12 Dec: 1,640 sent, limit 2,971, 1.6% bounced')
    expect(bars[0]).toHaveAccessibleName(/^29 Nov: 0 sent/)
    expect(within(card).getByText('29 Nov')).toBeInTheDocument()
    expect(within(card).getByText('12 Dec (today)')).toBeInTheDocument()
  })

  it('tells the four kinds apart and names each in a legend', async () => {
    await openDrawer(
      makeView({
        history: historyOf([764, 500, 400, 0], {
          0: { stopped: true, bounced_pct: 6.2 },
          1: { outcome: 'held' }
        })
      })
    )
    const card = await screen.findByTestId('history-card')
    expect(within(card).getAllByTestId('history-bar').map((bar) => bar.getAttribute('data-kind'))).toEqual([
      'none',
      'sent',
      'held',
      'stopped'
    ])
    const legend = within(card).getByTestId('history-legend')
    for (const word of ['Sent', 'Stopped (a bad day)', 'Stayed the same', 'No emails']) {
      expect(within(legend).getByText(word)).toBeInTheDocument()
    }
  })

  it('counts no stops', async () => {
    await openDrawer(makeView())
    expect(await screen.findByTestId('history-stops')).toHaveTextContent(
      /^No stops in the last 14 days\.$/
    )
  })

  it('says that with the stop off none could happen', async () => {
    await openDrawer(makeView({ bounce_stop_enabled: false }))
    expect(await screen.findByTestId('history-stops')).toHaveTextContent(
      'No stops in the last 14 days. With the stop off, none could happen.'
    )
  })

  it('counts the stops with their days and shares', async () => {
    await openDrawer(
      makeView({
        history: historyOf([764, 500, 400, 300], {
          0: { stopped: true, bounced_pct: 6.2 },
          3: { stopped: true, bounced_pct: 5.4 }
        })
      })
    )
    expect(await screen.findByTestId('history-stops')).toHaveTextContent(
      'Stopped twice in the last 14 days: 9 Dec at 5.4%, 12 Dec at 6.2%.'
    )
  })

  it('says once for one stop', async () => {
    await openDrawer(makeView({ history: historyOf([764, 500], { 0: { stopped: true, bounced_pct: 6.2 } }) }))
    expect(await screen.findByTestId('history-stops')).toHaveTextContent(
      'Stopped once in the last 14 days: 12 Dec at 6.2%.'
    )
  })

  it('says nothing of stops when the server does not tell which days stopped', async () => {
    await openDrawer(
      makeView({
        history: historyOf([764, 500]).map((entry) => ({ ...entry, stopped: undefined }))
      })
    )
    await screen.findByTestId('history-card')
    expect(screen.queryByTestId('history-stops')).not.toBeInTheDocument()
  })

  it('shows no card for a domain with no history', async () => {
    await openDrawer(makeView({ history: undefined }))
    await screen.findByTestId('warmup-card')
    expect(screen.queryByTestId('history-card')).not.toBeInTheDocument()
  })
})

describe('saving what changed', () => {
  const save = (user: ReturnType<typeof userEvent.setup>) =>
    user.click(screen.getByRole('button', { name: 'Save' }))
  it('writes nothing when nothing was changed', async () => {
    const { user } = await openDrawer(makeView())
    await screen.findByTestId('warmup-card')
    await save(user)
    expect(saved()).toEqual([])
  })

  it('writes nothing for a scale retyped to the same numbers', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Last day of step 2', '10')
    await retype(user, 'Growth of step 1', '25')
    await save(user)
    expect(saved()).toEqual([])
  })

  it('sends the start limit alone', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Start limit', '600')
    await save(user)
    await waitFor(() =>
      expect(saved()).toEqual([{ workspace_id: 'ws1', domain: DOMAIN, warmup_start_cap: 600 }])
    )
  })

  it('sends the cut after a bad day alone', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Cut after a bad day', '30')
    await save(user)
    await waitFor(() =>
      expect(saved()).toEqual([{ workspace_id: 'ws1', domain: DOMAIN, warmup_bad_day_cut_pct: 30 }])
    )
  })

  it('sends the share of the limit that must be used alone', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Share of the limit used', '40')
    await save(user)
    await waitFor(() =>
      expect(saved()).toEqual([{ workspace_id: 'ws1', domain: DOMAIN, warmup_min_use_pct: 40 }])
    )
  })

  it('sends the threshold of the stop alone', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Stop at', '8')
    await save(user)
    await waitFor(() =>
      expect(saved()).toEqual([{ workspace_id: 'ws1', domain: DOMAIN, bounce_stop_threshold_pct: 8 }])
    )
  })

  it('sends the whole scale when one step changed, the last step with no last day', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Last day of step 2', '12')
    await save(user)
    await waitFor(() =>
      expect(saved()).toEqual([
        {
          workspace_id: 'ws1',
          domain: DOMAIN,
          warmup_steps: [
            { until_day: 5, growth_pct: 25 },
            { until_day: 12, growth_pct: 15 },
            { until_day: 14, growth_pct: 10 },
            { until_day: null, growth_pct: 3 }
          ]
        }
      ])
    )
  })

  it('sends the whole scale when only a growth changed', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Growth of step 4', '4')
    await save(user)
    await waitFor(() => expect(saved()).toHaveLength(1))
    expect(saved()[0]).toEqual({
      workspace_id: 'ws1',
      domain: DOMAIN,
      warmup_steps: [
        { until_day: 5, growth_pct: 25 },
        { until_day: 10, growth_pct: 15 },
        { until_day: 14, growth_pct: 10 },
        { until_day: null, growth_pct: 4 }
      ]
    })
  })

  it('sends several changed fields in the one request, and no field that did not change', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Start limit', '600')
    await retype(user, 'Cut after a bad day', '30')
    await save(user)
    await waitFor(() => expect(saved()).toHaveLength(1))
    expect(saved()[0]).toStrictEqual({
      workspace_id: 'ws1',
      domain: DOMAIN,
      warmup_start_cap: 600,
      warmup_bad_day_cut_pct: 30
    })
  })

  it('refuses last days of 5 and 4, and sends nothing', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Last day of step 2', '4')
    expect(await screen.findByText('The last day comes after day 5')).toBeInTheDocument()
    await save(user)
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(saved()).toEqual([])
  })

  it('refuses last days of 5 and 5, and sends nothing', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Last day of step 2', '5')
    expect(await screen.findByText('The last day comes after day 5')).toBeInTheDocument()
    await save(user)
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(saved()).toEqual([])
  })

  it('refuses a last day that is not whole, and a growth over 100', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Last day of step 1', '5.5')
    expect(await screen.findByText('The last day is a whole number')).toBeInTheDocument()
    await retype(user, 'Last day of step 1', '5')
    await retype(user, 'Growth of step 3', '101')
    expect((await screen.findAllByText('The growth is a number from 0 to 100')).length).toBeGreaterThan(0)
    await save(user)
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(saved()).toEqual([])
  })

  it('refuses a cut over 90, a share over 100, a stop of 0 and an empty start limit', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Cut after a bad day', '91')
    expect(await screen.findByText('The cut is a number from 0 to 90')).toBeInTheDocument()
    await retype(user, 'Cut after a bad day', '90')
    await retype(user, 'Share of the limit used', '101')
    expect(await screen.findByText('The share is a number from 0 to 100')).toBeInTheDocument()
    await retype(user, 'Share of the limit used', '100')
    await retype(user, 'Stop at', '0')
    expect(await screen.findByText('The stop is a number from 1 to 50')).toBeInTheDocument()
    await retype(user, 'Stop at', '5')
    await user.clear(screen.getByLabelText('Start limit'))
    expect(await screen.findByText('The start limit is a whole number from 1')).toBeInTheDocument()
    await save(user)
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(saved()).toEqual([])
  })

  it('takes the edges: a cut of 90, a share of 0 and a stop of 50', async () => {
    const { user } = await openDrawer(makeView())
    await retype(user, 'Cut after a bad day', '90')
    await retype(user, 'Share of the limit used', '0')
    await retype(user, 'Stop at', '50')
    await save(user)
    await waitFor(() => expect(saved()).toHaveLength(1))
    expect(saved()[0]).toStrictEqual({
      workspace_id: 'ws1',
      domain: DOMAIN,
      warmup_bad_day_cut_pct: 90,
      warmup_min_use_pct: 0,
      bounce_stop_threshold_pct: 50
    })
  })
})

describe('the two confirmations of the warm-up', () => {
  const warmupSwitch = () => screen.getByRole('switch', { name: 'Warm-up' })

  it('asks before switching the warm-up off, in the words of the design, and changes the form only', async () => {
    const { user } = await openDrawer(makeView())
    await screen.findByTestId('warmup-card')
    await user.click(warmupSwitch())

    await dialogOf('Switch warm-up off?')
    expect(
      screen.getByText("The domain's own cap of 3,000 emails a day applies from now on.")
    ).toBeInTheDocument()
    expect(saved()).toEqual([])
    // Nothing changed behind the question.
    expect(warmupSwitch()).toBeChecked()

    await user.click(screen.getByRole('button', { name: 'Switch off' }))
    await waitFor(() => expect(warmupSwitch()).not.toBeChecked())
    expect(saved()).toEqual([])
    expect(await screen.findByTestId('warmup-off')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(saved()).toEqual([{ workspace_id: 'ws1', domain: DOMAIN, warmup_enabled: false }])
    )
  })

  it('drops an unsaved change to the scale when the warm-up is switched off', async () => {
    const { user } = await openDrawer(makeView())
    await screen.findByTestId('warmup-card')
    await retype(user, 'Start limit', '0')
    await user.click(warmupSwitch())
    const question = await dialogOf('Switch warm-up off?')
    await user.click(within(question).getByRole('button', { name: 'Switch off' }))
    await waitFor(() => expect(warmupSwitch()).not.toBeChecked())

    // An impossible limit behind a greyed box would otherwise stop the save with no way to mend it.
    expect(screen.getByLabelText('Start limit')).toHaveValue('500')
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(saved()).toEqual([{ workspace_id: 'ws1', domain: DOMAIN, warmup_enabled: false }])
    )
  })

  it('keeps the warm-up on when the question is cancelled', async () => {
    const { user } = await openDrawer(makeView())
    await screen.findByTestId('warmup-card')
    await user.click(warmupSwitch())
    const question = await dialogOf('Switch warm-up off?')
    await user.click(within(question).getByRole('button', { name: 'Cancel' }))

    await waitFor(() => expectClosed('Switch warm-up off?'))
    expect(warmupSwitch()).toBeChecked()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(saved()).toEqual([])
  })

  it('asks before switching the warm-up on, with the start limit and the domain cap', async () => {
    const { user } = await openDrawer(makeView({ warmup_enabled: false }))
    await screen.findByTestId('warmup-card')
    await user.click(warmupSwitch())

    await dialogOf('Switch warm-up on?')
    expect(
      screen.getByText(
        "The limit starts at 500 emails a day and grows from there. The domain's own cap of 3,000 does not apply while warm-up is on."
      )
    ).toBeInTheDocument()
    expect(saved()).toEqual([])

    await user.click(screen.getByRole('button', { name: 'Switch on' }))
    await waitFor(() => expect(warmupSwitch()).toBeChecked())
    expect(await screen.findByText('How the limit grows')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(saved()).toEqual([{ workspace_id: 'ws1', domain: DOMAIN, warmup_enabled: true }])
    )
  })

  it('names the cap that was typed, not the one that was opened with', async () => {
    const { user } = await openDrawer(makeView({ warmup_enabled: false }))
    const cap = await screen.findByLabelText('Cap per day')
    await user.clear(cap)
    await user.type(cap, '4500')
    await user.click(warmupSwitch())
    expect(await screen.findByText(/The domain's own cap of 4,500 does not apply/)).toBeInTheDocument()
  })
})

describe('the confirmation of the stop', () => {
  const stopSwitch = () => screen.getByRole('switch', { name: 'Daily stop' })

  it('asks in the words of the design, and will not turn it off without a reason of 10 characters', async () => {
    const { user } = await openDrawer(makeView())
    await screen.findByTestId('bounce-card')
    await user.click(stopSwitch())

    await dialogOf(`Turn off the daily stop for ${DOMAIN}?`)
    expect(
      screen.getByText(
        'Without it, this domain keeps sending even when 5% or more of its emails bounce. Gmail and Microsoft can then block the domain, and every flow that sends from it.'
      )
    ).toBeInTheDocument()
    expect(screen.getByText('Shown on the domain while the stop is off')).toBeInTheDocument()
    expect(
      screen.getByText('Your reason is saved with your name and the time.')
    ).toBeInTheDocument()
    expect(screen.getByText('Saved with your name. At least 10 characters.')).toBeInTheDocument()
    expect(
      screen.getByPlaceholderText('For example: running a one-off test with a clean list.')
    ).toBeInTheDocument()

    const turnOff = screen.getByRole('button', { name: 'Turn it off' })
    expect(turnOff).toBeDisabled()
    await user.type(screen.getByLabelText('Reason (required)'), 'too short')
    expect(turnOff).toBeDisabled()
    await user.type(screen.getByLabelText('Reason (required)'), '!')
    expect(turnOff).toBeEnabled()
    expect(saved()).toEqual([])
  })

  it('switches the stop off in the form, and Save sends it with the reason', async () => {
    const { user } = await openDrawer(makeView())
    await screen.findByTestId('bounce-card')
    await user.click(stopSwitch())
    await user.type(await screen.findByLabelText('Reason (required)'), '  running a one-off test  ')
    await user.click(screen.getByRole('button', { name: 'Turn it off' }))

    await waitFor(() => expect(stopSwitch()).not.toBeChecked())
    expect(saved()).toEqual([])
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(saved()).toEqual([
        {
          workspace_id: 'ws1',
          domain: DOMAIN,
          bounce_stop_enabled: false,
          bounce_stop_reason: 'running a one-off test'
        }
      ])
    )
  })

  it('keeps the stop on with "Keep it on"', async () => {
    const { user } = await openDrawer(makeView())
    await screen.findByTestId('bounce-card')
    await user.click(stopSwitch())
    await user.click(await screen.findByRole('button', { name: 'Keep it on' }))

    expect(stopSwitch()).toBeChecked()
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(saved()).toEqual([])
  })

  it('switches the stop on again without asking, and sends nothing for a stop that was on', async () => {
    const { user } = await openDrawer(makeView())
    await screen.findByTestId('bounce-card')
    await user.click(stopSwitch())
    await user.type(await screen.findByLabelText('Reason (required)'), 'a test with a clean list')
    await user.click(screen.getByRole('button', { name: 'Turn it off' }))
    await waitFor(() => expect(stopSwitch()).not.toBeChecked())

    await user.click(stopSwitch())
    await waitFor(() => expect(stopSwitch()).toBeChecked())
    // No second question was asked: the one dialog there is stays the one that was closed.
    expect(screen.queryAllByText(`Turn off the daily stop for ${DOMAIN}?`)).toHaveLength(1)
    await user.click(screen.getByRole('button', { name: 'Save' }))
    expect(saved()).toEqual([])
  })

  it('follows what the server says applies when the domain has no choice of its own', async () => {
    const off = await openDrawer(makeView({ bounce_stop_enabled: null, bounce_stop_applies: false }))
    await screen.findByTestId('bounce-card')
    expect(stopSwitch()).not.toBeChecked()
    expect(screen.getByTestId('bounce-status')).toHaveAttribute('data-status', 'no-stop')
    await off.user.click(screen.getByRole('button', { name: 'Save' }))
    expect(saved()).toEqual([])
    off.unmount()

    await openDrawer(makeView({ bounce_stop_enabled: null, bounce_stop_applies: true }))
    await screen.findByTestId('bounce-card')
    expect(stopSwitch()).toBeChecked()
  })

  it('says who switched the stop off, when and why', async () => {
    await openDrawer(
      makeView({
        bounce_stop_enabled: false,
        bounce_stop_applies: false,
        bounce_stop_reason: 'clean list test',
        bounce_stop_changed_by: 'u-tony',
        bounce_stop_changed_at: '2026-12-11T02:00:00Z'
      })
    )
    expect(await screen.findByTestId('bounce-off-why')).toHaveTextContent(
      'Switched off on 11 Dec by tony: clean list test'
    )
  })

  it('switches a stop that is off on without asking, and sends only that', async () => {
    const { user } = await openDrawer(makeView({ bounce_stop_enabled: false }))
    await screen.findByTestId('bounce-card')
    await user.click(stopSwitch())
    await waitFor(() => expect(stopSwitch()).toBeChecked())
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(saved()).toEqual([{ workspace_id: 'ws1', domain: DOMAIN, bounce_stop_enabled: true }])
    )
  })
})

describe('the table and the old drawer', () => {
  it('shows the limit a warming domain sends by, not its own cap', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    renderPage()
    const row = (await screen.findByText(DOMAIN)).closest('tr')!
    expect(within(row).getByText('2,971')).toBeInTheDocument()
    expect(within(row).queryByText('3,000')).not.toBeInTheDocument()
  })

  it('says the day and the growth in the Warm-up column', async () => {
    vi.mocked(senderDomainService.list).mockResolvedValue({
      sender_domains: [
        makeView({ domain: 'a.example.com' }),
        makeView({ domain: 'b.example.com', warmup_day: 23 }),
        makeView({ domain: 'c.example.com', warmup_enabled: false }),
        makeView({
          domain: 'd.example.com',
          warmup_day: 3,
          history: historyOf([100, 90], { 1: { outcome: 'held' } })
        }),
        makeView({
          domain: 'e.example.com',
          warmup_day: 23,
          history: historyOf([100, 90], { 1: { outcome: 'stepped_back' } })
        })
      ]
    })
    renderPage()
    const row = async (domain: string) => (await screen.findByText(domain)).closest('tr') as HTMLElement

    const a = await row('a.example.com')
    expect(within(a).getByText('Day 12')).toBeInTheDocument()
    expect(within(a).getByText('growing')).toBeInTheDocument()
    const b = await row('b.example.com')
    expect(within(b).getByText('Day 23')).toBeInTheDocument()
    expect(within(b).getByText('growing 3% a day')).toBeInTheDocument()
    const c = await row('c.example.com')
    expect(within(c).getByText('Off')).toBeInTheDocument()
    const d = await row('d.example.com')
    expect(within(d).getByText('Day 3')).toBeInTheDocument()
    expect(within(d).getByText('limit stayed')).toBeInTheDocument()
    const e = await row('e.example.com')
    expect(within(e).getByText('limit cut')).toBeInTheDocument()
  })

  it('shows today\'s drawer, with its old fields and no cards, for a view without the new fields', async () => {
    const old = {
      domain: 'old.example.com',
      daily_cap: 480,
      warmup_day: 4,
      warmup_status: 'warming',
      state: 'active',
      has_record: true,
      updated_at: '2026-12-10T00:05:00Z',
      updated_by: 'migration',
      integrations: [],
      pools: [],
      last_24h: { sent: 0, delivered: 0, deferred: 0, bounced: 0 }
    } as SenderDomainView
    await openDrawer(old)

    expect(await screen.findByLabelText('Cap per day')).toBeInTheDocument()
    expect(screen.getByLabelText('Warm-up day')).toBeInTheDocument()
    expect(screen.getByLabelText('Warm-up status')).toBeInTheDocument()
    expect(screen.getByLabelText('Health gates')).toBeInTheDocument()
    expect(screen.getByLabelText('Hold the cap')).toBeInTheDocument()
    expect(screen.queryByTestId('warmup-panel')).not.toBeInTheDocument()
    expect(screen.queryByTestId('warmup-card')).not.toBeInTheDocument()
  })

  it('has none of the old fields once the server answers the new ones', async () => {
    await openDrawer(makeView())
    await screen.findByTestId('warmup-card')
    expect(screen.queryByLabelText('Warm-up day')).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Warm-up status')).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Health gates')).not.toBeInTheDocument()
    expect(screen.queryByLabelText('Hold the cap')).not.toBeInTheDocument()
  })
})

describe('what a member who cannot manage may do', () => {
  it('disables every control of the cards and offers no Save', async () => {
    await openDrawer(makeView(), { canManage: false })
    await screen.findByTestId('warmup-card')

    expect(screen.getByRole('switch', { name: 'Warm-up' })).toBeDisabled()
    expect(screen.getByRole('switch', { name: 'Daily stop' })).toBeDisabled()
    const panel = screen.getByTestId('warmup-panel')
    const boxes = within(panel).getAllByRole('spinbutton')
    expect(boxes.length).toBeGreaterThanOrEqual(10)
    for (const box of boxes) expect(box).toBeDisabled()
    expect(screen.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument()
  })

  it('cannot open the question by clicking a disabled switch', async () => {
    const { user } = await openDrawer(makeView(), { canManage: false })
    await screen.findByTestId('warmup-card')
    await user.click(screen.getByRole('switch', { name: 'Warm-up' }))
    expectClosed('Switch warm-up off?')
  })

  it('still reads every number', async () => {
    await openDrawer(makeView(), { canManage: false })
    expect(await screen.findByTestId('warmup-numbers')).toHaveTextContent('2,971')
    expect(screen.getByTestId('bounce-status')).toHaveTextContent('1.6% bounced so far today')
  })

  it('disables the cap field of a domain whose warm-up is off', async () => {
    await openDrawer(makeView({ warmup_enabled: false }), { canManage: false })
    expect(await screen.findByLabelText('Cap per day')).toBeDisabled()
  })
})

describe('words', () => {
  it('writes no em dash anywhere in the drawer, in any of its states', async () => {
    const views = [
      makeView(),
      makeView({ warmup_day: 23 }),
      makeView({ warmup_enabled: false, bounce_stop_enabled: false }),
      makeView({
        state: 'held_gate',
        state_resumes_at: '2026-12-13T00:00:00Z',
        bounce_stop_at: '2026-12-12T01:12:00Z',
        hard_bounce_rate_today: 6.2,
        history: historyOf([764, 500], { 0: { stopped: true, bounced_pct: 6.2 } })
      }),
      makeView({ feedback_missing: true, history: historyOf([140, 28], { 1: { outcome: 'held', happened: 'Stayed at 500' } }) })
    ]
    for (const view of views) {
      const { baseElement, unmount } = await openDrawer(view)
      await screen.findByTestId('warmup-card')
      expect(baseElement.textContent).not.toContain('\u2014')
      unmount()
    }
  })

  it('says every state on the phone too, in one column', async () => {
    setViewportNarrow(true)
    vi.mocked(senderDomainService.list).mockResolvedValue({ sender_domains: [makeView()] })
    const user = userEvent.setup()
    renderPage()
    await user.click(await screen.findByRole('button', { name: 'Edit' }))

    expect(await screen.findByTestId('warmup-progress')).toHaveTextContent('Day 12 of 14')
    expect(screen.getByTestId('bounce-status')).toHaveTextContent('Sending')
    expect(screen.getAllByTestId('history-bar')).toHaveLength(14)
  })
})

describe('the sending day of the sending rules', () => {
  const stopped = (resumes: string) =>
    makeView({
      state: 'held_gate',
      state_since: '2026-12-12T01:12:00Z',
      state_resumes_at: resumes,
      bounce_stop_at: '2026-12-12T01:12:00Z',
      hard_bounce_rate_today: 6.2
    })

  it('says 08:00 in Brisbane when the day turns at 22:00 UTC, and dates the history by it', async () => {
    rules.current = { sending_day_reset_utc: '22:00' }
    // 12:00 on 12 Dec in Brisbane: the running day began at 08:00, which the server calls 11 Dec.
    const dates = [...Array(14).keys()].map((back) => new Date(Date.UTC(2026, 11, 11 - back)).toISOString().slice(0, 10))
    const history = historyOf(SENT_14).map((day, index) => ({ ...day, date: dates[index] }))
    await openDrawer(makeView({ history }))
    expect(await screen.findByTestId('sending-day')).toHaveTextContent(
      'A sending day starts at 08:00 Brisbane time (22:00 UTC) and ends at 08:00 the next day.'
    )
    expect(screen.getByTestId('history-card')).toHaveTextContent('12 Dec (today)')
  })

  it('says until 08:00 tomorrow, and after midnight until 08:00 today', async () => {
    rules.current = { sending_day_reset_utc: '22:00' }
    const { unmount } = await openDrawer(stopped('2026-12-12T22:00:00Z'))
    const status = await screen.findByTestId('bounce-status')
    expect(status).toHaveTextContent('Stopped until 08:00 tomorrow')
    expect(status).toHaveTextContent('Starts again at 08:00 Brisbane (22:00 UTC).')
    unmount()

    vi.setSystemTime(new Date('2026-12-12T17:20:00Z'))
    await openDrawer(stopped('2026-12-12T22:00:00Z'))
    expect(await screen.findByTestId('bounce-status')).toHaveTextContent('Stopped until 08:00 today')
  })

  it('names the date when the stop lasts longer than tomorrow', async () => {
    await openDrawer(stopped('2026-12-14T22:00:00Z'))
    expect(await screen.findByTestId('bounce-status')).toHaveTextContent('Stopped until 08:00 15 Dec')
  })

  it('says until when a stop lasts in the question before it is switched off', async () => {
    rules.current = { sending_day_reset_utc: '22:00' }
    const { user } = await openDrawer(makeView())
    await user.click(await screen.findByRole('switch', { name: 'Daily stop' }))
    expect(await dialogOf(`Turn off the daily stop for ${DOMAIN}?`)).toHaveTextContent(
      'With the stop on, a domain that reaches 5% stops until the sending day ends at 08:00 Brisbane time.'
    )
  })

  it('names no time while the rules cannot be read', async () => {
    rules.current = undefined
    await openDrawer(makeView())
    expect(await screen.findByTestId('warmup-panel')).toBeInTheDocument()
    expect(screen.queryByTestId('sending-day')).not.toBeInTheDocument()
  })
})

describe('what the daily stop can see', () => {
  const status = () => screen.findByTestId('bounce-status')

  it('never says a domain is sending safely when nobody reports its bounces', async () => {
    await openDrawer(
      makeView({
        bounce_stop_blind: true,
        hard_bounce_rate_today: undefined,
        bounce_stop_today: { sent: 0, hard_bounced: 0, left_out: 1640, no_results: ['Postal kanga'] }
      })
    )
    expect(await status()).toHaveAttribute('data-status', 'blind')
    expect(await status()).toHaveTextContent("Sending, but the stop can't see bounces")
    expect(await status()).toHaveTextContent("so the stop can't work and the domain isn't protected.")
    expect(await status()).toHaveTextContent('No result per email from: Postal kanga.')
  })

  it("counts what the stop counts, not the whole day, and says what it leaves out", async () => {
    await openDrawer(
      makeView({
        sent_today: 1640,
        hard_bounced_today: 26,
        hard_bounce_rate_today: 2.5,
        bounce_stop_today: { sent: 1000, hard_bounced: 25, rate_pct: 2.5, left_out: 640, no_results: ['Postal kanga'] }
      })
    )
    expect(await status()).toHaveTextContent('2.5% bounced so far today (25 of 1,000).')
    expect(await screen.findByTestId('bounce-left-out')).toHaveTextContent(
      "640 more emails today don't count: no delivery results from Postal kanga."
    )
  })

  it('does not call a day empty whose emails the stop leaves out', async () => {
    await openDrawer(
      makeView({
        hard_bounce_rate_today: undefined,
        bounce_stop_today: { sent: 0, hard_bounced: 0, left_out: 12, no_results: [] }
      })
    )
    expect(await status()).toHaveTextContent("None of today's 12 emails count towards the stop yet.")
  })

  it('names the platform that keeps a domain out of the stop', async () => {
    await openDrawer(makeView({ bounce_stop_applies: false, bounce_stop_enabled: undefined, bounce_stop_skipped_platform: 'postal' }))
    expect(await status()).toHaveAttribute('data-status', 'no-stop')
    expect(await status()).toHaveTextContent('Emails sent through postal are left out of the stop.')
  })
})

describe('the limit per minute on the integration', () => {
  const held = {
    binding_limit: 'provider_rate',
    binding_limit_text: "About 1,440 a day today, held by the provider's rate limit"
  }

  it('is named when it is lower than the limit of the warm-up', async () => {
    await openDrawer(makeView(held))
    expect(screen.getByTestId('held-by-rate')).toHaveTextContent(
      'Held back by the limit per minute on the integration (about 1,440 a day).'
    )
  })

  it('is named for a domain without warm-up too, and without a number the server did not send', async () => {
    await openDrawer(makeView({ ...held, warmup_enabled: false, binding_limit_text: undefined }))
    expect(screen.getByTestId('held-by-rate')).toHaveTextContent(/^Held back by the limit per minute on the integration\.$/)
  })

  it('is not named when another limit holds the domain', async () => {
    await openDrawer(makeView({ binding_limit: 'warmup_cap', binding_limit_text: "About 2,971 a day today, held by the warm-up's limit (day 12)" }))
    expect(screen.queryByTestId('held-by-rate')).not.toBeInTheDocument()
  })
})
