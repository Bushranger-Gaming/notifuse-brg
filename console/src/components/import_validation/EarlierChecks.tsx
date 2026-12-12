import { Link } from '@tanstack/react-router'
import { Button, Empty, Skeleton } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { EmailValidationJob } from '../../services/api/emailValidation'
import { useIsNarrow } from '../../hooks/useIsNarrow'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { NO_DATA, formatCount } from '../../lib/format'
import { Notice } from './Notice'
import { Card } from './CheckParts'
import { useCheckJobs } from './checkHooks'
import { useCheckStatusLabel } from './checkWords'
import { useReportDownload } from './useReportDownload'
import {
  anyNotChecked,
  isActive,
  jobProgressPercent,
  jobStatus,
  jobTotals,
  nextCheckAt,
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

const CELL = 'h-14 px-2 align-middle text-xs leading-[18px] text-[#1e1e1e]'
const HEAD = 'h-9 px-2 text-left align-middle text-xs font-semibold leading-[18px] text-[#334155]'
const HEAD_RULE = 'border-0 border-b border-solid border-[#e5e7eb]'
const ROW_RULE = 'border-0 border-b border-solid border-[#f0f0f0]'
const NUMBER = 'text-right tabular-nums'

/** The link that opens one check's results, styled as the small buttons beside it. */
function ResultsLink({ workspaceId, job }: { workspaceId: string; job: EmailValidationJob }) {
  const { t } = useLingui()
  const name = job.name
  return (
    <Link
      to="/console/workspace/$workspaceId/contacts/import/check"
      params={{ workspaceId }}
      search={{ job: job.id }}
      aria-label={t`Open the results of ${name}`}
      className="inline-flex h-6 items-center rounded-md border border-solid border-[#d9d9d9] bg-white px-2 text-sm leading-[22px] !font-normal !text-[#1e1e1e] no-underline hover:!border-[#7763f1] hover:!text-[#7763f1]"
      data-testid={`open-check-${job.id}`}
    >
      {t`Results`}
    </Link>
  )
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

function StatusCell({ job, timezone }: { job: EmailValidationJob; timezone: string }) {
  const { t } = useLingui()
  const label = useCheckStatusLabel()(job)
  const status = jobStatus(job)
  const name = job.name
  const nextStart = nextCheckAt(job)
  const nextCheck = nextStart ? formatDayAndClock(nextStart, timezone) : ''
  return (
    <div className="flex flex-col gap-0.5">
      <div className="flex items-center gap-1.5">
        <span aria-hidden className={`inline-block size-2 shrink-0 rounded-full ${DOT_COLOR[status.kind]}`} />
        <span className="text-xs leading-[18px] text-[#1e1e1e]">{label}</span>
      </div>
      {isActive(job) ? <ProgressBar percent={jobProgressPercent(job)} label={t`Progress of ${name}`} /> : null}
      {nextStart ? (
        <span className="text-xs leading-[18px] text-[#5f6775]">{t`Next check ${nextCheck}`}</span>
      ) : null}
    </div>
  )
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex flex-col gap-0.5">
      <span className="text-xs leading-[18px] text-[#5f6775]">{label}</span>
      <span className="text-sm font-semibold leading-[22px] tabular-nums text-[#1e1e1e]">{value}</span>
    </div>
  )
}

interface ListProps {
  workspaceId: string
  jobs: EmailValidationJob[]
  timezone: string
  now: number
  busy: string | null
  onReport: (job: EmailValidationJob) => void
}

function ReportButton({ job, busy, onReport }: { job: EmailValidationJob; busy: string | null; onReport: (job: EmailValidationJob) => void }) {
  const { t } = useLingui()
  const name = job.name
  const partial = isActive(job)
  return (
    <Button
      size="small"
      loading={busy === job.id}
      onClick={() => onReport(job)}
      aria-label={partial ? t`Download the partial report of ${name}` : t`Download the report of ${name}`}
    >
      {partial ? t`Partial report (CSV)` : t`Report (CSV)`}
    </Button>
  )
}

function ChecksTable({ workspaceId, jobs, timezone, now, busy, onReport }: ListProps) {
  const { t } = useLingui()
  const showNotChecked = anyNotChecked(jobs)
  return (
    <div tabIndex={0} role="region" aria-label={t`Earlier checks`} className="w-full overflow-x-auto" data-testid="checks-table">
      <table className="w-full min-w-max border-separate border-spacing-0 text-xs">
        <thead>
          <tr>
            <th className={`${HEAD} ${HEAD_RULE} w-[210px]`}>{t`Check`}</th>
            <th className={`${HEAD} ${HEAD_RULE} w-[220px]`}>{t`Status`}</th>
            <th className={`${HEAD} ${HEAD_RULE} w-[110px]`}>{t`Started`}</th>
            <th className={`${HEAD} ${HEAD_RULE} w-[76px]`}>{t`By`}</th>
            <th className={`${HEAD} ${HEAD_RULE} ${NUMBER} w-[84px]`}>{t`Addresses`}</th>
            <th className={`${HEAD} ${HEAD_RULE} ${NUMBER} w-[72px]`}>{t`Passed`}</th>
            <th className={`${HEAD} ${HEAD_RULE} ${NUMBER} w-[76px]`}>{t`Rejected`}</th>
            <th className={`${HEAD} ${HEAD_RULE} ${NUMBER} w-[76px]`}>{t`Skipped`}</th>
            {showNotChecked ? <th className={`${HEAD} ${HEAD_RULE} ${NUMBER} w-[96px]`}>{t`Not checked`}</th> : null}
            <th className={`${HEAD} ${HEAD_RULE} w-[190px]`}>
              <span className="sr-only">{t`Open and download`}</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {jobs.map((job) => {
            const totals = jobTotals(job.counts)
            return (
              <tr key={job.id} className="hover:bg-[#f9f9f9]" data-testid="check-row">
                <td className={`${CELL} ${ROW_RULE} font-semibold`}>
                  <span className="block max-w-[194px] truncate" title={job.name}>
                    {job.name}
                  </span>
                </td>
                <td className={`${CELL} ${ROW_RULE}`}>
                  <StatusCell job={job} timezone={timezone} />
                </td>
                <td className={`${CELL} ${ROW_RULE} whitespace-nowrap`}>
                  {formatStarted(job.created_at, timezone, new Date(now))}
                </td>
                <td className={`${CELL} ${ROW_RULE}`}>
                  <span className="block max-w-[60px] truncate" title={job.created_by}>
                    {startedByName(job.created_by) || NO_DATA}
                  </span>
                </td>
                <td className={`${CELL} ${ROW_RULE} ${NUMBER}`}>{formatCount(totals.staged)}</td>
                <td className={`${CELL} ${ROW_RULE} ${NUMBER}`}>{formatCount(totals.passed)}</td>
                <td className={`${CELL} ${ROW_RULE} ${NUMBER}`}>{formatCount(totals.rejected)}</td>
                <td className={`${CELL} ${ROW_RULE} ${NUMBER}`}>{formatCount(totals.skipped)}</td>
                {showNotChecked ? (
                  <td className={`${CELL} ${ROW_RULE} ${NUMBER}`}>
                    {totals.notChecked > 0 ? formatCount(totals.notChecked) : NO_DATA}
                  </td>
                ) : null}
                <td className={`${CELL} ${ROW_RULE}`}>
                  <div className="flex items-center justify-end gap-2">
                    <ResultsLink workspaceId={workspaceId} job={job} />
                    <ReportButton job={job} busy={busy} onReport={onReport} />
                  </div>
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

function ChecksCards({ workspaceId, jobs, timezone, now, busy, onReport }: ListProps) {
  const { t } = useLingui()
  return (
    <ul className="!m-0 flex list-none flex-col gap-3 p-0" data-testid="checks-cards">
      {jobs.map((job) => {
        const totals = jobTotals(job.counts)
        const meta = [formatStarted(job.created_at, timezone, new Date(now)), startedByName(job.created_by)].filter(
          (part) => part !== ''
        )
        return (
          <li key={job.id} className="flex flex-col gap-3 rounded-md border border-solid border-[#e5e7eb] bg-white p-4" data-testid="check-card">
            <div className="flex flex-col gap-1.5">
              <span className="break-words text-sm font-medium leading-[22px] text-[#1e1e1e]">{job.name}</span>
              <StatusCell job={job} timezone={timezone} />
              <span className="text-xs leading-[18px] text-[#5f6775]">{meta.join(' · ')}</span>
            </div>
            <div className="h-px bg-[#f0f0f0]" />
            <div className="flex flex-wrap gap-x-6 gap-y-2">
              <Stat label={t`Addresses`} value={formatCount(totals.staged)} />
              <Stat label={t`Passed`} value={formatCount(totals.passed)} />
              <Stat label={t`Rejected`} value={formatCount(totals.rejected)} />
              <Stat label={t`Skipped`} value={formatCount(totals.skipped)} />
              {totals.notChecked > 0 ? <Stat label={t`Not checked`} value={formatCount(totals.notChecked)} /> : null}
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <ResultsLink workspaceId={workspaceId} job={job} />
              <ReportButton job={job} busy={busy} onReport={onReport} />
            </div>
          </li>
        )
      })}
    </ul>
  )
}

/**
 * The earlier checks of the workspace, newest first, with their totals. No address is listed
 * here: a check's addresses are in its results and its report. While a check runs the list is read
 * again every few seconds, in one request.
 */
export function EarlierChecks({ workspaceId }: { workspaceId: string }) {
  const { t } = useLingui()
  const timezone = useWorkspaceTimezone(workspaceId)
  const isNarrow = useIsNarrow()
  const { data: jobs, isLoading, isError, error, refetch, dataUpdatedAt } = useCheckJobs(workspaceId)
  const { busy, download } = useReportDownload(workspaceId)

  if (isLoading) {
    return (
      <div data-testid="checks-loading" aria-busy="true">
        <Skeleton active paragraph={{ rows: 3 }} />
      </div>
    )
  }
  if (isError || !jobs) {
    return (
      <Notice
        tone="error"
        title={t`The earlier checks could not be loaded`}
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
  const now = dataUpdatedAt || Date.now()
  const listProps: ListProps = { workspaceId, jobs, timezone, now, busy, onReport: (job) => void download(job) }

  return (
    <Card
      title={t`Earlier checks`}
      description={t`The addresses of a check are in its results and its report, never in this list.`}
      testId="earlier-checks"
    >
      <div className="flex items-center gap-2 text-xs leading-[18px]" data-testid="checks-summary">
        <span className="text-[#4b5563]">{t`${plural(jobs.length, { one: '# check', other: '# checks' })}`}</span>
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
          description={t`No checks yet. Paste a list or choose a file above to run one.`}
          data-testid="checks-empty"
        />
      ) : isNarrow ? (
        <ChecksCards {...listProps} />
      ) : (
        <ChecksTable {...listProps} />
      )}
    </Card>
  )
}
