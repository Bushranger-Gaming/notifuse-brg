import { createElement, type ReactNode } from 'react'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { DEFAULT_SENDING_RULES, sendingRulesQueryKey, useSendingRules } from './useSendingRules'
import { workspaceService } from '../services/api/workspace'

vi.mock('../services/api/workspace', () => ({
  workspaceService: { getSendingRules: vi.fn() }
}))

// The document the server answers for a workspace that never saved its rules
// (domain.DefaultSendingRules, pinned by defaultSendingRulesJSON in sending_rules_test.go). This
// copy is what the console falls back to while the rules load or when they cannot be read, so
// the two have to stay the same document.
const serverDefaults = {
  deliverability_thresholds: {
    complaint_amber_pct: 0.1,
    complaint_red_pct: 0.3,
    hard_bounce_amber_pct: 2,
    hard_bounce_red_pct: 5
  },
  bounce_alert: { enabled: true, rate_pct: 3, min_sent: 200 },
  soft_bounce_rule: { enabled: true, count: 5, window_days: 30 },
  signup_alert: { enabled: true },
  auto_slowdown: { enabled: true, trigger_421_pct: 3, factor: 0.25, duration_minutes: 60 },
  default_integration_throttle: {
    rate_limit_per_minute: 6,
    throttle: {
      enabled: true,
      per_destination: true,
      max_per_window: 50,
      window_seconds: 300,
      spread_randomly: true,
      group_limits: { gmail: 15, microsoft: 20, yahoo: 10, apple: 20, other: 50 }
    }
  },
  bounce_stop_scope: 'all',
  bounce_stop_skip_platforms: [],
  night_pause: { mode: 'hours', from: '01:00', to: '08:00', time_zone: 'Australia/Brisbane' }
}

describe('DEFAULT_SENDING_RULES', () => {
  it('is the document the server defaults to', () => {
    expect(DEFAULT_SENDING_RULES).toEqual(serverDefaults)
  })
})

describe('sendingRulesQueryKey', () => {
  it('is per workspace, so one workspace never reads the rules of another', () => {
    expect(sendingRulesQueryKey('ws1')).not.toEqual(sendingRulesQueryKey('ws2'))
  })
})

describe('useSendingRules', () => {
  beforeEach(() => {
    vi.mocked(workspaceService.getSendingRules).mockReset()
  })

  // The client keeps TanStack Query's own default of three retries, which is what the app runs on.
  const wrapper = ({ children }: { children: ReactNode }) =>
    createElement(
      QueryClientProvider,
      { client: new QueryClient({ defaultOptions: { queries: { retryDelay: 1 } } }) },
      children
    )

  it('asks once and gives up when the workspace refuses it (403), so a Deliverability page load costs one refusal', async () => {
    vi.mocked(workspaceService.getSendingRules).mockRejectedValue(
      Object.assign(new Error('Insufficient permissions'), { status: 403 })
    )

    const { result } = renderHook(() => useSendingRules('ws1'), { wrapper })

    await waitFor(() => expect(result.current.isError).toBe(true))
    // Give any retry, at the 1 ms delay above, the chance to show itself.
    await new Promise((resolve) => setTimeout(resolve, 100))
    expect(workspaceService.getSendingRules).toHaveBeenCalledTimes(1)
  })

  it('does not ask without a workspace', () => {
    renderHook(() => useSendingRules(undefined), { wrapper })
    expect(workspaceService.getSendingRules).not.toHaveBeenCalled()
  })
})
