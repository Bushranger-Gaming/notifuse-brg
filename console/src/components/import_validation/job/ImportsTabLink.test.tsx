import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ImportsTab } from '../ImportsTab'
import { cancelledJob, finishedJob, runningJob } from './jobFixtures'

const listJobs = vi.fn()
let narrow = false

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ workspaceId: 'ws1' }),
  Link: ({ children, to, params, ...rest }: { children: React.ReactNode; to: string; params: Record<string, string> } & Record<string, unknown>) => (
    <a href={to.replace('$workspaceId', params.workspaceId).replace('$jobId', params.jobId)} data-testid={rest['data-testid'] as string}>
      {children}
    </a>
  )
}))
vi.mock('../../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' } }] })
}))
vi.mock('../../../hooks/useIsNarrow', () => ({ useIsNarrow: () => narrow }))
vi.mock('../../../services/api/emailValidation', () => ({
  listEmailValidationJobs: (...args: unknown[]) => listJobs(...args),
  downloadEmailValidationReport: vi.fn(),
  getEmailValidationStatus: vi.fn()
}))
vi.mock('../../../services/api/list', () => ({
  listsApi: { list: async () => ({ lists: [{ id: 'list-cold', name: 'Kanga cold – Dec' }] }) }
}))

function renderTab() {
  listJobs.mockResolvedValue([runningJob(), finishedJob(), cancelledJob()])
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
})

describe('the link from the history to the page of an import', () => {
  it('makes the file name of each row a link to that import', async () => {
    renderTab()

    const table = await screen.findByTestId('imports-table')
    const links = within(table).getAllByTestId('job-link')
    expect(links.map((link) => link.textContent)).toEqual(['cold-batch-dec.csv', 'cold-batch-3.csv', 'cold-batch-1.csv'])
    expect(links[0]).toHaveAttribute('href', '/console/workspace/ws1/contacts/import/jobs/job-1')
    expect(links[1]).toHaveAttribute('href', '/console/workspace/ws1/contacts/import/jobs/job-finished')
    expect(links[2]).toHaveAttribute('href', '/console/workspace/ws1/contacts/import/jobs/job-cancelled')
  })

  it('does the same on a narrow screen', async () => {
    narrow = true
    renderTab()

    const cards = await screen.findByTestId('imports-cards')
    const links = within(cards).getAllByTestId('job-link')
    expect(links).toHaveLength(3)
    expect(links[1]).toHaveAttribute('href', '/console/workspace/ws1/contacts/import/jobs/job-finished')
  })

  it('puts no address in a link', async () => {
    renderTab()

    const table = await screen.findByTestId('imports-table')
    for (const link of within(table).getAllByTestId('job-link')) {
      expect(link.getAttribute('href')).not.toContain('@')
      expect(link.textContent).not.toContain('@')
    }
  })
})
