import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ApiError } from '../../../services/api/errors'
import { cancelledJob, finishedJob, poll } from './jobFixtures'
import { calls, pausedPoll, renderPage, resetKit, withJob } from './jobPageKit'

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
})
afterEach(() => {
  vi.useRealTimers()
})

describe('a paused import', () => {
  it('says it is paused, offers Resume and Cancel, keeps the feed and shows no estimate', async () => {
    renderPage(pausedPoll())

    expect(await screen.findByTestId('notice-paused')).toHaveTextContent('Nothing is checked until you resume.')
    expect(screen.getByTestId('job-state')).toHaveTextContent('Paused')
    expect(screen.getByTestId('resume-import')).toBeInTheDocument()
    expect(screen.queryByTestId('pause-import')).not.toBeInTheDocument()
    expect(screen.getByTestId('cancel-import')).toBeInTheDocument()
    expect(await screen.findByTestId('feed-table')).toBeInTheDocument()
    expect(screen.queryByText(/Expected to finish/)).not.toBeInTheDocument()
  })

  it('resumes it', async () => {
    const user = userEvent.setup()
    calls.act.mockResolvedValue({ success: true })
    renderPage(pausedPoll())

    await screen.findByTestId('resume-import')
    calls.getJob.mockResolvedValue(poll())
    await user.click(screen.getByTestId('resume-import'))
    expect(calls.act).toHaveBeenCalledWith('resume', 'ws1', 'job-1')
    expect(await screen.findByTestId('pause-import')).toBeInTheDocument()
    expect(screen.getByTestId('job-state')).toHaveTextContent('Running')
  })

  it('words the safe answer of the cancel question as keeping it paused', async () => {
    const user = userEvent.setup()
    renderPage(pausedPoll())

    await user.click(await screen.findByTestId('cancel-import'))
    expect(screen.getByTestId('keep-running')).toHaveTextContent('Keep it paused')
  })
})

describe('Pause and Cancel', () => {
  it('pauses a running import and then shows it as paused', async () => {
    const user = userEvent.setup()
    calls.act.mockResolvedValue({ success: true })
    renderPage(poll())

    await screen.findByTestId('pause-import')
    calls.getJob.mockResolvedValue(pausedPoll())
    await user.click(screen.getByTestId('pause-import'))
    expect(calls.act).toHaveBeenCalledWith('pause', 'ws1', 'job-1')
    expect(await screen.findByTestId('notice-paused')).toBeInTheDocument()
    expect(screen.getByTestId('resume-import')).toBeInTheDocument()
  })

  it('asks before it cancels, and says what stays and what is never checked', async () => {
    const user = userEvent.setup()
    renderPage(poll())

    expect(screen.queryByTestId('cancel-confirm')).not.toBeInTheDocument()
    await user.click(await screen.findByTestId('cancel-import'))

    const dialog = screen.getByRole('alertdialog')
    expect(dialog).toHaveAccessibleName('Cancel this import?')
    expect(dialog).toHaveTextContent('Everyone already added to Kanga cold – Dec (1,454) stays there.')
    expect(dialog).toHaveTextContent('Addresses not checked yet (3,154) are never checked.')
    expect(dialog).toHaveTextContent('The report stays available.')
    expect(calls.act).not.toHaveBeenCalled()
    // The safe answer has focus.
    expect(screen.getByTestId('keep-running')).toHaveFocus()
    expect(screen.getByTestId('cancel-import')).toHaveAttribute('aria-expanded', 'true')
  })

  it('leaves the import alone on Keep running, and puts focus back on Cancel import', async () => {
    const user = userEvent.setup()
    renderPage(poll())

    await user.click(await screen.findByTestId('cancel-import'))
    await user.click(screen.getByTestId('keep-running'))
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(calls.act).not.toHaveBeenCalled()
    expect(screen.getByTestId('cancel-import')).toHaveFocus()
  })

  it('closes on Escape and puts focus back', async () => {
    const user = userEvent.setup()
    renderPage(poll())

    await user.click(await screen.findByTestId('cancel-import'))
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(screen.getByTestId('cancel-import')).toHaveFocus()
  })

  it('cancels on confirm, then shows the cancelled import with focus on its title', async () => {
    const user = userEvent.setup()
    calls.act.mockResolvedValue({ success: true })
    renderPage(poll())

    await user.click(await screen.findByTestId('cancel-import'))
    calls.getJob.mockResolvedValue(withJob(cancelledJob({ name: 'cold-batch-dec.csv' })))
    await user.click(screen.getByTestId('confirm-cancel'))

    expect(calls.act).toHaveBeenCalledWith('cancel', 'ws1', 'job-1')
    await waitFor(() => expect(screen.getByTestId('job-state')).toHaveTextContent('Cancelled'))
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(screen.queryByTestId('cancel-import')).not.toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('job-title')).toHaveFocus())
  })

  it('says so when the server refuses because the state is not the one shown, and shows where it stands', async () => {
    const user = userEvent.setup()
    calls.act.mockRejectedValue(new ApiError('The job is not in a state this applies to', 409))
    renderPage(poll())

    await screen.findByTestId('pause-import')
    calls.getJob.mockResolvedValue(withJob(finishedJob({ name: 'cold-batch-dec.csv' })))
    await user.click(screen.getByTestId('pause-import'))

    const error = await screen.findByTestId('action-error')
    expect(error).toHaveAttribute('role', 'alert')
    expect(error).toHaveTextContent('The import could not be changed')
    expect(error).toHaveTextContent('The page now shows where it stands.')
    await waitFor(() => expect(screen.getByTestId('job-state')).toHaveTextContent('Finished'))
  })

  it("shows the server's own message when it refuses for another reason", async () => {
    const user = userEvent.setup()
    calls.act.mockRejectedValue(new ApiError('Insufficient permissions: write access to contacts required', 403))
    renderPage(poll())

    await user.click(await screen.findByTestId('pause-import'))
    expect(await screen.findByTestId('action-error')).toHaveTextContent('Insufficient permissions: write access to contacts required')
  })
})
