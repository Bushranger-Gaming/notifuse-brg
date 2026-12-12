import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { POLL_MS } from '../hooks'
import { jobQueryKeys, useJobAction, useJobFeed, useJobStatus } from './jobHooks'
import type { EmailValidationJobStatus } from '../../../services/api/emailValidationJob'
import { feedRows, poll } from './jobFixtures'

const getJob = vi.fn()
const getFeed = vi.fn()
const act_ = vi.fn()
// The service modules are replaced whole: the real ones pull the whole router in through the client.
vi.mock('../../../services/api/emailValidationJob', () => ({
  getEmailValidationJob: (...args: unknown[]) => getJob(...args),
  getEmailValidationFeed: (...args: unknown[]) => getFeed(...args),
  actOnEmailValidationJob: (...args: unknown[]) => act_(...args)
}))
vi.mock('../../../services/api/emailValidation', () => ({
  listEmailValidationJobs: vi.fn(),
  getEmailValidationStatus: vi.fn()
}))
vi.mock('../../../services/api/list', () => ({ listsApi: { list: vi.fn() } }))

function wrapper() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>
}

function setHidden(hidden: boolean) {
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  document.dispatchEvent(new Event('visibilitychange'))
}

beforeEach(() => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  getJob.mockReset()
  getFeed.mockReset()
  act_.mockReset()
  setHidden(false)
})
afterEach(() => {
  vi.useRealTimers()
  setHidden(false)
})

const tick = (ms: number) =>
  act(async () => {
    await vi.advanceTimersByTimeAsync(ms)
  })

describe('useJobStatus', () => {
  it('reads the one job, with the workspace and the job id, and nothing else', async () => {
    getJob.mockResolvedValue(poll({ state: 'finished' }))
    const { result } = renderHook(() => useJobStatus('ws1', 'job-1'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data?.job.state).toBe('finished'))
    expect(getJob).toHaveBeenCalledWith('ws1', 'job-1')
    expect(getJob).toHaveBeenCalledTimes(1)
  })

  it('reads again every five seconds while the job runs, and stops for good when it finishes', async () => {
    getJob.mockResolvedValueOnce(poll({ state: 'running' }))
    getJob.mockResolvedValueOnce(poll({ state: 'running' }))
    getJob.mockResolvedValue(poll({ state: 'finished' }))
    const { result } = renderHook(() => useJobStatus('ws1', 'job-1'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data?.job.state).toBe('running'))
    expect(getJob).toHaveBeenCalledTimes(1)

    await tick(POLL_MS)
    expect(getJob).toHaveBeenCalledTimes(2)
    await tick(POLL_MS)
    expect(getJob).toHaveBeenCalledTimes(3)
    await vi.waitFor(() => expect(result.current.data?.job.state).toBe('finished'))

    await tick(POLL_MS * 8)
    expect(getJob).toHaveBeenCalledTimes(3)
  })

  it('does not read a paused job on a timer', async () => {
    getJob.mockResolvedValue(poll({ state: 'paused', waiting_reason: 'paused' }))
    const { result } = renderHook(() => useJobStatus('ws1', 'job-1'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data).toBeDefined())
    await tick(POLL_MS * 6)
    expect(getJob).toHaveBeenCalledTimes(1)
  })

  it('does not read while the tab is hidden, and reads again when it is back', async () => {
    getJob.mockResolvedValue(poll({ state: 'running' }))
    const { result } = renderHook(() => useJobStatus('ws1', 'job-1'), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data).toBeDefined())
    const afterFirst = getJob.mock.calls.length

    act(() => setHidden(true))
    await tick(POLL_MS * 4)
    expect(getJob).toHaveBeenCalledTimes(afterFirst)

    act(() => setHidden(false))
    await tick(POLL_MS)
    expect(getJob.mock.calls.length).toBeGreaterThan(afterFirst)
  })

  it('keeps the last numbers when a read fails, and goes on reading on the timer', async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const own = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>
    getJob.mockResolvedValueOnce(poll({ state: 'running' }))
    getJob.mockRejectedValueOnce(new Error('Failed to fetch'))
    getJob.mockResolvedValue(poll({ state: 'running' }, { probes_today: 7 }))
    renderHook(() => useJobStatus('ws1', 'job-1'), { wrapper: own })
    const key = jobQueryKeys.job('ws1', 'job-1')
    const read = () => client.getQueryData<EmailValidationJobStatus>(key)
    await vi.waitFor(() => expect(client.getQueryState(key)?.status).toBe('success'))

    // The tick after it reads again and fails; the numbers of the read before stay.
    await tick(POLL_MS)
    await vi.waitFor(() => expect(client.getQueryState(key)?.status).toBe('error'))
    expect(read()?.job.counts.total).toBe(5000)

    // And the next tick reads again: the page does not stay on the failure.
    await tick(POLL_MS)
    await vi.waitFor(() => expect(client.getQueryState(key)?.status).toBe('success'))
    expect(read()?.validator.probes_today).toBe(7)
  })
})

describe('useJobFeed', () => {
  it('reads the feed with the job while it runs, and not at all once the job ended', async () => {
    getFeed.mockResolvedValue(feedRows())
    const { result, rerender } = renderHook(({ state }) => useJobFeed('ws1', 'job-1', { state }), {
      wrapper: wrapper(),
      initialProps: { state: 'running' as const } as { state: 'running' | 'paused' | 'finished' | 'cancelled' }
    })
    await vi.waitFor(() => expect(result.current.data).toHaveLength(6))
    expect(getFeed).toHaveBeenCalledWith('ws1', 'job-1')
    expect(getFeed).toHaveBeenCalledTimes(1)

    await tick(POLL_MS)
    expect(getFeed).toHaveBeenCalledTimes(2)

    rerender({ state: 'finished' })
    await tick(POLL_MS * 6)
    expect(getFeed).toHaveBeenCalledTimes(2)
  })

  it('reads a paused job\'s feed once and not again; a hidden tab reads nothing', async () => {
    getFeed.mockResolvedValue(feedRows())
    const { result } = renderHook(() => useJobFeed('ws1', 'job-1', { state: 'paused' }), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.data).toHaveLength(6))
    await tick(POLL_MS * 6)
    expect(getFeed).toHaveBeenCalledTimes(1)

    const { result: running } = renderHook(() => useJobFeed('ws1', 'job-2', { state: 'running' }), { wrapper: wrapper() })
    await vi.waitFor(() => expect(running.current.data).toBeDefined())
    const before = getFeed.mock.calls.length
    act(() => setHidden(true))
    await tick(POLL_MS * 4)
    expect(getFeed).toHaveBeenCalledTimes(before)
  })

  it('does not read before the job is known', async () => {
    renderHook(() => useJobFeed('ws1', 'job-1', undefined), { wrapper: wrapper() })
    await tick(POLL_MS * 2)
    expect(getFeed).not.toHaveBeenCalled()
  })
})

describe('useJobAction', () => {
  it('sends the action for this job, then reads the job and the feed again', async () => {
    getJob.mockResolvedValue(poll({ state: 'paused', waiting_reason: 'paused' }))
    act_.mockResolvedValue({ success: true })
    const w = wrapper()
    const { result } = renderHook(
      () => ({ status: useJobStatus('ws1', 'job-1'), action: useJobAction('ws1', 'job-1') }),
      { wrapper: w }
    )
    await vi.waitFor(() => expect(result.current.status.data).toBeDefined())
    expect(getJob).toHaveBeenCalledTimes(1)

    await act(async () => {
      await result.current.action.mutateAsync('resume')
    })
    expect(act_).toHaveBeenCalledWith('resume', 'ws1', 'job-1')
    expect(getJob).toHaveBeenCalledTimes(2)
  })

  it('reads the job again even when the server refuses, since its state is not the one shown', async () => {
    getJob.mockResolvedValue(poll({ state: 'finished' }))
    act_.mockRejectedValue(new Error('conflict'))
    const { result } = renderHook(
      () => ({ status: useJobStatus('ws1', 'job-1'), action: useJobAction('ws1', 'job-1') }),
      { wrapper: wrapper() }
    )
    await vi.waitFor(() => expect(result.current.status.data).toBeDefined())
    await act(async () => {
      await result.current.action.mutateAsync('pause').catch(() => undefined)
    })
    expect(getJob).toHaveBeenCalledTimes(2)
  })
})
