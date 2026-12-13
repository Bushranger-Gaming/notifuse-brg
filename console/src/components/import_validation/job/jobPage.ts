import type { EmailValidationJob } from '../../../services/api/emailValidation'
import type {
  EmailValidationLaneStop,
  EmailValidationRow,
  EmailValidationValidatorSummary
} from '../../../services/api/emailValidationJob'
import { POLL_MS } from '../hooks'
import { doneCount, jobStatus, jobTotals, nextCheckAt } from '../jobDisplay'

/** The figures the job page shows, read from the job's counters. A counter the server leaves out is 0. */
export interface JobFigures {
  /** The rows staged in the job. */
  total: number
  /**
   * Decided by the rules or a mailbox check: passed (the addresses that skipped the probe included) or rejected. The
   * server's own `checked` also holds the people added without a check; they have their own figure beside it.
   */
  checked: number
  /**
   * The people that are done: total minus those still waiting for a check, waiting for the retry or never decided
   * (a cancelled job). Checked, not checked, already in the CRM and suppressed people are all in it. Progress is counted in
   * this against `total`: the heading, the percent and the bar read this one number.
   */
  done: number
  safe: number
  risky: number
  /** Passed by the probe: safe and risky. The addresses that skipped it are counted apart. */
  passed: number
  /** Passed without a probe, because an earlier email to the address was delivered. */
  skipped: number
  /** Added without a mailbox check; part of `added`, never of `passed`. */
  notChecked: number
  /** People who were already contacts and were left alone: not added, not passed, not rejected. */
  alreadyInCrm: number
  /** People who must not be mailed (unsubscribed, complained, bounced), refused before any check: not added, not passed. */
  suppressed: number
  rejected: number
  /** The probe could not tell once; waiting for the one retry. */
  retrying: number
  /** What is in the list so far: passed, skipped and not checked, once inserted. */
  added: number
  /** Passed a check, not inserted yet: counted as checked and passed, not as added. A finished import has none. */
  approved: number
  /** Without a check and ready: they join mixed in with the checked people. Not added yet. */
  ready: number
  /** Waiting for a check or its retry: what the server still has to decide. */
  undecided: number
  /** Left undecided by a cancelled job. */
  cancelled: number
  /** Rejected because the probe could not tell twice. */
  unknownAfterRetry: number
}

export function jobFigures(job: Pick<EmailValidationJob, 'counts' | 'rejects' | 'ready_unchecked'>): JobFigures {
  const { counts } = job
  const ready = Math.max(0, job.ready_unchecked ?? 0)
  const totals = jobTotals(counts)
  const retrying = Math.max(0, counts.unknown_retrying ?? 0)
  return {
    total: totals.staged,
    checked: Math.max(0, (counts.checked ?? 0) - totals.notChecked),
    done: doneCount(counts),
    safe: counts.passed_safe ?? 0,
    risky: counts.passed_risky ?? 0,
    passed: totals.passed,
    skipped: totals.skipped,
    notChecked: totals.notChecked,
    // Apart from passed, added and rejected: staged = added + rejected + these two + cancelled + what is undecided.
    alreadyInCrm: totals.alreadyInCrm,
    suppressed: totals.suppressed,
    rejected: totals.rejected,
    retrying,
    added: totals.added,
    approved: Math.max(0, (counts.approved ?? 0) - ready),
    ready,
    undecided: Math.max(0, counts.staged ?? 0) + retrying,
    cancelled: counts.cancelled ?? 0,
    unknownAfterRetry: job.rejects?.unknown ?? 0
  }
}

export type BarKind = 'passed' | 'skipped' | 'notChecked' | 'alreadyInCrm' | 'suppressed' | 'rejected' | 'retrying'

export interface BarSegment {
  kind: BarKind
  /** Its share of the bar, 0 to 100. */
  percent: number
}

/**
 * The segments of the progress bar, in the order the design draws them: passed, skipped, not
 * checked, already in the CRM, suppressed, rejected, retrying. Each is its share of the staged rows; together they never pass the
 * bar, and a segment with anything in it is at least a sliver wide.
 */
export function barSegments(figures: JobFigures): BarSegment[] {
  if (figures.total <= 0) return []
  const parts: Array<[BarKind, number]> = [
    ['passed', figures.passed],
    ['skipped', figures.skipped],
    ['notChecked', figures.notChecked],
    ['alreadyInCrm', figures.alreadyInCrm],
    ['suppressed', figures.suppressed],
    ['rejected', figures.rejected],
    ['retrying', figures.retrying]
  ]
  const segments: BarSegment[] = []
  let used = 0
  for (const [kind, count] of parts) {
    if (count <= 0) continue
    const wanted = Math.max(0.5, (count / figures.total) * 100)
    const percent = Math.min(wanted, 100 - used)
    if (percent <= 0) break
    segments.push({ kind, percent })
    used += percent
  }
  return segments
}

/** One line of "Rejects by reason". */
export interface RejectLine {
  code: string
  count: number
  /** Its share of the rejected addresses, as a whole percentage. */
  share: number
  /** The width of its bar against the largest reason, 0 to 100. */
  bar: number
}

/**
 * The rejects of a job by reason, the largest first. All it reads of the job is its rejected counter and its
 * rejects, so the totals of the status tab pass as a job here.
 */
export function rejectLines(job: {
  counts: Pick<EmailValidationJob['counts'], 'rejected'>
  rejects?: EmailValidationJob['rejects']
}): RejectLine[] {
  const entries = Object.entries(job.rejects ?? {})
    .filter(([, count]) => count > 0)
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
  if (entries.length === 0) return []
  const sum = entries.reduce((total, [, count]) => total + count, 0)
  const whole = Math.max(job.counts.rejected ?? 0, sum)
  const largest = entries[0][1]
  return entries.map(([code, count]) => ({
    code,
    count,
    share: Math.round((count / whole) * 100),
    bar: (count / largest) * 100
  }))
}

/** True while the server is still running the free rules: normal progress, shown as such. */
export function isCheckingRules(job: Pick<EmailValidationJob, 'state' | 'waiting_reason'>): boolean {
  return job.state === 'running' && job.waiting_reason === 'checking_rules'
}

/** What the job page can do about the job in its state. */
export interface JobControls {
  pause: boolean
  resume: boolean
  cancel: boolean
}

export function jobControls(job: Pick<EmailValidationJob, 'state'>): JobControls {
  return {
    pause: job.state === 'running',
    resume: job.state === 'paused',
    cancel: job.state === 'running' || job.state === 'paused'
  }
}

/**
 * How often the job is read again: every few seconds while it runs and the tab is on screen,
 * never otherwise. A paused, finished or cancelled job is read when the page opens and when asked.
 */
export function jobPollInterval(
  job: Pick<EmailValidationJob, 'state'> | undefined,
  visible: boolean
): number | false {
  return visible && job?.state === 'running' ? POLL_MS : false
}

/** What the server says about when the job finishes, and only that. */
export interface JobEstimate {
  /** When the last check is expected to start, at the latest; absent where the server gives none. */
  finishAt?: string
  /** When the next check can start, for a job that waits. */
  nextCheckAt?: string
  /** The next workspace midnight, when the daily cap starts again. */
  capResetsAt?: string
  /** The addresses of earlier imports checked first. */
  rowsAhead: number
}

/**
 * The server's estimate for a job, where it has one. A validator that is off or not answering has
 * none worth showing: the server's times for it assume a checker that works. A paused job has none.
 */
export function jobEstimate(job: Pick<EmailValidationJob, 'state' | 'waiting_reason' | 'eta'>): JobEstimate {
  const status = jobStatus(job)
  const eta = job.eta
  const estimate: JobEstimate = { rowsAhead: Math.max(0, eta?.rows_ahead ?? 0) }
  if (status.kind === 'running' || (status.kind === 'waiting' && (status.reason === 'daily_cap' || status.reason === 'queued'))) {
    estimate.finishAt = eta?.finish_at || undefined
  }
  estimate.nextCheckAt = nextCheckAt(job)
  estimate.capResetsAt = eta?.cap_resets_at || undefined
  return estimate
}

export type FeedTone = 'safe' | 'risky' | 'delivered' | 'leftAlone' | 'rejected' | 'retry' | 'notChecked' | 'other'

/** The reasons of a row the server skipped because the person is not to be added: left alone, not checked. */
const LEFT_ALONE_REASONS: ReadonlySet<string> = new Set(['already_contact', 'suppressed'])

/**
 * How a feed entry reads: passed safe or risky, skipped (already delivered), left alone, rejected,
 * retrying, added unchecked. "Skipped" has meant one thing: passed without a probe because an earlier
 * email to the address was delivered. A skipped row with a left-alone reason is another thing, so it
 * is told apart by its reason and never reads as delivered.
 */
export function feedTone(row: Pick<EmailValidationRow, 'state' | 'outcome' | 'result' | 'reason_code'>): FeedTone {
  if (row.state === 'retry') return 'retry'
  if (row.state === 'skipped') return LEFT_ALONE_REASONS.has(row.reason_code ?? '') ? 'leftAlone' : 'delivered'
  const outcome: string = row.outcome
  // "added, not checked" in an upload, "not checked" in a check; the result and the reason say the same.
  if (
    outcome === 'not checked' ||
    outcome === 'added, not checked' ||
    row.result === 'not_checked' ||
    row.reason_code === 'not_checked'
  ) {
    return 'notChecked'
  }
  if (outcome === 'rejected') return 'rejected'
  if (outcome === 'passed') {
    if (row.result === 'delivered') return 'delivered'
    return row.result === 'risky' ? 'risky' : 'safe'
  }
  return 'other'
}

export type FeedFilter = 'all' | 'rejected' | 'retrying'

export function filterFeed(rows: readonly EmailValidationRow[], filter: FeedFilter): EmailValidationRow[] {
  if (filter === 'all') return [...rows]
  const wanted: FeedTone = filter === 'rejected' ? 'rejected' : 'retry'
  return rows.filter((row) => feedTone(row) === wanted)
}

/** The shortest reason an owner gives for starting the Microsoft checks again (the server's own floor). */
export const RESTART_REASON_MIN = 10

/** How many characters a reason counts for: people, not code units, and not the spaces around it. */
export function reasonLength(reason: string): number {
  return Array.from(reason.trim()).length
}

/** True while the Microsoft checks are stopped. */
export function laneStopped(lane: EmailValidationLaneStop | undefined): boolean {
  return lane?.stopped === true
}

/**
 * True while the validator can ask nothing: the job waits because it is switched off, or the validator is not set up
 * or not on. Whatever pace a provider has then, nothing is asked at it.
 */
export function validatorAsksNothing(
  job: Pick<EmailValidationJob, 'waiting_reason'>,
  validator: Pick<EmailValidationValidatorSummary, 'configured' | 'on'> | undefined
): boolean {
  if (job.waiting_reason === 'validator_off') return true
  return Boolean(validator && (!validator.configured || !validator.on))
}

/** Why the server says that a validator which is on asks nobody for now; it promises no end time then either. */
const ASKS_NOBODY_NOW: ReadonlySet<string> = new Set(['validator_unreachable', 'probe_ip_listed', 'control_inbox_failed'])

/** True while no provider is asked at its pace, whoever's fault it is. */
export function nobodyAsked(
  job: Pick<EmailValidationJob, 'waiting_reason'>,
  validator: Pick<EmailValidationValidatorSummary, 'configured' | 'on'> | undefined
): boolean {
  return validatorAsksNothing(job, validator) || ASKS_NOBODY_NOW.has(job.waiting_reason ?? '')
}

/** The two ways Microsoft people are asked that the console has a name for: at Microsoft's mail server, or through its web page. */
type Way = 'ms_mail' | 'web'

/** True for a name of a way the console knows. The server may send another (for example `port25`). */
export function isKnownWay(name: string): name is Way {
  return name === 'ms_mail' || name === 'web'
}

/** True when the server tells Microsoft's people by way (`microsoft_lanes` or `microsoft_by_lane`); a server of today does not. */
export function microsoftWaysTold(job: Pick<EmailValidationJob, 'eta'>): boolean {
  return Boolean(job.eta?.microsoft_lanes || job.eta?.microsoft_by_lane)
}

/** The people of this job still to check by one way. Only meant for a server that tells the ways: a way it leaves out has none. */
function wayWaiting(job: Pick<EmailValidationJob, 'eta'>, way: Way): number {
  const eta = job.eta
  const told = eta?.microsoft_lanes ? eta.microsoft_lanes[way]?.pending : eta?.microsoft_by_lane?.[way]
  return Math.max(0, told ?? 0)
}

/**
 * The people of this job who still wait for a Microsoft check by a way the console has no name for. Only meant for a
 * server that tells the ways. Such a way has no stop we know of, so these people always go on.
 */
export function microsoftOtherWaiting(job: Pick<EmailValidationJob, 'eta'>): number {
  const eta = job.eta
  const told: [string, number | undefined][] = eta?.microsoft_lanes
    ? Object.entries(eta.microsoft_lanes).map(([name, lane]) => [name, lane?.pending])
    : Object.entries(eta?.microsoft_by_lane ?? {})
  return told.reduce((sum, [name, count]) => (isKnownWay(name) ? sum : sum + Math.max(0, count ?? 0)), 0)
}

/**
 * The people of this job who still wait for a Microsoft check through the web page, the way the stop notice and its
 * button are about. A server that tells the ways says how many; one that does not has only the whole group.
 */
export function microsoftWaiting(job: Pick<EmailValidationJob, 'eta'>): number {
  if (microsoftWaysTold(job)) return wayWaiting(job, 'web')
  return Math.max(0, job.eta?.pending_by_group?.microsoft ?? 0)
}

/** The people of this job who still wait for a Microsoft check at its mail server; 0 where the server does not tell the ways. */
export function microsoftMailWaiting(job: Pick<EmailValidationJob, 'eta'>): number {
  return microsoftWaysTold(job) ? wayWaiting(job, 'ms_mail') : 0
}

/**
 * True when a provider other than Microsoft has people of this job left to check; false when the server says none has.
 * Undefined where the server does not say (an older one has no `pending_by_group`).
 */
export function otherProvidersLeft(job: Pick<EmailValidationJob, 'eta'>): boolean | undefined {
  const groups = job.eta?.pending_by_group
  if (!groups) return undefined
  return Object.entries(groups).some(([group, people]) => group !== 'microsoft' && people > 0)
}

type Held = Pick<EmailValidationJob, 'eta' | 'waiting_reason'>
type Stops = Pick<EmailValidationValidatorSummary, 'microsoft_lane' | 'microsoft_mail_lane'> | undefined

/**
 * True when the stopped Microsoft checks through the web page hold people of this job back: they are stopped and
 * someone of the job waits for that way. Where the server does not tell the ways, the stop also holds when it says
 * everything left is Microsoft's. A way that holds nobody of this job is not this page's news, and while the server
 * tells the ways, "everything left is Microsoft's" says nothing about the web page.
 */
export function microsoftHeld(job: Held, validator: Pick<EmailValidationValidatorSummary, 'microsoft_lane'> | undefined): boolean {
  if (!laneStopped(validator?.microsoft_lane)) return false
  if (microsoftWaiting(job) > 0) return true
  return !microsoftWaysTold(job) && job.waiting_reason === 'microsoft_stopped'
}

/**
 * True when the stopped checks at Microsoft's mail server hold people of this job back. Needs the server to tell the
 * ways: without it nobody is known to wait for that way.
 */
export function microsoftMailHeld(job: Pick<EmailValidationJob, 'eta'>, validator: Pick<EmailValidationValidatorSummary, 'microsoft_mail_lane'> | undefined): boolean {
  return laneStopped(validator?.microsoft_mail_lane) && microsoftMailWaiting(job) > 0
}

/** True when the people of the mail server way go on: somebody waits for it and its checks are not stopped. */
export function mailServerGoesOn(job: Pick<EmailValidationJob, 'eta'>, validator: Pick<EmailValidationValidatorSummary, 'microsoft_mail_lane'> | undefined): boolean {
  return microsoftMailWaiting(job) > 0 && !laneStopped(validator?.microsoft_mail_lane)
}

/**
 * True when some Microsoft people besides the web way go on while the web way is held: the notice of the web stop then
 * speaks of the web page alone, as the rest of Microsoft is not stopped. The people of a way the console has no name
 * for count, as no stop of it is known.
 */
export function mailWayGoesOn(job: Pick<EmailValidationJob, 'eta'>, validator: Pick<EmailValidationValidatorSummary, 'microsoft_mail_lane'> | undefined): boolean {
  return mailServerGoesOn(job, validator) || microsoftOtherWaiting(job) > 0
}

/**
 * True when the job waits for Microsoft only because the checks at its mail server stopped: every way with people is
 * stopped, and the people are not of the web way or of a way the console has no name for. Nothing else of the job goes
 * on, and no other notice says why.
 */
export function onlyMailWayStopped(job: Held, validator: Stops): boolean {
  return (
    job.waiting_reason === 'microsoft_stopped' &&
    microsoftWaysTold(job) &&
    microsoftWaiting(job) === 0 &&
    microsoftOtherWaiting(job) === 0 &&
    microsoftMailHeld(job, validator)
  )
}

/**
 * True when the stop of the web way is the page's news, also when the server says every way with people stopped:
 * a server that tells the ways must name people of the web way for it.
 */
export function showWebStop(job: Held, validator: Stops): boolean {
  if (microsoftHeld(job, validator)) return true
  if (job.waiting_reason !== 'microsoft_stopped') return false
  return microsoftWaysTold(job) ? microsoftWaiting(job) > 0 : true
}

/**
 * True when the stop covers all that is left of the job, so there is nothing else to check. While Microsoft
 * is stopped and other providers still have people, the server's times cover those other providers only.
 */
export function onlyMicrosoftLeft(job: Pick<EmailValidationJob, 'waiting_reason'>): boolean {
  return job.waiting_reason === 'microsoft_stopped'
}

/**
 * What the server's times (the next check, the finish) leave out: nothing, the other providers' people only, or the
 * others with one Microsoft way that goes on. The times are the server's; this says only for whom they stand.
 */
export type TimesLeaveOut = 'nothing' | 'microsoft' | 'web' | 'mail'

export function timesLeaveOut(job: Held, validator: Stops): TimesLeaveOut {
  if (onlyMicrosoftLeft(job)) return 'nothing'
  const web = microsoftHeld(job, validator)
  const mail = microsoftMailHeld(job, validator)
  if (!web && !mail) return 'nothing'
  // With both held, what goes on is not told in one word: the times stand for the other providers.
  if (web && mail) return 'microsoft'
  const webGoes = microsoftWaysTold(job) && microsoftWaiting(job) > 0 && !web
  // The people of a way the console has no name for go on, whatever is stopped.
  if (web && mailWayGoesOn(job, validator)) return 'web'
  if (mail && (webGoes || microsoftOtherWaiting(job) > 0)) return 'mail'
  return 'microsoft'
}

/** The name an owner's email gives (the part before the @); an id, which has no @, gives none. */
export function restartedByName(restartedBy: string | undefined): string {
  if (!restartedBy) return ''
  const at = restartedBy.indexOf('@')
  return at > 0 ? restartedBy.slice(0, at) : ''
}
