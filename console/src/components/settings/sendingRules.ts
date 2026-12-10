import {
  DESTINATION_GROUPS,
  THROTTLE_WINDOW_SECONDS,
  type GroupLimitFormValues
} from './destinationThrottle'
import type {
  DefaultIntegrationThrottle,
  DestinationGroup,
  SendTimeEligibilityRule,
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

/** Whether a window is one the server takes (60, 300, 900 or 3600 seconds). */
export const isOfferedWindow = (value: unknown): value is ThrottleWindowSeconds =>
  THROTTLE_WINDOW_SECONDS.some((seconds) => seconds === value)

/**
 * The form values for rules read from the server. Every destination group is named, with null
 * for one that has no limit of its own, so that loading other rules into the form replaces the
 * limits it held instead of merging into them.
 */
export const formValuesFromSendingRules = (rules: SendingRules): SendingRulesFormValues => {
  const throttle = rules.default_integration_throttle.throttle
  return {
    ...rules,
    // The eligibility checks are named in full, empty ones as empty, because the form store
    // merges what it is given: loading other rules into the form has to replace the checks it
    // held, not merge into them, the same as the group limits below.
    send_time_eligibility: {
      enabled: rules.send_time_eligibility.enabled === true,
      sources: rules.send_time_eligibility.sources ?? [],
      rules: rules.send_time_eligibility.rules ?? []
    },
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
 * reads as "use the maximum". The server checks the numbers of the default throttle whether or not
 * it is switched on, so a maximum the form lets stay empty while it is off goes as the default's,
 * and so would a window the select does not offer.
 *
 * The send-time eligibility block is carried through as loaded, with only its switch taken from
 * the form: the checks themselves are written through the API, and the form holds no fields for
 * them, so what the form returns cannot be trusted to name them.
 */
export const sendingRulesFromFormValues = (
  values: SendingRulesFormValues,
  defaults: SendingRules,
  eligibility?: SendTimeEligibilityRule
): SendingRules => {
  const defaultThrottle = defaults.default_integration_throttle.throttle
  const throttle = values.default_integration_throttle.throttle

  // While the throttle is per destination the form has checked every limit. While it is not, the
  // limits are hidden, nobody can correct one, and only the usable ones are kept: the server
  // refuses a limit below 1 whether or not it is read.
  const perDestination = throttle.per_destination === true
  const groupLimits: Partial<Record<DestinationGroup, number>> = {}
  for (const group of DESTINATION_GROUPS) {
    const limit = throttle.group_limits?.[group]
    if (typeof limit === 'number' && (perDestination || isWholeAtLeastOne(limit))) {
      groupLimits[group] = limit
    }
  }

  // The checks the store holds go back only when they say something: a reset leaves the
  // store's arrays empty, and an empty checks list is no key at all, as the server reads it.
  const saved: SendingRules = {
    ...values,
    send_time_eligibility: { enabled: values.send_time_eligibility?.enabled === true },
    default_integration_throttle: {
      rate_limit_per_minute: values.default_integration_throttle.rate_limit_per_minute,
      throttle: {
        enabled: throttle.enabled === true,
        per_destination: perDestination,
        // The server holds the maximum to 1 or more whether or not the throttle is on, so an empty
        // one, which the form allows while it is off, goes as the default's.
        max_per_window: isWholeAtLeastOne(throttle.max_per_window)
          ? throttle.max_per_window
          : defaultThrottle.max_per_window,
        // The select only offers the windows the server takes, and the form asks for one. A value
        // outside them (a saved 0, say) is never sent on: the default's window stands in.
        window_seconds: isOfferedWindow(throttle.window_seconds)
          ? throttle.window_seconds
          : defaultThrottle.window_seconds,
        spread_randomly: throttle.spread_randomly === true,
        group_limits: groupLimits
      }
    }
  }
  if (eligibility?.sources?.length) saved.send_time_eligibility.sources = eligibility.sources
  if (eligibility?.rules?.length) saved.send_time_eligibility.rules = eligibility.rules
  return saved
}
