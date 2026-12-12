import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ApiError } from '../services/api/errors'
import { workspaceService } from '../services/api/workspace'
import { useIntegrationHealth } from './useIntegrationHealth'

vi.mock('../services/api/workspace', () => ({ workspaceService: { integrationHealth: vi.fn() } }))

const ANSWER = {
  since: '2026-12-12T04:00:00Z',
  integrations: {
    one: {
      last_sent_at: null,
      errors_last_hour: null,
      recipient_errors_last_hour: null,
      last_error: null,
      last_error_class: null,
      last_error_at: null,
      waiting: 0
    }
  }
}

const read = () => {
  const client = new QueryClient()
  return renderHook(() => useIntegrationHealth('ws1')('one').state, {
    wrapper: ({ children }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>
  })
}
const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))

beforeEach(() => {
  vi.useFakeTimers()
  vi.mocked(workspaceService.integrationHealth).mockReset()
})
afterEach(() => vi.useRealTimers())

describe('useIntegrationHealth', () => {
  it('reads again after a failure that passes, such as a restart of the server', async () => {
    vi.mocked(workspaceService.integrationHealth)
      .mockRejectedValueOnce(new ApiError('Bad gateway', 502))
      .mockResolvedValue(ANSWER)
    const { result } = read()
    await pass(10)
    expect(result.current).toBe('failed')

    await pass(61000)
    expect(result.current).toBe('read')
  })

  it('asks a server without the route once', async () => {
    vi.mocked(workspaceService.integrationHealth).mockRejectedValue(new ApiError('Not found', 404))
    const { result } = read()
    await pass(10)
    expect(result.current).toBe('unsupported')

    await pass(200000)
    expect(workspaceService.integrationHealth).toHaveBeenCalledTimes(1)
  })
})
