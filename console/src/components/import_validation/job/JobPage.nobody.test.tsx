import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { screen } from '@testing-library/react'
import { message } from 'antd'
import { counts } from '../fixtures'
import { cancelledJob, finishedJob } from './jobFixtures'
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
  vi.mocked(message.error).mockClear()
})
afterEach(() => {
  vi.useRealTimers()
})


const nobody = (overrides = {}, counted = {}) =>
  finishedJob({
    counts: counts({ total: 259, checked: 259, rejected: 1, inserted: 0, already_in_crm: 252, suppressed: 6, ...counted }),
    rejects: { invalid: 1 },
    existing_contacts: 'skip',
    ...overrides
  })

describe('a finished import that added nobody', () => {
  it('says why on top, from the job\'s own counts, the biggest reason first, and what to do next', async () => {
    renderPage(withJob(nobody()))

    const notice = await screen.findByTestId('notice-nobody-added')
    expect(notice).toHaveTextContent('Nobody was added.')
    expect(notice).toHaveTextContent(
      '252 people were already in the CRM and were skipped, 6 must not be mailed, 1 address was rejected. To check them and add them to the list, import the file again and choose Update them.'
    )
    // On top: before the summary.
    const summary = screen.getByTestId('summary-heading')
    expect(notice.compareDocumentPosition(summary) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('puts the biggest reason first, whichever it is', async () => {
    renderPage(withJob(nobody({}, { already_in_crm: 2, suppressed: 6, rejected: 200 })))
    expect(await screen.findByTestId('notice-nobody-added')).toHaveTextContent(
      '200 addresses were rejected, 6 must not be mailed, 2 people were already in the CRM and were skipped. To check them'
    )
  })

  it('says the singular for one, and leaves out a reason that has nobody', async () => {
    renderPage(withJob(nobody({}, { already_in_crm: 1, suppressed: 1, rejected: 0 })))
    const notice = await screen.findByTestId('notice-nobody-added')
    expect(notice).toHaveTextContent('1 person was already in the CRM and was skipped, 1 must not be mailed. To check them')
    expect(notice).not.toHaveTextContent('rejected')
  })

  it('leaves out the next step when nobody was skipped for being in the CRM', async () => {
    renderPage(withJob(nobody({}, { already_in_crm: 0, suppressed: 0, rejected: 259 })))
    const notice = await screen.findByTestId('notice-nobody-added')
    expect(notice).toHaveTextContent('259 addresses were rejected.')
    expect(notice).not.toHaveTextContent('import the file again')
  })

  it('leaves out the next step when the import already updated the people in the CRM', async () => {
    renderPage(withJob(nobody({ existing_contacts: 'update' })))
    expect(await screen.findByTestId('notice-nobody-added')).not.toHaveTextContent('import the file again')
  })

  it('says it for an import into no list, without the words about the list', async () => {
    renderPage(withJob(nobody({ list_ids: [] })))
    const notice = await screen.findByTestId('notice-nobody-added')
    expect(notice).toHaveTextContent('252 people were already in the CRM and were skipped, 6 must not be mailed, 1 address was rejected. To check them, import the file again and choose Update them.')
    expect(notice).not.toHaveTextContent('to the list')
  })

  it('says "the lists" for several', async () => {
    renderPage(withJob(nobody({ list_ids: ['list-cold', 'list-players'] })))
    expect(await screen.findByTestId('notice-nobody-added')).toHaveTextContent('To check them and add them to the lists, import the file again')
  })

  it('is not there when somebody was added, for a check, or for a cancelled import', async () => {
    const { unmount } = renderPage(withJob(finishedJob()))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('notice-nobody-added')).not.toBeInTheDocument()
    unmount()

    resetKit()
    const check = renderPage(withJob(nobody({ kind: 'check' })))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('notice-nobody-added')).not.toBeInTheDocument()
    check.unmount()

    resetKit()
    renderPage(withJob(cancelledJob({ counts: counts({ total: 259, cancelled: 259, already_in_crm: 0 }) })))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('notice-nobody-added')).not.toBeInTheDocument()
  })
})
