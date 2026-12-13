import type { ReactNode } from 'react'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { Clock, Info } from 'lucide-react'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import { formatCount } from '../../../lib/format'
import { jobProgressPercent, jobStatus } from '../jobDisplay'
import { formatDayAndClock } from '../time'
import { barSegments, jobEstimate, type JobFigures, type TimesLeaveOut } from './jobPage'
import { SEGMENT } from './feedLook'

type Dot = 'passed' | 'rejected' | 'retrying' | 'skipped' | 'notChecked' | 'alreadyInCrm' | 'suppressed'

interface StatProps {
  label: string
  value: number
  dot?: Dot
  note?: string
  testId: string
}

function Stat({ label, value, dot, note, testId }: StatProps) {
  return (
    <div className="flex min-w-0 flex-col gap-1" data-testid={testId}>
      <span className="flex items-center gap-1.5 text-xs leading-[18px] text-[#5f6775]">
        {dot ? <span aria-hidden className={`inline-block size-1.5 shrink-0 rounded-full ${SEGMENT[dot]}`} /> : null}
        {label}
      </span>
      <span className="text-[22px] font-normal leading-7 tabular-nums text-[#1e1e1e]">{formatCount(value)}</span>
      {note ? <span className="text-xs leading-[18px] text-[#5f6775]">{note}</span> : null}
    </div>
  )
}

const COLUMNS: Record<number, string> = {
  4: 'lg:grid-cols-4',
  5: 'lg:grid-cols-5',
  6: 'lg:grid-cols-6',
  7: 'lg:grid-cols-7'
}

interface JobSummaryProps {
  job: EmailValidationJob
  figures: JobFigures
  timezone: string
  /** The lists the people are added to, as a sentence; empty while the page does not know them. */
  listsText: string
  /** What the server's times leave out while a stopped Microsoft way holds people back: see `timesLeaveOut`. */
  leaveOut?: TimesLeaveOut
}

/**
 * The numbers of the import: how far it is, split by what became of each address. While it runs
 * that is progress and what the server expects; once it ended it is what went into the list and
 * what was left out, with safe and risky apart. The estimate is the server's, never the page's.
 */
export function JobSummary({ job, figures, timezone, listsText, leaveOut = 'nothing' }: JobSummaryProps) {
  const { t } = useLingui()
  const status = jobStatus(job)
  const active = job.state === 'running' || job.state === 'paused'
  const check = job.kind === 'check'
  const name = job.name
  const segments = barSegments(figures)

  const percent = active
    ? jobProgressPercent(job)
    : figures.total > 0
      ? Math.min(100, Math.max(0, Math.round(((check ? figures.passed + figures.skipped : figures.added) / figures.total) * 100)))
      : 0

  const total = formatCount(figures.total)
  const doneText = formatCount(figures.done)
  const addedText = formatCount(check ? figures.passed + figures.skipped : figures.added)
  let heading: string
  if (active) heading = t`${doneText} of ${total} done`
  else if (check) heading = t`${addedText} of ${total} passed`
  else if (job.state === 'cancelled') heading = t`${addedText} of ${total} added before it was cancelled`
  else if (listsText !== '') heading = t`${addedText} of ${total} added to ${listsText}`
  else heading = t`${addedText} of ${total} added`

  // While the import runs, people decided to pass but not inserted yet are in Checked and in Passed, not in
  // "added": so the label stops saying "inserted" and says how many are not added yet.
  const approvedText = formatCount(figures.approved)
  const readyText = formatCount(figures.ready)
  const notAddedYet = active && figures.approved > 0
  const passedLabel = check || notAddedYet ? t`Passed` : t`Passed (inserted)`
  const safeText = formatCount(figures.safe)
  const riskyText = formatCount(figures.risky)
  const split = t`${safeText} safe · ${riskyText} risky`

  const stats: ReactNode[] = []
  const add = (node: ReactNode) => stats.push(node)
  add(<Stat key="staged" testId="stat-staged" label={t`Staged`} value={figures.total} />)
  if (active) {
    add(<Stat key="checked" testId="stat-checked" label={t`Checked`} value={figures.checked} />)
    add(
      <Stat
        key="passed"
        testId="stat-passed"
        label={passedLabel}
        value={figures.passed}
        dot="passed"
        note={notAddedYet && !check ? t`${approvedText} not added yet` : undefined}
      />
    )
    add(<Stat key="rejected" testId="stat-rejected" label={t`Rejected`} value={figures.rejected} dot="rejected" />)
    add(<Stat key="retrying" testId="stat-retrying" label={t`Unknown, retrying`} value={figures.retrying} dot="retrying" />)
    add(<Stat key="skipped" testId="stat-skipped" label={t`Skipped (already delivered)`} value={figures.skipped} dot="skipped" />)
  } else {
    add(<Stat key="passed" testId="stat-passed" label={passedLabel} value={figures.passed} dot="passed" note={split} />)
    add(<Stat key="skipped" testId="stat-skipped" label={t`Skipped (already delivered)`} value={figures.skipped} dot="skipped" note={t`Passed without a probe`} />)
  }
  if (figures.notChecked > 0) {
    add(
      <Stat
        key="notChecked"
        testId="stat-not-checked"
        label={t`Not checked`}
        value={figures.notChecked}
        dot="notChecked"
        note={active ? (figures.ready > 0 ? t`${readyText} ready, not added yet` : undefined) : check ? t`No mailbox check was made` : t`Added without a mailbox check`}
      />
    )
  }
  if (figures.alreadyInCrm > 0) {
    add(
      <Stat
        key="alreadyInCrm"
        testId="stat-already-in-crm"
        label={t`Already in CRM`}
        value={figures.alreadyInCrm}
        dot="alreadyInCrm"
        note={active ? undefined : t`Left alone`}
      />
    )
  }
  if (figures.suppressed > 0) {
    add(
      <Stat
        key="suppressed"
        testId="stat-suppressed"
        label={t`Suppressed`}
        value={figures.suppressed}
        dot="suppressed"
        note={active ? undefined : t`Not to be mailed`}
      />
    )
  }
  if (!active) {
    add(
      <Stat
        key="rejected"
        testId="stat-rejected"
        label={t`Rejected`}
        value={figures.rejected}
        dot="rejected"
        note={check ? undefined : t`Not added to any list`}
      />
    )
    if (figures.unknownAfterRetry > 0) {
      add(
        <Stat
          key="unknown"
          testId="stat-unknown"
          label={t`Unknown after one retry`}
          value={figures.unknownAfterRetry}
          dot="retrying"
          note={t`Counted in rejected`}
        />
      )
    }
    if (job.state === 'cancelled' && figures.cancelled > 0) {
      add(
        <Stat
          key="cancelled"
          testId="stat-cancelled"
          label={t`Never checked`}
          value={figures.cancelled}
          note={t`Dropped when the import was cancelled`}
        />
      )
    }
  }
  // One plain sentence for each figure that is above zero and not obvious from its name, starting with its label. What puts
  // somebody in "not checked": their provider cannot be asked, its checks were switched off, or it gave no answer twice (and the
  // provider's setting is to add such people, which is what Microsoft does unless told otherwise).
  const notes: Array<[string, string]> = []
  if (figures.ready > 0) {
    notes.push([
      'ready-unchecked',
      t`Ready, joins with the others: ${plural(figures.ready, {
        one: '# person without a check.',
        other: '# people without a check.'
      })} They join at the pace of the checked people, so the list never gets a lot of them at once.`
    ])
  }
  if (figures.notChecked > figures.ready) {
    const count = figures.notChecked - figures.ready
    notes.push([
      'not-checked',
      // A check adds nobody to any list: its sentence says so by not saying "added".
      check
        ? t`Not checked: ${plural(count, {
            one: '# person was not checked.',
            other: '# people were not checked.'
          })} Their provider can't be checked, its checks were off, or it gave no answer twice. They don't count as passed.`
        : t`Not checked: ${plural(count, {
            one: '# person was added without a check.',
            other: '# people were added without a check.'
          })} Their provider can't be checked, its checks were off, or it gave no answer twice. They don't count as passed.`
    ])
  }
  if (figures.alreadyInCrm > 0) {
    const count = figures.alreadyInCrm
    notes.push([
      'already-in-crm',
      t`Already in CRM: ${plural(count, {
        one: '# person was already a contact.',
        other: '# people were already contacts.'
      })} They were left alone: not checked, not changed and not added.`
    ])
  }
  if (figures.suppressed > 0) {
    const count = figures.suppressed
    notes.push([
      'suppressed',
      t`Suppressed: ${plural(count, {
        one: '# person must not be mailed again.',
        other: '# people must not be mailed again.'
      })} They unsubscribed, complained or bounced, and were refused before any check.`
    ])
  }
  if ((job.checked_recently ?? 0) > 0) {
    notes.push([
      'checked-recently',
      t`Checked less than 30 days ago: ${plural(job.checked_recently ?? 0, {
        one: '# person was not asked again.',
        other: '# people were not asked again.'
      })} The earlier answer counts.`
    ])
  }
  const columns = COLUMNS[Math.min(7, Math.max(4, stats.length))]

  // What the server expects, and only that: where it gives no time, none is shown.
  const estimate = jobEstimate(job)
  const lines: string[] = []
  if (active) {
    if (estimate.finishAt) {
      const at = formatDayAndClock(estimate.finishAt, timezone)
      lines.push(
        leaveOut === 'microsoft'
          ? t`Expected to finish by ${at} (${timezone}) for the other providers.`
          : leaveOut === 'web'
            ? t`Expected to finish by ${at} (${timezone}), not counting the Microsoft checks through the web page.`
            : leaveOut === 'mail'
              ? t`Expected to finish by ${at} (${timezone}), not counting the checks at Microsoft's mail server.`
              : t`Expected to finish by ${at} (${timezone}).`
      )
    }
    // The notice of a daily cap and the notice of a wait for a retry say when themselves.
    if (
      estimate.nextCheckAt &&
      status.kind === 'waiting' &&
      status.reason !== 'daily_cap' &&
      status.reason !== 'waiting_for_retry'
    ) {
      const at = formatDayAndClock(estimate.nextCheckAt, timezone)
      lines.push(
        leaveOut === 'microsoft'
          ? t`The next check for the other providers can start at ${at} (${timezone}).`
          : leaveOut === 'web'
            ? t`The next check can start at ${at} (${timezone}), not counting the Microsoft checks through the web page.`
            : leaveOut === 'mail'
              ? t`The next check can start at ${at} (${timezone}), not counting the checks at Microsoft's mail server.`
              : t`The next check can start at ${at} (${timezone}).`
      )
    }
    if (figures.undecided > 0) {
      lines.push(
        t`${plural(figures.undecided, {
          one: '# address is still waiting for its check.',
          other: '# addresses are still waiting for their check.'
        })}`
      )
    }
  }

  return (
    <section
      aria-label={t`Progress`}
      className="flex flex-col gap-5 rounded-md border border-solid border-[#e5e7eb] bg-white p-4"
      data-testid="job-summary"
    >
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5">
          <h2 className="!m-0 text-xl font-normal leading-7 text-[#1e1e1e]" data-testid="summary-heading">
            {heading}
          </h2>
          <span className="text-sm leading-[22px] text-[#5f6775]" data-testid="summary-percent">
            {percent}%
          </span>
        </div>
        <div
          role="progressbar"
          aria-label={t`Progress of ${name}`}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={percent}
          className="flex h-3 w-full overflow-hidden rounded-md bg-[#f0f0f0]"
          data-testid="progress-bar"
        >
          {segments.map((segment) => (
            <div
              key={segment.kind}
              className={SEGMENT[segment.kind]}
              style={{ width: `${segment.percent}%` }}
              data-segment={segment.kind}
            />
          ))}
        </div>
        {active ? (
          // Said politely, and only when the whole percentage moves: not at every read.
          <span className="sr-only" role="status" aria-live="polite" data-testid="progress-announce">
            {t`${percent} percent done`}
          </span>
        ) : null}
      </div>

      <div className={`grid grid-cols-2 gap-x-6 gap-y-5 sm:grid-cols-3 ${columns}`}>{stats}</div>

      {notes.map(([id, text]) => (
        <p key={id} className="!m-0 flex items-start gap-1.5 text-xs leading-[18px] text-[#5f6775]" data-testid={`${id}-note`}>
          <Info aria-hidden size={14} strokeWidth={2} className="mt-0.5 shrink-0 text-[#6b7280]" />
          <span>{text}</span>
        </p>
      ))}

      {lines.length > 0 ? (
        <div
          className="flex items-start gap-2 border-0 border-t border-solid border-[#f0f0f0] pt-4"
          data-testid="job-estimate"
        >
          <Clock aria-hidden size={16} strokeWidth={2} className="mt-[3px] shrink-0 text-[#6b7280]" />
          <p className="!m-0 text-sm leading-[22px] text-[#1e1e1e]">{lines.join(' ')}</p>
        </div>
      ) : null}
    </section>
  )
}
