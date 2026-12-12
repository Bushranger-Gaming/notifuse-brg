import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { POLL_MS, anyRunning, pollInterval, useImportJobs, useValidatorStatus } from './hooks'
import { job, status } from './fixtures'

const listJobs = vi.fn()
const getStatus = vi.fn()
// The service modules are replaced whole: the real ones pull the whole router in through the client.
vi.mock('../../services/api/emailValidation', () => ({
  listEmailValidationJobs: (...args: unknown[]) => listJobs(...args),
  getEmailValidationStatus: (...args: unknown[]) => getStatus(...args)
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

describe('pollInterval', () => {
  it('polls only while something runs and the tab is visible', () => {
    const running = [job({ state: 'running' })]
    const idle = [job({ state: 'finished' }), job({ id: 'j2', state: 'cancelled' }), job({ id: 'j3', state: 'paused' })]
    expect(pollInterval(running, true)).toBe(POLL_MS)
    expect(pollInterval(running, false)).toBe(false)
    expect(pollInterval(idle, true)).toBe(false)
    expect(pollInterval(undefined, true)).toBe(false)
    expect(POLL_MS).toBe(5000)
  })

  it('counts a running job with a waiting reason as running: it can start again by itself', () => {
    expect(anyRunning([job({ state: 'running', waiting_reason: 'daily_cap' })])).toBe(true)
  })
})

describe('useImportJobs', () => {
  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    listJobs.mockReset()
    setHidden(false)
  })
  afterEach(() => {
    vi.useRealTimers()
    setHidden(false)
  })

  it('reads the history once for all the imports, not once for each', async () => {
    listJobs.mockResolvedValue([job({ state: 'finished' }), job({ id: 'j2', state: 'finished' })])
    const { result } = renderHook(() => useImportJobs('ws1'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data).toHaveLength(2))

    expect(listJobs).toHaveBeenCalledTimes(1)
    expect(listJobs).toHaveBeenCalledWith('ws1', { kind: 'upload', limit: 50 })
  })

  it('reads again every five seconds while an import runs, and stops when none does', async () => {
    listJobs.mockResolvedValueOnce([job({ state: 'running' })])
    listJobs.mockResolvedValueOnce([job({ state: 'running' })])
    listJobs.mockResolvedValue([job({ state: 'finished' })])
    const { result } = renderHook(() => useImportJobs('ws1'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data?.[0].state).toBe('running'))
    expect(listJobs).toHaveBeenCalledTimes(1)

    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_MS)
    })
    expect(listJobs).toHaveBeenCalledTimes(2)

    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_MS)
    })
    expect(listJobs).toHaveBeenCalledTimes(3)
    await vi.waitFor(() => expect(result.current.data?.[0].state).toBe('finished'))

    // Nothing runs now: no more reads, however long it waits.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_MS * 6)
    })
    expect(listJobs).toHaveBeenCalledTimes(3)
  })

  it('does not read while the tab is hidden, and reads again when it is back', async () => {
    listJobs.mockResolvedValue([job({ state: 'running' })])
    const { result } = renderHook(() => useImportJobs('ws1'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data).toBeDefined())
    const afterFirst = listJobs.mock.calls.length

    act(() => setHidden(true))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_MS * 4)
    })
    expect(listJobs).toHaveBeenCalledTimes(afterFirst)

    act(() => setHidden(false))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_MS)
    })
    expect(listJobs.mock.calls.length).toBeGreaterThan(afterFirst)
  })
})

describe('useValidatorStatus', () => {
  it('reads the status once and never on a timer', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    getStatus.mockReset()
    getStatus.mockResolvedValue(status())
    const { result } = renderHook(() => useValidatorStatus('ws1'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data?.on).toBe(true))

    await act(async () => {
      await vi.advanceTimersByTimeAsync(POLL_MS * 6)
    })
    expect(getStatus).toHaveBeenCalledTimes(1)
    expect(getStatus).toHaveBeenCalledWith('ws1')
    vi.useRealTimers()
  })
})
