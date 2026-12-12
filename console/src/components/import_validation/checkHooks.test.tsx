import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { POLL_MS } from './hooks'
import { ROWS_PAGE, useCheckJob, useCheckJobs, useCheckRows, useValidationTotals } from './checkHooks'
import { checkJob, jobPoll, row, runningCheck, totals } from './checkFixtures'

const getJob = vi.fn()
const listJobs = vi.fn()
const listRows = vi.fn()
const getTotals = vi.fn()
// The service module is replaced whole: the real one pulls the whole router in through the client.
vi.mock('../../services/api/emailValidation', () => ({
  listEmailValidationJobs: (...args: unknown[]) => listJobs(...args),
  getEmailValidationStatus: vi.fn()
}))
vi.mock('../../services/api/emailValidationChecks', () => ({
  getEmailValidationJob: (...args: unknown[]) => getJob(...args),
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
  getJob.mockReset()
  listJobs.mockReset()
  listRows.mockReset()
  getTotals.mockReset()
  setHidden(false)
})
afterEach(() => {
  vi.useRealTimers()
  setHidden(false)
})

describe('useCheckJob', () => {
  it('reads the one small status of the check, with only its two ids', async () => {
    getJob.mockResolvedValue(jobPoll())
    const { result } = renderHook(() => useCheckJob('ws1', 'check-1'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data?.job.id).toBe('check-1'))

    expect(getJob).toHaveBeenCalledTimes(1)
    expect(getJob).toHaveBeenCalledWith('ws1', 'check-1')
  })

  it('reads again every five seconds while the check runs, and stops once it has ended', async () => {
    getJob.mockResolvedValueOnce(jobPoll({}, runningCheck()))
    getJob.mockResolvedValueOnce(jobPoll({}, runningCheck()))
    getJob.mockResolvedValue(jobPoll({ state: 'finished' }, runningCheck()))
    const { result } = renderHook(() => useCheckJob('ws1', 'check-run'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data?.job.state).toBe('running'))
    expect(getJob).toHaveBeenCalledTimes(1)

    await advance(POLL_MS)
    expect(getJob).toHaveBeenCalledTimes(2)
    await advance(POLL_MS)
    expect(getJob).toHaveBeenCalledTimes(3)
    await vi.waitFor(() => expect(result.current.data?.job.state).toBe('finished'))

    await advance(POLL_MS * 6)
    expect(getJob).toHaveBeenCalledTimes(3)
  })

  it('counts a running check that is waiting as running: it can go on by itself', async () => {
    getJob.mockResolvedValue(jobPoll({ waiting_reason: 'daily_cap' }, runningCheck()))
    const { result } = renderHook(() => useCheckJob('ws1', 'check-run'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data).toBeDefined())
    const first = getJob.mock.calls.length

    await advance(POLL_MS)
    expect(getJob.mock.calls.length).toBeGreaterThan(first)
  })

  it('does not read a check that is paused, cancelled or finished on a timer', async () => {
    for (const state of ['paused', 'cancelled', 'finished'] as const) {
      getJob.mockReset()
      getJob.mockResolvedValue(jobPoll({ state }, runningCheck()))
      const { result, unmount } = renderHook(() => useCheckJob('ws1', 'check-run'), { wrapper: wrapper() })
      await vi.waitFor(() => expect(result.current.data?.job.state).toBe(state))
      await advance(POLL_MS * 4)
      expect(getJob).toHaveBeenCalledTimes(1)
      unmount()
    }
  })

  it('does not read while the tab is hidden, and reads again when it is back', async () => {
    getJob.mockResolvedValue(jobPoll({}, runningCheck()))
    const { result } = renderHook(() => useCheckJob('ws1', 'check-run'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data).toBeDefined())
    const afterFirst = getJob.mock.calls.length

    act(() => setHidden(true))
    await advance(POLL_MS * 4)
    expect(getJob).toHaveBeenCalledTimes(afterFirst)

    act(() => setHidden(false))
    await advance(POLL_MS)
    expect(getJob.mock.calls.length).toBeGreaterThan(afterFirst)
  })

  it('hands a failure to the caller, with the status the server gave', async () => {
    getJob.mockRejectedValue(Object.assign(new Error('Job not found'), { status: 404 }))
    const { result } = renderHook(() => useCheckJob('ws1', 'missing'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.isError).toBe(true))

    expect((result.current.error as { status?: number }).status).toBe(404)
    expect(getJob).toHaveBeenCalledTimes(1)
  })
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
