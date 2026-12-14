import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { message } from 'antd'
import { ImportsTab } from './ImportsTab'
import { counts, job } from './fixtures'
import type { EmailValidationJob } from '../../services/api/emailValidation'

const listJobs = vi.fn()
const downloadReport = vi.fn()
const downloadBlob = vi.fn()
let narrow = false

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ workspaceId: 'ws1' }),
  Link: ({ children }: { children: React.ReactNode }) => <a>{children}</a>
}))
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' } }] })
}))
vi.mock('../../hooks/useIsNarrow', () => ({ useIsNarrow: () => narrow }))
vi.mock('../../services/api/emailValidation', () => ({
  listEmailValidationJobs: (...args: unknown[]) => listJobs(...args),
  downloadEmailValidationReport: (...args: unknown[]) => downloadReport(...args),
  getEmailValidationStatus: vi.fn()
}))
vi.mock('../../services/api/list', () => ({
  listsApi: {
    list: async () => ({
      lists: [
        { id: 'list-cold', name: 'Kanga cold – Dec' },
        { id: 'list-players', name: 'Kanga players' }
      ]
    })
  }
}))
vi.mock('../../lib/download', () => ({ downloadBlob: (...args: unknown[]) => downloadBlob(...args) }))

// The six imports of the design: one running at 37%, four finished, one cancelled.
const RUNNING = job({
  id: 'running',
  name: 'cold-batch-dec.csv',
  state: 'running',
  created_at: '2026-12-11T12:02:00Z',
  finished_at: undefined,
  list_ids: ['list-cold'],
  counts: counts({ total: 5000, checked: 1846, staged: 3154, passed: 1454, passed_safe: 1302, passed_risky: 100, skipped_delivered: 52, rejected: 392, inserted: 1454 })
})
const FINISHED = job({
  id: 'finished',
  name: 'cold-batch-3.csv',
  created_by: 'adrian@example.test',
  created_at: '2026-12-08T11:40:00Z',
  finished_at: '2026-12-09T21:40:00Z',
  counts: counts({ total: 3000, checked: 3000, passed: 2250, passed_safe: 2000, passed_risky: 120, skipped_delivered: 130, rejected: 750, inserted: 2250 })
})
const CANCELLED = job({
  id: 'cancelled',
  name: 'cold-batch-1.csv',
  state: 'cancelled',
  created_by: 'tony@example.test',
  created_at: '2026-12-01T08:22:00Z',
  finished_at: '2026-12-01T10:52:00Z',
  counts: counts({ total: 800, checked: 490, passed: 410, passed_safe: 390, passed_risky: 10, skipped_delivered: 10, rejected: 90, cancelled: 310, inserted: 500 })
})

function renderTab(jobs: EmailValidationJob[] | Error) {
  if (jobs instanceof Error) listJobs.mockRejectedValue(jobs)
  else listJobs.mockResolvedValue(jobs)
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <ImportsTab />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  narrow = false
  listJobs.mockReset()
  downloadReport.mockReset()
  downloadBlob.mockReset()
  vi.mocked(message.error).mockClear()
  // 7 h 44 m after the running import started, on 11 Dec 19:46 UTC.
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-11T19:46:00Z'))
})
afterEach(() => {
  vi.useRealTimers()
})

describe('ImportsTab', () => {
  it('lists each import with its state, list, start on the workspace clock and totals', async () => {
    renderTab([RUNNING, FINISHED, CANCELLED])

    await screen.findByText('cold-batch-dec.csv')
    for (const heading of ['File', 'Status', 'Started', 'By', 'List', 'Mode', 'Staged', 'Passed', 'Rejected', 'Skipped', 'Duration']) {
      expect(screen.getAllByText(heading).length).toBeGreaterThan(0)
    }
    // 12:02 UTC is 22:02 in Brisbane, the workspace's zone, whatever zone the browser is in.
    expect(screen.getByText('11 Dec, 22:02')).toBeInTheDocument()
    expect(screen.getByText('8 Dec, 21:40')).toBeInTheDocument()
    expect(screen.getByText('Running')).toBeInTheDocument()
    expect(screen.getByText('Finished')).toBeInTheDocument()
    expect(screen.getByText('Cancelled')).toBeInTheDocument()
    expect(screen.getAllByText('Kanga cold – Dec').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Cold (verified)')).toHaveLength(3)
    // Passed is the probe's passes; the addresses that skipped the probe are counted apart.
    expect(screen.getByText('1,402')).toBeInTheDocument()
    expect(screen.getByText('2,120')).toBeInTheDocument()
    expect(screen.getByText('392')).toBeInTheDocument()
    expect(screen.getByText('52')).toBeInTheDocument()
  })

  it('counts the people already in the CRM and the suppressed ones in the progress of a running import', async () => {
    renderTab([
      job({
        id: 'crm',
        name: 'mostly-contacts.csv',
        state: 'running',
        finished_at: undefined,
        counts: counts({ total: 2000, staged: 20, checked: 780, already_in_crm: 1000, suppressed: 200 })
      })
    ])

    // 1,980 of 2,000 are done; the server's checked (780) leaves the people it left alone out.
    expect(await screen.findByRole('progressbar', { name: 'Progress of mostly-contacts.csv' })).toHaveAttribute('aria-valuenow', '99')
  })

  it('shows the progress of a running import, how long it has run, and a partial report', async () => {
    renderTab([RUNNING, FINISHED])

    const bar = await screen.findByRole('progressbar', { name: 'Progress of cold-batch-dec.csv' })
    expect(bar).toHaveAttribute('aria-valuenow', '37')
    expect(screen.getByText('37%')).toBeInTheDocument()
    expect(screen.getByText('7 h 44 m so far')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Download the partial report of cold-batch-dec.csv' })).toHaveTextContent(
      'Partial report (CSV)'
    )
    expect(screen.getByRole('button', { name: 'Download the report of cold-batch-3.csv' })).toHaveTextContent('Report (CSV)')
    expect(screen.queryByRole('progressbar', { name: 'Progress of cold-batch-3.csv' })).not.toBeInTheDocument()
  })

  it('says how many contacts a cancelled import kept in the list', async () => {
    renderTab([CANCELLED])

    expect(await screen.findByText('500 kept in the list')).toBeInTheDocument()
    expect(screen.getByText('2 h 30 m')).toBeInTheDocument()
  })

  it('says why a running import waits, with the server\'s next start on the workspace clock', async () => {
    renderTab([
      job({
        id: 'cap',
        name: 'waiting.csv',
        state: 'running',
        waiting_reason: 'daily_cap',
        finished_at: undefined,
        counts: counts({ total: 100, staged: 60, checked: 40 }),
        eta: { rows_ahead: 0, seconds_per_probe: 0, next_start_at: '2026-12-12T14:00:00Z' }
      }),
      job({ id: 'off', name: 'off.csv', state: 'running', waiting_reason: 'validator_off', finished_at: undefined, counts: counts({ total: 10, staged: 10 }) }),
      // The server dates a next start even for a validator that does not answer: it is only "now", so it is not shown.
      job({ id: 'down', name: 'down.csv', state: 'running', waiting_reason: 'validator_unreachable', finished_at: undefined, counts: counts({ total: 10, staged: 10 }), eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: '2026-12-11T19:46:03Z' } }),
      job({ id: 'queued', name: 'queued.csv', state: 'running', waiting_reason: 'queued', finished_at: undefined, counts: counts({ total: 10, staged: 10 }) }),
      job({ id: 'paused', name: 'paused.csv', state: 'paused', finished_at: undefined, counts: counts({ total: 10, staged: 5, checked: 5 }) })
    ])

    expect(await screen.findByText('Waiting for the daily cap')).toBeInTheDocument()
    expect(screen.getByText('Next check Sun 13 Dec, 00:00')).toBeInTheDocument()
    expect(screen.getAllByText(/Next check/)).toHaveLength(1)
    expect(screen.getByText('Waiting: validator off')).toBeInTheDocument()
    expect(screen.getByText('Waiting: validator not answering')).toBeInTheDocument()
    expect(screen.getByText('Queued behind another import')).toBeInTheDocument()
    expect(screen.getByText('Paused')).toBeInTheDocument()
  })

  it('words the newer reasons a running import waits, and shows a time only where the server gave one', async () => {
    const waiting = (id: string, reason: string, eta?: { rows_ahead: number; seconds_per_probe: number; next_start_at?: string }) =>
      job({
        id,
        name: `${id}.csv`,
        state: 'running',
        waiting_reason: reason,
        finished_at: undefined,
        counts: counts({ total: 100, staged: 60, checked: 40 }),
        eta
      })
    renderTab([
      waiting('microsoft', 'microsoft_stopped'),
      waiting('retry', 'waiting_for_retry', { rows_ahead: 0, seconds_per_probe: 15, next_start_at: '2026-12-12T14:00:00Z' }),
      waiting('listed', 'probe_ip_listed'),
      waiting('control', 'control_inbox_failed'),
      waiting('paused', 'provider_paused'),
      waiting('resting', 'port_25_stalls')
    ])

    expect(await screen.findByText('Waiting: Microsoft stopped')).toBeInTheDocument()
    expect(screen.getByText('Waiting for the next try')).toBeInTheDocument()
    expect(screen.getByText('Waiting: validator on a block list')).toBeInTheDocument()
    expect(screen.getByText('Waiting: validator test failed')).toBeInTheDocument()
    expect(screen.getByText('Waiting: provider paused')).toBeInTheDocument()
    expect(screen.getByText('Waiting: servers resting')).toBeInTheDocument()
    expect(screen.getAllByText(/Next check/)).toHaveLength(1)
    expect(screen.getByText('Next check Sun 13 Dec, 00:00')).toBeInTheDocument()
  })

  it('shows a job whose free rules are running as Running with its progress, never as waiting', async () => {
    renderTab([
      job({
        id: 'rules',
        name: 'rules.csv',
        state: 'running',
        waiting_reason: 'checking_rules',
        finished_at: undefined,
        counts: counts({ total: 100, staged: 60, checked: 40 }),
        eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: null, finish_at: null }
      })
    ])

    expect(await screen.findByText('Running')).toBeInTheDocument()
    expect(screen.getByRole('progressbar', { name: 'Progress of rules.csv' })).toHaveAttribute('aria-valuenow', '40')
    expect(screen.queryByText(/^Waiting/)).not.toBeInTheDocument()
    expect(screen.queryByText(/Next check/)).not.toBeInTheDocument()
  })

  it('says Waiting, and nothing more, for a reason it does not know, and shows no time the server left null', async () => {
    renderTab([
      job({
        id: 'odd',
        name: 'odd.csv',
        state: 'running',
        waiting_reason: 'something_new',
        finished_at: undefined,
        counts: counts({ total: 10, staged: 10 }),
        eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: null, finish_at: null }
      }),
      job({
        id: 'cap-null',
        name: 'cap-null.csv',
        state: 'running',
        waiting_reason: 'daily_cap',
        finished_at: undefined,
        counts: counts({ total: 10, staged: 10 }),
        eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: null, finish_at: null }
      })
    ])

    expect(await screen.findByText('Waiting')).toBeInTheDocument()
    expect(screen.getByText('Waiting for the daily cap')).toBeInTheDocument()
    expect(screen.queryByText(/Next check/)).not.toBeInTheDocument()
  })

  it('shows a Not checked figure only for an import that has one, and the column only when one does', async () => {
    const { unmount } = renderTab([RUNNING, FINISHED])
    await screen.findByText('cold-batch-3.csv')
    expect(screen.queryByText('Not checked')).not.toBeInTheDocument()
    unmount()

    renderTab([
      RUNNING,
      job({
        id: 'yahoo',
        name: 'with-yahoo.csv',
        counts: counts({ total: 40, checked: 40, passed: 30, passed_safe: 30, rejected: 4, not_checked: 6, inserted: 36 })
      })
    ])
    await screen.findByText('with-yahoo.csv')
    expect(screen.getAllByText('Not checked').length).toBeGreaterThan(0)
    // The row that has some shows it; the row with none shows a dash, never 0.
    expect(screen.getByText('6')).toBeInTheDocument()
    // It is its own figure: Passed stays at the probe's passes.
    expect(screen.getByText('30')).toBeInTheDocument()
  })

  it('shows Already in CRM and Suppressed as their own figures, only when the server counts some', async () => {
    renderTab([
      FINISHED,
      job({
        id: 'skippy',
        name: 'with-crm.csv',
        counts: counts({ total: 100, checked: 100, passed: 40, passed_safe: 40, rejected: 5, already_in_crm: 41, suppressed: 14, inserted: 40 })
      })
    ])
    await screen.findByText('with-crm.csv')

    expect(screen.getAllByText('Already in CRM').length).toBeGreaterThan(0)
    expect(screen.getAllByText('Suppressed').length).toBeGreaterThan(0)
    expect(screen.getByText('41')).toBeInTheDocument()
    expect(screen.getByText('14')).toBeInTheDocument()
    // Not checked has none anywhere, so it has no column.
    expect(screen.queryByText('Not checked')).not.toBeInTheDocument()
  })

  it('has none of the optional columns when the server counts none of them', async () => {
    renderTab([FINISHED, RUNNING])
    await screen.findByText('cold-batch-3.csv')
    for (const label of ['Already in CRM', 'Suppressed', 'Not checked']) {
      expect(screen.queryByText(label)).not.toBeInTheDocument()
    }
  })

  it('counts the imports and the running ones', async () => {
    renderTab([RUNNING, FINISHED, CANCELLED])
    const summary = await screen.findByTestId('imports-summary')
    expect(summary).toHaveTextContent('3 imports')
    expect(summary).toHaveTextContent('1 running')
  })

  it('says "1 import" for one, and nothing about running when none runs', async () => {
    renderTab([FINISHED])
    const summary = await screen.findByTestId('imports-summary')
    expect(summary).toHaveTextContent('1 import')
    expect(summary).not.toHaveTextContent('running')
  })

  it('lists no address: the name before the @ for who started it, and nothing else', async () => {
    const { container } = renderTab([RUNNING, FINISHED, CANCELLED])
    await screen.findByText('cold-batch-3.csv')

    expect(screen.getAllByText('adrian').length).toBeGreaterThan(0)
    expect(screen.getByText('tony')).toBeInTheDocument()
    expect(container.textContent).not.toMatch(/@/)
    expect(screen.getByText(/Addresses are never listed here/)).toBeInTheDocument()
  })

  it('invites the first import when there is none', async () => {
    renderTab([])
    expect(await screen.findByTestId('imports-empty')).toBeInTheDocument()
    expect(screen.getByText('No imports yet. Use Import contacts to start one.')).toBeInTheDocument()
    expect(screen.getByTestId('imports-summary')).toHaveTextContent('0 imports')
  })

  it('says it could not load the imports, with the server\'s words and a way to try again', async () => {
    renderTab(new Error('Failed to list the jobs'))

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The imports could not be loaded')
    expect(alert).toHaveTextContent('Failed to list the jobs')

    listJobs.mockResolvedValue([FINISHED])
    await userEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('cold-batch-3.csv')).toBeInTheDocument()
  })

  it('downloads the report of an import under the name the server gave it', async () => {
    downloadReport.mockResolvedValue({ blob: new Blob(['email,outcome\n']), filename: 'cold-batch-3-report.csv' })
    renderTab([FINISHED])

    await userEvent.click(await screen.findByRole('button', { name: 'Download the report of cold-batch-3.csv' }))

    await waitFor(() => expect(downloadBlob).toHaveBeenCalledTimes(1))
    expect(downloadReport).toHaveBeenCalledWith('ws1', 'finished')
    expect(downloadBlob.mock.calls[0][1]).toBe('cold-batch-3-report.csv')
  })

  it('says when a report could not be downloaded', async () => {
    downloadReport.mockRejectedValue(new Error('Job not found'))
    renderTab([FINISHED])

    await userEvent.click(await screen.findByRole('button', { name: 'Download the report of cold-batch-3.csv' }))

    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Job not found'))
    expect(downloadBlob).not.toHaveBeenCalled()
  })

  it('shows one card per import on a narrow screen, with the same figures', async () => {
    narrow = true
    renderTab([RUNNING, FINISHED, job({ id: 'yahoo', name: 'with-yahoo.csv', counts: counts({ total: 40, checked: 40, passed: 30, passed_safe: 30, not_checked: 6, inserted: 36 }) })])

    const cards = await screen.findByTestId('imports-cards')
    expect(within(cards).getAllByRole('listitem')).toHaveLength(3)
    expect(screen.queryByTestId('imports-table')).not.toBeInTheDocument()
    expect(within(cards).getByText('7 h 44 m so far', { exact: false })).toBeInTheDocument()
    // Not checked is on the card that has some, and only there.
    expect(within(cards).getAllByText('Not checked')).toHaveLength(1)
    expect(within(cards).getByRole('progressbar', { name: 'Progress of cold-batch-dec.csv' })).toHaveAttribute('aria-valuenow', '37')
  })
})
