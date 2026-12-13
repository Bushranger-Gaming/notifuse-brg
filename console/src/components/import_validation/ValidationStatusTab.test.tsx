import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ValidationStatusTab } from './ValidationStatusTab'
import { status } from './fixtures'
import { totals } from './checkFixtures'
import { stoppedByOutlook } from './job/jobFixtures'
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
vi.mock('../../services/api/emailValidationJob', () => ({
  getEmailValidationJob: vi.fn(),
  getEmailValidationFeed: vi.fn(),
  actOnEmailValidationJob: vi.fn(),
  restartEmailValidationMicrosoftLane: vi.fn()
}))
vi.mock('../../services/api/auth', async () => (await import('./job/jobPageMocks')).authApiMock)
vi.mock('../../services/api/workspace', async () => (await import('./job/jobPageMocks')).workspaceApiMock)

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

const RAW = 'the probe could not be reached: dial tcp: lookup validator.invalid on 127.0.0.11:53: no such host'

/** What a block says on the page itself: its text with every Details control taken out. */
function textOutsideDetails(element: HTMLElement): string {
  const clone = element.cloneNode(true) as HTMLElement
  clone.querySelectorAll('details').forEach((node) => node.remove())
  return clone.textContent ?? ''
}

describe('ValidationStatusTab: the validator', () => {
  it('says it is on and answering, with its version and when it last worked', async () => {
    renderStatus(status({ reacher_version: '0.11.2', checked_at: '2026-12-12T01:58:00Z', last_success_at: '2026-12-12T01:30:00Z', dnsbl: LISTS }))

    expect(await screen.findByTestId('validator-state')).toHaveTextContent('On and answering')
    const card = screen.getByTestId('status-validator')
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

    expect(await screen.findByTestId('validator-state')).toHaveTextContent(title)
  })

  it('says in plain words why it is not answering, and keeps the server words behind Details', async () => {
    renderStatus(status({ reachable: false, reachable_error: RAW }))

    await screen.findByTestId('validator-state')
    const problem = screen.getByTestId('validator-problem')
    expect(textOutsideDetails(problem)).toBe("The validator's address can't be reached")
    const details = within(problem).getByTestId('validator-problem-details')
    expect(details.tagName).toBe('DETAILS')
    expect(details).toHaveTextContent(RAW)
  })

  it('says a refused token as a refusal', async () => {
    renderStatus(status({ reachable: false, reachable_error: 'Access token rejected' }))

    const problem = await screen.findByTestId('validator-problem')
    expect(textOutsideDetails(problem)).toBe('The validator refused the access token')
  })

  it('says what it can of a failed last test while it has not been asked since', async () => {
    renderStatus(status({ reachable: undefined, last_test: { at: '2026-12-12T01:00:00Z', ok: false, error: RAW } }))

    const problem = await screen.findByTestId('validator-problem')
    expect(textOutsideDetails(problem)).toBe("The validator's address can't be reached")
  })

  it('names no problem when it answers', async () => {
    renderStatus(status())

    await screen.findByTestId('validator-state')
    expect(screen.queryByTestId('validator-problem')).not.toBeInTheDocument()
  })

  it('says validator in every title and sentence, never checker', async () => {
    renderStatus(status({ dnsbl: [{ zone: 'zen.spamhaus.org', listed: false, cant_tell: true }], daily_capacity: 0, probes_today: 0 }))

    await screen.findByTestId('validator-state')
    const page = screen.getByTestId('validation-status-tab').textContent ?? ''
    expect(page).toContain("The validator's server on block lists")
    expect(page).toContain('Whether the validator is on and answering')
    expect(page).not.toMatch(/checker/i)
  })

  it('says no check has succeeded yet, when none has', async () => {
    renderStatus(status({ last_success_at: undefined }))

    expect(await screen.findByTestId('last-success')).toHaveTextContent('None yet')
  })

  it('links the integration settings, where the connection test lives, and builds no test of its own', async () => {
    renderStatus(status())

    await screen.findByTestId('status-validator')
    expect(within(screen.getByTestId('status-last')).getByRole('link', { name: /Test the connection in Email validation settings/ })).toBeInTheDocument()
    expect(within(screen.getByTestId('status-validator')).getByRole('link', { name: /Email validation settings/ })).toBeInTheDocument()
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

describe('ValidationStatusTab: what holds the validator back', () => {
  it('says when the stopped Microsoft checks go on by themselves, unless Microsoft is paused too', async () => {
    const lane = { ...stoppedByOutlook(), resumes_at: '2026-12-13T22:40:00Z', rest_hours: 24 }
    const first = renderStatus(status({ microsoft_lane: lane }))
    expect(await screen.findByTestId('status-microsoft-stopped')).toHaveTextContent(
      'The checks go on by themselves on Mon 14 Dec, 08:40 (Australia/Brisbane).'
    )
    first.unmount()
    renderStatus(status({ microsoft_lane: lane, paused_groups: ['microsoft'] }))
    expect(await screen.findByTestId('status-microsoft-stopped')).toHaveTextContent('Microsoft is also paused in the settings')
  })

  it('tells the Microsoft checks stopped, with the window that stopped them and since when, in the workspace zone', async () => {
    renderStatus(status({ microsoft_lane: stoppedByOutlook() }))

    const notice = await screen.findByTestId('status-microsoft-stopped')
    expect(notice).toHaveTextContent('The Microsoft checks stopped')
    expect(notice).toHaveTextContent('16 of the last 30 checks at outlook.com got no answer (the limit is 15).')
    // 18:30 UTC on 11 Dec is 04:30 on Sat 12 Dec in Brisbane.
    expect(notice).toHaveTextContent('The Microsoft checks stopped themselves on Sat 12 Dec, 04:30 (Australia/Brisbane).')
    expect(notice).toHaveTextContent('The checks stay stopped until a workspace owner starts them again.')
    expect(notice).toHaveTextContent('The button is on the page of an import or a check that waits for them.')
    // The status page only tells: nobody starts anything from here.
    expect(screen.queryByRole('button', { name: /Start the Microsoft checks again/ })).not.toBeInTheDocument()
  })

  it('tells the stop of the checks at Microsoft\'s mail server, with the time they go on and that nobody is lost, and no button', async () => {
    renderStatus(status({ microsoft_mail_lane: { stopped: true, since: '2026-12-11T18:30:00Z', resumes_at: '2026-12-13T22:40:00Z' } }))

    const notice = await screen.findByTestId('status-microsoft-mail-stopped')
    expect(notice).toHaveTextContent("The checks at Microsoft's mail server stopped")
    expect(notice).toHaveTextContent('They go on by themselves on Mon 14 Dec, 08:40 (Australia/Brisbane).')
    expect(notice).toHaveTextContent('Nobody is lost or rejected because of this.')
    // The status page has no people to count.
    expect(notice).not.toHaveTextContent('waiting for them')
    expect(within(notice).queryByRole('button')).not.toBeInTheDocument()
    expect(screen.queryByTestId('status-microsoft-stopped')).not.toBeInTheDocument()
  })

  it('leaves out the time when the mail server stop has none, and says nothing when it did not stop', async () => {
    const first = renderStatus(status({ microsoft_mail_lane: { stopped: true } }))
    const notice = await screen.findByTestId('status-microsoft-mail-stopped')
    expect(notice).not.toHaveTextContent('go on by themselves')
    expect(notice).toHaveTextContent('Nobody is lost or rejected because of this.')
    first.unmount()

    getStatus.mockReset()
    renderStatus(status({ microsoft_mail_lane: { stopped: false } }))
    await screen.findByTestId('validator-state')
    expect(screen.queryByTestId('status-microsoft-mail-stopped')).not.toBeInTheDocument()
    expect(screen.queryByTestId('status-holds')).not.toBeInTheDocument()
  })

  it('names the web page in the web stop when the mail server stopped as well, and keeps the old words when it did not', async () => {
    const first = renderStatus(status({ microsoft_lane: stoppedByOutlook(), microsoft_mail_lane: { stopped: true } }))
    const both = await screen.findByTestId('status-microsoft-stopped')
    expect(both).toHaveTextContent('The Microsoft checks through the web page stopped')
    expect(both).toHaveTextContent('16 of the last 30 checks at outlook.com got no answer (the limit is 15).')
    expect(both).toHaveTextContent('The Microsoft checks through the web page stopped themselves on Sat 12 Dec, 04:30 (Australia/Brisbane).')
    expect(screen.getByTestId('status-microsoft-mail-stopped')).toBeInTheDocument()
    first.unmount()

    getStatus.mockReset()
    renderStatus(status({ microsoft_lane: stoppedByOutlook() }))
    const alone = await screen.findByTestId('status-microsoft-stopped')
    expect(alone).toHaveTextContent('The Microsoft checks stopped')
    expect(alone).not.toHaveTextContent('web page')
    expect(screen.queryByTestId('status-microsoft-mail-stopped')).not.toBeInTheDocument()
  })

  it('names no window when the server names none, and still says how many got no answer', async () => {
    renderStatus(status({ microsoft_lane: { stopped: true, since: '2026-12-11T18:30:00Z', silent: 4, of: 22 } }))

    expect(await screen.findByTestId('status-microsoft-stopped')).toHaveTextContent('4 of the last 22 Microsoft checks got no answer.')
  })

  it('says who started the Microsoft checks again, when, and why, once they run', async () => {
    renderStatus(
      status({
        microsoft_lane: { stopped: false, restarted_at: '2026-12-12T01:00:00Z', restarted_by: 'tony@example.test', restart_reason: 'Microsoft answers again, checked by hand' }
      })
    )

    const line = await screen.findByTestId('microsoft-restarted')
    expect(line).toHaveTextContent('The Microsoft checks were started again by tony on Sat 12 Dec, 11:00 (Australia/Brisbane).')
    expect(line).toHaveTextContent('Reason given: Microsoft answers again, checked by hand')
    expect(screen.queryByTestId('status-microsoft-stopped')).not.toBeInTheDocument()
  })

  it('names the providers that are not trusted for now, each with its own count', async () => {
    renderStatus(
      status({
        brakes: [
          { provider_group: 'gmail', invalid: 21, of: 50, since: '2026-12-12T01:00:00Z' },
          { provider_group: 'other', invalid: 9, of: 20 }
        ]
      })
    )

    const notice = await screen.findByTestId('notice-brakes')
    expect(within(notice).getByTestId('brake-gmail')).toHaveTextContent('21 of the last 50 Gmail answers said invalid.')
    expect(within(notice).getByTestId('brake-other')).toHaveTextContent('9 of the last 20 answers for other providers said invalid.')
  })

  it('says nothing when nothing holds: no brakes, a null list, a lane that never stopped', async () => {
    const { unmount } = renderStatus(status({ brakes: [] }))
    await screen.findByTestId('status-validator')
    expect(screen.queryByTestId('status-holds')).not.toBeInTheDocument()
    unmount()

    renderStatus(status({ brakes: null, microsoft_lane: undefined }))
    await screen.findByTestId('status-validator')
    expect(screen.queryByTestId('status-holds')).not.toBeInTheDocument()
  })

  it('says in plain words that the worker stopped on purpose, with the server words behind Details', async () => {
    renderStatus(status({ blocked: 'the checker answered by the web method, which was not chosen' }))

    const problem = await screen.findByTestId('validator-problem')
    expect(problem).toHaveTextContent('The validator answered by a method other than the one chosen in its settings')
    expect(within(problem).getByTestId('validator-problem-details')).toHaveTextContent('the checker answered by the web method, which was not chosen')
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

  it('says there is no daily cap when the server sends null, as it does for an integration with none', async () => {
    renderStatus(status({ probes_today: 5, daily_capacity: 5760, daily_cap: null }))

    expect(await screen.findByTestId('daily-cap')).toHaveTextContent('No daily cap')
  })

  it('says there is no daily cap when it is 0 (an older server) or not sent at all', async () => {
    const { unmount } = renderStatus(status({ probes_today: 5, daily_capacity: 5760, daily_cap: 0 }))
    expect(await screen.findByTestId('daily-cap')).toHaveTextContent('No daily cap')
    unmount()

    renderStatus(status({ probes_today: 5, daily_capacity: 5760, daily_cap: undefined }))
    expect(await screen.findByTestId('daily-cap')).toHaveTextContent('No daily cap')
  })

  it('has nothing to measure against without a capacity, and says why', async () => {
    renderStatus(status({ configured: false, on: false, probes_today: 0, daily_capacity: 0 }))

    expect(await screen.findByTestId('today-no-capacity')).toHaveTextContent('no capacity to measure against')
    expect(screen.queryByRole('progressbar', { name: 'Checks used today' })).not.toBeInTheDocument()
  })
})

describe('ValidationStatusTab: the last error and the last test', () => {
  it('says the last error in plain words with the time it happened, and keeps the server words behind Details', async () => {
    renderStatus(status({ last_error: RAW, last_error_at: '2026-12-11T04:00:00Z' }))

    const line = await screen.findByTestId('last-error')
    expect(textOutsideDetails(line)).toContain("The validator's address can't be reached")
    expect(textOutsideDetails(line)).not.toContain('dial tcp')
    expect(within(line).getByTestId('last-error-details')).toHaveTextContent(RAW)
    // 04:00 UTC on 11 Dec is 14:00 in Brisbane, yesterday there.
    expect(line).toHaveTextContent('11 Dec, 14:00')
  })

  it('has a plain sentence even for an error it does not know', async () => {
    renderStatus(status({ last_error: 'unexpected status 500', last_error_at: '2026-12-11T04:00:00Z' }))

    const line = await screen.findByTestId('last-error')
    expect(textOutsideDetails(line)).toContain('The validator did not answer')
    expect(within(line).getByTestId('last-error-details')).toHaveTextContent('unexpected status 500')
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

  it('shows a last test that failed with the reason in plain words, and the server words behind Details', async () => {
    renderStatus(status({ last_test: { at: '2026-12-12T01:02:00Z', ok: false, error: 'Access token rejected' } }))

    const line = await screen.findByTestId('last-test')
    expect(textOutsideDetails(line)).toContain('Failed: The validator refused the access token')
    expect(within(line).getByTestId('last-test-details')).toHaveTextContent('Access token rejected')
  })

  it('shows no Details for a last test that passed', async () => {
    renderStatus(status({ last_test: { at: '2026-12-12T01:02:00Z', ok: true, status: 'safe' } }))

    const line = await screen.findByTestId('last-test')
    expect(within(line).queryByTestId('last-test-details')).not.toBeInTheDocument()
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
      'The mailbox does not exist301 40%',
      'Not a valid email address138 18%',
      'Disposable email domain112 15%',
      'The domain cannot receive email76 10%',
      'Shared role address47 6%',
      'The domain looks like a typo44 6%',
      'Unknown after one retry32 4%'
    ])
  })

  it('shows Already in CRM and Suppressed as their own numbers only when they are above 0', async () => {
    const { unmount } = renderStatus(status(), totals())
    await screen.findByTestId('totals-passed')
    expect(screen.queryByTestId('totals-already-in-crm')).not.toBeInTheDocument()
    expect(screen.queryByTestId('totals-suppressed')).not.toBeInTheDocument()
    unmount()

    renderStatus(status(), totals({ already_in_crm: 41, suppressed: 14 }))
    expect(await screen.findByTestId('totals-already-in-crm')).toHaveTextContent('41')
    expect(screen.getByTestId('totals-suppressed')).toHaveTextContent('14')
    expect(screen.getByTestId('totals-suppressed')).toHaveTextContent('Not to be mailed')
  })

  it('is not empty when only people were left alone', async () => {
    renderStatus(status(), totals({ passed: 0, passed_safe: 0, passed_risky: 0, skipped_delivered: 0, rejected: 0, rejects_by_reason: {}, suppressed: 3 }))

    expect(await screen.findByTestId('totals-suppressed')).toHaveTextContent('3')
    expect(screen.queryByTestId('totals-empty')).not.toBeInTheDocument()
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
    // Three causes in short, not "their mail provider cannot be checked", which is true of Yahoo only.
    expect(figure).toHaveTextContent("Their provider can't be checked, its checks were off, or it gave no answer twice")
    expect(figure).not.toHaveTextContent('Their mail provider cannot be checked')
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
    expect(screen.getByTestId('validator-state')).toHaveTextContent('On and answering')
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
    expect(screen.queryByTestId('status-validator')).not.toBeInTheDocument()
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
    await screen.findByTestId('validator-state')
    const statusReads = getStatus.mock.calls.length
    const totalsReads = getTotals.mock.calls.length

    await userEvent.click(screen.getByTestId('status-refresh'))

    await vi.waitFor(() => expect(getStatus.mock.calls.length).toBeGreaterThan(statusReads))
    expect(getTotals.mock.calls.length).toBeGreaterThan(totalsReads)
  })
})
