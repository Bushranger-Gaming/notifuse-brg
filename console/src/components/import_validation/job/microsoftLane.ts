import type { EmailValidationLaneStop, EmailValidationLaneWindow } from '../../../services/api/emailValidationJob'

/** The group of Microsoft domains whose count stopped the checks. */
export type LaneGroup = 'outlook' | 'other'

/** What stopped the Microsoft checks, read from the server's answer: the one group named, its count and its limit. */
export interface LaneReading {
  /** The group that stopped the checks; absent where the server does not say which. */
  group?: LaneGroup
  silent?: number
  of?: number
  /** The limit of that group; more checks than this without an answer stops it. */
  max?: number
}

/**
 * THE ONE PLACE that knows the server's names for what stopped the Microsoft checks. The server has two windows
 * and says which one stopped the lane: `window_a` is every Microsoft domain except outlook.com ("the other
 * Microsoft domains"), `window_b` is outlook.com alone. Any other name is read as no window, and so is a window
 * the answer does not carry: both fall back to the flat count of the stop, with no group named. Nothing about
 * the window that did not stop the lane is read, so it is never shown.
 */
export function readLane(lane: EmailValidationLaneStop): LaneReading {
  let group: LaneGroup | undefined
  let counted: EmailValidationLaneWindow | undefined
  if (lane.stopped_by === 'window_a') {
    group = 'other'
    counted = lane.window_a
  } else if (lane.stopped_by === 'window_b') {
    group = 'outlook'
    counted = lane.window_b
  }
  if (group && counted) return { group, silent: counted.silent, of: counted.of, max: counted.max }
  return { silent: lane.silent, of: lane.of }
}
