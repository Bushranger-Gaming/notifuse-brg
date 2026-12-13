import type { EmailValidationEtaLane, EmailValidationJob, EmailValidationJobEta } from '../../../services/api/emailValidation'
import type { EmailValidationLaneStop } from '../../../services/api/emailValidationJob'
import { isKnownWay, laneStopped } from './jobPage'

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
  /** Set only on the rows Microsoft is split into, one for each way it is asked; `other` is every way the console has no name for. */
  lane?: Way
  /**
   * Microsoft's one row, where one of its two ways stopped and the other did not: the row is not "Stopped", so this
   * says who waits for the stopped way and when it goes on, for a line under the card.
   */
  stoppedWay?: { way: MicrosoftWay; people: number; resumesAt?: string }
}

/** The two ways Microsoft people are asked: at Microsoft's mail server, or through its web page. */
export type MicrosoftWay = 'ms_mail' | 'web'
const WAYS: readonly MicrosoftWay[] = ['ms_mail', 'web']
/** The ways of a row, the known two and the one that folds the others. */
type Way = MicrosoftWay | 'other'
const ORDER: readonly Way[] = ['ms_mail', 'web', 'other']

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

/**
 * Sets the numbers a row takes from the lanes of its way, which are the way's own and not the group's. Several lanes
 * (ways the console has no name for) fold into one: people and pace added, the latest end.
 */
function takeLanes(row: Row, lanes: EmailValidationEtaLane[]) {
  row.people = lanes.reduce((sum, lane) => sum + lane.pending, 0)
  row.perMinute = lanes.reduce((sum, lane) => sum + lane.pace_per_minute, 0)
  const slow = lanes.map((lane) => lane.seconds_between_checks ?? 0)
  row.slow = slow.filter((seconds) => seconds > 0)
  row.fast = slow.some((seconds) => !(seconds > 0))
  // No end while the way is stopped or asks nobody: the group's end is not this way's, so none is shown.
  const ends = lanes.flatMap((lane) => (time(lane.finish_at) === null ? [] : [lane.finish_at as string]))
  row.at = ends.sort((a, b) => (time(b) as number) - (time(a) as number))[0]
}

/** The row has no single pace: the group's pace is the web page's only while two ways are asked at different speeds. */
function clearPace(row: Row) {
  row.perMinute = undefined
  row.slow = []
  row.fast = true
}

/**
 * Microsoft's row or rows. Three ways to be told, newest first: `microsoft_lanes` (each way's own people, pace and
 * end), `microsoft_by_lane` (each way's people only) and neither (the group's numbers, and the web page's stop, which
 * is the only stop an older server knows). A way counts when it has people: the server leaves out one that has none.
 * A way under a name the console does not know counts as one more way, `other`, and is never stopped: no stop of it
 * is known.
 */
function microsoftRows(base: Row, eta: EmailValidationJobEta, stops: MicrosoftStops): Row[] {
  const lanes = eta.microsoft_lanes
  const byLane = eta.microsoft_by_lane
  const own = (people: number | undefined) => (people !== undefined && people > 0 ? people : 0)

  const otherLanes = Object.entries(lanes ?? {}).flatMap(([name, lane]) => (!isKnownWay(name) && lane && own(lane.pending) > 0 ? [lane] : []))
  const fromLanes: Way[] = [...WAYS.filter((way) => own(lanes?.[way]?.pending) > 0), ...(otherLanes.length > 0 ? (['other'] as const) : [])]

  const counted = Object.entries(byLane ?? {})
  const unknownPeople = counted.reduce((sum, [name, people]) => (isKnownWay(name) ? sum : sum + own(people)), 0)
  const fromCounts: { way: Way; people: number }[] = [
    ...WAYS.map((way) => ({ way, people: own(byLane?.[way]) })),
    { way: 'other' as const, people: unknownPeople }
  ].filter(({ people }) => people > 0)

  if (fromLanes.length === 0 && fromCounts.length === 0) {
    if (laneStopped(stops.web)) hold(base, stops.web?.resumes_at)
    return [base]
  }

  if (fromLanes.length > 0) {
    // Two ways are two rows, each with its own stop; one way is Microsoft's row, with that way's numbers and stop.
    const split = fromLanes.length > 1
    return fromLanes.map((way) => {
      const row: Row = { ...base, lane: split ? way : undefined }
      takeLanes(row, way === 'other' ? otherLanes : [(lanes as NonNullable<typeof lanes>)[way] as EmailValidationEtaLane])
      row.held = undefined
      if (way !== 'other' && laneStopped(stops[way])) hold(row, stops[way]?.resumes_at)
      return row
    })
  }

  // Only the people of each way are known. The server's own total can differ from the group's: the ways' count is shown.
  base.people = fromCounts.reduce((sum, way) => sum + way.people, 0)
  // The group's pace is true only while the map names one way. The server names every way it has, one at 0 too, and
  // while there are two the group's pace is the web page's.
  if (counted.filter(([, people]) => people !== undefined).length > 1) clearPace(base)
  if (fromCounts.length === 1) {
    const only = fromCounts[0].way
    if (only !== 'other' && laneStopped(stops[only])) hold(base, stops[only]?.resumes_at)
    return [base]
  }
  // A way the console has no name for is never stopped.
  const stopped = fromCounts.flatMap((way) => (way.way !== 'other' && laneStopped(stops[way.way]) ? [{ way: way.way, people: way.people }] : []))
  const first = (list: typeof stopped) =>
    list
      .map(({ way }) => stops[way]?.resumes_at)
      .filter((at): at is string => time(at) !== null)
      .sort((a, b) => (time(a) as number) - (time(b) as number))[0]
  if (stopped.length === fromCounts.length) hold(base, first(stopped))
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
      return b.people - a.people || a.group.localeCompare(b.group) || ORDER.indexOf(a.lane ?? 'ms_mail') - ORDER.indexOf(b.lane ?? 'ms_mail')
    })
}
