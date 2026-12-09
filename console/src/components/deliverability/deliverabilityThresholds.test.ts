import { describe, it, expect } from 'vitest'
import { rateStatus } from './deliverabilityThresholds'
import { DEFAULT_SENDING_RULES } from '../../hooks/useSendingRules'
import type { DeliverabilityThresholds } from '../../services/api/types'

const defaults = DEFAULT_SENDING_RULES.deliverability_thresholds

describe('rateStatus', () => {
  it('flags a complaint rate at the amber number amber and at the red number red', () => {
    expect(rateStatus('complaint', 0.09, defaults)).toBe('ok')
    expect(rateStatus('complaint', 0.1, defaults)).toBe('amber')
    expect(rateStatus('complaint', 0.29, defaults)).toBe('amber')
    expect(rateStatus('complaint', 0.3, defaults)).toBe('red')
    expect(rateStatus('complaint', 5, defaults)).toBe('red')
  })

  it('flags a hard bounce rate on its own pair of numbers', () => {
    expect(rateStatus('hard_bounce', 1.9, defaults)).toBe('ok')
    expect(rateStatus('hard_bounce', 2, defaults)).toBe('amber')
    expect(rateStatus('hard_bounce', 4.9, defaults)).toBe('amber')
    expect(rateStatus('hard_bounce', 5, defaults)).toBe('red')
    // 0.5% would be amber as a complaint rate and is nothing as a bounce rate.
    expect(rateStatus('complaint', 0.5, defaults)).toBe('red')
    expect(rateStatus('hard_bounce', 0.5, defaults)).toBe('ok')
  })

  it('reads the thresholds it is given, not numbers of its own', () => {
    const stored: DeliverabilityThresholds = {
      complaint_amber_pct: 0.5,
      complaint_red_pct: 1,
      hard_bounce_amber_pct: 8,
      hard_bounce_red_pct: 10
    }
    expect(rateStatus('complaint', 0.2, stored)).toBe('ok')
    expect(rateStatus('complaint', 0.5, stored)).toBe('amber')
    expect(rateStatus('complaint', 1, stored)).toBe('red')
    expect(rateStatus('hard_bounce', 6, stored)).toBe('ok')
    expect(rateStatus('hard_bounce', 9, stored)).toBe('amber')
    expect(rateStatus('hard_bounce', 10, stored)).toBe('red')
  })

  it('flags nothing for a day that sent nothing', () => {
    expect(rateStatus('complaint', null, defaults)).toBe('ok')
    expect(rateStatus('hard_bounce', Number.NaN, defaults)).toBe('ok')
  })
})
