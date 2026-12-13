import { useLingui } from '@lingui/react/macro'
import type { EmailValidationLaneStop, EmailValidationLaneWindow } from '../../../services/api/emailValidationJob'
import { formatCount } from '../../../lib/format'
import { formatDayAndClock } from '../time'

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

/**
 * The sentence of how the stopped Microsoft checks go on: by themselves when their rest is over, with the time,
 * unless an owner also paused Microsoft in the settings. A server that gives no time is one from before the rests.
 */
export function useLaneResumes() {
  const { t } = useLingui()
  return (lane: EmailValidationLaneStop, timezone: string, pausedByHand: boolean): string => {
    if (pausedByHand) return t`Microsoft is also paused in the settings, so the checks go on only after a workspace owner ends that pause.`
    if (!lane.resumes_at) return t`The checks stay stopped until a workspace owner starts them again.`
    const when = formatDayAndClock(lane.resumes_at, timezone)
    return t`The checks go on by themselves on ${when} (${timezone}).`
  }
}

/**
 * The sentence of why the Microsoft checks stopped and since when: the group that stopped them, its count and its
 * limit, and the day. One place for the import page, the check page and the status tab; the server's names are read
 * by `readLane` and nowhere else. With `webPage` the sentences say that these are the checks through the web page, for
 * where Microsoft is also asked at its mail server and that way is not what stopped.
 */
export function useLaneWhy() {
  const { t } = useLingui()
  return (lane: EmailValidationLaneStop, timezone: string, webPage = false): string => {
    const since = lane.since ? formatDayAndClock(lane.since, timezone) : ''
    const reading = readLane(lane)
    const silent = formatCount(reading.silent)
    const of = formatCount(reading.of)
    const max = formatCount(reading.max)
    const hasCounts = typeof reading.silent === 'number' && typeof reading.of === 'number' && reading.of > 0
    let counted: string
    if (hasCounts && reading.group === 'outlook' && typeof reading.max === 'number') {
      counted = t`${silent} of the last ${of} checks at outlook.com got no answer (the limit is ${max}).`
    } else if (hasCounts && reading.group === 'other' && typeof reading.max === 'number') {
      counted = t`${silent} of the last ${of} checks at the other Microsoft domains got no answer (the limit is ${max}).`
    } else if (hasCounts) {
      counted = webPage
        ? t`${silent} of the last ${of} Microsoft checks through the web page got no answer.`
        : t`${silent} of the last ${of} Microsoft checks got no answer.`
    } else {
      counted = webPage
        ? t`Too many Microsoft checks through the web page got no answer.`
        : t`Too many Microsoft checks got no answer.`
    }
    const stoppedOn = since
      ? webPage
        ? t`The Microsoft checks through the web page stopped themselves on ${since} (${timezone}).`
        : t`The Microsoft checks stopped themselves on ${since} (${timezone}).`
      : webPage
        ? t`The Microsoft checks through the web page stopped themselves.`
        : t`The Microsoft checks stopped themselves.`
    return `${counted} ${stoppedOn}`
  }
}
