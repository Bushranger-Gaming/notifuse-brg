import type { EmailValidationJob } from '../../../services/api/emailValidation'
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
  /** Checks a minute; 0 for a provider that is not asked. */
  perMinute?: number
}

const time = (value: string | undefined) => {
  const parsed = value ? Date.parse(value) : NaN
  return Number.isNaN(parsed) ? null : parsed
}

const groupOf = (group: string) => (KNOWN_GROUPS.has(group) ? group : 'other')

/**
 * The providers that still have people of the job to check, from what the server answers today: paused ones on top,
 * then the one that ends last. Empty when the server did not say who waits (no pending_by_group) or nobody does.
 */
export function waitingRows(job: Pick<EmailValidationJob, 'eta'>, microsoftLane?: EmailValidationLaneStop): WaitingRow[] {
  const eta = job.eta
  if (!eta?.pending_by_group) return []

  // Unknown groups fold into `other`, so each provider has one row whatever the server calls it.
  const rows = new Map<string, WaitingRow & { slow: number[]; fast: boolean }>()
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
  const microsoft = rows.get('microsoft')
  if (microsoft && !microsoft.held && laneStopped(microsoftLane)) {
    microsoft.held = 'stopped'
    // An owner's pause of Microsoft does not end by itself, so only the stop carries a time.
    if (time(microsoftLane?.resumes_at) !== null) microsoft.resumesAt = microsoftLane?.resumes_at
  }

  const rank = (row: WaitingRow) => (row.held ? 0 : 1)
  return [...rows.values()]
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
      return b.people - a.people || a.group.localeCompare(b.group)
    })
}
