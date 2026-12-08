import type {
  DestinationSlowdown,
  ThrottleSettings,
  ThrottleWindowSeconds
} from '../../services/api/types'

/** Window sizes the server accepts, smallest first. */
export const THROTTLE_WINDOW_SECONDS: readonly ThrottleWindowSeconds[] = [60, 300, 900, 3600]

export const DEFAULT_THROTTLE_WINDOW_SECONDS: ThrottleWindowSeconds = 3600

/** What the drawer's `throttle` form fields hold. Every key is optional: the form starts empty. */
export interface ThrottleFormValues {
  enabled?: boolean
  per_destination?: boolean
  max_per_window?: number | null
  window_seconds?: ThrottleWindowSeconds
  spread_randomly?: boolean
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
  spread_randomly: throttle?.spread_randomly ?? false
})

const isValidLimit = (value: unknown): value is number =>
  typeof value === 'number' && Number.isInteger(value) && value >= 1

/**
 * The `throttle` block to save, or undefined for "no block" (which the server reads as off).
 *
 * An integration that never had throttling and still has it off sends no block, so saving an
 * unrelated change does not start writing one into every integration. One that already has a
 * block keeps it when switched off, so its numbers are there when it is switched back on.
 * Switched on, the block is always sent, even with a bad limit: the form rejects that before it
 * gets here, and if it ever did not the server's validation error is better than a silent off.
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

  return {
    enabled,
    per_destination: values.per_destination === true,
    max_per_window: isValidLimit(max) ? max : 0,
    window_seconds: values.window_seconds ?? DEFAULT_THROTTLE_WINDOW_SECONDS,
    spread_randomly: values.spread_randomly === true
  }
}

/** The slowdowns still in force at `now`. An entry with an unreadable `until` is not in force. */
export const filterActiveSlowdowns = (
  slowdowns: DestinationSlowdown[] | undefined | null,
  now: number
): DestinationSlowdown[] =>
  (slowdowns ?? []).filter((slowdown) => {
    const until = Date.parse(slowdown.until)
    return !Number.isNaN(until) && until > now
  })
