import { useLayoutEffect, useRef, useState } from 'react'
import { Link, useParams } from '@tanstack/react-router'
import { Button, Empty, Skeleton, message } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { Info } from 'lucide-react'
import {
  downloadEmailValidationReport,
  type EmailValidationJob
} from '../../services/api/emailValidation'
import type { List } from '../../services/api/types'
import { useIsNarrow } from '../../hooks/useIsNarrow'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { downloadBlob } from '../../lib/download'
import { NO_DATA, formatCount } from '../../lib/format'
import { Notice } from './Notice'
import { useImportJobs, useImportLists } from './hooks'
import {
  optionalFigures,
  type OptionalFigure,
  isActive,
  jobDurationMs,
  nextCheckAt,
  jobProgressPercent,
  jobStatus,
  jobTotals,
  splitDuration,
  startedByName,
  type JobStatusKind
} from './jobDisplay'
import { formatDayAndClock, formatStarted } from './time'

const DOT_COLOR: Record<JobStatusKind, string> = {
  running: 'bg-[#1677ff]',
  waiting: 'bg-[#1677ff]',
  paused: 'bg-[#fa8c16]',
  finished: 'bg-[#52c41a]',
  cancelled: 'bg-[#bfbfbf]'
}

/** The name of an import, as the link to its page. */
function JobLink({ job, workspaceId, className }: { job: EmailValidationJob; workspaceId: string; className: string }) {
  return (
    <Link
      to="/console/workspace/$workspaceId/contacts/import/jobs/$jobId"
      params={{ workspaceId, jobId: job.id }}
      className={className}
      title={job.name}
      data-testid="job-link"
    >
      {job.name}
    </Link>
  )
}

/** The words of a job's state, and of why a running job is not moving. */
function useStatusLabel() {
  const { t } = useLingui()
  return (job: EmailValidationJob): string => {
    const status = jobStatus(job)
    switch (status.kind) {
      case 'finished':
        return t`Finished`
      case 'cancelled':
        return t`Cancelled`
      case 'paused':
        return t`Paused`
      case 'running':
        return t`Running`
      default:
        switch (status.reason) {
          case 'validator_off':
            return t`Waiting: validator off`
          case 'validator_unreachable':
            return t`Waiting: validator not answering`
          case 'daily_cap':
            return t`Waiting for the daily cap`
          case 'queued':
            return t`Queued behind another import`
          case 'microsoft_stopped':
            return t`Waiting: Microsoft stopped`
          case 'provider_paused':
            return t`Waiting: provider paused`
          case 'waiting_for_retry':
            return t`Waiting for the next try`
          case 'probe_ip_listed':
            return t`Waiting: validator on a block list`
          case 'control_inbox_failed':
            return t`Waiting: validator test failed`
          case 'port_25_stalls':
            return t`Waiting: servers resting`
          default:
            return t`Waiting`
        }
    }
  }
}

/** A duration in the units the history uses: "4 min", "3 h 05 m", "1 d 10 h". */
function useDurationText() {
  const { t } = useLingui()
  return (ms: number): string => {
    const { days, hours, minutes } = splitDuration(ms)
    if (days > 0) return t`${days} d ${hours} h`
    if (hours > 0) {
      const paddedMinutes = String(minutes).padStart(2, '0')
      return t`${hours} h ${paddedMinutes} m`
    }
    if (minutes > 0) return t`${minutes} min`
    return t`Under 1 min`
  }
}

function ProgressBar({ percent, label }: { percent: number; label: string }) {
  return (
    <div className="flex items-center gap-1.5">
      <div
        role="progressbar"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percent}
        className="flex h-1 w-[70px] items-start rounded-sm bg-[#f0f0f0]"
      >
        <div className="h-1 rounded-sm bg-[#7763f1]" style={{ width: `${percent}%` }} />
      </div>
      <span className="text-xs leading-[18px] text-[#5f6775]">{percent}%</span>
    </div>
  )
}

interface StatusCellProps {
  job: EmailValidationJob
  timezone: string
}

function StatusCell({ job, timezone }: StatusCellProps) {
  const { t } = useLingui()
  const label = useStatusLabel()(job)
  const status = jobStatus(job)
  const active = isActive(job)
  const percent = jobProgressPercent(job)
  const nextStart = nextCheckAt(job)
  const name = job.name
  const nextCheck = nextStart ? formatDayAndClock(nextStart, timezone) : ''
  const kept = formatCount(job.counts.inserted)
  return (
    <div className="flex flex-col gap-0.5">
      <div className="flex items-center gap-1.5">
        <span
          aria-hidden
          className={`inline-block size-2 shrink-0 rounded-full ${DOT_COLOR[status.kind]}`}
        />
        <span className="text-xs leading-[18px] text-[#1e1e1e]">{label}</span>
      </div>
      {active ? <ProgressBar percent={percent} label={t`Progress of ${name}`} /> : null}
      {nextStart ? (
        <span className="text-xs leading-[18px] text-[#5f6775]">
          {t`Next check ${nextCheck}`}
        </span>
      ) : null}
      {status.kind === 'cancelled' ? (
        <span className="text-xs leading-[18px] text-[#5f6775]">
          {t`${kept} kept in the list`}
        </span>
      ) : null}
    </div>
  )
}

interface ReportButtonProps {
  job: EmailValidationJob
  /** The table's small button (24px, 12px text); the cards keep the full-size one. */
  compact?: boolean
  onDownload: (job: EmailValidationJob) => Promise<void>
  busy: boolean
}

function ReportButton({ job, onDownload, busy, compact }: ReportButtonProps) {
  const { t } = useLingui()
  const partial = isActive(job)
  const name = job.name
  return (
    <Button
      size={compact ? 'small' : 'middle'}
      className={compact ? '!h-6 !px-[7px] !text-xs' : undefined}
      loading={busy}
      onClick={() => void onDownload(job)}
      aria-label={
        partial ? t`Download the partial report of ${name}` : t`Download the report of ${name}`
      }
    >
      {partial ? t`Partial report (CSV)` : t`Report (CSV)`}
    </Button>
  )
}

interface RowContext {
  workspaceId: string
  timezone: string
  listNames: Map<string, string>
  now: number
}

function listText(job: EmailValidationJob, context: RowContext): string {
  const names = job.list_ids.map((id) => context.listNames.get(id) ?? id)
  return names.length > 0 ? names.join(', ') : NO_DATA
}

const CELL = 'h-14 px-2 align-middle text-xs leading-[18px] text-[#1e1e1e]'
const HEAD = 'h-9 px-2 text-left align-middle text-xs font-semibold leading-[18px] text-[#334155]'
const GROUP = 'h-6 px-2 text-left align-middle text-xs font-semibold leading-[18px] text-[#5f6775]'
const HEAD_RULE = 'border-0 border-b border-solid border-[#e5e7eb]'
const NUMBER = 'text-right tabular-nums'
// The mode is the same on every row until warm imports have a record, so it gives way first: below
// 1536px the numbers people come for (staged, passed, rejected, skipped) have the room.
const MODE_COLUMN = 'hidden 2xl:table-cell'
// Pinned cells are opaque, or the columns that scroll under them show through.
const PIN_LEFT = 'sticky left-0 z-[2] bg-[#f9f9f9]'
const PIN_RIGHT = 'sticky right-0 z-[2] bg-[#f9f9f9]'

/**
 * The history on a wide screen: a table that is as wide as its columns need and scrolls sideways
 * inside its own box, with the file name pinned on the left and the report on the right.
 */
function ImportsTable({
  jobs,
  context,
  onDownload,
  downloading
}: {
  jobs: EmailValidationJob[]
  context: RowContext
  onDownload: (job: EmailValidationJob) => Promise<void>
  downloading: string | null
}) {
  const { t } = useLingui()
  const durationText = useDurationText()
  const optional = optionalFigures(jobs)
  const optionalLabel: Record<OptionalFigure, string> = {
    notChecked: t`Not checked`,
    alreadyInCrm: t`Already in CRM`,
    suppressed: t`Suppressed`
  }
  const box = useRef<HTMLDivElement>(null)
  // The edge of a pinned column shows a shadow only while something scrolls under it.
  const [scroll, setScroll] = useState({ left: false, right: false })
  const measure = () => {
    const element = box.current
    if (!element) return
    const left = element.scrollLeft > 1
    const right = element.scrollLeft + element.clientWidth < element.scrollWidth - 1
    setScroll((previous) => (previous.left === left && previous.right === right ? previous : { left, right }))
  }
  useLayoutEffect(measure)

  const totalColumns = 4 + optional.length
  const leftShadow = scroll.left ? 'shadow-[6px_0_6px_-6px_rgba(0,0,0,0.12)]' : ''
  const rightShadow = scroll.right ? 'shadow-[-6px_0_6px_-6px_rgba(0,0,0,0.12)]' : ''

  return (
    <div
      ref={box}
      onScroll={measure}
      tabIndex={0}
      role="region"
      aria-label={t`Imports`}
      className="w-full overflow-x-auto"
      data-testid="imports-table"
    >
      <table className="w-full min-w-max border-separate border-spacing-0 text-xs">
        <thead>
          <tr>
            <th className={`${GROUP} w-[180px] ${PIN_LEFT} ${leftShadow}`}>
              {t`Import`}
            </th>
            <th colSpan={4} />
            <th className={MODE_COLUMN} />
            <th colSpan={totalColumns} className={GROUP}>
              {t`Totals`}
            </th>
            <th />
            <th className={`${PIN_RIGHT} ${rightShadow} w-[128px]`} />
          </tr>
          <tr>
            <th className={`${HEAD} ${PIN_LEFT} ${leftShadow} ${HEAD_RULE}`}>{t`File`}</th>
            <th className={`${HEAD} ${HEAD_RULE} w-[176px]`}>{t`Status`}</th>
            <th className={`${HEAD} ${HEAD_RULE} w-[94px]`}>{t`Started`}</th>
            <th className={`${HEAD} ${HEAD_RULE} w-[64px]`}>{t`By`}</th>
            <th className={`${HEAD} ${HEAD_RULE} w-[124px]`}>{t`List`}</th>
            <th className={`${HEAD} ${HEAD_RULE} ${MODE_COLUMN} w-[110px]`}>{t`Mode`}</th>
            <th className={`${HEAD} ${HEAD_RULE} ${NUMBER} w-[60px]`}>{t`Staged`}</th>
            <th className={`${HEAD} ${HEAD_RULE} ${NUMBER} w-[60px]`}>{t`Passed`}</th>
            <th className={`${HEAD} ${HEAD_RULE} ${NUMBER} w-[64px]`}>{t`Rejected`}</th>
            <th className={`${HEAD} ${HEAD_RULE} ${NUMBER} w-[60px]`}>{t`Skipped`}</th>
            {optional.map((figure) => (
              <th key={figure} className={`${HEAD} ${HEAD_RULE} ${NUMBER} w-[96px]`}>
                {optionalLabel[figure]}
              </th>
            ))}
            <th className={`${HEAD} ${HEAD_RULE} w-[124px]`}>{t`Duration`}</th>
            <th className={`${PIN_RIGHT} ${rightShadow} ${HEAD_RULE}`}>
              <span className="sr-only">{t`Report (CSV)`}</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {jobs.map((job) => {
            const totals = jobTotals(job.counts)
            const ms = jobDurationMs(job, context.now)
            const elapsed = ms === null ? '' : durationText(ms)
            const list = listText(job, context)
            const row = 'border-0 border-b border-solid border-[#f0f0f0]'
            return (
              <tr key={job.id} className="group hover:bg-[#f9f9f9]">
                <td className={`${CELL} ${row} ${PIN_LEFT} ${leftShadow} font-semibold`}>
                  <JobLink
                    job={job}
                    workspaceId={context.workspaceId}
                    className="block max-w-[164px] truncate !font-semibold !text-[#1e1e1e] hover:!text-[#7763f1]"
                  />
                </td>
                <td className={`${CELL} ${row}`}>
                  <StatusCell job={job} timezone={context.timezone} />
                </td>
                <td className={`${CELL} ${row} whitespace-nowrap`}>
                  {formatStarted(job.created_at, context.timezone, new Date(context.now))}
                </td>
                <td className={`${CELL} ${row}`}>
                  <span className="block max-w-[48px] truncate" title={job.created_by}>
                    {startedByName(job.created_by) || NO_DATA}
                  </span>
                </td>
                <td className={`${CELL} ${row}`}>
                  <span className="block max-w-[108px] truncate" title={list}>
                    {list}
                  </span>
                </td>
                <td className={`${CELL} ${row} ${MODE_COLUMN} whitespace-nowrap`}>{t`Cold (verified)`}</td>
                <td className={`${CELL} ${row} ${NUMBER}`}>{formatCount(totals.staged)}</td>
                <td className={`${CELL} ${row} ${NUMBER}`}>{formatCount(totals.passed)}</td>
                <td className={`${CELL} ${row} ${NUMBER}`}>{formatCount(totals.rejected)}</td>
                <td className={`${CELL} ${row} ${NUMBER}`}>{formatCount(totals.skipped)}</td>
                {optional.map((figure) => (
                  <td key={figure} className={`${CELL} ${row} ${NUMBER}`}>
                    {totals[figure] > 0 ? formatCount(totals[figure]) : NO_DATA}
                  </td>
                ))}
                <td className={`${CELL} ${row} whitespace-nowrap`}>
                  {ms === null ? NO_DATA : isActive(job) ? t`${elapsed} so far` : elapsed}
                </td>
                <td className={`${CELL} ${row} ${PIN_RIGHT} ${rightShadow} text-right`}>
                  <ReportButton compact job={job} onDownload={onDownload} busy={downloading === job.id} />
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex flex-col gap-0.5">
      <span className="text-xs leading-[18px] text-[#5f6775]">{label}</span>
      <span className="text-sm font-semibold leading-[22px] text-[#1e1e1e]">{value}</span>
    </div>
  )
}

/** The history on a narrow screen: one card per import. */
function ImportsCards({
  jobs,
  context,
  onDownload,
  downloading
}: {
  jobs: EmailValidationJob[]
  context: RowContext
  onDownload: (job: EmailValidationJob) => Promise<void>
  downloading: string | null
}) {
  const { t } = useLingui()
  const durationText = useDurationText()
  const statusLabel = useStatusLabel()
  return (
    <ul className="!m-0 flex list-none flex-col gap-3 p-0" data-testid="imports-cards">
      {jobs.map((job) => {
        const status = jobStatus(job)
        const totals = jobTotals(job.counts)
        const active = isActive(job)
        const ms = jobDurationMs(job, context.now)
        const nextStart = nextCheckAt(job)
        const name = job.name
        const nextCheck = nextStart ? formatDayAndClock(nextStart, context.timezone) : ''
        const kept = formatCount(job.counts.inserted)
        const elapsed = ms === null ? '' : durationText(ms)
        const meta = [
          formatStarted(job.created_at, context.timezone, new Date(context.now)),
          startedByName(job.created_by),
          elapsed === '' ? '' : active ? t`${elapsed} so far` : elapsed
        ].filter((part) => part !== '')
        return (
          <li
            key={job.id}
            className="flex flex-col gap-3 rounded-md border border-solid border-[#e5e7eb] bg-white p-4"
          >
            <div className="flex flex-col gap-1.5">
              <JobLink
                job={job}
                workspaceId={context.workspaceId}
                className="break-words text-sm !font-medium leading-[22px] !text-[#1e1e1e] hover:!text-[#7763f1]"
              />
              <div className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
                <span
                  aria-hidden
                  className={`inline-block size-2 shrink-0 rounded-full ${DOT_COLOR[status.kind]}`}
                />
                <span className="text-xs leading-[18px] text-[#1e1e1e]">{statusLabel(job)}</span>
                {active ? (
                  <ProgressBar percent={jobProgressPercent(job)} label={t`Progress of ${name}`} />
                ) : null}
                {status.kind === 'cancelled' ? (
                  <span className="text-xs leading-[18px] text-[#5f6775]">
                    {t`${kept} kept in the list`}
                  </span>
                ) : null}
              </div>
              {nextStart ? (
                <span className="text-xs leading-[18px] text-[#5f6775]">
                  {t`Next check ${nextCheck}`}
                </span>
              ) : null}
              <span className="text-xs leading-[18px] text-[#5f6775]">
                {t`Cold (verified)`} · {listText(job, context)}
              </span>
            </div>
            <div className="h-px bg-[#f0f0f0]" />
            <div className="flex flex-wrap gap-x-6 gap-y-2">
              <Stat label={t`Staged`} value={formatCount(totals.staged)} />
              <Stat label={t`Passed`} value={formatCount(totals.passed)} />
              <Stat label={t`Rejected`} value={formatCount(totals.rejected)} />
              <Stat label={t`Skipped`} value={formatCount(totals.skipped)} />
              {totals.notChecked > 0 ? (
                <Stat label={t`Not checked`} value={formatCount(totals.notChecked)} />
              ) : null}
              {totals.alreadyInCrm > 0 ? (
                <Stat label={t`Already in CRM`} value={formatCount(totals.alreadyInCrm)} />
              ) : null}
              {totals.suppressed > 0 ? (
                <Stat label={t`Suppressed`} value={formatCount(totals.suppressed)} />
              ) : null}
            </div>
            <span className="text-xs leading-[18px] text-[#5f6775]">{meta.join(' · ')}</span>
            <div>
              <ReportButton job={job} onDownload={onDownload} busy={downloading === job.id} />
            </div>
          </li>
        )
      })}
    </ul>
  )
}

/**
 * The Imports tab: every upload of the workspace, newest first, with its state and its totals.
 * It lists no address. While an import runs it is read again every few seconds, in one request.
 */
export function ImportsTab() {
  const { t } = useLingui()
  const { workspaceId } = useParams({ from: '/console/workspace/$workspaceId' })
  const timezone = useWorkspaceTimezone(workspaceId)
  const isNarrow = useIsNarrow()
  const { data: jobs, isLoading, isError, error, refetch, dataUpdatedAt } = useImportJobs(workspaceId)
  const { data: lists } = useImportLists(workspaceId)
  const [downloading, setDownloading] = useState<string | null>(null)

  const listNames = new Map<string, string>((lists ?? []).map((list: List) => [list.id, list.name]))
  // The clock the durations count to: the moment the history was last read, so a table that is
  // not being read again does not tick on its own.
  const context: RowContext = { workspaceId, timezone, listNames, now: dataUpdatedAt || Date.now() }

  const onDownload = async (job: EmailValidationJob) => {
    setDownloading(job.id)
    try {
      const file = await downloadEmailValidationReport(workspaceId, job.id)
      downloadBlob(file.blob, file.filename ?? `${job.name}-report.csv`)
    } catch (failure) {
      message.error(failure instanceof Error ? failure.message : t`The report could not be downloaded`)
    } finally {
      setDownloading(null)
    }
  }

  if (isLoading) {
    return (
      <div data-testid="imports-loading" aria-busy="true">
        <Skeleton active paragraph={{ rows: 5 }} />
      </div>
    )
  }

  if (isError || !jobs) {
    return (
      <Notice
        tone="error"
        title={t`The imports could not be loaded`}
        actions={
          <Button size="small" onClick={() => void refetch()}>
            {t`Try again`}
          </Button>
        }
      >
        {error instanceof Error ? error.message : null}
      </Notice>
    )
  }

  const running = jobs.filter((job) => job.state === 'running').length

  return (
    <div className="flex flex-col gap-4" data-testid="imports-tab">
      <div className="flex items-center gap-2 text-xs leading-[18px]" data-testid="imports-summary">
        <span className="text-[#4b5563]">
          {t`${plural(jobs.length, { one: '# import', other: '# imports' })}`}
        </span>
        {running > 0 ? (
          <>
            <span aria-hidden className="text-[#6b7280]">
              ·
            </span>
            <span className="text-[#0958d9]">{t`${running} running`}</span>
          </>
        ) : null}
      </div>

      {jobs.length === 0 ? (
        <Empty
          image={Empty.PRESENTED_IMAGE_SIMPLE}
          description={t`No imports yet. Use Import contacts to start one.`}
          data-testid="imports-empty"
        />
      ) : isNarrow ? (
        <ImportsCards
          jobs={jobs}
          context={context}
          onDownload={onDownload}
          downloading={downloading}
        />
      ) : (
        <ImportsTable
          jobs={jobs}
          context={context}
          onDownload={onDownload}
          downloading={downloading}
        />
      )}

      <p className="!m-0 flex max-w-[760px] items-start gap-1.5 text-xs leading-[18px] text-[#5f6775]">
        <Info aria-hidden size={14} strokeWidth={2} className="mt-0.5 shrink-0 text-[#6b7280]" />
        <span>
          {t`Addresses are never listed here. Totals and reasons only; the full report and the rejected file are downloads. A running import shows its addresses in its live feed.`}
        </span>
      </p>
    </div>
  )
}
