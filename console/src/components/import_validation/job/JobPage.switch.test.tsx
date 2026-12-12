import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient } from '@tanstack/react-query'
import { ApiError } from '../../../services/api/errors'
import { poll } from './jobFixtures'
import { jobQueryKeys } from './jobHooks'
import { calls, env, renderPage, resetKit } from './jobPageKit'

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

// Browser Back or Forward from one import to another changes only the id in the address: the router keeps the
// page mounted. What the page holds for the first import must not be there for the second.
const OTHER = 'job-2'

/** What the server answers for each of the two imports. */
function answerBoth() {
  calls.getJob.mockImplementation(async (_workspace: string, id: string) =>
    id === OTHER ? poll({ id: OTHER, name: 'the-other-import.csv' }) : poll()
  )
}

/** A client that already holds the other import, as it does after the person has been on it before. */
function clientWithOther() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(jobQueryKeys.job('ws1', OTHER), poll({ id: OTHER, name: 'the-other-import.csv' }))
  client.setQueryData(jobQueryKeys.feed('ws1', OTHER), [])
  return client
}

describe('going from one import to another', () => {
  it('closes the open "Cancel this import?" question, so Cancel cannot be pressed for the other import', async () => {
    const user = userEvent.setup()
    calls.act.mockResolvedValue({ success: true })
    const view = renderPage(poll(), undefined, clientWithOther())
    answerBoth()

    await user.click(await screen.findByTestId('cancel-import'))
    expect(screen.getByRole('alertdialog')).toBeInTheDocument()

    env.jobId = OTHER
    act(() => view.again())

    await waitFor(() => expect(screen.getByTestId('job-title')).toHaveTextContent('the-other-import.csv'))
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    expect(screen.getByTestId('cancel-import')).toHaveAttribute('aria-expanded', 'false')
    expect(calls.act).not.toHaveBeenCalled()
  })

  it('shows no action error of the first import on the second', async () => {
    const user = userEvent.setup()
    calls.act.mockRejectedValue(new ApiError('The job is not in a state this applies to', 409))
    const view = renderPage(poll(), undefined, clientWithOther())
    answerBoth()

    await user.click(await screen.findByTestId('pause-import'))
    expect(await screen.findByTestId('action-error')).toBeInTheDocument()

    env.jobId = OTHER
    act(() => view.again())

    await waitFor(() => expect(screen.getByTestId('job-title')).toHaveTextContent('the-other-import.csv'))
    expect(screen.queryByTestId('action-error')).not.toBeInTheDocument()
  })

  it('acts on the import it shows: Cancel on the second import sends the second id', async () => {
    const user = userEvent.setup()
    calls.act.mockResolvedValue({ success: true })
    const view = renderPage(poll(), undefined, clientWithOther())
    answerBoth()

    await screen.findByTestId('job-title')
    env.jobId = OTHER
    act(() => view.again())
    await waitFor(() => expect(screen.getByTestId('job-title')).toHaveTextContent('the-other-import.csv'))

    await user.click(screen.getByTestId('pause-import'))
    await waitFor(() => expect(calls.act).toHaveBeenCalledWith('pause', 'ws1', OTHER))
  })
})
