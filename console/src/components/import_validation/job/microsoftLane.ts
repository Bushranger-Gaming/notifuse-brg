import type { EmailValidationLaneStop } from '../../../services/api/emailValidationJob'

/** The group of Microsoft domains whose count stopped the checks. */
export type LaneGroup = 'outlook' | 'other'

/** What stopped the Microsoft checks, read from the server's answer: the one group named, its count and its limit. */
export interface LaneReading {
  /** The group that stopped the checks; absent where the server does not say (it counted the lane as one). */
  group?: LaneGroup
  silent?: number
  of?: number
  /** The limit of that group; one more checks without an answer stops it. */
  max?: number
}

function groupOf(name: string | undefined): LaneGroup | undefined {
  if (!name) return undefined
  return name.toLowerCase().includes('outlook') ? 'outlook' : 'other'
}

/**
 * THE ONE PLACE that knows the server's field names for what stopped the Microsoft checks (the two counts and
 * the name of the group that stopped them). The count of the group that stopped them wins; a server that
 * counts the lane as one has only the flat `silent` and `of`. Nothing about the group that did not stop them
 * is read, so it is never shown.
 */
export function readLane(lane: EmailValidationLaneStop): LaneReading {
  const group = groupOf(lane.stopped_by)
  const part = group === 'outlook' ? lane.outlook : group === 'other' ? lane.others : undefined
  if (group && part) return { group, silent: part.silent, of: part.of, max: part.max }
  return { silent: lane.silent, of: lane.of, max: lane.max }
}
