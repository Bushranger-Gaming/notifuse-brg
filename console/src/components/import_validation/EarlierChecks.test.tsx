import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { message } from 'antd'
import { EarlierChecks } from './EarlierChecks'
import { counts } from './fixtures'
import { checkJob, runningCheck } from './checkFixtures'
import type { EmailValidationJob } from '../../services/api/emailValidation'

const listJobs = vi.fn()
const downloadReport = vi.fn()
const downloadBlob = vi.fn()
let narrow = false

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ workspaceId: 'ws1' }),
  Link: ({ children, search, ...rest }: { children: React.ReactNode; search?: { job?: string }; 'aria-label'?: string }) => (
    <a href={`/check?job=${search?.job ?? ''}`} aria-label={rest['aria-label']}>
      {children}
    </a>
  )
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
vi.mock('../../services/api/emailValidationChecks', () => ({
  getEmailValidationJob: vi.fn(),
  getEmailValidationTotals: vi.fn(),
  listEmailValidationJobRows: vi.fn(),
  checkEmailList: vi.fn(),
  changeEmailValidationJob: vi.fn()
}))
vi.mock('../../services/api/list', () => ({ listsApi: { list: vi.fn() } }))
vi.mock('../../lib/download', () => ({ downloadBlob: (...args: unknown[]) => downloadBlob(...args) }))

const FINISHED = checkJob({ id: 'finished', name: 'judge-leads-dec.csv', created_by: 'adrian@example.test' })
const RUNNING = runningCheck({ id: 'running', name: 'cold-list.csv', created_by: 'tony@example.test', created_at: '2026-12-11T12:30:00Z' })
const CANCELLED = checkJob({
  id: 'cancelled',
  name: 'old-list.csv',
  state: 'cancelled',
  counts: counts({ total: 100, checked: 60, passed: 50, passed_safe: 50, rejected: 10, cancelled: 40 })
})

function renderList(jobs: EmailValidationJob[] | Error) {
  if (jobs instanceof Error) listJobs.mockRejectedValue(jobs)
  else listJobs.mockResolvedValue(jobs)
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <EarlierChecks workspaceId="ws1" />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  narrow = false
  listJobs.mockReset()
  downloadReport.mockReset()
  downloadBlob.mockReset()
  vi.mocked(message.error).mockClear()
})
afterEach(() => {
  vi.useRealTimers()
})

describe('EarlierChecks', () => {
  it('lists each check with its state, start on the workspace clock and totals, and no address', async () => {
    renderList([RUNNING, FINISHED, CANCELLED])

    await screen.findByText('judge-leads-dec.csv')
    for (const heading of ['Check', 'Status', 'Started', 'By', 'Addresses', 'Passed', 'Rejected', 'Skipped']) {
      expect(screen.getAllByText(heading).length).toBeGreaterThan(0)
    }
    // 12:02 UTC is 22:02 in Brisbane, the workspace's zone, whatever zone the browser is in.
    expect(screen.getAllByText('11 Dec, 22:02')).toHaveLength(2)
    expect(screen.getByText('11 Dec, 22:30')).toBeInTheDocument()
    expect(screen.getByText('Running')).toBeInTheDocument()
    expect(screen.getByText('Finished')).toBeInTheDocument()
    expect(screen.getByText('Cancelled')).toBeInTheDocument()
    expect(screen.getByText('3 checks')).toBeInTheDocument()
    expect(screen.getByText('1 running')).toBeInTheDocument()
    // The passes of the probe and the ones that skipped it are counted apart.
    expect(screen.getByText('1,402')).toBeInTheDocument()
    expect(screen.getByText('392')).toBeInTheDocument()
    expect(screen.getByText('52')).toBeInTheDocument()
    // The person who started it shows by the part before the @, and no address is listed.
    expect(screen.getByTestId('earlier-checks').textContent).not.toContain('@')
    expect(screen.getAllByText('adrian').length).toBeGreaterThan(0)
  })

  it('shows the progress of a running check and offers a partial report for it', async () => {
    renderList([RUNNING, FINISHED])

    const bar = await screen.findByRole('progressbar', { name: 'Progress of cold-list.csv' })
    expect(bar).toHaveAttribute('aria-valuenow', '37')
    expect(screen.getByRole('button', { name: 'Download the partial report of cold-list.csv' })).toHaveTextContent('Partial report (CSV)')
    expect(screen.getByRole('button', { name: 'Download the report of judge-leads-dec.csv' })).toHaveTextContent('Report (CSV)')
    expect(screen.queryByRole('progressbar', { name: 'Progress of judge-leads-dec.csv' })).not.toBeInTheDocument()
  })

  it("says when a waiting check's next probe is, from the server's time and the workspace clock", async () => {
    renderList([
      runningCheck({
        id: 'cap',
        name: 'waiting.csv',
        waiting_reason: 'daily_cap',
        eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: '2026-12-12T14:00:00Z' }
      })
    ])

    await screen.findByText('Waiting for the daily cap')
    // 14:00 UTC is midnight in Brisbane.
    expect(screen.getByText('Next check Sun 13 Dec, 00:00')).toBeInTheDocument()
  })

  it('opens a check from its Results link, which holds a job and no address', async () => {
    renderList([FINISHED])

    const link = await screen.findByRole('link', { name: 'Open the results of judge-leads-dec.csv' })
    expect(link).toHaveAttribute('href', '/check?job=finished')
  })

  it('has a Not checked column only when a check has people who were not checked', async () => {
    renderList([FINISHED])
    await screen.findByText('judge-leads-dec.csv')
    expect(screen.queryByText('Not checked')).not.toBeInTheDocument()
  })

  it('shows the Not checked figure of the checks that have one', async () => {
    renderList([
      checkJob({ id: 'a', name: 'with-yahoo.csv', counts: counts({ total: 10, checked: 10, passed_safe: 4, rejected: 1, not_checked: 5 }) }),
      FINISHED
    ])

    await screen.findByText('with-yahoo.csv')
    expect(screen.getByText('Not checked')).toBeInTheDocument()
    expect(screen.getByText('5')).toBeInTheDocument()
  })

  it('says there are none yet', async () => {
    renderList([])

    expect(await screen.findByTestId('checks-empty')).toHaveTextContent('No checks yet')
    expect(screen.getByText('0 checks')).toBeInTheDocument()
  })

  it('says it could not load, and tries again', async () => {
    renderList(new Error('Failed to list the jobs'))

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('The earlier checks could not be loaded')
    expect(alert).toHaveTextContent('Failed to list the jobs')
    listJobs.mockResolvedValue([FINISHED])
    await userEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('judge-leads-dec.csv')).toBeInTheDocument()
  })

  it('downloads the report of a check, with the name the server gave', async () => {
    downloadReport.mockResolvedValue({ blob: new Blob(['email']), filename: 'judge-leads-dec-report.csv' })
    renderList([FINISHED])

    await userEvent.click(await screen.findByRole('button', { name: 'Download the report of judge-leads-dec.csv' }))
    await waitFor(() => expect(downloadBlob).toHaveBeenCalledWith(expect.any(Blob), 'judge-leads-dec-report.csv'))
    expect(downloadReport).toHaveBeenCalledWith('ws1', 'finished')
  })

  it('says so when the report cannot be downloaded', async () => {
    downloadReport.mockRejectedValue(new Error('Job not found'))
    renderList([FINISHED])

    await userEvent.click(await screen.findByRole('button', { name: 'Download the report of judge-leads-dec.csv' }))
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Job not found'))
    expect(downloadBlob).not.toHaveBeenCalled()
  })

  it('is a card for each check on a narrow screen', async () => {
    narrow = true
    renderList([RUNNING, FINISHED])

    expect(await screen.findAllByTestId('check-card')).toHaveLength(2)
    expect(screen.queryByTestId('checks-table')).not.toBeInTheDocument()
    expect(screen.getByRole('progressbar', { name: 'Progress of cold-list.csv' })).toBeInTheDocument()
    expect(screen.getAllByRole('link', { name: /Open the results of/ })).toHaveLength(2)
  })
})
