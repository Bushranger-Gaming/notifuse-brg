import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { message } from 'antd'
import { ApiError } from '../../../services/api/errors'
import { counts } from '../fixtures'
import { cancelledJob, finishedJob, poll } from './jobFixtures'
import { calls, pausedPoll, renderPage, resetKit, stat, withJob } from './jobPageKit'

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
})
afterEach(() => {
  vi.useRealTimers()
})

describe('a finished import', () => {
  it('shows what went into the list, safe and risky apart, and what was left out', async () => {
    renderPage(withJob(finishedJob()))

    expect(await screen.findByTestId('job-state')).toHaveTextContent('Finished')
    // 11:40 UTC on 8 Dec is 21:40 in Brisbane; 21:25 UTC on 9 Dec is 07:25 on 10 Dec.
    expect(screen.getByTestId('job-subtitle')).toHaveTextContent(
      'Cold (verified) · into Kanga cold – Dec · started Tue 8 Dec, 21:40 by adrian · finished Thu 10 Dec, 07:25 (1 d 9 h)'
    )
    expect(screen.getByTestId('summary-heading')).toHaveTextContent('2,250 of 3,000 added to Kanga cold – Dec')
    expect(screen.getByTestId('summary-percent')).toHaveTextContent('75%')
    expect(stat('staged')).toHaveTextContent('3,000')
    expect(stat('passed')).toHaveTextContent('2,120')
    expect(stat('passed')).toHaveTextContent('1,830 safe · 290 risky')
    expect(stat('skipped')).toHaveTextContent('130')
    expect(stat('skipped')).toHaveTextContent('Passed without a probe')
    expect(stat('rejected')).toHaveTextContent('750')
    expect(stat('rejected')).toHaveTextContent('Not added to any list')
    expect(stat('unknown')).toHaveTextContent('32')
    expect(stat('unknown')).toHaveTextContent('Counted in rejected')
    expect(screen.getByTestId('rejects-by-reason')).toHaveTextContent('750 of 3,000 rejected')
    expect(screen.getByTestId('rejects-by-reason')).not.toHaveTextContent('so far')
  })

  it('has no controls, no live feed, no estimate and no settings, and reads no feed', async () => {
    renderPage(withJob(finishedJob()))

    await screen.findByTestId('job-page')
    for (const id of ['pause-import', 'resume-import', 'cancel-import', 'live-feed', 'job-estimate', 'job-settings']) {
      expect(screen.queryByTestId(id)).not.toBeInTheDocument()
    }
    expect(calls.getFeed).not.toHaveBeenCalled()
  })

  it('downloads the report, the one place the addresses are, from the server', async () => {
    const user = userEvent.setup()
    const blob = new Blob(['email,outcome\n'])
    calls.downloadReport.mockResolvedValue({ blob, filename: 'email-validation-cold-batch-3.csv' })
    renderPage(withJob(finishedJob()))

    const panel = await screen.findByTestId('downloads')
    expect(panel).toHaveTextContent('Full report (CSV)')
    expect(panel).toHaveTextContent('3,000 lines.')
    expect(panel).toHaveTextContent('No addresses are shown on this page.')
    await user.click(screen.getByRole('button', { name: 'Download full report' }))
    await waitFor(() => expect(calls.downloadBlob).toHaveBeenCalledWith(blob, 'email-validation-cold-batch-3.csv'))
    expect(calls.downloadReport).toHaveBeenCalledWith('ws1', 'job-finished', {})
  })

  it('offers the rejected rows alone to fix, from the server\'s only=rejected, when something was rejected', async () => {
    const user = userEvent.setup()
    const blob = new Blob(['email,outcome\n'])
    calls.downloadReport.mockResolvedValue({ blob, filename: 'email-validation-cold-batch-3-rejected.csv' })
    renderPage(withJob(finishedJob()))

    const card = await screen.findByTestId('download-card-rejected')
    expect(card).toHaveTextContent('Rejected file to fix (CSV)')
    expect(card).toHaveTextContent('The 750 rejected addresses, with their reasons and, for typos such as gmial.com, the suggested fixes. Correct them and import the file again.')
    await user.click(screen.getByTestId('download-rejected'))
    await waitFor(() => expect(calls.downloadReport).toHaveBeenCalledWith('ws1', 'job-finished', { only: 'rejected' }))
    expect(calls.downloadBlob).toHaveBeenCalledWith(blob, 'email-validation-cold-batch-3-rejected.csv')
    // The full report is its own card and its own call.
    expect(calls.downloadReport).toHaveBeenCalledTimes(1)
  })

  it('has no rejected file when nothing was rejected, and says the one rejected address in the singular', async () => {
    const view = renderPage(withJob(finishedJob({ counts: counts({ total: 10, checked: 10, passed: 10, passed_safe: 10, inserted: 10 }), rejects: {} })))
    await screen.findByTestId('download-card-report')
    expect(screen.queryByTestId('download-card-rejected')).not.toBeInTheDocument()
    expect(screen.queryByTestId('download-rejected')).not.toBeInTheDocument()
    view.unmount()

    calls.getJob.mockReset()
    renderPage(withJob(finishedJob({ counts: counts({ total: 10, checked: 10, passed: 9, passed_safe: 9, rejected: 1, inserted: 9 }), rejects: { invalid: 1 } })))
    expect(await screen.findByTestId('download-card-rejected')).toHaveTextContent('The 1 rejected address, with its reason and, for a typo such as gmial.com, the suggested fix. Correct it and import the file again.')
  })

  it('offers the rejected file for a cancelled import too', async () => {
    renderPage(withJob(cancelledJob()))

    expect(await screen.findByTestId('download-card-rejected')).toHaveTextContent('The 90 rejected addresses')
  })

  it('says when the report could not be downloaded', async () => {
    const user = userEvent.setup()
    calls.downloadReport.mockRejectedValue(new Error('Job not found'))
    renderPage(withJob(finishedJob()))

    await user.click(await screen.findByRole('button', { name: 'Download full report' }))
    await waitFor(() => expect(message.error).toHaveBeenCalledWith('Job not found'))
  })

  it('opens the list on the contacts page', async () => {
    renderPage(withJob(finishedJob()))

    const link = await screen.findByTestId('open-list')
    expect(link).toHaveTextContent('Open list')
    expect(link).toHaveAttribute('href', '/console/workspace/ws1/contacts?list_id=list-cold')
  })

  it('names every list and has one link per list when the import went into several', async () => {
    renderPage(withJob(finishedJob({ list_ids: ['list-cold', 'list-players'] })))

    const links = await screen.findAllByTestId('open-list')
    expect(links.map((item) => item.textContent)).toEqual(['Open Kanga cold – Dec', 'Open Kanga players'])
    expect(links[1]).toHaveAttribute('href', '/console/workspace/ws1/contacts?list_id=list-players')
    expect(screen.getByTestId('summary-heading')).toHaveTextContent('added to Kanga cold – Dec and Kanga players')
  })

  it('shows not checked apart from passed, with why, when contacts were added without a mailbox check', async () => {
    renderPage(withJob(finishedJob({ counts: { ...finishedJob().counts, not_checked: 120, inserted: 2370 } })))

    expect(await screen.findByTestId('stat-not-checked')).toHaveTextContent('120')
    expect(screen.getByTestId('stat-not-checked')).toHaveTextContent('Added without a mailbox check')
    expect(screen.getByTestId('not-checked-note')).toBeInTheDocument()
    // Passed stays what the probe passed; the added number carries the not checked.
    expect(stat('passed')).toHaveTextContent('2,120')
    expect(screen.getByTestId('summary-heading')).toHaveTextContent('2,370 of 3,000 added to Kanga cold – Dec')
  })

  it('says in its note that a check adds nobody to a list, and a real import that it adds them', async () => {
    const view = renderPage(withJob(finishedJob({ kind: 'check', counts: { ...finishedJob().counts, not_checked: 5 } })))
    const note = await screen.findByTestId('not-checked-note')
    expect(note).toHaveTextContent("Not checked: 5 people were not checked. Their provider can't be checked, its checks were off, or it gave no answer twice. They don't count as passed.")
    expect(note).not.toHaveTextContent(/added/i)
    view.unmount()

    calls.getJob.mockReset()
    renderPage(withJob(finishedJob({ counts: { ...finishedJob().counts, not_checked: 5, inserted: 2255 } })))
    expect(await screen.findByTestId('not-checked-note')).toHaveTextContent('Not checked: 5 people were added without a check.')
  })

  it('never shows more than 100 percent of an import added', async () => {
    renderPage(withJob(finishedJob({ counts: counts({ total: 10, checked: 10, passed: 12, passed_safe: 12, inserted: 12 }), rejects: {} })))

    expect(await screen.findByTestId('summary-percent')).toHaveTextContent('100%')
    expect(screen.queryByText('120%')).not.toBeInTheDocument()
    expect(screen.getByTestId('progress-bar')).toHaveAttribute('aria-valuenow', '100')
  })

  it('has no not checked number when there is none', async () => {
    renderPage(withJob(finishedJob()))

    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('stat-not-checked')).not.toBeInTheDocument()
  })

  it('shows no Unknown after one retry when nothing was rejected that way', async () => {
    renderPage(withJob(finishedJob({ rejects: { invalid: 750 } })))

    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('stat-unknown')).not.toBeInTheDocument()
  })

  it('says nothing was rejected when nothing was', async () => {
    renderPage(
      withJob(finishedJob({ counts: counts({ total: 10, checked: 10, passed: 10, passed_safe: 10, inserted: 10 }), rejects: {} }))
    )

    expect(await screen.findByTestId('rejects-empty')).toHaveTextContent('Nothing has been rejected.')
  })

  it('draws the bar the way the design does: passed, skipped, rejected', async () => {
    renderPage(withJob(finishedJob()))

    const bar = await screen.findByTestId('progress-bar')
    expect(Array.from(bar.children).map((child) => child.getAttribute('data-segment'))).toEqual(['passed', 'skipped', 'rejected'])
    expect(bar).toHaveAttribute('aria-valuenow', '75')
  })
})

describe('a cancelled import', () => {
  it('says what it kept and what it never checked', async () => {
    renderPage(withJob(cancelledJob()))

    expect(await screen.findByTestId('job-state')).toHaveTextContent('Cancelled')
    // 10:52 UTC on 1 Dec is 20:52 in Brisbane.
    expect(screen.getByTestId('job-subtitle')).toHaveTextContent('cancelled Tue 1 Dec, 20:52 (2 h 30 m)')
    expect(screen.getByTestId('summary-heading')).toHaveTextContent('500 of 800 added before it was cancelled')
    expect(stat('cancelled')).toHaveTextContent('310')
    expect(stat('cancelled')).toHaveTextContent('Dropped when the import was cancelled')
    expect(screen.queryByTestId('cancel-import')).not.toBeInTheDocument()
    expect(screen.getByTestId('download-report')).toBeInTheDocument()
    expect(calls.getFeed).not.toHaveBeenCalled()
  })
})

describe('when the page cannot show the import', () => {
  it('says the import does not exist, with a way back, on a 404', async () => {
    renderPage(new ApiError('Job not found', 404))

    const problem = await screen.findByTestId('job-problem-notFound')
    expect(problem).toHaveTextContent('This import does not exist')
    expect(within(problem).getByTestId('back-to-imports')).toHaveAttribute('href', '/console/workspace/ws1/contacts/import')
    expect(screen.queryByTestId('job-page')).not.toBeInTheDocument()
    expect(calls.getFeed).not.toHaveBeenCalled()
  })

  it("says the person cannot see it, with the server's reason, on a 403", async () => {
    renderPage(new ApiError('Insufficient permissions: read access to contacts required', 403))

    const problem = await screen.findByTestId('job-problem-forbidden')
    expect(problem).toHaveTextContent('You cannot see this import')
    expect(problem).toHaveTextContent('Insufficient permissions: read access to contacts required')
    expect(problem).toHaveTextContent('Ask a workspace owner for read access to contacts.')
  })

  it('says the import could not be loaded and tries again on request', async () => {
    const user = userEvent.setup()
    renderPage(new Error('Failed to fetch'))

    const problem = await screen.findByTestId('job-problem-failed')
    expect(problem).toHaveTextContent('The import could not be loaded')
    expect(problem).toHaveTextContent('Failed to fetch')
    calls.getJob.mockResolvedValue(poll())
    await user.click(within(problem).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByTestId('job-title')).toHaveTextContent('cold-batch-dec.csv')
  })

  it('shows a skeleton while the first read is on its way', async () => {
    calls.getJob.mockReturnValue(new Promise(() => undefined))
    renderPage()

    expect(await screen.findByTestId('job-loading')).toHaveAttribute('aria-busy', 'true')
    expect(screen.getByTestId('back-to-imports')).toBeInTheDocument()
  })

  it('keeps the last numbers when a later read fails, says so, and tries again on request', async () => {
    const user = userEvent.setup()
    calls.act.mockResolvedValue({ success: true })
    renderPage(pausedPoll())

    await screen.findByTestId('resume-import')
    // The next read, after an action, fails.
    calls.getJob.mockRejectedValueOnce(new Error('Failed to fetch'))
    await user.click(screen.getByTestId('resume-import'))

    const notice = await screen.findByTestId('notice-read-failed')
    expect(notice).toHaveAttribute('role', 'alert')
    expect(notice).toHaveTextContent('The latest numbers could not be read')
    expect(notice).toHaveTextContent('Failed to fetch')
    // The moment of the last read that worked: 05:46:00 on 12 Dec in Brisbane.
    expect(notice).toHaveTextContent('Showing the numbers from 05:46:00.')
    expect(screen.getByTestId('summary-heading')).toHaveTextContent('1,846 of 5,000 done')

    calls.getJob.mockResolvedValue(poll())
    await user.click(within(notice).getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(screen.queryByTestId('notice-read-failed')).not.toBeInTheDocument())
  })
})
