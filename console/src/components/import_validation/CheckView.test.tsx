import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { message } from 'antd'
import { CheckView } from './CheckView'
import { counts } from './fixtures'
import { POLL_MS } from './hooks'
import { checkJob, jobPoll, row, runningCheck, sampleRows, skippedRows, suppressedRows } from './checkFixtures'
import { stoppedByOthers } from './job/jobFixtures'
import type { EmailValidationJobStatus, EmailValidationRow } from '../../services/api/emailValidationJob'

const getJob = vi.fn()
const listRows = vi.fn()
const change = vi.fn()
const downloadReport = vi.fn()
const downloadBlob = vi.fn()
let narrow = false

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    children,
    to,
    params
  }: {
    children: React.ReactNode
    to: string
    params?: Record<string, string>
  }) => (
    <a href="/link" data-to={to} data-params={JSON.stringify(params ?? {})}>
      {children}
    </a>
  )
}))
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' } }] })
}))
vi.mock('../../hooks/useIsNarrow', () => ({ useIsNarrow: () => narrow }))
vi.mock('../../services/api/emailValidation', () => ({
  downloadEmailValidationReport: (...args: unknown[]) => downloadReport(...args),
  listEmailValidationJobs: vi.fn(),
  getEmailValidationStatus: vi.fn(),
  testEmailValidationConnection: vi.fn()
}))
vi.mock('../../services/api/emailValidationJob', () => ({
  getEmailValidationJob: (...args: unknown[]) => getJob(...args),
  getEmailValidationFeed: vi.fn(),
  actOnEmailValidationJob: (...args: unknown[]) => change(...args)
}))
vi.mock('../../services/api/emailValidationChecks', () => ({
  listEmailValidationJobRows: (...args: unknown[]) => listRows(...args),
  getEmailValidationTotals: vi.fn(),
  checkEmailList: vi.fn()
}))
vi.mock('../../services/api/list', () => ({ listsApi: { list: vi.fn() } }))
vi.mock('../../services/api/auth', async () => (await import('./job/jobPageMocks')).authApiMock)
vi.mock('../../services/api/workspace', async () => (await import('./job/jobPageMocks')).workspaceApiMock)
vi.mock('../../lib/download', () => ({ downloadBlob: (...args: unknown[]) => downloadBlob(...args) }))

/** True when a row's result wears the dot of the colour given: no green for a pass, no red for a reject. */
function dotOf(element: HTMLElement, colour: string): boolean {
  return element.querySelector(`[class*="${colour}"]`) !== null && element.querySelector('[class*="52c41a"]') === null
}

function setHidden(hidden: boolean) {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  document.dispatchEvent(new Event('visibilitychange'))
}

function renderView(poll: EmailValidationJobStatus | Error, rows: EmailValidationRow[] | Error = sampleRows()) {
  if (poll instanceof Error) getJob.mockRejectedValue(poll)
  else getJob.mockResolvedValue(poll)
  if (rows instanceof Error) listRows.mockRejectedValue(rows)
  else listRows.mockResolvedValue({ rows, next_after_id: rows.length ? rows[rows.length - 1].id : 0 })
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <CheckView workspaceId="ws1" jobId="check-1" />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  narrow = false
  getJob.mockReset()
  listRows.mockReset()
  change.mockReset()
  downloadReport.mockReset()
  downloadBlob.mockReset()
  vi.mocked(message.error).mockClear()
  setHidden(false)
})
afterEach(() => {
  vi.useRealTimers()
  setHidden(false)
})

describe('CheckView: a finished check', () => {
  it('names the check, says it is finished and when, and that nothing was added to any list', async () => {
    renderView(jobPoll({ created_by: 'adrian@example.test' }))

    expect(await screen.findByRole('heading', { name: 'judge-leads-dec.csv', level: 2 })).toBeInTheDocument()
    expect(screen.getByTestId('check-state')).toHaveTextContent('Finished')
    // 12:02 UTC is 22:02 in Brisbane, whatever zone the browser is in.
    expect(screen.getByTestId('check-meta')).toHaveTextContent('Check of a list · started Fri 11 Dec, 22:02 by adrian · finished Fri 11 Dec, 22:09')
    expect(screen.getByTestId('check-counts')).toHaveTextContent('Nothing was added to any contact list.')
  })

  it('moves focus to the name so a screen reader starts there', async () => {
    renderView(jobPoll())

    const heading = await screen.findByRole('heading', { name: 'judge-leads-dec.csv' })
    await waitFor(() => expect(heading).toHaveFocus())
  })

  it('shows the counts: passed split into safe and risky, already delivered, rejected', async () => {
    renderView(jobPoll())

    await screen.findByTestId('check-counts')
    expect(screen.getByRole('heading', { name: '40 of 40 done' })).toBeInTheDocument()
    expect(screen.getByTestId('figure-total')).toHaveTextContent('40')
    expect(screen.getByTestId('figure-passed')).toHaveTextContent('26')
    expect(screen.getByTestId('figure-passed')).toHaveTextContent('22 safe · 4 risky')
    expect(screen.getByTestId('figure-delivered')).toHaveTextContent('3')
    expect(screen.getByTestId('figure-rejected')).toHaveTextContent('11')
    expect(screen.queryByTestId('figure-waiting')).not.toBeInTheDocument()
    const bar = screen.getByRole('progressbar', { name: 'Progress of judge-leads-dec.csv' })
    expect(bar).toHaveAttribute('aria-valuenow', '100')
  })

  it('shows no Not checked figure when nobody was not checked, and one when someone was', async () => {
    const { unmount } = renderView(jobPoll())
    await screen.findByTestId('check-counts')
    expect(screen.queryByTestId('figure-not-checked')).not.toBeInTheDocument()
    expect(screen.queryByTestId('not-checked-why')).not.toBeInTheDocument()
    unmount()

    renderView(jobPoll({ counts: counts({ total: 10, checked: 10, passed_safe: 4, rejected: 1, not_checked: 5 }) }))
    const figure = await screen.findByTestId('figure-not-checked')
    expect(figure).toHaveTextContent('Not checked')
    expect(figure).toHaveTextContent('5')
    const why = screen.getByTestId('not-checked-why')
    // Part 2's three causes, none of them "the provider does not allow it", which is true of Yahoo only.
    expect(why).toHaveTextContent("Not checked: neither passed nor rejected. Their provider can't be checked, its checks were off, or it gave no answer twice.")
    expect(why).not.toHaveTextContent('does not allow')
    expect(why).not.toHaveTextContent('added')
  })

  it('shows Already in CRM and Suppressed only above 0, as the import page does', async () => {
    const { unmount } = renderView(jobPoll())
    await screen.findByTestId('check-counts')
    expect(screen.queryByTestId('figure-already-in-crm')).not.toBeInTheDocument()
    expect(screen.queryByTestId('figure-suppressed')).not.toBeInTheDocument()
    unmount()

    renderView(jobPoll({ counts: counts({ total: 20, checked: 20, passed_safe: 10, rejected: 4, already_in_crm: 4, suppressed: 2 }) }))
    expect(await screen.findByTestId('figure-already-in-crm')).toHaveTextContent('4')
    expect(screen.getByTestId('figure-already-in-crm')).toHaveTextContent('Already in CRM')
    expect(screen.getByTestId('figure-suppressed')).toHaveTextContent('2')
  })

  it('counts what is done against the total, the people left alone included, and never calls not-checked people checked', async () => {
    renderView(jobPoll({ counts: counts({ total: 11, checked: 9, passed_safe: 4, not_checked: 2, rejected: 3, suppressed: 2, inserted: 6 }) }, checkJob({ rejects: { syntax: 3 } })))

    expect(await screen.findByRole('heading', { name: '11 of 11 done' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: '11 of 11 done' }).textContent).not.toMatch(/checked/)
    expect(screen.getByTestId('figure-suppressed')).toHaveTextContent('2')
    expect(screen.getByTestId('figure-suppressed')).toHaveTextContent('Not to be mailed')
    // The check is finished: the bar is full, the people left alone are part of it.
    expect(screen.getByRole('progressbar', { name: 'Progress of judge-leads-dec.csv' })).toHaveAttribute('aria-valuenow', '100')
  })

  it('reads a counter the server does not send as 0', async () => {
    const bare = { ...checkJob(), counts: { total: 12 } } as unknown as ReturnType<typeof checkJob>
    renderView(jobPoll({}, bare))

    await screen.findByTestId('check-counts')
    expect(screen.getByTestId('figure-total')).toHaveTextContent('12')
    expect(screen.getByTestId('figure-passed')).toHaveTextContent('0')
    expect(screen.getByTestId('figure-rejected')).toHaveTextContent('0')
  })

  it('lists the rejects by reason in words, with the share of each, and marks a typo as fixable', async () => {
    renderView(jobPoll())

    const card = await screen.findByTestId('check-rejects')
    expect(card).toHaveTextContent('11 of 40 rejected')
    // The import page's own list: the same words, the share of each as a whole percentage.
    const lines = ['invalid', 'syntax', 'disposable', 'role', 'typo_domain'].map((code) => within(card).getByTestId(`reject-${code}`))
    expect(lines.map((line) => line.textContent)).toEqual([
      'The mailbox does not exist3 27%',
      'Not a valid email address3 27%',
      'Disposable email domain2 18%',
      'Shared role address2 18%',
      'The domain looks like a typofixable1 9%'
    ])
  })

  it('has no rejects card for a check with no rejects', async () => {
    renderView(jobPoll({ rejects: {} }))

    await screen.findByTestId('check-counts')
    expect(screen.queryByTestId('check-rejects')).not.toBeInTheDocument()
  })

  it('downloads the report with the name the server gave', async () => {
    downloadReport.mockResolvedValue({ blob: new Blob(['email']), filename: 'judge-leads-dec-report.csv' })
    renderView(jobPoll())

    await userEvent.click(await screen.findByRole('button', { name: 'Download the report of judge-leads-dec.csv' }))

    await waitFor(() => expect(downloadBlob).toHaveBeenCalledWith(expect.any(Blob), 'judge-leads-dec-report.csv'))
    expect(downloadReport).toHaveBeenCalledWith('ws1', 'check-1')
  })

  it('has no Pause or Cancel for a check that has ended', async () => {
    renderView(jobPoll())

    await screen.findByTestId('check-counts')
    expect(screen.queryByRole('button', { name: 'Pause' })).not.toBeInTheDocument()
    expect(screen.queryByTestId('cancel-check')).not.toBeInTheDocument()
  })
})

describe('CheckView: the results', () => {
  it('shows the addresses and what became of each, with the reason in words', async () => {
    renderView(jobPoll())

    const table = await screen.findByTestId('rows-table')
    const rows = within(table).getAllByTestId('check-result-row')
    expect(rows).toHaveLength(9)
    const text = (i: number) => rows[i].textContent
    // Time (the workspace's clock: 12:03 UTC is 22:03 in Brisbane), address, stage, result, reason.
    expect(text(0)).toBe('11 Dec, 22:03qa+safe0001@example.testMailbox checkPassed · safeMailbox exists')
    expect(text(1)).toBe('11 Dec, 22:03qa+risky0002@example.testMailbox checkPassed · riskyCatch-all domain, mailbox cannot be confirmed')
    expect(text(2)).toBe('11 Dec, 22:03qa+delivered0003@example.testDelivery historySkippedAlready delivered, passes without a probe')
    // The reason is in the console's words for a code it knows, as in the live feed.
    expect(text(3)).toContain('not-an-address-4Free rulesRejectedNot a valid email address')
    expect(text(5)).toBe("11 Dec, 22:03qa+yahoo0006@example.testFree rulesNot checkedWe can't check Yahoo mailboxes")
    expect(text(6)).toBe('–qa+wait0007@example.test–WaitingWaiting for its turn')
    expect(text(7)).toContain('qa+retry0008@example.testMailbox checkUnknown, retryingNot answered yet; it is asked once more later')
    expect(text(8)).toBe('–qa+gone0009@example.test–Cancelled–')
    expect(screen.getByTestId('rows-shown')).toHaveTextContent('Showing 9 addresses')
  })

  it('says a skipped row is already in the CRM or not to be mailed, as the import page does, and never as a delivery', async () => {
    renderView(jobPoll(), skippedRows())

    const rows = await screen.findAllByTestId('check-result-row')
    expect(rows).toHaveLength(2)
    expect(rows[0].textContent).toContain('qa+crm0021@example.testFree rulesLeft aloneAlready in the CRM, left alone')
    expect(rows[0].textContent).not.toContain('delivered')
    expect(dotOf(rows[0], 'b37feb')).toBe(true)
    expect(rows[1].textContent).toContain('qa+mute0022@example.testFree rulesLeft aloneNot to be mailed (unsubscribed, complained or bounced)')
    expect(rows[1].textContent).not.toContain('delivered')
    expect(dotOf(rows[1], 'b37feb')).toBe(true)
  })

  it('says the same on a narrow screen', async () => {
    narrow = true
    renderView(jobPoll(), skippedRows())

    const cards = await screen.findAllByTestId('check-row-card')
    expect(cards[0]).toHaveTextContent('Left alone')
    expect(cards[0]).toHaveTextContent('Already in the CRM, left alone')
    expect(cards[1]).toHaveTextContent('Not to be mailed (unsubscribed, complained or bounced)')
  })

  it('shows an address on the suppression list as the server sends it: left alone, no time, the reason in words', async () => {
    renderView(jobPoll({ counts: counts({ total: 2, checked: 0, suppressed: 2 }) }), suppressedRows())

    const rows = await screen.findAllByTestId('check-result-row')
    expect(rows[0].textContent).toBe('–qa+bounced0031@example.testFree rulesLeft aloneNot to be mailed (unsubscribed, complained or bounced)')
    expect(dotOf(rows[0], 'b37feb')).toBe(true)
    expect(rows[1].textContent).toContain('qa+complained0032@example.test')
  })

  it('offers the Left alone group only when someone was left alone, and asks the server for the skipped rows', async () => {
    const { unmount } = renderView(jobPoll())
    await screen.findByTestId('rows-table')
    expect(Array.from(document.querySelectorAll('.ant-segmented-item-label')).map((node) => node.textContent)).not.toContain('Left alone')
    unmount()

    renderView(jobPoll({ counts: counts({ total: 12, checked: 10, passed_safe: 8, rejected: 2, suppressed: 2 }) }), suppressedRows())
    await screen.findByTestId('rows-table')
    expect(Array.from(document.querySelectorAll('.ant-segmented-item-label')).map((node) => node.textContent)).toEqual(['All', 'Passed', 'Rejected', 'Left alone'])

    await userEvent.click(screen.getByText('Left alone', { selector: '.ant-segmented-item-label' }))

    await waitFor(() => expect(listRows).toHaveBeenLastCalledWith('ws1', 'check-1', { afterId: 0, limit: 100, states: ['skipped'] }))
  })

  it('offers the corrected address of a typo, as the live feed words it', async () => {
    renderView(jobPoll())

    const table = await screen.findByTestId('rows-table')
    expect(within(table).getAllByTestId('check-result-row')[4]).toHaveTextContent('(did you mean qa+typo0005@gmail.example.test?)')
  })

  it('keeps every address out of the page outside the results', async () => {
    renderView(jobPoll({ created_by: 'adrian@example.test' }))

    await screen.findByTestId('rows-table')
    const outside = ['check-counts', 'check-rejects', 'check-meta'].map((id) => screen.getByTestId(id).textContent).join(' ')
    expect(outside).not.toContain('@')
  })

  it('narrows the rows to a group by asking the server for those states', async () => {
    renderView(jobPoll())
    await screen.findByTestId('rows-table')
    expect(listRows).toHaveBeenLastCalledWith('ws1', 'check-1', { afterId: 0, limit: 100, states: [] })

    await userEvent.click(screen.getByText('Rejected', { selector: '.ant-segmented-item-label' }))

    await waitFor(() => expect(listRows).toHaveBeenLastCalledWith('ws1', 'check-1', { afterId: 0, limit: 100, states: ['rejected'] }))
  })

  it('splits the Passed group in two while the check has people who were not checked: the server keeps them as passed, and the result tells them apart', async () => {
    renderView(jobPoll({ counts: counts({ total: 10, checked: 10, passed_safe: 4, rejected: 1, not_checked: 5 }) }))

    await screen.findByTestId('rows-table')
    expect(Array.from(document.querySelectorAll('.ant-segmented-item-label')).map((node) => node.textContent)).toEqual(['All', 'Passed', 'Not checked', 'Rejected'])

    await userEvent.click(screen.getByText('Passed', { selector: '.ant-segmented-item-label' }))
    await waitFor(() =>
      expect(listRows).toHaveBeenLastCalledWith('ws1', 'check-1', { afterId: 0, limit: 100, states: ['passed'], results: ['safe', 'risky', 'delivered'] })
    )

    await userEvent.click(screen.getByText('Not checked', { selector: '.ant-segmented-item-label' }))
    await waitFor(() =>
      expect(listRows).toHaveBeenLastCalledWith('ws1', 'check-1', { afterId: 0, limit: 100, states: [], results: ['not_checked'] })
    )
  })

  it('has no Not checked group for a check where everybody was checked', async () => {
    renderView(jobPoll({ counts: counts({ total: 10, checked: 10, passed_safe: 8, rejected: 2 }) }))

    await screen.findByTestId('rows-table')
    expect(Array.from(document.querySelectorAll('.ant-segmented-item-label')).map((node) => node.textContent)).not.toContain('Not checked')
  })

  it('keeps the filter in a box of its own that scrolls, so its longest words never widen the page, and every option is still an option', async () => {
    renderView(jobPoll({ counts: counts({ total: 12, checked: 10, passed_safe: 4, not_checked: 4, rejected: 2, suppressed: 2 }) }, checkJob({ rejects: { syntax: 2 } })), suppressedRows())

    await screen.findByTestId('rows-table')
    const box = screen.getByTestId('results-filter-box')
    // On a narrow screen the group is wider than the card: it scrolls inside this box, which never grows past its card.
    expect(box).toHaveClass('overflow-x-auto', 'max-w-full', 'min-w-0')
    const options = within(box).getAllByRole('radio')
    expect(options).toHaveLength(5)
    // By keyboard: the arrow keys walk the options, so the one that is out of sight is reachable and is brought into view.
    options[0].focus()
    await userEvent.keyboard('{ArrowRight}')
    await waitFor(() =>
      expect(listRows).toHaveBeenLastCalledWith('ws1', 'check-1', { afterId: 0, limit: 100, states: ['passed'], results: ['safe', 'risky', 'delivered'] })
    )
  })

  it('offers only the groups that have something: no Waiting or Cancelled for a clean finish', async () => {
    renderView(jobPoll())

    await screen.findByTestId('rows-table')
    const labels = Array.from(document.querySelectorAll('.ant-segmented-item-label')).map((node) => node.textContent)
    expect(labels).toEqual(['All', 'Passed', 'Rejected'])
  })

  it('pages a long check, a page at a time, from where the last page ended', async () => {
    const page = (from: number) => Array.from({ length: 100 }, (_, i) => row({ id: from + i, row: from + i, email: `qa+p${from + i}@example.test` }))
    getJob.mockResolvedValue(jobPoll())
    listRows.mockResolvedValueOnce({ rows: page(1), next_after_id: 100 })
    listRows.mockResolvedValueOnce({ rows: page(101).slice(0, 30), next_after_id: 130 })
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={client}>
        <CheckView workspaceId="ws1" jobId="check-1" />
      </QueryClientProvider>
    )

    await screen.findByTestId('rows-table')
    expect(screen.getByTestId('rows-shown')).toHaveTextContent('Showing 100 addresses')
    await userEvent.click(screen.getByTestId('rows-more'))

    await waitFor(() => expect(screen.getByTestId('rows-shown')).toHaveTextContent('Showing 130 addresses'))
    expect(listRows).toHaveBeenLastCalledWith('ws1', 'check-1', { afterId: 100, limit: 100, states: [] })
    // The last page was short: there is no more to show.
    expect(screen.queryByTestId('rows-more')).not.toBeInTheDocument()
  })

  it('says when a group has nothing in it', async () => {
    renderView(jobPoll(), [])

    expect(await screen.findByTestId('rows-empty')).toHaveTextContent('No addresses in this group yet.')
  })

  it('says it could not load the results, and tries again', async () => {
    renderView(jobPoll(), new Error('Failed to read the rows'))

    const alert = await screen.findByText('The results could not be loaded')
    expect(alert).toBeInTheDocument()
    expect(screen.getByText('Failed to read the rows')).toBeInTheDocument()
    listRows.mockResolvedValue({ rows: sampleRows(), next_after_id: 9 })
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByTestId('rows-table')).toBeInTheDocument()
  })

  it('is a card for each address on a narrow screen', async () => {
    narrow = true
    renderView(jobPoll())

    expect(await screen.findAllByTestId('check-row-card')).toHaveLength(9)
    expect(screen.queryByTestId('rows-table')).not.toBeInTheDocument()
    expect(screen.getAllByTestId('check-row-card')[3]).toHaveTextContent('not-an-address-4')
  })
})

describe('CheckView: a check that runs', () => {
  it('counts the people left alone as done, so the heading, the percent and the bar say the same number', async () => {
    // 100 people: 20 suppressed, 30 decided by a check, 50 still to check. The server's checked (30) leaves the suppressed out.
    renderView(
      jobPoll({}, runningCheck({ counts: counts({ total: 100, checked: 30, staged: 50, suppressed: 20, passed_safe: 20, rejected: 10 }) }))
    )

    expect(await screen.findByRole('heading', { name: '50 of 100 done' })).toBeInTheDocument()
    expect(screen.getByText('50%')).toBeInTheDocument()
    expect(screen.getByRole('progressbar', { name: 'Progress of cold-list.csv' })).toHaveAttribute('aria-valuenow', '50')
  })

  it('does not count the people a cancel left as done', async () => {
    renderView(jobPoll({ state: 'cancelled' }, checkJob({ counts: counts({ total: 100, checked: 60, passed_safe: 55, rejected: 5, cancelled: 40 }) })))

    expect(await screen.findByRole('heading', { name: '60 of 100 done' })).toBeInTheDocument()
  })

  it('shows how far it is, and what is still to check', async () => {
    renderView(jobPoll({}, runningCheck()))

    expect(await screen.findByRole('heading', { name: '1,846 of 5,000 done' })).toBeInTheDocument()
    expect(screen.getByTestId('check-state')).toHaveTextContent('Running')
    expect(screen.getByText('37%')).toBeInTheDocument()
    expect(screen.getByRole('progressbar', { name: 'Progress of cold-list.csv' })).toHaveAttribute('aria-valuenow', '37')
    expect(screen.getByTestId('figure-waiting')).toHaveTextContent('3,154')
    expect(screen.getByRole('button', { name: 'Download the partial report of cold-list.csv' })).toHaveTextContent('Partial report (CSV)')
  })

  it("shows only the server's estimate of the finish, in the workspace's zone, and no pace of its own", async () => {
    renderView(jobPoll({}, runningCheck()))

    // 22:00 UTC on 12 Dec is 08:00 on Sun 13 Dec in Brisbane.
    expect(await screen.findByTestId('check-estimate')).toHaveTextContent('Estimated finish Sun 13 Dec, 08:00')
    expect(screen.getByTestId('check-view').textContent).not.toMatch(/per minute|a minute|Sydney/i)
  })

  it.each([
    ['the validator is off', { waiting_reason: 'validator_off' }],
    ['the validator is not answering', { waiting_reason: 'validator_unreachable' }],
    ['the check is paused', { state: 'paused' as const }]
  ])('names no finish when %s: the server\'s estimate assumes a validator that works', async (_name, overrides) => {
    renderView(jobPoll({}, runningCheck(overrides)))

    await screen.findByTestId('check-counts')
    expect(screen.queryByTestId('check-estimate')).not.toBeInTheDocument()
  })

  it('still names the finish while the daily cap or the queue holds it: the estimate counts them', async () => {
    renderView(jobPoll({}, runningCheck({ waiting_reason: 'daily_cap' })))

    expect(await screen.findByTestId('check-estimate')).toHaveTextContent('Estimated finish Sun 13 Dec, 08:00')
  })

  it('shows no estimate when the server gave none', async () => {
    renderView(jobPoll({}, runningCheck({ eta: undefined })))

    await screen.findByTestId('check-counts')
    expect(screen.queryByTestId('check-estimate')).not.toBeInTheDocument()
    expect(screen.queryByTestId('check-next')).not.toBeInTheDocument()
  })

  it('does not read the addresses until asked, then reads them, and again on Refresh', async () => {
    renderView(jobPoll({}, runningCheck()))

    await screen.findByTestId('results-on-request')
    expect(listRows).not.toHaveBeenCalled()
    await userEvent.click(screen.getByTestId('show-results'))
    await screen.findByTestId('rows-table')
    expect(listRows).toHaveBeenCalledTimes(1)

    await userEvent.click(screen.getByTestId('refresh-results'))
    await waitFor(() => expect(listRows).toHaveBeenCalledTimes(2))
  })

  it('offers the Waiting group while it runs', async () => {
    renderView(jobPoll({}, runningCheck()))

    await screen.findByTestId('results-on-request')
    const labels = Array.from(document.querySelectorAll('.ant-segmented-item-label')).map((node) => node.textContent)
    expect(labels).toEqual(['All', 'Passed', 'Rejected', 'Waiting'])
  })

  it('pauses it', async () => {
    change.mockResolvedValue({ success: true })
    renderView(jobPoll({}, runningCheck()))

    await userEvent.click(await screen.findByRole('button', { name: 'Pause' }))

    await waitFor(() => expect(change).toHaveBeenCalledWith('pause', 'ws1', 'check-1'))
  })

  it('asks before it cancels, and says what stays', async () => {
    change.mockResolvedValue({ success: true })
    renderView(jobPoll({}, runningCheck()))

    await userEvent.click(await screen.findByTestId('cancel-check'))
    expect(await screen.findByText('Cancel this check?')).toBeInTheDocument()
    expect(screen.getByText(/Addresses not checked yet will never be checked\. The results so far and the report stay\./)).toBeInTheDocument()
    expect(change).not.toHaveBeenCalled()

    const buttons = screen.getAllByRole('button', { name: 'Cancel check' })
    await userEvent.click(buttons[buttons.length - 1])
    await waitFor(() => expect(change).toHaveBeenCalledWith('cancel', 'ws1', 'check-1'))
  })

  it('keeps it running when the person says Keep running', async () => {
    renderView(jobPoll({}, runningCheck()))

    await userEvent.click(await screen.findByTestId('cancel-check'))
    await userEvent.click(await screen.findByRole('button', { name: 'Keep running' }))

    expect(change).not.toHaveBeenCalled()
  })

  it('asks to keep a paused check paused, not running', async () => {
    renderView(jobPoll({}, runningCheck({ state: 'paused', eta: undefined })))

    await userEvent.click(await screen.findByTestId('cancel-check'))

    expect(await screen.findByRole('button', { name: 'Keep it paused' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Keep running' })).not.toBeInTheDocument()
  })

  it('says so when the server refuses the change, and reads the check again', async () => {
    change.mockRejectedValue(new Error('The job is not in a state this applies to'))
    renderView(jobPoll({}, runningCheck()))

    await userEvent.click(await screen.findByRole('button', { name: 'Pause' }))

    await waitFor(() => expect(message.error).toHaveBeenCalledWith('The job is not in a state this applies to'))
    await waitFor(() => expect(getJob.mock.calls.length).toBeGreaterThan(1))
  })

  it('keeps the last numbers and says the refresh failed, when a later read fails', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    getJob.mockResolvedValueOnce(jobPoll({}, runningCheck()))
    getJob.mockRejectedValue(new Error('Failed to fetch'))
    listRows.mockResolvedValue({ rows: [], next_after_id: 0 })
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={client}>
        <CheckView workspaceId="ws1" jobId="check-1" />
      </QueryClientProvider>
    )
    await screen.findByRole('heading', { name: '1,846 of 5,000 done' })

    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_MS)
    })

    expect(await screen.findByTestId('check-refresh-failed')).toHaveTextContent('The numbers could not be refreshed')
    expect(screen.getByRole('heading', { name: '1,846 of 5,000 done' })).toBeInTheDocument()
  })
})

describe('CheckView: a check that waits', () => {
  it.each([
    ['validator_off', 'Waiting: validator off', 'notice-validator-off', 'Waiting: the validator is switched off', 'Nothing is checked until it is switched on again. The check goes on by itself when it is.'],
    ['validator_unreachable', 'Waiting: validator not answering', 'notice-validator-unreachable', 'Waiting: the validator is not answering', 'The check goes on by itself as soon as the validator answers. The results so far stay.'],
    ['daily_cap', 'Waiting for the daily cap', 'notice-daily-cap', 'Daily cap reached', 'Checking continues when the day turns over. Nothing is lost.']
  ])("says why when the reason is %s, in the import page's own notice, which words a check", async (reason, chip, testId, title, body) => {
    renderView(jobPoll({}, runningCheck({ waiting_reason: reason, eta: undefined })))

    const notice = await screen.findByTestId(testId)
    expect(screen.getByTestId('check-state')).toHaveTextContent(chip)
    expect(notice).toHaveTextContent(title)
    expect(notice).toHaveTextContent(body)
    expect(notice).not.toHaveTextContent('import')
    expect(screen.queryByTestId('check-waiting')).not.toBeInTheDocument()
  })

  it('says how many addresses of earlier work come first when it is queued, in the check\'s own words', async () => {
    renderView(jobPoll({}, runningCheck({ waiting_reason: 'queued', eta: { rows_ahead: 120, seconds_per_probe: 15 } })))

    const notice = await screen.findByTestId('check-waiting')
    expect(screen.getByTestId('check-state')).toHaveTextContent('Queued behind earlier work')
    expect(notice).toHaveTextContent('Queued behind earlier work')
    expect(notice).toHaveTextContent('120 addresses of earlier checks and imports are checked first.')
  })

  it('says in the check\'s words that the people of a paused provider wait, with the way to the settings', async () => {
    renderView(
      jobPoll(
        {},
        runningCheck({
          waiting_reason: 'provider_paused',
          eta: { rows_ahead: 0, seconds_per_probe: 15, pending_by_group: { microsoft: 700 }, paused_by_group: { microsoft: 700 } }
        })
      )
    )

    const notice = await screen.findByTestId('notice-paused-microsoft')
    expect(notice).toHaveTextContent('Microsoft is paused: 700 people of this check wait.')
    expect(notice).toHaveTextContent('A workspace owner can set it back to Check in the Email validation settings.')
    expect(notice).not.toHaveTextContent('import')
    expect(screen.getByTestId('check-state')).toHaveTextContent('Waiting: provider paused')
    expect(screen.queryByTestId('check-waiting')).not.toBeInTheDocument()
  })

  it('says it in a quiet line while the other providers of the check go on', async () => {
    renderView(
      jobPoll(
        {},
        runningCheck({
          eta: { rows_ahead: 0, seconds_per_probe: 15, paused_by_group: { yahoo: 1 } }
        })
      )
    )

    expect(await screen.findByTestId('paused-yahoo')).toHaveTextContent(
      'Yahoo is paused: 1 person of this check waits. They wait until a workspace owner chooses Off in the Email validation settings.'
    )
  })

  it('says a provider is asked slowly, in the same line as the import page', async () => {
    renderView(
      jobPoll(
        {},
        runningCheck({
          eta: {
            rows_ahead: 0,
            seconds_per_probe: 15,
            pending_by_group: { microsoft: 7451 },
            seconds_between_checks: { microsoft: 180 }
          }
        })
      )
    )

    expect(await screen.findByTestId('slow-microsoft')).toHaveTextContent(
      'Microsoft is asked slowly: 1 check every 3 minutes. 7451 people are waiting for it.'
    )
  })

  it('links the integration settings when the validator is the reason', async () => {
    renderView(jobPoll({}, runningCheck({ waiting_reason: 'validator_unreachable', eta: undefined })))

    const notice = await screen.findByTestId('notice-validator-unreachable')
    expect(within(notice).getByRole('link', { name: /Email validation settings/ })).toBeInTheDocument()
  })

  it('does not claim the free rules decide anything while the validator is off: nothing moves', async () => {
    renderView(jobPoll({}, runningCheck({ waiting_reason: 'validator_off', eta: undefined })))

    const notice = await screen.findByTestId('notice-validator-off')
    expect(notice).not.toHaveTextContent('free rules')
  })

  it('does not say a blocked check tries again by itself: only a passing test clears it, and the notice has the Test button', async () => {
    renderView(
      jobPoll({}, runningCheck({ waiting_reason: 'validator_unreachable', eta: undefined }), { blocked: 'the validator answered by a method that was not chosen' })
    )

    const notice = await screen.findByTestId('notice-validator-unreachable')
    expect(within(notice).getByTestId('test-connection')).toBeInTheDocument()
    expect(notice).toHaveTextContent('The validator answered by a method other than the one chosen in its settings')
    expect(notice).toHaveTextContent('Nothing is asked until a test of the connection passes. The results so far stay.')
    expect(notice).not.toHaveTextContent('goes on by itself')
  })

  it("names the server's time when the daily cap starts again, in the workspace's zone", async () => {
    renderView(
      jobPoll({}, runningCheck({ waiting_reason: 'daily_cap', eta: { rows_ahead: 0, seconds_per_probe: 15, cap_resets_at: '2026-12-12T14:00:00Z' } }))
    )

    expect(await screen.findByTestId('notice-daily-cap')).toHaveTextContent('Checking continues at Sun 13 Dec, 00:00 (Australia/Brisbane). Nothing is lost.')
  })

  it('shows the next check only where the server gave a time for it', async () => {
    renderView(
      jobPoll({}, runningCheck({ waiting_reason: 'queued', eta: { rows_ahead: 10, seconds_per_probe: 15, next_start_at: '2026-12-12T14:00:00Z' } }))
    )
    expect(await screen.findByTestId('check-next')).toHaveTextContent('Next check Sun 13 Dec, 00:00')
  })

  it('leaves the next check to the notice when the daily limit holds the check: the notice names the time', async () => {
    renderView(
      jobPoll({}, runningCheck({ waiting_reason: 'daily_cap', eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: '2026-12-12T14:00:00Z' } }))
    )

    await screen.findByTestId('notice-daily-cap')
    expect(screen.queryByTestId('check-next')).not.toBeInTheDocument()
  })

  it('has no next check for a validator that is off: the server has none to name', async () => {
    renderView(
      jobPoll({}, runningCheck({ waiting_reason: 'validator_off', eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: '2026-12-12T01:00:00Z' } }))
    )

    await screen.findByTestId('notice-validator-off')
    expect(screen.queryByTestId('check-next')).not.toBeInTheDocument()
  })

  it('says it is paused, and resumes from the notice', async () => {
    change.mockResolvedValue({ success: true })
    renderView(jobPoll({}, runningCheck({ state: 'paused', eta: undefined })))

    const notice = await screen.findByTestId('check-waiting')
    expect(screen.getByTestId('check-state')).toHaveTextContent('Paused')
    expect(notice).toHaveTextContent('This check is paused')
    expect(screen.queryByRole('button', { name: 'Pause' })).not.toBeInTheDocument()
    await userEvent.click(within(notice).getByRole('button', { name: 'Resume' }))
    await waitFor(() => expect(change).toHaveBeenCalledWith('resume', 'ws1', 'check-1'))
  })
})

describe('CheckView: what holds a check, in the import page\'s own notices', () => {
  const ETA = { rows_ahead: 0, seconds_per_probe: 15, pending_by_group: { microsoft: 6, other: 4 } }

  it('says when every server that is on rests, in the words of a check, and not the plain waiting line', async () => {
    renderView(jobPoll({}, runningCheck({ waiting_reason: 'port_25_stalls', eta: undefined })))

    const notice = await screen.findByTestId('notice-port-25-stalls')
    expect(notice).toHaveTextContent('The results so far stay.')
    expect(notice).not.toHaveTextContent('import')
    expect(screen.queryByTestId('check-waiting')).not.toBeInTheDocument()
  })

  it('says when the validator\'s server is on a block list, in the words of a check', async () => {
    renderView(jobPoll({}, runningCheck({ waiting_reason: 'probe_ip_listed', eta: undefined })))

    const notice = await screen.findByTestId('notice-probe-ip-listed')
    expect(notice).toHaveTextContent("A block list names the validator's server")
    expect(notice).toHaveTextContent('The check goes on by itself when it is taken off.')
    expect(notice).not.toHaveTextContent('import')
    expect(screen.queryByTestId('check-waiting')).not.toBeInTheDocument()
  })

  it('says when the validator failed its own test address, and when it is tried again, in the workspace zone', async () => {
    renderView(jobPoll({}, runningCheck({ waiting_reason: 'control_inbox_failed', eta: undefined }), { hold: 'control_inbox_failed', hold_until: '2026-12-12T14:00:00Z' }))

    expect(await screen.findByTestId('notice-control-inbox-failed')).toHaveTextContent('It is tried again at Sun 13 Dec, 00:00 (Australia/Brisbane).')
  })

  it('says that every address left waits for its next try, with the time the server gave', async () => {
    renderView(jobPoll({}, runningCheck({ waiting_reason: 'waiting_for_retry', eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: '2026-12-12T14:00:00Z' } })))

    expect(await screen.findByTestId('notice-waiting-for-retry')).toHaveTextContent('The next one is asked at Sun 13 Dec, 00:00 (Australia/Brisbane).')
  })

  it('tells the Microsoft checks stopped, as a check: the group that stopped them, how many wait, that nobody is lost', async () => {
    renderView(
      jobPoll({}, runningCheck({ waiting_reason: 'microsoft_stopped', eta: ETA }), { microsoft_lane: stoppedByOthers({ silent: 6, of: 30 }) })
    )

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('6 of the last 30 checks at the other Microsoft domains got no answer (the limit is 5).')
    expect(notice).toHaveTextContent('6 people of this check are waiting for Microsoft.')
    expect(notice).toHaveTextContent("Everything left to check is Microsoft's, so the check waits.")
    expect(notice).not.toHaveTextContent('import')
    expect(notice).toHaveTextContent('Nobody is lost or rejected because of this.')
    // Nobody here is a workspace owner: no button, only the sentence.
    expect(screen.queryByTestId('restart-microsoft')).not.toBeInTheDocument()
    // The check's own state says why it waits, in the import page's words.
    expect(screen.getByTestId('check-state')).toHaveTextContent('Waiting: Microsoft stopped')
  })

  it('says the server\'s finish does not count the second tries, when some are still to come', async () => {
    renderView(jobPoll({}, runningCheck({ counts: counts({ total: 100, checked: 60, staged: 30, unknown_retrying: 10, passed_safe: 50, rejected: 10 }), eta: { rows_ahead: 0, seconds_per_probe: 15, finish_at: '2026-12-12T22:00:00Z' } })))

    expect(await screen.findByTestId('check-estimate')).toHaveTextContent('Estimated finish Sun 13 Dec, 08:00')
    expect(screen.getByTestId('check-estimate').textContent).not.toMatch(/at the latest/i)
    expect(screen.getByTestId('check-estimate-retries')).toHaveTextContent('Second tries are not counted in it.')
  })

  it('has no such note when nothing waits for a second try', async () => {
    renderView(jobPoll({}, runningCheck({ counts: counts({ total: 100, checked: 60, staged: 40, passed_safe: 50, rejected: 10 }), eta: { rows_ahead: 0, seconds_per_probe: 15, finish_at: '2026-12-12T22:00:00Z' } })))

    await screen.findByTestId('check-estimate')
    expect(screen.queryByTestId('check-estimate-retries')).not.toBeInTheDocument()
  })

  it('says the estimate covers the other providers while the Microsoft checks are stopped and others go on', async () => {
    renderView(
      jobPoll({}, runningCheck({ eta: { ...ETA, finish_at: '2026-12-12T22:00:00Z' } }), { microsoft_lane: stoppedByOthers() })
    )

    expect(await screen.findByTestId('check-estimate')).toHaveTextContent('Estimated finish for the other providers Sun 13 Dec, 08:00')
  })

  describe('with Microsoft asked in two ways', () => {
    const WAYS = {
      ...ETA,
      finish_at: '2026-12-12T22:00:00Z',
      next_start_at: '2026-12-12T19:47:00Z',
      microsoft_by_lane: { ms_mail: 4, web: 2 }
    }
    const MAIL_BACK = { resumes_at: '2026-12-13T22:40:00Z' }

    it('says the web page stopped, with its people, and the mail server goes on', async () => {
      renderView(jobPoll({}, runningCheck({ eta: WAYS }), { microsoft_lane: stoppedByOthers() }))

      const notice = await screen.findByTestId('notice-microsoft-stopped')
      expect(notice).toHaveTextContent('The Microsoft checks through the web page stopped')
      expect(notice).toHaveTextContent('2 people of this check are waiting for the Microsoft checks through the web page.')
      expect(notice).toHaveTextContent("The other providers and the checks at Microsoft's mail server go on.")
      expect(screen.getByTestId('check-estimate')).toHaveTextContent(
        'Estimated finish, not counting the Microsoft checks through the web page Sun 13 Dec, 08:00'
      )
    })

    it('has no web notice for a check whose Microsoft people are all at the mail server', async () => {
      renderView(jobPoll({}, runningCheck({ eta: { ...WAYS, microsoft_by_lane: { ms_mail: 6 } } }), { microsoft_lane: stoppedByOthers() }))

      await screen.findByTestId('check-counts')
      expect(screen.queryByTestId('notice-microsoft-stopped')).not.toBeInTheDocument()
      expect(screen.getByTestId('check-estimate')).toHaveTextContent('Estimated finish Sun 13 Dec, 08:00')
      expect(screen.getByTestId('check-estimate')).not.toHaveTextContent('other providers')
    })

    it('says the mail server stopped when it is all that is left, in the words of a check, with no button', async () => {
      renderView(
        jobPoll(
          {},
          runningCheck({ waiting_reason: 'microsoft_stopped', eta: { ...ETA, pending_by_group: { microsoft: 6 }, microsoft_by_lane: { ms_mail: 6 } } }),
          { microsoft_mail_lane: stoppedByOthers(MAIL_BACK) }
        )
      )

      const notice = await screen.findByTestId('notice-microsoft-mail-stopped')
      expect(notice).toHaveTextContent("The checks at Microsoft's mail server stopped")
      expect(notice).toHaveTextContent('6 people of this check are waiting for them. They go on by themselves on Mon 14 Dec, 08:40 (Australia/Brisbane).')
      expect(notice).not.toHaveTextContent('import')
      expect(screen.queryByTestId('notice-microsoft-stopped')).not.toBeInTheDocument()
      expect(within(notice).queryByRole('button')).not.toBeInTheDocument()
    })

    it('says the times leave the mail server out while it is stopped and the web page goes on', async () => {
      renderView(jobPoll({}, runningCheck({ eta: WAYS }), { microsoft_mail_lane: stoppedByOthers(MAIL_BACK) }))

      expect(await screen.findByTestId('check-estimate')).toHaveTextContent(
        "Estimated finish, not counting the checks at Microsoft's mail server Sun 13 Dec, 08:00"
      )
    })

    it('says the next check the same way', async () => {
      renderView(jobPoll({}, runningCheck({ waiting_reason: 'queued', eta: WAYS }), { microsoft_lane: stoppedByOthers() }))

      expect(await screen.findByTestId('check-next')).toHaveTextContent(
        'Next check, not counting the Microsoft checks through the web page Sun 13 Dec, 05:47'
      )
    })
  })

  it('says which providers are not trusted for now, while the check goes on', async () => {
    renderView(jobPoll({}, runningCheck(), { brakes: [{ provider_group: 'gmail', invalid: 21, of: 50, since: '2026-12-12T01:00:00Z' }] }))

    const notice = await screen.findByTestId('notice-brakes')
    expect(notice).toHaveTextContent('21 of the last 50 Gmail answers said invalid.')
    expect(screen.getByTestId('check-state')).toHaveTextContent('Running')
  })

  it('has no notices for a check that moves and holds nothing', async () => {
    renderView(jobPoll({}, runningCheck(), { brakes: [], microsoft_lane: undefined }))

    await screen.findByTestId('check-counts')
    expect(screen.queryByTestId('notice-brakes')).not.toBeInTheDocument()
    expect(screen.queryByTestId('notice-microsoft-stopped')).not.toBeInTheDocument()
    expect(screen.getByTestId('check-notices')).toBeEmptyDOMElement()
  })
})

describe('CheckView: a row waiting to be asked again', () => {
  // 08:30 UTC on 13 Dec 2099 is 18:30 in Brisbane: far enough ahead to be in the future whenever the test runs.
  const waiting = (overrides: Partial<EmailValidationRow> = {}) =>
    row({ id: 8, row: 8, email: 'qa+retry0008@example.test', state: 'retry', outcome: 'pending', result: undefined, attempts: 1, ...overrides })

  // While a check runs its addresses are read when the person asks for them.
  const showResults = async () => userEvent.click(await screen.findByTestId('show-results'))

  it('says when, in the workspace clock, under the reason of a running check', async () => {
    renderView(jobPoll({}, runningCheck()), [...sampleRows(), waiting({ asked_again_at: '2099-12-13T08:30:00Z' })])

    await showResults()
    await screen.findByTestId('rows-table')
    expect(await screen.findByTestId('row-asked-again')).toHaveTextContent('Asked again about Sun 13 Dec, 18:30')
    expect(screen.getAllByTestId('row-asked-again')).toHaveLength(1)
  })

  it('says it on a narrow screen as one more part of the card', async () => {
    narrow = true
    renderView(jobPoll({}, runningCheck()), [waiting({ asked_again_at: '2099-12-13T08:30:00Z' })])

    await showResults()
    const card = await screen.findByTestId('check-row-card')
    expect(card).toHaveTextContent('Asked again about Sun 13 Dec, 18:30')
  })

  it('says nothing without a time, when the time has passed, or when the check is paused, cancelled or finished', async () => {
    const cases: Array<[EmailValidationJobStatus, Partial<EmailValidationRow>]> = [
      [jobPoll({}, runningCheck()), {}],
      [jobPoll({}, runningCheck()), { asked_again_at: '2020-12-13T08:30:00Z' }],
      [jobPoll({}, runningCheck({ state: 'paused' })), { asked_again_at: '2099-12-13T08:30:00Z' }],
      [jobPoll({ state: 'cancelled' }, checkJob()), { asked_again_at: '2099-12-13T08:30:00Z' }],
      [jobPoll({}, checkJob()), { asked_again_at: '2099-12-13T08:30:00Z' }]
    ]
    for (const [poll, overrides] of cases) {
      const { unmount } = renderView(poll, [waiting(overrides)])
      if (poll.job.state === 'running' || poll.job.state === 'paused') await showResults()
      await screen.findByTestId('rows-table')
      expect(screen.queryByTestId('row-asked-again')).not.toBeInTheDocument()
      unmount()
    }
  })
})

describe('CheckView: a cancelled check', () => {
  it('says it was cancelled, keeps the results and the report, and offers the Cancelled group', async () => {
    renderView(
      jobPoll(
        {
          state: 'cancelled',
          counts: counts({ total: 100, checked: 60, passed: 50, passed_safe: 45, passed_risky: 5, rejected: 10, cancelled: 40 })
        },
        checkJob()
      )
    )

    await screen.findByTestId('rows-table')
    expect(screen.getByTestId('check-state')).toHaveTextContent('Cancelled')
    expect(screen.getByRole('heading', { name: '60 of 100 done' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Download the report of judge-leads-dec.csv' })).toBeInTheDocument()
    expect(screen.queryByTestId('cancel-check')).not.toBeInTheDocument()
    const labels = Array.from(document.querySelectorAll('.ant-segmented-item-label')).map((node) => node.textContent)
    expect(labels).toEqual(['All', 'Passed', 'Rejected', 'Cancelled'])
  })
})

describe('CheckView: when the check cannot be shown', () => {
  it('does not call an import a check: it says what it is and links to the import', async () => {
    renderView(jobPoll({ kind: 'upload', name: 'cold-batch-dec.csv' }))

    const box = await screen.findByTestId('check-wrong-kind')
    expect(box).toHaveTextContent('This is an import, not a check')
    // The import's own page, for the id the check view was opened with.
    const link = within(box).getByRole('link', { name: 'Open that import' })
    expect(link).toHaveAttribute('data-to', '/console/workspace/$workspaceId/contacts/import/jobs/$jobId')
    expect(JSON.parse(link.getAttribute('data-params') ?? '{}')).toEqual({ workspaceId: 'ws1', jobId: 'check-1' })
    expect(screen.queryByTestId('check-counts')).not.toBeInTheDocument()
    expect(screen.queryByText(/Nothing was added to any contact list/)).not.toBeInTheDocument()
  })


  it('says there is no such check, and how to get back', async () => {
    renderView(Object.assign(new Error('Job not found'), { status: 404 }))

    const box = await screen.findByTestId('check-not-found')
    expect(box).toHaveTextContent('This check does not exist')
    expect(within(box).getByRole('link', { name: 'Check a list' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Try again' })).not.toBeInTheDocument()
  })

  it('says it could not load, with the server words, and tries again', async () => {
    renderView(new Error('You do not have access to this workspace'))

    const box = await screen.findByTestId('check-failed')
    expect(box).toHaveTextContent('The check could not be loaded')
    expect(box).toHaveTextContent('You do not have access to this workspace')
    getJob.mockResolvedValue(jobPoll())
    await userEvent.click(within(box).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByTestId('check-view')).toBeInTheDocument()
  })

  it('shows a skeleton while it loads, with the way back', async () => {
    getJob.mockReturnValue(new Promise(() => undefined))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={client}>
        <CheckView workspaceId="ws1" jobId="check-1" />
      </QueryClientProvider>
    )

    expect(screen.getByTestId('check-loading')).toHaveAttribute('aria-busy', 'true')
    expect(within(screen.getByTestId('check-loading')).getByRole('link', { name: 'Check a list' })).toBeInTheDocument()
  })
})
