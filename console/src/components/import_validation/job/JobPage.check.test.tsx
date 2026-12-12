import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { screen } from '@testing-library/react'
import { finishedJob, runningJob } from './jobFixtures'
import { renderPage, resetKit, withJob } from './jobPageKit'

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

describe('a check opened on the page of an import', () => {
  it('says it is a check and links to the check view of the same job', async () => {
    renderPage(withJob(finishedJob({ id: 'check-7', kind: 'check', name: 'judge-leads-dec.csv', list_ids: [] })))

    const notice = await screen.findByTestId('notice-is-a-check')
    expect(notice).toHaveTextContent('This is a check, not an import')
    const link = screen.getByTestId('open-that-check')
    expect(link).toHaveTextContent('Open that check')
    // The check view of this workspace, opened on the check by its id.
    expect(link).toHaveAttribute('href', '/console/workspace/ws1/contacts/import/check?job=check-7')
  })

  it('says it also for a check that is still running', async () => {
    renderPage(withJob(runningJob({ id: 'check-8', kind: 'check', name: 'cold-list.csv', list_ids: [] })))

    expect(await screen.findByTestId('notice-is-a-check')).toBeInTheDocument()
    expect(screen.getByTestId('open-that-check')).toHaveAttribute('href', '/console/workspace/ws1/contacts/import/check?job=check-8')
  })

  it('has no such notice on the page of an import', async () => {
    renderPage(withJob(finishedJob()))

    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('notice-is-a-check')).not.toBeInTheDocument()
    expect(screen.queryByTestId('open-that-check')).not.toBeInTheDocument()
  })
})
