import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ImportValidationLayout } from './ImportValidationLayout'
import { counts, job, status } from './fixtures'

const listJobs = vi.fn()

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ workspaceId: 'ws1' }),
  useLinkProps: ({ to, params }: { to: string; params: Record<string, string> }) => ({
    href: to.replace('$workspaceId', params.workspaceId),
    onClick: vi.fn()
  }),
  Outlet: () => <div data-testid="outlet" />,
  Link: ({ children, to, params, ...rest }: { children: React.ReactNode; to: string; params: Record<string, string> } & Record<string, unknown>) => (
    <a href={to.replace('$workspaceId', params.workspaceId).replace('$section', params.section ?? '')} data-testid={rest['data-testid'] as string}>
      {children}
    </a>
  )
}))
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' } }] })
}))
vi.mock('../../services/api/emailValidation', () => ({
  getEmailValidationStatus: async () => status(),
  listEmailValidationJobs: (...args: unknown[]) => listJobs(...args)
}))
vi.mock('../../services/api/list', () => ({ listsApi: { list: vi.fn() } }))

function renderLayout() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <ImportValidationLayout />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  listJobs.mockReset()
  listJobs.mockResolvedValue([
    job({ id: 'a', state: 'finished', counts: counts({ total: 3 }) }),
    job({ id: 'b', state: 'finished' })
  ])
})

describe('ImportValidationLayout', () => {
  it('has one header with the validator chip and the Import contacts button, over three tabs', async () => {
    renderLayout()

    expect(screen.getByRole('heading', { level: 1, name: 'Import and validation' })).toBeInTheDocument()
    expect(screen.getByText('Add contacts from a file. Cold imports check addresses before they go into a list, except at a provider whose checks are off.')).toBeInTheDocument()
    expect(await screen.findByTestId('validator-chip')).toBeInTheDocument()

    const nav = screen.getByRole('navigation', { name: 'Import and validation sections' })
    expect(nav).toHaveTextContent('Imports')
    expect(nav).toHaveTextContent('Check a list')
    expect(nav).toHaveTextContent('Validation status')
    expect(screen.getByTestId('outlet')).toBeInTheDocument()
  })

  it('leads Import contacts to the start page of an import', async () => {
    renderLayout()
    expect(screen.getByRole('link', { name: 'Import contacts' })).toHaveAttribute('href', '/console/workspace/ws1/contacts/import/new')
  })

  it('counts the imports on the first tab once they are loaded', async () => {
    renderLayout()
    expect(await screen.findByTestId('tab-imports')).toHaveTextContent('Imports')
    await vi.waitFor(() => expect(screen.getByTestId('tab-imports')).toHaveTextContent('2'))
  })

  it('points the tabs at their own addresses', () => {
    renderLayout()
    expect(screen.getByTestId('tab-imports')).toHaveAttribute('href', '/console/workspace/ws1/contacts/import')
    expect(screen.getByTestId('tab-check')).toHaveAttribute('href', '/console/workspace/ws1/contacts/import/check')
    expect(screen.getByTestId('tab-status')).toHaveAttribute('href', '/console/workspace/ws1/contacts/import/status')
  })
})
