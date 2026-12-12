import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ValidationStatusTab } from './ValidationStatusTab'
import { status } from './fixtures'
import { totals } from './checkFixtures'
import type { EmailValidationStatusBlock } from '../../services/api/emailValidation'
import type { EmailValidationTotals } from '../../services/api/emailValidationChecks'

const getStatus = vi.fn()
const getTotals = vi.fn()

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ workspaceId: 'ws1' }),
  Link: ({ children }: { children: React.ReactNode }) => <a href="/settings">{children}</a>
}))
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' } }] })
}))
vi.mock('../../services/api/emailValidation', () => ({
  getEmailValidationStatus: (...args: unknown[]) => getStatus(...args),
  listEmailValidationJobs: vi.fn()
}))
vi.mock('../../services/api/emailValidationChecks', () => ({
  getEmailValidationTotals: (...args: unknown[]) => getTotals(...args)
}))
vi.mock('../../services/api/list', () => ({ listsApi: { list: vi.fn() } }))

const NOW = new Date('2026-12-12T02:00:00Z')

function renderStatus(block: EmailValidationStatusBlock | Error, sums: EmailValidationTotals | Error = totals()) {
  if (block instanceof Error) getStatus.mockRejectedValue(block)
  else getStatus.mockResolvedValue(block)
  if (sums instanceof Error) getTotals.mockRejectedValue(sums)
  else getTotals.mockResolvedValue(sums)
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <ValidationStatusTab />
    </QueryClientProvider>
  )
}

const LISTS = [
  { zone: 'zen.spamhaus.org', listed: false, cant_tell: false },
  { zone: 'b.barracudacentral.org', listed: false, cant_tell: false }
]

beforeEach(() => {
  getStatus.mockReset()
  getTotals.mockReset()
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(NOW)
})
afterEach(() => {
  vi.useRealTimers()
})

describe('ValidationStatusTab: the checker', () => {
  it('says it is on and answering, with its version and when it last worked', async () => {
    renderStatus(status({ reacher_version: '0.11.2', checked_at: '2026-12-12T01:58:00Z', last_success_at: '2026-12-12T01:30:00Z', dnsbl: LISTS }))

    expect(await screen.findByTestId('checker-state')).toHaveTextContent('On and answering')
    const card = screen.getByTestId('status-checker')
    expect(card).toHaveTextContent('0.11.2')
    // 01:58 UTC is 11:58 in Brisbane, still today there.
    expect(card).toHaveTextContent('today 11:58')
    expect(screen.getByTestId('last-success')).toHaveTextContent('today 11:30')
  })

  it.each([
    ['switched off', status({ on: false, reachable: undefined }), 'Switched off'],
    ['not set up', status({ configured: false, on: false, reachable: undefined, last_test: undefined }), 'Not set up'],
    ['not answering', status({ reachable: false, reachable_error: 'Access token rejected' }), 'Not answering'],
    ['failing its last test with no answer yet', status({ reachable: undefined, last_test: { at: '2026-12-12T01:00:00Z', ok: false, error: 'Unreachable' } }), 'The last connection test failed']
  ])('says so when it is %s', async (_name, block, title) => {
    renderStatus(block)

    expect(await screen.findByTestId('checker-state')).toHaveTextContent(title)
  })

  it('gives the reason in the server words when it is not answering', async () => {
    renderStatus(status({ reachable: false, reachable_error: 'Access token rejected' }))

    await screen.findByTestId('checker-state')
    expect(screen.getByTestId('status-checker')).toHaveTextContent('Access token rejected')
  })

  it('says no check has succeeded yet, when none has', async () => {
    renderStatus(status({ last_success_at: undefined }))

    expect(await screen.findByTestId('last-success')).toHaveTextContent('None yet')
  })

  it('links the integration settings, where the connection test lives, and builds no test of its own', async () => {
    renderStatus(status())

    await screen.findByTestId('status-checker')
    expect(within(screen.getByTestId('status-last')).getByRole('link', { name: /Test the connection in Email validation settings/ })).toBeInTheDocument()
    expect(within(screen.getByTestId('status-checker')).getByRole('link', { name: /Email validation settings/ })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /test connection/i })).not.toBeInTheDocument()
  })
})

describe('ValidationStatusTab: block lists', () => {
  it('says not listed only for a list that answered', async () => {
    renderStatus(status({ probe_ip: '203.0.113.9', dnsbl: LISTS }))

    const card = await screen.findByTestId('status-blocklists')
    expect(screen.getByTestId('probe-ip')).toHaveTextContent('203.0.113.9')
    const verdicts = within(card).getAllByTestId('blocklist-verdict').map((node) => node.textContent)
    expect(verdicts).toEqual(['Not listed', 'Not listed'])
  })

  it('says listed for a list that lists the server', async () => {
    renderStatus(status({ dnsbl: [{ zone: 'zen.spamhaus.org', listed: true, cant_tell: false }, LISTS[1]] }))

    const spamhaus = await screen.findByTestId('blocklist-zen.spamhaus.org')
    expect(spamhaus).toHaveTextContent('Listed')
    expect(spamhaus).not.toHaveTextContent('Not listed')
  })

  it("says can't tell, never not listed, for a list whose answer cannot be trusted", async () => {
    renderStatus(
      status({
        dnsbl: [
          { zone: 'zen.spamhaus.org', listed: false, cant_tell: true, detail: 'the resolver does not answer for this list' },
          { zone: 'b.barracudacentral.org', cant_tell: false }
        ]
      })
    )

    const spamhaus = await screen.findByTestId('blocklist-zen.spamhaus.org')
    expect(spamhaus).toHaveTextContent("Can't tell")
    expect(spamhaus).not.toHaveTextContent('Not listed')
    expect(spamhaus).toHaveTextContent('the resolver does not answer for this list')
    // A list that sent no answer at all is not "not listed" either.
    expect(screen.getByTestId('blocklist-b.barracudacentral.org')).toHaveTextContent("Can't tell")
    expect(screen.getByTestId('status-blocklists')).toHaveTextContent('It does not mean the server is not listed.')
  })

  it('says no list has been asked when there are none', async () => {
    renderStatus(status({ dnsbl: [], probe_ip: undefined }))

    expect(await screen.findByTestId('blocklists-none')).toHaveTextContent('No block list has been asked yet.')
    expect(screen.queryByTestId('probe-ip')).not.toBeInTheDocument()
  })
})

describe("ValidationStatusTab: today's checks", () => {
  it("shows the checks started today against today's capacity", async () => {
    renderStatus(status({ probes_today: 384, daily_capacity: 1920, daily_cap: 2000, pace_per_minute: 4, cap_resets_at: '2026-12-12T14:00:00Z', timezone: 'Australia/Brisbane' }))

    expect(await screen.findByTestId('today-figure')).toHaveTextContent('384')
    expect(screen.getByTestId('today-figure')).toHaveTextContent('of 1,920 today')
    expect(screen.getByRole('progressbar', { name: 'Checks used today' })).toHaveAttribute('aria-valuenow', '20')
    expect(screen.getByTestId('daily-cap')).toHaveTextContent('2,000')
    // 14:00 UTC is midnight in Brisbane: the next day, 00:00.
    expect(screen.getByTestId('cap-resets')).toHaveTextContent('13 Dec, 00:00')
    expect(screen.getByTestId('cap-resets')).toHaveTextContent('Australia/Brisbane')
  })

  it('shows no pace, which belongs to the integration, only what the server gives for today', async () => {
    renderStatus(status({ probes_today: 5, daily_capacity: 100, pace_per_minute: 4 }))

    await screen.findByTestId('today-figure')
    expect(screen.getByTestId('status-today').textContent).not.toMatch(/per minute|a minute/i)
  })

  it('says there is no daily cap when it is 0', async () => {
    renderStatus(status({ probes_today: 5, daily_capacity: 5760, daily_cap: 0 }))

    expect(await screen.findByTestId('daily-cap')).toHaveTextContent('No daily cap')
  })

  it('has nothing to measure against without a capacity, and says why', async () => {
    renderStatus(status({ configured: false, on: false, probes_today: 0, daily_capacity: 0 }))

    expect(await screen.findByTestId('today-no-capacity')).toHaveTextContent('no capacity to measure against')
    expect(screen.queryByRole('progressbar', { name: 'Checks used today' })).not.toBeInTheDocument()
  })
})

describe('ValidationStatusTab: the last error and the last test', () => {
  it('shows the last error in the server words with the time it happened', async () => {
    renderStatus(status({ last_error: 'the probe could not be reached', last_error_at: '2026-12-11T04:00:00Z' }))

    const line = await screen.findByTestId('last-error')
    expect(line).toHaveTextContent('the probe could not be reached')
    // 04:00 UTC on 11 Dec is 14:00 in Brisbane, yesterday there.
    expect(line).toHaveTextContent('11 Dec, 14:00')
  })

  it('says no error was recorded, when there is none', async () => {
    renderStatus(status({ last_error: undefined }))

    expect(await screen.findByTestId('last-error')).toHaveTextContent('No error recorded')
  })

  it('shows a last test that passed, with its verdict and when', async () => {
    renderStatus(status({ last_test: { at: '2026-12-12T01:02:00Z', ok: true, status: 'safe' } }))

    const line = await screen.findByTestId('last-test')
    expect(line).toHaveTextContent('Passed · safe')
    expect(line).toHaveTextContent('today 11:02')
  })

  it('shows a last test that failed, with the reason', async () => {
    renderStatus(status({ last_test: { at: '2026-12-12T01:02:00Z', ok: false, error: 'Access token rejected' } }))

    expect(await screen.findByTestId('last-test')).toHaveTextContent('Failed: Access token rejected')
  })

  it('says the test never ran, when it did not', async () => {
    renderStatus(status({ last_test: undefined }))

    expect(await screen.findByTestId('last-test')).toHaveTextContent('Never run')
  })
})

describe('ValidationStatusTab: the last 30 days', () => {
  it('shows what passed split into safe, risky and already delivered, and what was rejected', async () => {
    renderStatus(status())

    expect(await screen.findByRole('heading', { name: 'Last 30 days' })).toBeInTheDocument()
    const passed = await screen.findByTestId('totals-passed')
    expect(passed).toHaveTextContent('3,330')
    expect(passed).toHaveTextContent('2,800 safe · 330 risky · 200 already delivered')
    expect(screen.getByTestId('totals-rejected')).toHaveTextContent('750')
  })

  it('lists the rejects by reason in words, most first, with their share', async () => {
    renderStatus(status())

    const lines = await screen.findAllByTestId('totals-reject-line')
    expect(lines.map((line) => line.textContent)).toEqual([
      'Mailbox does not exist301 40%',
      'Not a valid email address138 18%',
      'Disposable email domain112 15%',
      'The domain cannot receive email76 10%',
      'Shared role address47 6.3%',
      'The domain looks like a typo44 5.9%',
      'Unknown after one retry32 4.3%'
    ])
  })

  it('shows Not checked as its own number only when it is above 0', async () => {
    const { unmount } = renderStatus(status(), totals({ not_checked: 0 }))
    await screen.findByTestId('totals-passed')
    expect(screen.queryByTestId('totals-not-checked')).not.toBeInTheDocument()
    unmount()

    renderStatus(status(), totals({ not_checked: 410 }))
    const figure = await screen.findByTestId('totals-not-checked')
    expect(figure).toHaveTextContent('Not checked')
    expect(figure).toHaveTextContent('410')
    // It is not part of the passes or the rejects.
    expect(screen.getByTestId('totals-passed')).toHaveTextContent('3,330')
    expect(screen.getByTestId('totals-rejected')).toHaveTextContent('750')
  })

  it('reads a field the server does not send as 0', async () => {
    const bare = { days: 30, rejects_by_reason: {}, by_day: [] } as unknown as EmailValidationTotals
    renderStatus(status(), bare)

    expect(await screen.findByTestId('totals-empty')).toHaveTextContent('Nothing was checked in this time.')
  })

  it('says it holds no address', async () => {
    renderStatus(status())

    const card = await screen.findByTestId('status-totals')
    expect(card).toHaveTextContent('Counts only: no address is kept here.')
    expect(card.textContent).not.toContain('@')
  })

  it('says the totals could not be loaded, keeps the status, and tries again', async () => {
    renderStatus(status(), new Error('Failed to read the totals'))

    const alert = await screen.findByText('The totals could not be loaded')
    expect(alert).toBeInTheDocument()
    expect(screen.getByTestId('checker-state')).toHaveTextContent('On and answering')
    getTotals.mockResolvedValue(totals())
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByTestId('totals-passed')).toBeInTheDocument()
  })
})

describe('ValidationStatusTab: loading and failing', () => {
  it('says the status could not be read, with the server words, and still shows the totals', async () => {
    renderStatus(new Error('Failed to read the validator status'))

    const box = await screen.findByTestId('status-failed')
    expect(box).toHaveTextContent("The validator's status could not be read")
    expect(box).toHaveTextContent('Failed to read the validator status')
    expect(await screen.findByTestId('totals-passed')).toBeInTheDocument()
    expect(screen.queryByTestId('status-checker')).not.toBeInTheDocument()
  })

  it('shows a skeleton while the status is read', () => {
    getStatus.mockReturnValue(new Promise(() => undefined))
    getTotals.mockReturnValue(new Promise(() => undefined))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={client}>
        <ValidationStatusTab />
      </QueryClientProvider>
    )

    expect(screen.getByTestId('status-loading')).toHaveAttribute('aria-busy', 'true')
    expect(screen.getByTestId('totals-loading')).toHaveAttribute('aria-busy', 'true')
  })

  it('reads both again when Refresh is pressed, and never on a timer', async () => {
    renderStatus(status())
    await screen.findByTestId('checker-state')
    const statusReads = getStatus.mock.calls.length
    const totalsReads = getTotals.mock.calls.length

    await userEvent.click(screen.getByTestId('status-refresh'))

    await vi.waitFor(() => expect(getStatus.mock.calls.length).toBeGreaterThan(statusReads))
    expect(getTotals.mock.calls.length).toBeGreaterThan(totalsReads)
  })
})
