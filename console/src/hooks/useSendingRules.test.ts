import { describe, it, expect } from 'vitest'
import { DEFAULT_SENDING_RULES, sendingRulesQueryKey } from './useSendingRules'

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
  soft_bounce_rule: { enabled: true, count: 3, window_days: 30 },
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
  }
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
