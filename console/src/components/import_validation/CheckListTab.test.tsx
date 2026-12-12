import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { CheckListTab } from './CheckListTab'
import { status } from './fixtures'
import { checkJob, jobPoll } from './checkFixtures'

const navigate = vi.fn()
let search: { job?: string } = {}

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ workspaceId: 'ws1' }),
  useNavigate: () => navigate,
  useSearch: () => search,
  Link: ({ children }: { children: React.ReactNode }) => <a href="/link">{children}</a>
}))
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' } }] })
}))
vi.mock('../../hooks/useIsNarrow', () => ({ useIsNarrow: () => false }))
vi.mock('../../services/api/emailValidation', () => ({
  getEmailValidationStatus: async () => status(),
  listEmailValidationJobs: async () => [checkJob()],
  downloadEmailValidationReport: vi.fn()
}))
vi.mock('../../services/api/emailValidationJob', () => ({
  getEmailValidationJob: async () => jobPoll(),
  getEmailValidationFeed: vi.fn(),
  actOnEmailValidationJob: vi.fn()
}))
vi.mock('../../services/api/emailValidationChecks', () => ({
  checkEmailList: vi.fn(),
  listEmailValidationJobRows: async () => ({ rows: [], next_after_id: 0 }),
  getEmailValidationTotals: vi.fn()
}))
vi.mock('../../services/api/list', () => ({ listsApi: { list: vi.fn() } }))
vi.mock('../../services/api/auth', async () => (await import('./job/jobPageMocks')).authApiMock)
vi.mock('../../services/api/workspace', async () => (await import('./job/jobPageMocks')).workspaceApiMock)

function renderTab() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <CheckListTab />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  navigate.mockReset()
  search = {}
})

describe('CheckListTab', () => {
  it('is the start of a check with the earlier checks under it, when no check is chosen', async () => {
    renderTab()

    expect(await screen.findByTestId('new-check')).toBeInTheDocument()
    expect(await screen.findByTestId('earlier-checks')).toBeInTheDocument()
    expect(screen.queryByTestId('check-view')).not.toBeInTheDocument()
  })

  it("is that check's results, and no form, when the address holds a job", async () => {
    search = { job: 'check-1' }
    renderTab()

    expect(await screen.findByTestId('check-view')).toBeInTheDocument()
    expect(screen.queryByTestId('new-check')).not.toBeInTheDocument()
    expect(screen.queryByTestId('earlier-checks')).not.toBeInTheDocument()
  })
})
