import {
  DEFAULT_THROTTLE_WINDOW_SECONDS,
  DESTINATION_GROUPS,
  type GroupLimitFormValues
} from './destinationThrottle'
import type {
  DefaultIntegrationThrottle,
  DestinationGroup,
  SendingRules,
  ThrottleWindowSeconds
} from '../../services/api/types'

/**
 * Bounds the server holds each number to, so the form can refuse what the server would, with a
 * message that names the number. They mirror domain.SendingRules.Validate.
 */
export const SENDING_RULES_LIMITS = {
  maxPct: 100,
  minSent: { min: 1, max: 10_000_000 },
  softBounceCount: { min: 1, max: 100 },
  softBounceWindowDays: { min: 1, max: 365 },
  slowdownFactor: { min: 0.05, max: 1 },
  slowdownMinutes: { min: 1, max: 1440 }
} as const

/** The form's view of the default throttle: the group limits may be empty. */
export interface DefaultThrottleFormValues extends Omit<DefaultIntegrationThrottle, 'throttle'> {
  throttle: Omit<DefaultIntegrationThrottle['throttle'], 'group_limits'> & {
    group_limits: GroupLimitFormValues
  }
}

/** What the Sending rules form holds: the rules, with the default throttle's limits editable. */
export type SendingRulesFormValues = Omit<SendingRules, 'default_integration_throttle'> & {
  default_integration_throttle: DefaultThrottleFormValues
}

const isWholeAtLeastOne = (value: unknown): value is number =>
  typeof value === 'number' && Number.isInteger(value) && value >= 1

/**
 * The form values for rules read from the server. Every destination group is named, with null
 * for one that has no limit of its own, so that loading other rules into the form replaces the
 * limits it held instead of merging into them.
 */
export const formValuesFromSendingRules = (rules: SendingRules): SendingRulesFormValues => {
  const throttle = rules.default_integration_throttle.throttle
  return {
    ...rules,
    default_integration_throttle: {
      ...rules.default_integration_throttle,
      throttle: {
        ...throttle,
        group_limits: Object.fromEntries(
          DESTINATION_GROUPS.map((group) => [group, throttle.group_limits?.[group] ?? null])
        ) as GroupLimitFormValues
      }
    }
  }
}

/**
 * The document to save, from what the form holds. Groups left empty are left out, which the server
 * reads as "use the maximum". A maximum or window the form lets stay empty while the throttle is
 * off falls back to the default's: the server reads nothing from a disabled block, but it never
 * stores a number it cannot read back.
 */
export const sendingRulesFromFormValues = (
  values: SendingRulesFormValues,
  defaults: SendingRules
): SendingRules => {
  const defaultThrottle = defaults.default_integration_throttle.throttle
  const throttle = values.default_integration_throttle.throttle

  const groupLimits: Partial<Record<DestinationGroup, number>> = {}
  for (const group of DESTINATION_GROUPS) {
    const limit = throttle.group_limits?.[group]
    if (typeof limit === 'number') groupLimits[group] = limit
  }

  return {
    ...values,
    default_integration_throttle: {
      rate_limit_per_minute: values.default_integration_throttle.rate_limit_per_minute,
      throttle: {
        enabled: throttle.enabled === true,
        per_destination: throttle.per_destination === true,
        max_per_window: isWholeAtLeastOne(throttle.max_per_window)
          ? throttle.max_per_window
          : defaultThrottle.max_per_window,
        window_seconds: (throttle.window_seconds ??
          DEFAULT_THROTTLE_WINDOW_SECONDS) as ThrottleWindowSeconds,
        spread_randomly: throttle.spread_randomly === true,
        group_limits: groupLimits
      }
    }
  }
}
