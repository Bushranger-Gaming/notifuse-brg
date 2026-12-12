import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ValidatorStatusChip } from './ValidatorStatusChip'
import { status } from './fixtures'
import type { EmailValidationStatusBlock } from '../../services/api/emailValidation'

const getStatus = vi.fn()

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children, to, params, target, ...rest }: { children: React.ReactNode; to: string; params: Record<string, string>; target?: string } & Record<string, unknown>) => (
    <a href={to.replace('$workspaceId', params.workspaceId).replace('$section', params.section)} target={target} aria-label={rest['aria-label'] as string} data-testid={rest['data-testid'] as string}>
      {children}
    </a>
  )
}))
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' } }] })
}))
vi.mock('../../services/api/emailValidation', () => ({
  getEmailValidationStatus: (...args: unknown[]) => getStatus(...args),
  listEmailValidationJobs: vi.fn()
}))
vi.mock('../../services/api/list', () => ({ listsApi: { list: vi.fn() } }))

function renderChip() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <ValidatorStatusChip workspaceId="ws1" />
    </QueryClientProvider>
  )
}

async function chipText(block: EmailValidationStatusBlock | Error) {
  if (block instanceof Error) getStatus.mockRejectedValue(block)
  else getStatus.mockResolvedValue(block)
  renderChip()
  const chip = await screen.findByTestId('validator-chip')
  // The chip says "Checking the validator" until the status is in.
  await vi.waitFor(() => expect(chip.textContent).not.toContain('Checking the validator'))
  return chip
}

beforeEach(() => {
  getStatus.mockReset()
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-11T05:00:00Z'))
})
afterEach(() => vi.useRealTimers())

describe('ValidatorStatusChip', () => {
  it('says the validator is on and when its last test passed, on the workspace clock', async () => {
    // 04:02 UTC is 14:02 in Brisbane, the same day.
    const chip = await chipText(status())
    expect(chip).toHaveTextContent('Validator on · last test OK 14:02')
  })

  it('says the day too when the last test was on an earlier day', async () => {
    const chip = await chipText(status({ last_test: { at: '2026-12-09T04:02:00Z', ok: true } }))
    expect(chip).toHaveTextContent('Validator on · last test OK Wed 9 Dec, 14:02')
  })

  it('says a failed last test, and a validator that does not answer', async () => {
    const failed = await chipText(status({ reachable: undefined, last_test: { at: '2026-12-11T04:11:00Z', ok: false, error: 'Unreachable' } }))
    expect(failed).toHaveTextContent('Validator on · last test failed 14:11')
  })

  it('says a validator that does not answer', async () => {
    const chip = await chipText(status({ reachable: false, reachable_error: 'The endpoint timed out' }))
    expect(chip).toHaveTextContent('Validator not answering')
  })

  it('says a validator that is switched off, and one that is not set up', async () => {
    const off = await chipText(status({ on: false }))
    expect(off).toHaveTextContent('Validator off')
  })

  it('says a workspace with no integration has no validator set up', async () => {
    const chip = await chipText(status({ configured: false, on: false, reachable: undefined, last_test: undefined }))
    expect(chip).toHaveTextContent('Validator not set up')
  })

  it('says the status is unavailable when it cannot be read', async () => {
    const chip = await chipText(new Error('forbidden'))
    expect(chip).toHaveTextContent('Validator status unavailable')
  })

  it('leads to the Email validation settings in a new tab', async () => {
    const chip = await chipText(status())
    expect(chip).toHaveAttribute('href', '/console/workspace/ws1/settings/integrations')
    expect(chip).toHaveAttribute('target', '_blank')
    expect(chip.getAttribute('aria-label')).toContain('Open the Email validation settings in a new tab')
  })
})
