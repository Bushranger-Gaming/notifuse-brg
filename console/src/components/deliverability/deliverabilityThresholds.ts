import { DEFAULT_SENDING_RULES, useSendingRules } from '../../hooks/useSendingRules'
import type { DeliverabilityThresholds } from '../../services/api/types'

/** Which of the two rates a threshold pair belongs to. */
export type RateKind = 'complaint' | 'hard_bounce'

/** How a rate reads against its thresholds: nothing to flag, worth watching, or too high. */
export type RateStatus = 'ok' | 'amber' | 'red'

/**
 * Whether a day's rate, in percent of the emails sent, is flagged. A rate at or above the amber
 * number is amber and at or above the red number is red. `null` is a day that sent nothing, which
 * has no rate to flag.
 *
 * This is the one place the Deliverability page asks, so whatever colours it paints come from the
 * workspace's sending rules and never from a number written into the page.
 */
export function rateStatus(
  kind: RateKind,
  ratePct: number | null,
  thresholds: DeliverabilityThresholds
): RateStatus {
  if (ratePct === null || Number.isNaN(ratePct)) return 'ok'
  const amber = kind === 'complaint' ? thresholds.complaint_amber_pct : thresholds.hard_bounce_amber_pct
  const red = kind === 'complaint' ? thresholds.complaint_red_pct : thresholds.hard_bounce_red_pct
  if (ratePct >= red) return 'red'
  if (ratePct >= amber) return 'amber'
  return 'ok'
}

/**
 * The thresholds of a workspace: the ones its owners saved under Settings, Sending rules, or the
 * defaults while they load and if they cannot be read.
 */
export function useDeliverabilityThresholds(workspaceId: string | undefined): DeliverabilityThresholds {
  const { data } = useSendingRules(workspaceId)
  return data?.sending_rules.deliverability_thresholds ?? DEFAULT_SENDING_RULES.deliverability_thresholds
}
