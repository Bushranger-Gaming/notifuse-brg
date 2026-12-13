import { useQuery } from '@tanstack/react-query'
import { workspaceService } from '../services/api/workspace'
import type { SendingRules } from '../services/api/types'

/**
 * What the server answers for a workspace that never saved its sending rules. It is here for the
 * moments there is no answer to read, a page still loading or the request failing, so a screen
 * never has to guess; the server's own copy, sent with every read, is what "Reset to defaults"
 * uses. A test pins this to the server's document.
 */
export const DEFAULT_SENDING_RULES: SendingRules = {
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

export const sendingRulesQueryKey = (workspaceId: string | undefined) =>
  ['sending-rules', workspaceId] as const

/** The sending rules in force for a workspace, and the defaults the server would reset them to. */
export function useSendingRules(workspaceId: string | undefined) {
  return useQuery({
    queryKey: sendingRulesQueryKey(workspaceId),
    queryFn: () => workspaceService.getSendingRules(workspaceId ?? ''),
    enabled: Boolean(workspaceId),
    staleTime: 60000,
    refetchOnWindowFocus: false,
    // No retries: a member who may see the Deliverability page and may not read the workspace is
    // answered 403 every time, and retrying would send three more refusals per page load. Callers
    // that need the rules have their own fallback, and the Settings page offers "Try again".
    retry: false
  })
}
