import type {
  DestinationGroup,
  DestinationSlowdown,
  ThrottleSettings,
  ThrottleWindowSeconds
} from '../../services/api/types'

/** Window sizes the server accepts, smallest first. */
export const THROTTLE_WINDOW_SECONDS: readonly ThrottleWindowSeconds[] = [60, 300, 900, 3600]

export const DEFAULT_THROTTLE_WINDOW_SECONDS: ThrottleWindowSeconds = 3600

/** The destination groups, in the order the form and the card list them. */
export const DESTINATION_GROUPS: readonly DestinationGroup[] = [
  'gmail',
  'microsoft',
  'yahoo',
  'apple',
  'other'
]

/** What the drawer holds for the limit of each group: empty means "use the maximum per window". */
export type GroupLimitFormValues = Partial<Record<DestinationGroup, number | null>>

/** What the drawer's `throttle` form fields hold. Every key is optional: the form starts empty. */
export interface ThrottleFormValues {
  enabled?: boolean
  per_destination?: boolean
  max_per_window?: number | null
  window_seconds?: ThrottleWindowSeconds
  spread_randomly?: boolean
  group_limits?: GroupLimitFormValues
}

/**
 * The form values for an integration: its saved throttle block, or the defaults of a fresh one.
 *
 * `max_per_window` has no default on purpose. Flipping the switch on must not silently cap an
 * integration at a number nobody chose, so it stays empty and the form asks for it.
 */
export const throttleFormValuesFrom = (throttle?: ThrottleSettings): ThrottleFormValues => ({
  enabled: throttle?.enabled ?? false,
  per_destination: throttle?.per_destination ?? true,
  max_per_window: throttle?.max_per_window,
  window_seconds: throttle?.window_seconds ?? DEFAULT_THROTTLE_WINDOW_SECONDS,
  spread_randomly: throttle?.spread_randomly ?? false,
  // Every group is named, empty or not, so that a limit the form held for another integration is
  // replaced rather than merged into.
  group_limits: Object.fromEntries(
    DESTINATION_GROUPS.map((group) => [group, throttle?.group_limits?.[group]])
  ) as GroupLimitFormValues
})

const isValidLimit = (value: unknown): value is number =>
  typeof value === 'number' && Number.isInteger(value) && value >= 1

const isNumber = (value: unknown): value is number =>
  typeof value === 'number' && Number.isFinite(value)

/**
 * The limits the form holds, as the block carries them: the groups that have a number, and no
 * other. An empty group is left out, which the server reads as "use max_per_window". While the
 * throttle is per destination, a number that cannot work (0, negative) is sent as it is, so the
 * server's validation names the problem rather than the group silently falling back to another
 * limit. While it is not, nobody reads the limits and nobody can see them to correct one, so only
 * the usable ones are kept.
 */
const buildGroupLimits = (
  limits: GroupLimitFormValues | undefined,
  perDestination: boolean
): ThrottleSettings['group_limits'] => {
  const built: Partial<Record<DestinationGroup, number>> = {}
  for (const group of DESTINATION_GROUPS) {
    const value = limits?.[group]
    if (isNumber(value) && (perDestination || isValidLimit(value))) built[group] = value
  }
  return Object.keys(built).length > 0 ? built : undefined
}

/**
 * The limits a block gives its groups, in the order of the groups, for the card to list: only
 * the groups that have one of their own.
 */
export const groupLimitEntries = (
  limits: ThrottleSettings['group_limits'] | null | undefined
): Array<[DestinationGroup, number]> =>
  DESTINATION_GROUPS.flatMap((group): Array<[DestinationGroup, number]> => {
    const value = limits?.[group]
    return isNumber(value) ? [[group, value]] : []
  })

/**
 * The `throttle` block to save, or undefined for "no block" (which the server reads as off).
 *
 * An integration that never had throttling and still has it off sends no block, so saving an
 * unrelated change does not start writing one into every integration. One that already has a
 * block keeps it when switched off, so its numbers are there when it is switched back on.
 * Switched on, the block is always sent, even with a bad limit: the form rejects that before it
 * gets here, and if it ever did not the server's validation error is better than a silent off.
 *
 * The limits of the groups go along whatever the switches say: the server keeps them while the
 * throttle is off or not per destination, and reads them again when it is switched back on.
 */
export const buildThrottle = (
  values: ThrottleFormValues | undefined,
  hadThrottle: boolean
): ThrottleSettings | undefined => {
  if (!values) return undefined
  const enabled = values.enabled === true
  if (!enabled && !hadThrottle) return undefined

  const max = values.max_per_window
  if (!enabled && !isValidLimit(max)) return undefined

  const perDestination = values.per_destination === true
  const groupLimits = buildGroupLimits(values.group_limits, perDestination)

  return {
    enabled,
    per_destination: perDestination,
    max_per_window: isValidLimit(max) ? max : 0,
    window_seconds: values.window_seconds ?? DEFAULT_THROTTLE_WINDOW_SECONDS,
    spread_randomly: values.spread_randomly === true,
    ...(groupLimits ? { group_limits: groupLimits } : {})
  }
}

/**
 * The block a new integration is saved with when the owner left its throttle off.
 *
 * Absent is not the same as off for a new integration: the server fills an absent block in from
 * the workspace's sending rules, which is how an API client that never heard of throttling gets
 * the owners' defaults. A form that shows the throttle switched off has to say so, or the
 * integration would be saved throttled behind the owner's back. The numbers are the ones of an
 * untouched form; a disabled block is never read.
 */
export const disabledThrottle = (): ThrottleSettings => ({
  enabled: false,
  per_destination: true,
  max_per_window: 0,
  window_seconds: DEFAULT_THROTTLE_WINDOW_SECONDS,
  spread_randomly: false
})

/** The slowdowns still in force at `now`. An entry with an unreadable `until` is not in force. */
export const filterActiveSlowdowns = (
  slowdowns: DestinationSlowdown[] | undefined | null,
  now: number
): DestinationSlowdown[] =>
  (slowdowns ?? []).filter((slowdown) => {
    const until = Date.parse(slowdown.until)
    return !Number.isNaN(until) && until > now
  })
