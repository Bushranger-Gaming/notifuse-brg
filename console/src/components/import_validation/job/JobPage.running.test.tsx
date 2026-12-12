import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { message } from 'antd'
import { feedRow, feedRows, poll, runningJob, stoppedLane } from './jobFixtures'
import { calls, env, filterOption, renderPage, resetKit, stat } from './jobPageKit'

vi.mock('@tanstack/react-router', async () => {
  const kit = await import('./jobPageMocks')
  return { useParams: () => ({ workspaceId: 'ws1', jobId: kit.env.jobId }), Link: kit.routerLink }
})
vi.mock('../../../contexts/AuthContext', async () => {
  const kit = await import('./jobPageMocks')
  return { useAuth: () => ({ workspaces: kit.workspaces }) }
})
vi.mock('../../../services/api/auth', async () => (await import('./jobPageMocks')).authApiMock)
vi.mock('../../../services/api/workspace', async () => (await import('./jobPageMocks')).workspaceApiMock)
vi.mock('../../../hooks/useIsNarrow', async () => {
  const kit = await import('./jobPageMocks')
  return { useIsNarrow: () => kit.env.narrow }
})
vi.mock('../../../services/api/emailValidationJob', async () => {
  const kit = await import('./jobPageMocks')
  return {
    getEmailValidationJob: (...args: unknown[]) => kit.calls.getJob(...args),
    getEmailValidationFeed: (...args: unknown[]) => kit.calls.getFeed(...args),
    actOnEmailValidationJob: (...args: unknown[]) => kit.calls.act(...args)
  }
})
vi.mock('../../../services/api/emailValidation', async () => {
  const kit = await import('./jobPageMocks')
  return {
    listEmailValidationJobs: vi.fn(),
    getEmailValidationStatus: vi.fn(),
    downloadEmailValidationReport: (...args: unknown[]) => kit.calls.downloadReport(...args),
    testEmailValidationConnection: (...args: unknown[]) => kit.calls.testConnection(...args)
  }
})
vi.mock('../../../services/api/list', async () => {
  const kit = await import('./jobPageMocks')
  return { listsApi: { list: async () => ({ lists: kit.lists }) } }
})
vi.mock('../../../lib/download', async () => {
  const kit = await import('./jobPageMocks')
  return { downloadBlob: (...args: unknown[]) => kit.calls.downloadBlob(...args) }
})

beforeEach(() => {
  resetKit()
  vi.mocked(message.error).mockClear()
  vi.mocked(message.success).mockClear()
})
afterEach(() => {
  vi.useRealTimers()
})

describe('a running import', () => {
  it('says what it is, how far it is and what the server expects, on the workspace clock', async () => {
    renderPage(poll())

    expect(await screen.findByTestId('job-title')).toHaveTextContent('cold-batch-dec.csv')
    expect(screen.getByTestId('job-state')).toHaveTextContent('Running')
    // 12:02 UTC is 22:02 in Brisbane.
    expect(screen.getByTestId('job-subtitle')).toHaveTextContent(
      'Cold (verified) · into Kanga cold – Dec · started Fri 11 Dec, 22:02 by adrian'
    )
    expect(screen.getByTestId('summary-heading')).toHaveTextContent('1,846 of 5,000 done')
    expect(screen.getByTestId('summary-percent')).toHaveTextContent('37%')
    expect(screen.getByRole('progressbar', { name: 'Progress of cold-batch-dec.csv' })).toHaveAttribute('aria-valuenow', '37')
    expect(within(stat('staged')).getByText('5,000')).toBeInTheDocument()
    expect(within(stat('checked')).getByText('1,846')).toBeInTheDocument()
    // The probe's passes: safe and risky. The 52 that skipped the probe are counted apart.
    expect(within(stat('passed')).getByText('1,402')).toBeInTheDocument()
    expect(within(stat('rejected')).getByText('392')).toBeInTheDocument()
    expect(within(stat('retrying')).getByText('31')).toBeInTheDocument()
    expect(within(stat('skipped')).getByText('52')).toBeInTheDocument()
    expect(screen.queryByTestId('stat-not-checked')).not.toBeInTheDocument()
    // 22:00 UTC on 12 Dec is Sun 13 Dec 08:00 in Brisbane.
    const estimate = screen.getByTestId('job-estimate')
    expect(estimate).toHaveTextContent('Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane).')
    // The test stand-in of the plural macro does not group digits; the real one does (the QA run checks it).
    expect(estimate).toHaveTextContent('3154 addresses are still waiting for their check.')
  })

  it("shows no pace, no duration and no finish time of its own, and no zone but the workspace's", async () => {
    renderPage(poll({ eta: undefined }))

    await screen.findByTestId('job-page')
    const text = screen.getByTestId('job-page').textContent ?? ''
    expect(text).not.toMatch(/per minute|a minute|\/min|Sydney|about \d+ ?h|left at/i)
    // Where the server gives no estimate, none is shown.
    expect(screen.queryByText(/Expected to finish/)).not.toBeInTheDocument()
    expect(screen.getByTestId('job-estimate')).toHaveTextContent('3154 addresses are still waiting for their check.')
  })

  it('lists why addresses were rejected in plain words, the largest first, with the share of each', async () => {
    renderPage(poll())

    const panel = await screen.findByTestId('rejects-by-reason')
    expect(within(panel).getByText('392 of 5,000 rejected so far')).toBeInTheDocument()
    const items = within(panel).getAllByRole('listitem')
    expect(items).toHaveLength(6)
    expect(items[0]).toHaveTextContent('The mailbox does not exist')
    expect(items[0]).toHaveTextContent('168')
    expect(items[0]).toHaveTextContent('43%')
    expect(items[1]).toHaveTextContent('Not a valid email address')
    expect(items[1]).toHaveTextContent('19%')
    expect(items[2]).toHaveTextContent('Disposable email domain')
    expect(items[5]).toHaveTextContent('The domain looks like a typo')
    expect(items[5]).toHaveTextContent('fixable')
    expect(within(items[0]).queryByText('fixable')).not.toBeInTheDocument()
  })

  it("shows the settings of the import, with the day's checks from the server and no pace", async () => {
    renderPage(poll())

    const panel = await screen.findByTestId('job-settings')
    expect(panel).toHaveTextContent('ModeCold (verified)')
    expect(panel).toHaveTextContent('ListKanga cold – Dec')
    expect(panel).toHaveTextContent('Checks today1,384 used, all imports together')
    expect(panel).toHaveTextContent('StartedFri 11 Dec, 22:02')
    expect(panel).not.toHaveTextContent(/Pace/)
  })

  it('says how much of the daily cap is used when the server sends the cap, and what is used when it does not', async () => {
    const view = renderPage(poll({}, { probes_today: 1384, daily_cap: 2000 }))
    expect(await screen.findByTestId('job-settings')).toHaveTextContent('Checks today1,384 of 2,000, all imports together')
    view.unmount()

    for (const daily_cap of [null, 0, undefined]) {
      calls.getJob.mockReset()
      const again = renderPage(poll({}, { probes_today: 1384, daily_cap }))
      expect(await screen.findByTestId('job-settings')).toHaveTextContent('Checks today1,384 used, all imports together')
      again.unmount()
    }
  })

  it('names every list of the import', async () => {
    renderPage(poll({ list_ids: ['list-cold', 'list-players'] }))

    expect(await screen.findByTestId('job-subtitle')).toHaveTextContent('into Kanga cold – Dec and Kanga players')
    expect(screen.getByTestId('job-settings')).toHaveTextContent('ListsKanga cold – Dec and Kanga players')
  })

  it('shows not checked as its own number with one plain sentence, only when it is above zero', async () => {
    const view = renderPage(poll({ counts: { ...runningJob().counts, not_checked: 120, inserted: 1574 } }))

    expect(await screen.findByTestId('stat-not-checked')).toHaveTextContent('120')
    expect(screen.getByTestId('not-checked-note')).toHaveTextContent(
      "Not checked: 120 people were added without a check. Their provider can't be checked, its checks were off, or it gave no answer twice. They don't count as passed."
    )
    // Never inside passed: the passed number does not move.
    expect(within(stat('passed')).getByText('1,402')).toBeInTheDocument()
    view.unmount()

    calls.getJob.mockReset()
    renderPage(poll())
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('stat-not-checked')).not.toBeInTheDocument()
    expect(screen.queryByTestId('not-checked-note')).not.toBeInTheDocument()
  })

  it('announces the progress politely, by its whole percentage', async () => {
    renderPage(poll())

    const announce = await screen.findByTestId('progress-announce')
    expect(announce).toHaveAttribute('role', 'status')
    expect(announce).toHaveAttribute('aria-live', 'polite')
    expect(announce).toHaveTextContent('37 percent done')
  })
})

describe('the live feed', () => {
  it('shows the last decisions with their address, stage, result and reason, on the workspace clock', async () => {
    renderPage(poll())

    const table = await screen.findByTestId('feed-table')
    for (const heading of ['Time', 'Address', 'Stage', 'Result', 'Reason']) {
      expect(within(table).getByText(heading)).toBeInTheDocument()
    }
    expect(calls.getFeed).toHaveBeenCalledWith('ws1', 'job-1')
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(6)
    // 19:46:41 UTC is 05:46:41 in Brisbane.
    expect(rows[0]).toHaveTextContent('05:46:41')
    expect(rows[0]).toHaveTextContent('qa+cold1847@example.test')
    expect(rows[0]).toHaveTextContent('Mailbox check')
    expect(rows[0]).toHaveTextContent('Passed · safe')
    expect(rows[0]).toHaveTextContent('Mailbox exists')
    expect(rows[1]).toHaveTextContent('Free rules')
    expect(rows[1]).toHaveTextContent('Rejected')
    expect(rows[1]).toHaveTextContent('Disposable email domain')
    expect(rows[2]).toHaveTextContent('The domain looks like a typo (did you mean qa+cold1845@gmail.com?)')
    expect(rows[3]).toHaveTextContent('Passed · risky')
    expect(rows[3]).toHaveTextContent('Catch-all domain, mailbox cannot be confirmed')
    expect(rows[4]).toHaveTextContent('Delivery history')
    expect(rows[4]).toHaveTextContent('Skipped')
    expect(rows[4]).toHaveTextContent('Already delivered, passes without a probe')
    expect(rows[5]).toHaveTextContent('The mailbox does not exist')
  })

  it('shows an address nowhere else on the page', async () => {
    renderPage(poll())

    await screen.findByTestId('feed-table')
    const page = screen.getByTestId('job-page')
    for (const id of ['job-header', 'job-summary', 'rejects-by-reason', 'job-settings']) {
      expect(within(page).getByTestId(id).textContent ?? '').not.toContain('@')
    }
    expect(document.title).not.toContain('@')
  })

  it('filters the entries: all, rejected, retrying', async () => {
    const user = userEvent.setup()
    const retry = feedRow({ id: 11, email: 'qa+retry1@example.test', state: 'retry', outcome: 'pending', result: undefined, checked_at: '2026-12-11T19:40:05Z', attempts: 1 })
    renderPage(poll(), [...feedRows(), retry])

    await screen.findByTestId('feed-table')
    await user.click(filterOption('Rejected'))
    const rejected = within(screen.getByTestId('feed-table')).getAllByRole('row').slice(1)
    expect(rejected).toHaveLength(3)
    for (const row of rejected) expect(row).toHaveTextContent('Rejected')

    await user.click(filterOption('Retrying'))
    const retrying = within(screen.getByTestId('feed-table')).getAllByRole('row').slice(1)
    expect(retrying).toHaveLength(1)
    expect(retrying[0]).toHaveTextContent('qa+retry1@example.test')
    expect(retrying[0]).toHaveTextContent('Unknown, retrying')
    // The time of its first try, on the workspace clock: 19:40:05 UTC is 05:40:05 in Brisbane.
    expect(retrying[0]).toHaveTextContent('05:40:05')
  })

  it('reads a row waiting for its retry as Unknown, retrying with the time of its first try, in All as well', async () => {
    const retry = feedRow({ id: 11, email: 'qa+retry1@example.test', state: 'retry', outcome: 'pending', result: undefined, checked_at: '2026-12-11T19:40:05Z', attempts: 1 })
    renderPage(poll(), [...feedRows(), retry])

    const table = await screen.findByTestId('feed-table')
    const row = within(table).getAllByRole('row').find((item) => item.textContent?.includes('qa+retry1@example.test'))
    expect(row).toBeDefined()
    expect(row).toHaveTextContent('Unknown, retrying')
    expect(row).toHaveTextContent('05:40:05')
    expect(row).toHaveTextContent('Not answered yet; it is asked once more later')
    expect(row).not.toHaveTextContent('Rejected')
  })

  it('says when nothing has been checked yet', async () => {
    renderPage(poll(), [])

    expect(await screen.findByTestId('feed-empty')).toHaveTextContent('Nothing has been checked yet.')
  })

  it('says when a filter matches nothing', async () => {
    const user = userEvent.setup()
    renderPage(poll(), [feedRow()])

    await screen.findByTestId('feed-table')
    await user.click(filterOption('Retrying'))
    expect(await screen.findByTestId('feed-empty')).toHaveTextContent('No validation here matches this filter.')
  })

  it('shows ten entries and a button for all of them', async () => {
    const user = userEvent.setup()
    const many = Array.from({ length: 50 }, (_, index) => feedRow({ id: 100 + index, email: `qa+row${index}@example.test` }))
    renderPage(poll(), many)

    const table = await screen.findByTestId('feed-table')
    expect(within(table).getAllByRole('row')).toHaveLength(11)
    const toggle = screen.getByTestId('feed-toggle')
    expect(toggle).toHaveTextContent('Show all 50 validations')
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    await user.click(toggle)
    expect(within(screen.getByTestId('feed-table')).getAllByRole('row')).toHaveLength(51)
    expect(screen.getByTestId('feed-toggle')).toHaveTextContent('Show fewer')
  })

  it('is a list on a narrow screen, with the stage, time and reason under the address', async () => {
    env.narrow = true
    renderPage(poll())

    const list = await screen.findByTestId('feed-list')
    const items = within(list).getAllByRole('listitem')
    expect(items).toHaveLength(6)
    expect(items[1]).toHaveTextContent('qa+cold1846@example.test')
    expect(items[1]).toHaveTextContent('Rejected')
    expect(items[1]).toHaveTextContent('Free rules · 05:46:41 · Disposable email domain')
  })

  it('says it could not be read and offers another try, while the numbers stay', async () => {
    const user = userEvent.setup()
    renderPage(poll(), new Error('The server did not answer'))

    expect(await screen.findByText('The live feed could not be read')).toBeInTheDocument()
    expect(screen.getByTestId('summary-heading')).toHaveTextContent('1,846 of 5,000 done')
    calls.getFeed.mockResolvedValue(feedRows())
    await user.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByTestId('feed-table')).toBeInTheDocument()
  })
})

describe('why an import waits', () => {
  it('says the validator is switched off, shows no estimate and points to the settings', async () => {
    renderPage(poll({ waiting_reason: 'validator_off' }, { on: false }))

    const notice = await screen.findByTestId('notice-validator-off')
    expect(notice).toHaveTextContent('Waiting: the validator is switched off')
    expect(notice).toHaveTextContent('Nothing is checked until it is switched on again.')
    expect(within(notice).getByRole('link', { name: /Email validation settings/ })).toHaveAttribute(
      'href',
      '/console/workspace/ws1/settings/integrations'
    )
    expect(screen.getByTestId('job-state')).toHaveTextContent('Waiting: validator off')
    expect(screen.queryByText(/Expected to finish/)).not.toBeInTheDocument()
    expect(screen.queryByText(/The next check can start/)).not.toBeInTheDocument()
  })

  it('says the validator is not answering, with its last error, and tests the connection on request', async () => {
    const user = userEvent.setup()
    calls.testConnection.mockResolvedValue({ reachable: true, duration_ms: 90, test_address: 'qa@example.test' })
    renderPage(poll({ waiting_reason: 'validator_unreachable' }, { reachable: false, last_error: 'Connection timed out after 10 s' }))

    const notice = await screen.findByTestId('notice-validator-unreachable')
    expect(notice).toHaveAttribute('role', 'alert')
    expect(notice).toHaveTextContent('Waiting: the validator is not answering')
    // Plain words on the page; the server's own words wait behind Details.
    expect(notice).toHaveTextContent("The validator's address can't be reached. The import goes on by itself as soon as the validator answers.")
    const details = within(notice).getByTestId('validator-details')
    expect(details).toHaveTextContent('Details')
    expect(details).toHaveTextContent('Connection timed out after 10 s')
    expect(screen.queryByText(/Expected to finish/)).not.toBeInTheDocument()

    await user.click(screen.getByTestId('test-connection'))
    await waitFor(() => expect(calls.testConnection).toHaveBeenCalledWith({ workspace_id: 'ws1', integration_id: 'int1' }))
    await waitFor(() => expect(message.success).toHaveBeenCalledWith('The validator answered. The import goes on by itself.'))
    // The job is read again after the test.
    await waitFor(() => expect(calls.getJob).toHaveBeenCalledTimes(2))
  })

  it('reads the job again at once after a successful test, so the red notice goes without waiting for the next read', async () => {
    const user = userEvent.setup()
    calls.testConnection.mockResolvedValue({ reachable: true, duration_ms: 90, test_address: 'qa@example.test' })
    renderPage(poll({ waiting_reason: 'validator_unreachable' }, { reachable: false, last_error: 'Connection timed out after 10 s' }))

    await screen.findByTestId('notice-validator-unreachable')
    // The server now says it answers.
    calls.getJob.mockResolvedValue(poll({}, { reachable: true }))
    await user.click(screen.getByTestId('test-connection'))
    await waitFor(() => expect(screen.queryByTestId('notice-validator-unreachable')).not.toBeInTheDocument())
    expect(calls.getJob).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('job-state')).toHaveTextContent('Running')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('says why a test failed', async () => {
    const user = userEvent.setup()
    calls.testConnection.mockResolvedValue({ reachable: false, error: 'Access token rejected', duration_ms: 40, test_address: 'qa@example.test' })
    renderPage(poll({ waiting_reason: 'validator_unreachable' }, { reachable: false }))

    await user.click(await screen.findByTestId('test-connection'))
    // The server's words ("Access token rejected") are said in plain words.
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('The validator refused the access token'))
  })

  it('sorts the last error into plain words: address not reachable, token refused, or no answer; the raw words stay behind Details', async () => {
    for (const [raw, plain] of [
      ['Access token rejected', 'The validator refused the access token.'],
      ['the probe could not be reached: dial tcp: lookup validator.invalid: no such host', "The validator's address can't be reached."],
      ['Something the console has no word for', 'The validator did not answer.']
    ]) {
      calls.getJob.mockReset()
      const view = renderPage(poll({ waiting_reason: 'validator_unreachable' }, { reachable: false, last_error: raw }))
      const notice = await screen.findByTestId('notice-validator-unreachable')
      expect(notice).toHaveTextContent(plain)
      expect(within(notice).getByTestId('validator-details')).toHaveTextContent(raw)
      view.unmount()
    }
  })

  it('shows no Details when the server gave no words', async () => {
    renderPage(poll({ waiting_reason: 'validator_unreachable' }, { reachable: false, last_error: undefined }))

    const notice = await screen.findByTestId('notice-validator-unreachable')
    expect(notice).toHaveTextContent('The validator did not answer.')
    expect(within(notice).queryByTestId('validator-details')).not.toBeInTheDocument()
  })

  it('says the daily cap is reached and when checking continues, on the workspace clock', async () => {
    renderPage(
      poll(
        {
          waiting_reason: 'daily_cap',
          eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: '2026-12-12T14:00:00Z', finish_at: '2026-12-13T02:00:00Z', cap_resets_at: '2026-12-12T14:00:00Z' }
        },
        { probes_today: 2000 }
      )
    )

    const notice = await screen.findByTestId('notice-daily-cap')
    expect(notice).toHaveTextContent('Daily cap reached: 2,000 checks used today')
    expect(notice).toHaveTextContent('Checking continues at Sun 13 Dec, 00:00 (Australia/Brisbane). Nothing is lost.')
    expect(notice).toHaveTextContent('The cap is set in Email validation settings.')
    expect(screen.getByTestId('job-state')).toHaveTextContent('Waiting for the daily cap')
    // The server's finish estimate still stands; the next check is said once, in the notice.
    expect(screen.getByTestId('job-estimate')).toHaveTextContent('Expected to finish by Sun 13 Dec, 12:00 (Australia/Brisbane).')
    expect(screen.getByTestId('job-estimate')).not.toHaveTextContent('The next check can start')
  })

  it('says the import is queued behind another one, with the addresses ahead of it', async () => {
    renderPage(
      poll({
        waiting_reason: 'queued',
        eta: { rows_ahead: 800, seconds_per_probe: 15, next_start_at: '2026-12-12T01:00:00Z', finish_at: '2026-12-13T01:00:00Z' }
      })
    )

    const notice = await screen.findByTestId('notice-queued')
    expect(notice).toHaveTextContent('Queued behind another import')
    expect(notice).toHaveTextContent('800 addresses of earlier imports are checked first.')
    expect(screen.getByTestId('job-estimate')).toHaveTextContent('The next check can start at Sat 12 Dec, 11:00 (Australia/Brisbane).')
  })

  it('shows the free rules running as normal progress, not as a problem', async () => {
    renderPage(poll({ waiting_reason: 'checking_rules' }))

    const notice = await screen.findByTestId('notice-checking-rules')
    expect(notice).toHaveTextContent('Checking the free rules first')
    expect(notice).toHaveTextContent('The mailbox checks follow.')
    // Not an alert, and the import is simply running, with its estimate.
    expect(notice).toHaveAttribute('role', 'status')
    expect(screen.getByTestId('job-state')).toHaveTextContent('Running')
    expect(screen.getByTestId('job-estimate')).toHaveTextContent('Expected to finish by Sun 13 Dec, 08:00')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.queryByText(/validator/i)).not.toBeInTheDocument()
    expect(screen.getByTestId('pause-import')).toBeInTheDocument()
  })

  it('shows a reason it does not know as a neutral Waiting, and does not break', async () => {
    renderPage(poll({ waiting_reason: 'something_new' }))

    const notice = await screen.findByTestId('notice-waiting')
    expect(notice).toHaveTextContent('Waiting')
    expect(notice).toHaveTextContent('The server reports this import as waiting.')
    expect(screen.getByTestId('job-state')).toHaveTextContent('Waiting')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.getByTestId('summary-heading')).toHaveTextContent('1,846 of 5,000 done')
    expect(await screen.findByTestId('feed-table')).toBeInTheDocument()
  })

  it('shows no time, not "now" and no estimate of its own, while the validator is down and the server gives none', async () => {
    renderPage(
      poll(
        { waiting_reason: 'validator_unreachable', eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: null, finish_at: null, cap_resets_at: null } },
        { reachable: false, last_error: 'Connection timed out after 10 s' }
      )
    )

    await screen.findByTestId('notice-validator-unreachable')
    const estimate = screen.getByTestId('job-estimate')
    expect(estimate).toHaveTextContent('3154 addresses are still waiting for their check.')
    const page = (screen.getByTestId('job-page').textContent ?? '').replace(/\s+/g, ' ')
    expect(page).not.toMatch(/Expected to finish|next check can start|Checking continues|\bnow\b|Australia\/Brisbane/i)
  })

  it('shows no finish time for a running import when the server leaves it out', async () => {
    renderPage(poll({ eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: null, finish_at: null, cap_resets_at: null } }))

    await screen.findByTestId('job-page')
    expect(screen.queryByText(/Expected to finish/)).not.toBeInTheDocument()
    expect(screen.getByTestId('job-estimate')).toHaveTextContent('3154 addresses are still waiting for their check.')
  })

  it('says a queued import has no next check yet when the server gives no time', async () => {
    renderPage(poll({ waiting_reason: 'queued', eta: { rows_ahead: 800, seconds_per_probe: 15, next_start_at: null, finish_at: null } }))

    await screen.findByTestId('notice-queued')
    expect(screen.getByTestId('job-estimate')).not.toHaveTextContent(/next check can start|Expected to finish/)
  })

  it('says when the cap starts again from the server\'s own midnight when it gives no next check, and says nothing of a time when it gives neither', async () => {
    const view = renderPage(
      poll({ waiting_reason: 'daily_cap', eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: null, finish_at: null, cap_resets_at: '2026-12-12T14:00:00Z' } }, { probes_today: 2000 })
    )

    expect(await screen.findByTestId('notice-daily-cap')).toHaveTextContent('Checking continues at Sun 13 Dec, 00:00 (Australia/Brisbane). Nothing is lost.')
    view.unmount()

    calls.getJob.mockReset()
    renderPage(poll({ waiting_reason: 'daily_cap', eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: null, finish_at: null, cap_resets_at: null } }, { probes_today: 2000 }))
    const notice = await screen.findByTestId('notice-daily-cap')
    expect(notice).toHaveTextContent('Checking continues when the day turns over. Nothing is lost.')
    expect(notice).not.toHaveTextContent('Australia/Brisbane')
  })

  it('has no notice for an import that moves', async () => {
    renderPage(poll())

    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('notice-validator-off')).not.toBeInTheDocument()
    expect(screen.queryByTestId('notice-queued')).not.toBeInTheDocument()
    expect(screen.queryByTestId('notice-paused')).not.toBeInTheDocument()
  })
})

/** The eta of an import with 7,451 people at Microsoft, asked once in 3 minutes, and 120 at Gmail, asked as usual. */
const SLOW = {
  rows_ahead: 0,
  seconds_per_probe: 15,
  pending_by_group: { microsoft: 7451, gmail: 120 },
  pace_per_group: { microsoft: 1, gmail: 4 },
  seconds_between_checks: { microsoft: 180 }
}

describe('a provider that is asked slowly', () => {
  it('says so in one line: how slowly, and how many people wait for it', async () => {
    renderPage(poll({ eta: SLOW }))

    const line = await screen.findByTestId('slow-microsoft')
    expect(line).toHaveTextContent('Microsoft is asked slowly: 1 check every 3 minutes. 7451 people are waiting for it.')
    // Gmail is asked as usual: no line for it.
    expect(screen.queryByTestId('slow-gmail')).not.toBeInTheDocument()
  })

  it.each([
    [60, 'Microsoft is asked slowly: 1 check every minute.'],
    [90, 'Microsoft is asked slowly: 1 check every 90 seconds.'],
    [3600, 'Microsoft is asked slowly: 1 check every 60 minutes.']
  ])('words %s seconds between checks as the minutes or the seconds it is', async (seconds, words) => {
    renderPage(poll({ eta: { ...SLOW, seconds_between_checks: { microsoft: seconds } } }))

    expect(await screen.findByTestId('slow-microsoft')).toHaveTextContent(words)
  })

  it('says one person in the singular', async () => {
    renderPage(poll({ eta: { ...SLOW, pending_by_group: { microsoft: 1 } } }))

    expect(await screen.findByTestId('slow-microsoft')).toHaveTextContent('1 person is waiting for it.')
  })

  it('names every slow provider with people waiting, and leaves out one nobody waits for', async () => {
    renderPage(
      poll({
        eta: {
          ...SLOW,
          pending_by_group: { microsoft: 7451, yahoo: 0, gmail: 120 },
          seconds_between_checks: { microsoft: 180, yahoo: 600, gmail: 120 }
        }
      })
    )

    expect(await screen.findByTestId('slow-microsoft')).toHaveTextContent('Microsoft is asked slowly: 1 check every 3 minutes.')
    expect(screen.getByTestId('slow-gmail')).toHaveTextContent('Gmail is asked slowly: 1 check every 2 minutes. 120 people are waiting for it.')
    expect(screen.queryByTestId('slow-yahoo')).not.toBeInTheDocument()
  })

  it('says nothing when no provider is slow, or the server gives no slow pace', async () => {
    const view = renderPage(poll({ eta: { ...SLOW, seconds_between_checks: {} } }))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('slow-microsoft')).not.toBeInTheDocument()
    view.unmount()

    calls.getJob.mockReset()
    renderPage(poll({ eta: { rows_ahead: 0, seconds_per_probe: 15, pending_by_group: { microsoft: 7451 } } }))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('slow-microsoft')).not.toBeInTheDocument()
  })

  it('says nothing while the import is paused', async () => {
    renderPage(poll({ state: 'paused', waiting_reason: 'paused', eta: SLOW }))

    await screen.findByTestId('notice-paused')
    expect(screen.queryByTestId('slow-microsoft')).not.toBeInTheDocument()
  })

  it('says nothing while the validator is off', async () => {
    const view = renderPage(poll({ waiting_reason: 'validator_off', eta: SLOW }, { on: false }))
    await screen.findByTestId('notice-validator-off')
    expect(screen.queryByTestId('slow-microsoft')).not.toBeInTheDocument()
    view.unmount()

    calls.getJob.mockReset()
    renderPage(poll({ eta: SLOW }, { on: false }))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('slow-microsoft')).not.toBeInTheDocument()
  })

  it('says nothing about Microsoft while its checks are stopped: the stop has its own notice', async () => {
    renderPage(poll({ eta: SLOW }, { microsoft_lane: stoppedLane() }))

    await screen.findByTestId('notice-microsoft-stopped')
    expect(screen.queryByTestId('slow-microsoft')).not.toBeInTheDocument()
  })

  it('says nothing for an import that is over', async () => {
    renderPage(poll({ state: 'finished', waiting_reason: undefined, eta: SLOW }))

    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('slow-microsoft')).not.toBeInTheDocument()
  })
})

/** What the server says of an import whose Microsoft people wait because an owner paused Microsoft. */
const PAUSED = { rows_ahead: 0, seconds_per_probe: 15, pending_by_group: { microsoft: 5400 }, paused_by_group: { microsoft: 5400 } }

describe('a provider an owner paused', () => {
  it('says so in a notice when everything left waits for it: how many, what an owner does, and where', async () => {
    renderPage(poll({ waiting_reason: 'provider_paused', eta: PAUSED }))

    const notice = await screen.findByTestId('notice-paused-microsoft')
    expect(notice).toHaveTextContent('Microsoft is paused: 5400 people wait.')
    expect(notice).toHaveTextContent('A workspace owner can set it back to Check in the Email validation settings.')
    expect(within(notice).getByRole('link', { name: /Email validation settings/ })).toHaveAttribute('href', '/console/workspace/ws1/settings/integrations')
    expect(screen.getByTestId('job-state')).toHaveTextContent('Waiting: provider paused')
    // No time is promised for people nobody decides.
    expect(screen.queryByText(/Expected to finish/)).not.toBeInTheDocument()
    expect(screen.queryByTestId('notice-waiting')).not.toBeInTheDocument()
    expect(screen.queryByTestId('paused-microsoft')).not.toBeInTheDocument()
  })

  it('says one person in the singular', async () => {
    renderPage(poll({ waiting_reason: 'provider_paused', eta: { ...PAUSED, paused_by_group: { microsoft: 1 } } }))

    expect(await screen.findByTestId('notice-paused-microsoft')).toHaveTextContent('Microsoft is paused: 1 person waits.')
  })

  it('tells Yahoo apart: it waits until an owner chooses Off, since Yahoo has no Check', async () => {
    renderPage(poll({ waiting_reason: 'provider_paused', eta: { ...PAUSED, paused_by_group: { yahoo: 120 } } }))

    const notice = await screen.findByTestId('notice-paused-yahoo')
    expect(notice).toHaveTextContent('Yahoo is paused: 120 people wait.')
    expect(notice).toHaveTextContent('They wait until a workspace owner chooses Off in the Email validation settings.')
    expect(notice).not.toHaveTextContent('Check')
  })

  it('names both providers when both are paused', async () => {
    renderPage(poll({ waiting_reason: 'provider_paused', eta: { ...PAUSED, paused_by_group: { microsoft: 5400, yahoo: 120 } } }))

    expect(await screen.findByTestId('notice-paused-microsoft')).toHaveTextContent('Microsoft is paused: 5400 people wait.')
    expect(screen.getByTestId('notice-paused-yahoo')).toHaveTextContent('Yahoo is paused: 120 people wait.')
  })

  it('is a quiet line while other providers still go on, with no finish time promised', async () => {
    renderPage(poll({ eta: { ...PAUSED, pending_by_group: { microsoft: 5400, gmail: 100 }, finish_at: undefined } }))

    const line = await screen.findByTestId('paused-microsoft')
    expect(line).toHaveTextContent('Microsoft is paused: 5400 people wait. A workspace owner can set it back to Check in the Email validation settings.')
    expect(within(line).getByRole('link', { name: /Email validation settings/ })).toBeInTheDocument()
    expect(screen.queryByTestId('notice-paused-microsoft')).not.toBeInTheDocument()
    expect(screen.queryByText(/Expected to finish/)).not.toBeInTheDocument()
  })

  it('says nothing for a provider nobody of this import waits at, for any other group, or for an import that is not running', async () => {
    const view = renderPage(poll({ eta: { ...PAUSED, paused_by_group: { microsoft: 0, gmail: 9, other: 4 } } }))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('paused-microsoft')).not.toBeInTheDocument()
    expect(screen.queryByTestId('paused-gmail')).not.toBeInTheDocument()
    expect(screen.queryByTestId('paused-other')).not.toBeInTheDocument()
    view.unmount()

    calls.getJob.mockReset()
    renderPage(poll({ state: 'finished', waiting_reason: undefined, eta: PAUSED }))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('paused-microsoft')).not.toBeInTheDocument()
    expect(screen.queryByTestId('notice-paused-microsoft')).not.toBeInTheDocument()
  })
})
