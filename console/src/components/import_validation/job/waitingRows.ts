import type { EmailValidationEtaLane, EmailValidationJob, EmailValidationJobEta } from '../../../services/api/emailValidation'
import type { EmailValidationLaneStop } from '../../../services/api/emailValidationJob'
import { laneStopped } from './jobPage'

/** The groups the console has a name for. Any other group the server sends is counted with `other`. */
const KNOWN_GROUPS: ReadonlySet<string> = new Set(['gmail', 'apple', 'microsoft', 'yahoo', 'other'])

/** paused: an owner paused the provider. stopped: its checks stopped themselves. Neither has an end time of its checks. */
export type Held = 'paused' | 'stopped'

export interface WaitingRow {
  group: string
  /** People of this job who still have to be checked at this provider. */
  people: number
  held?: Held
  /** For stopped checks that go on by themselves: when. */
  resumesAt?: string
  /** When the server expects the last of them to be asked. */
  at?: string
  /** Seconds between two checks, for a provider asked less than once a minute. */
  secondsBetween?: number
  /** Checks a minute; 0 for a provider that is not asked. Absent when no single pace is true. */
  perMinute?: number
  /** Set only on the two rows Microsoft is split into, one for each way it is asked. */
  lane?: MicrosoftWay
  /**
   * Microsoft's one row, where one of its two ways stopped and the other did not: the row is not "Stopped", so this
   * says who waits for the stopped way and when it goes on, for a line under the card.
   */
  stoppedWay?: { way: MicrosoftWay; people: number; resumesAt?: string }
}

/** The two ways Microsoft people are asked: at Microsoft's mail server, or through its web page. */
export type MicrosoftWay = 'ms_mail' | 'web'
const WAYS: readonly MicrosoftWay[] = ['ms_mail', 'web']

/** The stop of each way: the mail server's own, and the one the web page has always had. */
export interface MicrosoftStops {
  ms_mail?: EmailValidationLaneStop
  web?: EmailValidationLaneStop
}

const time = (value: string | undefined) => {
  const parsed = value ? Date.parse(value) : NaN
  return Number.isNaN(parsed) ? null : parsed
}

const groupOf = (group: string) => (KNOWN_GROUPS.has(group) ? group : 'other')

type Row = WaitingRow & { slow: number[]; fast: boolean }

/** Stops a row because its checks stopped themselves; only a stop that goes on by itself carries a time. */
function hold(row: Row, resumesAt: string | undefined) {
  row.held = 'stopped'
  // An owner's pause of Microsoft does not end by itself, so only the stop carries a time.
  if (time(resumesAt) !== null) row.resumesAt = resumesAt
}

/** Sets the numbers a row takes from one way's lane, which are that way's own and not the group's. */
function takeLane(row: Row, lane: EmailValidationEtaLane) {
  row.people = lane.pending
  row.perMinute = lane.pace_per_minute
  row.slow = (lane.seconds_between_checks ?? 0) > 0 ? [lane.seconds_between_checks as number] : []
  row.fast = row.slow.length === 0
  // No end while the way is stopped or asks nobody: the group's end is not this way's, so none is shown.
  row.at = time(lane.finish_at) === null ? undefined : lane.finish_at
}

/**
 * Microsoft's row or rows. Three ways to be told, newest first: `microsoft_lanes` (each way's own people, pace and
 * end), `microsoft_by_lane` (each way's people only) and neither (the group's numbers, and the web page's stop, which
 * is the only stop an older server knows). A way counts when it has people: the server leaves out one that has none.
 */
function microsoftRows(base: Row, eta: EmailValidationJobEta, stops: MicrosoftStops): Row[] {
  const waysOf = (people: (way: MicrosoftWay) => number | undefined) =>
    WAYS.flatMap((way) => {
      const count = people(way)
      return count !== undefined && count > 0 ? [{ way, people: count }] : []
    })
  const lanes = eta.microsoft_lanes
  const fromLanes = waysOf((way) => lanes?.[way]?.pending)
  const ways = fromLanes.length > 0 ? fromLanes : waysOf((way) => eta.microsoft_by_lane?.[way])

  if (ways.length === 0) {
    if (laneStopped(stops.web)) hold(base, stops.web?.resumes_at)
    return [base]
  }

  if (fromLanes.length > 0) {
    // Two ways are two rows, each with its own stop; one way is Microsoft's row, with that way's numbers and stop.
    const split = fromLanes.length === 2
    return fromLanes.map(({ way }) => {
      const row: Row = { ...base, lane: split ? way : undefined }
      takeLane(row, (lanes as NonNullable<typeof lanes>)[way] as EmailValidationEtaLane)
      row.held = undefined
      if (laneStopped(stops[way])) hold(row, stops[way]?.resumes_at)
      return row
    })
  }

  // Only the people of each way are known. The server's own total can differ from the group's: the ways' count is shown.
  base.people = ways.reduce((sum, way) => sum + way.people, 0)
  if (ways.length === 1) {
    const stop = stops[ways[0].way]
    if (laneStopped(stop)) hold(base, stop?.resumes_at)
    return [base]
  }
  // No single pace is true while two ways are asked at different speeds: the group's pace is the web page's only.
  base.perMinute = undefined
  base.slow = []
  base.fast = true
  const stopped = ways.filter(({ way }) => laneStopped(stops[way]))
  const first = (list: typeof stopped) =>
    list
      .map(({ way }) => stops[way]?.resumes_at)
      .filter((at): at is string => time(at) !== null)
      .sort((a, b) => (time(a) as number) - (time(b) as number))[0]
  if (stopped.length === ways.length) hold(base, first(stopped))
  else if (stopped.length === 1) base.stoppedWay = { ...stopped[0], resumesAt: first(stopped) }
  return [base]
}

/**
 * The providers that still have people of the job to check, from what the server answers today: paused ones on top,
 * then the one that ends last. Empty when the server did not say who waits (no pending_by_group) or nobody does.
 */
export function waitingRows(job: Pick<EmailValidationJob, 'eta'>, stops: MicrosoftStops = {}): WaitingRow[] {
  const eta = job.eta
  if (!eta?.pending_by_group) return []

  // Unknown groups fold into `other`, so each provider has one row whatever the server calls it.
  const rows = new Map<string, Row>()
  const rowOf = (group: string) => {
    let row = rows.get(group)
    if (!row) {
      row = { group, people: 0, slow: [], fast: false }
      rows.set(group, row)
    }
    return row
  }
  for (const [name, count] of Object.entries(eta.pending_by_group)) {
    if (!(count > 0)) continue
    const row = rowOf(groupOf(name))
    row.people += count
    const seconds = eta.seconds_between_checks?.[name] ?? 0
    if (seconds > 0) row.slow.push(seconds)
    else row.fast = true
    const pace = eta.pace_per_group?.[name]
    if (pace !== undefined) row.perMinute = (row.perMinute ?? 0) + pace
    const end = eta.groups?.[name]?.finish_at
    if (time(end) !== null && (time(row.at) === null || (time(end) as number) > (time(row.at) as number))) row.at = end
  }
  for (const [name, count] of Object.entries(eta.paused_by_group ?? {})) {
    if (!(count > 0)) continue
    const row = rowOf(groupOf(name))
    row.people += count
    row.held = 'paused'
  }

  let list: Row[] = [...rows.values()]
  const microsoft = rows.get('microsoft')
  // An owner's pause of Microsoft ends only by an owner, whatever the server says of its ways: the row stays as it is.
  if (microsoft && !microsoft.held) list = list.flatMap((row) => (row === microsoft ? microsoftRows(microsoft, eta, stops) : [row]))

  const rank = (row: WaitingRow) => (row.held ? 0 : 1)
  return list
    .map(({ slow, fast, ...row }): WaitingRow => {
      // Several slow groups folded together are slow only when every one of them is; the fastest sets the pace.
      if (!fast && slow.length > 0) row.secondsBetween = Math.min(...slow)
      if (row.held) row.at = undefined
      return row
    })
    .sort((a, b) => {
      if (rank(a) !== rank(b)) return rank(a) - rank(b)
      const [first, second] = [time(a.at), time(b.at)]
      // A provider without a time of its own stands below those that have one.
      if (first !== second) return (second ?? -Infinity) - (first ?? -Infinity)
      // The same provider twice is Microsoft's two ways: the mail server first, always in the same order.
      return b.people - a.people || a.group.localeCompare(b.group) || WAYS.indexOf(a.lane ?? 'ms_mail') - WAYS.indexOf(b.lane ?? 'ms_mail')
    })
}
