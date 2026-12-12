import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { POLL_MS } from './hooks'
import { ROWS_PAGE, useCheckJobs, useCheckRows, useValidationTotals } from './checkHooks'
import { checkJob, row, runningCheck, totals } from './checkFixtures'

const listJobs = vi.fn()
const listRows = vi.fn()
const getTotals = vi.fn()
// The service module is replaced whole: the real one pulls the whole router in through the client.
vi.mock('../../services/api/emailValidation', () => ({
  listEmailValidationJobs: (...args: unknown[]) => listJobs(...args),
  getEmailValidationStatus: vi.fn()
}))
vi.mock('../../services/api/emailValidationChecks', () => ({
  listEmailValidationJobRows: (...args: unknown[]) => listRows(...args),
  getEmailValidationTotals: (...args: unknown[]) => getTotals(...args)
}))
vi.mock('../../services/api/list', () => ({ listsApi: { list: vi.fn() } }))
vi.mock('../../contexts/AuthContext', () => ({ useAuth: () => ({ workspaces: [] }) }))

function wrapper() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>
}

function setHidden(hidden: boolean) {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  document.dispatchEvent(new Event('visibilitychange'))
}

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms)
  })
}

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  listJobs.mockReset()
  listRows.mockReset()
  getTotals.mockReset()
  setHidden(false)
})
afterEach(() => {
  vi.useRealTimers()
  setHidden(false)
})

describe('useCheckJobs', () => {
  it('reads the earlier checks once, as a history of kind check', async () => {
    listJobs.mockResolvedValue([checkJob(), checkJob({ id: 'check-2' })])
    const { result } = renderHook(() => useCheckJobs('ws1'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data).toHaveLength(2))

    expect(listJobs).toHaveBeenCalledTimes(1)
    expect(listJobs).toHaveBeenCalledWith('ws1', { kind: 'check', limit: 50 })
    await advance(POLL_MS * 4)
    expect(listJobs).toHaveBeenCalledTimes(1)
  })

  it('reads again every five seconds while one of them runs', async () => {
    listJobs.mockResolvedValue([runningCheck(), checkJob()])
    const { result } = renderHook(() => useCheckJobs('ws1'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data).toHaveLength(2))
    const first = listJobs.mock.calls.length

    await advance(POLL_MS)
    expect(listJobs.mock.calls.length).toBeGreaterThan(first)
  })
})

describe('useCheckRows', () => {
  const page = (from: number, count: number) => ({
    rows: Array.from({ length: count }, (_, i) => row({ id: from + i, row: from + i, email: `qa+row${from + i}@example.test` })),
    next_after_id: from + count - 1
  })

  it('reads nothing until it is asked to', async () => {
    renderHook(() => useCheckRows('ws1', 'check-1', 'all', false), { wrapper: wrapper() })
    await advance(POLL_MS)

    expect(listRows).not.toHaveBeenCalled()
  })

  it('reads the first page, then the next from the id the last one ended on, while pages are full', async () => {
    listRows.mockResolvedValueOnce(page(1, ROWS_PAGE))
    listRows.mockResolvedValueOnce(page(ROWS_PAGE + 1, 20))
    const { result } = renderHook(() => useCheckRows('ws1', 'check-1', 'all', true), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data?.pages).toHaveLength(1))

    expect(listRows).toHaveBeenCalledWith('ws1', 'check-1', { afterId: 0, limit: ROWS_PAGE, states: [] })
    expect(result.current.hasNextPage).toBe(true)

    await act(async () => {
      await result.current.fetchNextPage()
    })
    expect(listRows).toHaveBeenLastCalledWith('ws1', 'check-1', { afterId: ROWS_PAGE, limit: ROWS_PAGE, states: [] })
    // A short page is the last one.
    await vi.waitFor(() => expect(result.current.hasNextPage).toBe(false))
    expect(result.current.data?.pages.flatMap((p) => p.rows)).toHaveLength(ROWS_PAGE + 20)
  })

  it('narrows the rows to the states of a group, and is never read on a timer', async () => {
    listRows.mockResolvedValue(page(1, 3))
    const { result } = renderHook(() => useCheckRows('ws1', 'check-1', 'rejected', true), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data).toBeDefined())

    expect(listRows).toHaveBeenCalledWith('ws1', 'check-1', { afterId: 0, limit: ROWS_PAGE, states: ['rejected'] })
    await advance(POLL_MS * 4)
    expect(listRows).toHaveBeenCalledTimes(1)
  })
})

describe('useValidationTotals', () => {
  it('reads the last 30 days once and never on a timer', async () => {
    getTotals.mockResolvedValue(totals())
    const { result } = renderHook(() => useValidationTotals('ws1'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data?.passed).toBe(3330))

    await advance(POLL_MS * 6)
    expect(getTotals).toHaveBeenCalledTimes(1)
    expect(getTotals).toHaveBeenCalledWith('ws1', 30)
  })
})
