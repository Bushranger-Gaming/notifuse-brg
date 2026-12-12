import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Button, Popconfirm, Segmented, Skeleton, message } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { ArrowLeft, Clock, Info } from 'lucide-react'
import type { EmailValidationJob } from '../../services/api/emailValidation'
import { changeEmailValidationJob } from '../../services/api/emailValidationChecks'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { formatCount, formatPercent } from '../../lib/format'
import { Notice } from './Notice'
import { Card, CountsBar, Figure, SettingsLink } from './CheckParts'
import { CheckRowsTable } from './CheckRowsTable'
import { checkFigures, rejectLines, type RowFilter } from './checkDisplay'
import { checkQueryKeys, useCheckJob } from './checkHooks'
import { useCheckStatusLabel, useReasonWords } from './checkWords'
import { useReportDownload } from './useReportDownload'
import { isActive, jobProgressPercent, jobStatus, nextCheckAt, startedByName, type JobStatusKind } from './jobDisplay'
import { formatDayAndClock } from './time'

const CHIP: Record<JobStatusKind, string> = {
  running: 'border-[#91caff] bg-[#e6f4ff] text-[#0958d9]',
  waiting: 'border-[#91caff] bg-[#e6f4ff] text-[#0958d9]',
  paused: 'border-[#ffd591] bg-[#fff7e6] text-[#ad4e00]',
  finished: 'border-[#b7eb8f] bg-[#f6ffed] text-[#237804]',
  cancelled: 'border-[#d9d9d9] bg-[#fafafa] text-[#595959]'
}

interface CheckViewProps {
  workspaceId: string
  jobId: string
}

/** The back link every state of this view has. */
function BackLink({ workspaceId }: { workspaceId: string }) {
  const { t } = useLingui()
  return (
    <Link
      to="/console/workspace/$workspaceId/contacts/import/check"
      params={{ workspaceId }}
      className="inline-flex items-center gap-1.5 self-start text-sm leading-[22px] !font-normal !text-[#7763f1]"
      data-testid="back-to-check"
    >
      <ArrowLeft aria-hidden size={14} strokeWidth={2} />
      {t`Check a list`}
    </Link>
  )
}

/** Why a running check is not moving, in words, with the server's time where it gave one. */
function WaitingNotice({
  job,
  workspaceId,
  timezone,
  onResume,
  resuming
}: {
  job: EmailValidationJob
  workspaceId: string
  timezone: string
  onResume: () => void
  resuming: boolean
}) {
  const { t } = useLingui()
  const status = jobStatus(job)
  if (status.kind === 'paused') {
    return (
      <Notice
        tone="warn"
        title={t`This check is paused`}
        data-testid="check-waiting"
        actions={
          <Button size="small" loading={resuming} onClick={onResume}>
            {t`Resume`}
          </Button>
        }
      >
        {t`Nothing is checked until you resume. The results so far stay.`}
      </Notice>
    )
  }
  if (status.kind !== 'waiting') return null
  switch (status.reason) {
    case 'validator_off':
      return (
        <Notice
          tone="warn"
          title={t`The validator is switched off`}
          data-testid="check-waiting"
          actions={<SettingsLink workspaceId={workspaceId}>{t`Email validation settings`}</SettingsLink>}
        >
          {t`The free rules decide what they can. A mailbox check waits, and starts by itself when the validator is switched on.`}
        </Notice>
      )
    case 'validator_unreachable':
      return (
        <Notice
          tone="warn"
          title={t`The validator is not answering`}
          data-testid="check-waiting"
          actions={<SettingsLink workspaceId={workspaceId}>{t`Email validation settings`}</SettingsLink>}
        >
          {t`A mailbox check waits and tries again by itself when the validator answers.`}
        </Notice>
      )
    case 'daily_cap': {
      const resets = job.eta?.cap_resets_at ? formatDayAndClock(job.eta.cap_resets_at, timezone) : ''
      return (
        <Notice tone="info" title={t`The daily limit is reached`} data-testid="check-waiting">
          {resets
            ? t`Checking goes on at ${resets}. Nothing is lost.`
            : t`Checking goes on when the daily count starts again. Nothing is lost.`}
        </Notice>
      )
    }
    case 'queued': {
      const ahead = job.eta?.rows_ahead ?? 0
      return (
        <Notice tone="info" title={t`Queued behind earlier work`} data-testid="check-waiting">
          {ahead > 0
            ? t`${plural(ahead, {
                one: '# address of earlier checks and imports is checked first.',
                other: '# addresses of earlier checks and imports are checked first.'
              })}`
            : t`Earlier checks and imports are checked first.`}
        </Notice>
      )
    }
    default:
      return null
  }
}

/** One check: its state, its counters (read again every few seconds while it runs), its rows and its report. */
export function CheckView({ workspaceId, jobId }: CheckViewProps) {
  const { t } = useLingui()
  const queryClient = useQueryClient()
  const timezone = useWorkspaceTimezone(workspaceId)
  const statusLabel = useCheckStatusLabel()
  const reasonWords = useReasonWords()
  const { data, isLoading, isError, error, refetch } = useCheckJob(workspaceId, jobId)
  const { busy, download } = useReportDownload(workspaceId)
  const [filter, setFilter] = useState<RowFilter>('all')
  const [asked, setAsked] = useState(false)
  const heading = useRef<HTMLHeadingElement>(null)

  const job = data?.job
  const active = job ? isActive(job) : false
  const hasJob = job !== undefined

  // The person lands on the check's name, so a screen reader starts there.
  useEffect(() => {
    heading.current?.focus()
  }, [jobId, hasJob])

  // The results read while it ran are stale once it ends: read them again once.
  const wasActive = useRef(false)
  useEffect(() => {
    if (wasActive.current && job && !active) {
      void queryClient.invalidateQueries({ queryKey: checkQueryKeys.rows(workspaceId, jobId) })
    }
    wasActive.current = active
  }, [active, job, jobId, queryClient, workspaceId])

  const act = useMutation({
    mutationFn: (action: 'pause' | 'resume' | 'cancel') => changeEmailValidationJob(action, workspaceId, jobId),
    onSuccess: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: checkQueryKeys.job(workspaceId, jobId) }),
        queryClient.invalidateQueries({ queryKey: checkQueryKeys.jobs(workspaceId) })
      ])
    },
    onError: async (failure) => {
      message.error(failure instanceof Error ? failure.message : t`The check could not be changed`)
      await queryClient.invalidateQueries({ queryKey: checkQueryKeys.job(workspaceId, jobId) })
    }
  })

  if (isLoading) {
    return (
      <div className="flex flex-col gap-4" data-testid="check-loading" aria-busy="true">
        <BackLink workspaceId={workspaceId} />
        <Skeleton active paragraph={{ rows: 5 }} />
      </div>
    )
  }

  if (!job) {
    const notFound = (error as { status?: number } | null)?.status === 404
    return (
      <div className="flex flex-col gap-4" data-testid={notFound ? 'check-not-found' : 'check-failed'}>
        <BackLink workspaceId={workspaceId} />
        {notFound ? (
          <Notice tone="error" title={t`This check does not exist`}>
            {t`It may have been removed, or the address is not right. Open one of the earlier checks from the list.`}
          </Notice>
        ) : (
          <Notice
            tone="error"
            title={t`The check could not be loaded`}
            actions={
              <Button size="small" onClick={() => void refetch()}>
                {t`Try again`}
              </Button>
            }
          >
            {error instanceof Error ? error.message : null}
          </Notice>
        )}
      </div>
    )
  }

  // An upload's job is not a check: the page would call it one, and say nothing was added to a list.
  if (job.kind !== 'check') {
    return (
      <div className="flex flex-col gap-4" data-testid="check-wrong-kind">
        <BackLink workspaceId={workspaceId} />
        <Notice
          tone="info"
          title={t`This is an import, not a check`}
          actions={
            <Link
              to="/console/workspace/$workspaceId/contacts/import"
              params={{ workspaceId }}
              className="text-sm leading-[22px] !font-normal !text-[#7763f1]"
            >
              {t`Open Imports`}
            </Link>
          }
        >
          {t`Imports are listed under Imports. Check a list only shows checks.`}
        </Notice>
      </div>
    )
  }

  const figures = checkFigures(job.counts)
  const status = jobStatus(job)
  const label = statusLabel(job)
  const percent = jobProgressPercent(job)
  const by = startedByName(job.created_by)
  const started = formatDayAndClock(job.created_at, timezone)
  const finished = job.finished_at ? formatDayAndClock(job.finished_at, timezone) : ''
  const nextStart = nextCheckAt(job)
  const nextCheck = nextStart ? formatDayAndClock(nextStart, timezone) : ''
  // The server's estimate of the finish assumes the validator works: with it off or not answering, or the
  // check paused, there is no finish to name.
  const noEstimate =
    status.kind === 'paused' ||
    (status.kind === 'waiting' && (status.reason === 'validator_off' || status.reason === 'validator_unreachable'))
  const estimate = active && !noEstimate && job.eta?.finish_at ? formatDayAndClock(job.eta.finish_at, timezone) : ''
  const name = job.name
  const startedLine = by ? t`Check of a list · started ${started} by ${by}` : t`Check of a list · started ${started}`
  const meta = finished ? `${startedLine} · ${t`finished ${finished}`}` : startedLine
  const safeText = formatCount(figures.safe)
  const riskyText = formatCount(figures.risky)
  const totalText = formatCount(figures.total)
  const checkedText = formatCount(figures.checked)
  const rejects = rejectLines(job.rejects)
  const rejectedText = formatCount(figures.rejected)

  const filterOptions: Array<{ value: RowFilter; label: string }> = [
    { value: 'all', label: t`All` },
    { value: 'passed', label: t`Passed` },
    { value: 'rejected', label: t`Rejected` }
  ]
  if (active || figures.waiting > 0) filterOptions.push({ value: 'waiting', label: t`Waiting` })
  if (figures.cancelled > 0) filterOptions.push({ value: 'cancelled', label: t`Cancelled` })
  const shownFilter = filterOptions.some((option) => option.value === filter) ? filter : 'all'
  // A running check does not re-read its rows on a timer: they are read when the person asks.
  const rowsEnabled = !active || asked

  const summary: ReactNode = (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs leading-[18px] text-[#5f6775]">
      <span className="flex items-center gap-1.5">
        <Info aria-hidden size={14} strokeWidth={2} className="shrink-0 text-[#6b7280]" />
        {t`Nothing was added to any contact list.`}
      </span>
      {nextStart ? (
        <span className="flex items-center gap-1.5" data-testid="check-next">
          <Clock aria-hidden size={14} strokeWidth={2} className="shrink-0 text-[#6b7280]" />
          {t`Next check ${nextCheck}`}
        </span>
      ) : null}
      {estimate ? (
        <span className="flex items-center gap-1.5" data-testid="check-estimate">
          <Clock aria-hidden size={14} strokeWidth={2} className="shrink-0 text-[#6b7280]" />
          {t`Estimated finish ${estimate}`}
        </span>
      ) : null}
    </div>
  )

  return (
    <div className="flex flex-col gap-5" data-testid="check-view">
      <div className="flex flex-col gap-2">
        <BackLink workspaceId={workspaceId} />
        <div className="flex flex-col gap-3 md:flex-row md:items-start md:justify-between">
          <div className="flex min-w-0 flex-col gap-1.5">
            <div className="flex flex-wrap items-center gap-3">
              <h2
                ref={heading}
                tabIndex={-1}
                className="!m-0 break-words text-2xl font-medium leading-8 text-[#1e1e1e] outline-none"
                data-testid="check-name-heading"
              >
                {job.name}
              </h2>
              <span
                className={`inline-flex h-[22px] items-center rounded border border-solid px-2 text-xs leading-5 ${CHIP[status.kind]}`}
                data-testid="check-state"
              >
                {label}
              </span>
            </div>
            <p className="!m-0 text-sm leading-[22px] text-[#5f6775]" data-testid="check-meta">
              {meta}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {job.state === 'running' && status.kind !== 'paused' ? (
              <Button loading={act.isPending && act.variables === 'pause'} onClick={() => act.mutate('pause')}>
                {t`Pause`}
              </Button>
            ) : null}
            {active ? (
              <Popconfirm
                title={t`Cancel this check?`}
                description={t`Addresses not checked yet will never be checked. The results so far and the report stay.`}
                okText={t`Cancel check`}
                cancelText={t`Keep running`}
                okButtonProps={{ danger: true }}
                onConfirm={() => act.mutate('cancel')}
              >
                <Button data-testid="cancel-check">{t`Cancel check`}</Button>
              </Popconfirm>
            ) : null}
            <Button
              loading={busy === job.id}
              onClick={() => void download(job)}
              aria-label={active ? t`Download the partial report of ${name}` : t`Download the report of ${name}`}
              data-testid="check-report"
            >
              {active ? t`Partial report (CSV)` : t`Report (CSV)`}
            </Button>
          </div>
        </div>
        <div className="sr-only" role="status" aria-live="polite">
          {label}
        </div>
      </div>

      {isError ? (
        <Notice
          tone="warn"
          title={t`The numbers could not be refreshed`}
          data-testid="check-refresh-failed"
          actions={
            <Button size="small" onClick={() => void refetch()}>
              {t`Try again`}
            </Button>
          }
        >
          {t`These are the last numbers that came in.`}
        </Notice>
      ) : null}

      <WaitingNotice
        job={job}
        workspaceId={workspaceId}
        timezone={timezone}
        onResume={() => act.mutate('resume')}
        resuming={act.isPending && act.variables === 'resume'}
      />

      <Card testId="check-counts">
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
          <h3 className="!m-0 text-lg font-medium leading-7 text-[#1e1e1e]">
            {job.state === 'finished'
              ? t`${plural(figures.total, { one: '# address checked', other: '# addresses checked' })}`
              : t`${checkedText} of ${totalText} checked`}
          </h3>
          <span className="text-sm leading-[22px] text-[#5f6775]">{percent}%</span>
        </div>
        <CountsBar counts={job.counts} percent={percent} label={t`Progress of ${name}`} />
        <div className="grid grid-cols-2 gap-x-4 gap-y-4 md:grid-cols-3 xl:grid-cols-6">
          <Figure label={t`Addresses`} value={formatCount(figures.total)} testId="figure-total" />
          <Figure
            label={t`Passed`}
            value={formatCount(figures.passed)}
            sub={t`${safeText} safe · ${riskyText} risky`}
            dot="bg-[#52c41a]"
            testId="figure-passed"
          />
          <Figure
            label={t`Already delivered`}
            value={formatCount(figures.delivered)}
            sub={t`Passed without a mailbox check`}
            dot="bg-[#bfbfbf]"
            testId="figure-delivered"
          />
          {figures.notChecked > 0 ? (
            <Figure
              label={t`Not checked`}
              value={formatCount(figures.notChecked)}
              sub={t`Neither passed nor rejected`}
              dot="bg-[#faad14]"
              testId="figure-not-checked"
            />
          ) : null}
          <Figure
            label={t`Rejected`}
            value={formatCount(figures.rejected)}
            sub={t`Would not be added`}
            dot="bg-[#ff4d4f]"
            testId="figure-rejected"
          />
          {active && figures.waiting > 0 ? (
            <Figure
              label={t`Still to check`}
              value={formatCount(figures.waiting)}
              sub={t`Not decided yet`}
              dot="bg-[#1677ff]"
              testId="figure-waiting"
            />
          ) : null}
        </div>
        {figures.notChecked > 0 ? (
          <p className="!m-0 text-xs leading-[18px] text-[#4b5563]" data-testid="not-checked-why">
            {t`Not checked: the mail provider of these addresses does not allow a mailbox check, so they were neither passed nor rejected.`}
          </p>
        ) : null}
        <div className="h-px w-full bg-[#f0f0f0]" />
        {summary}
      </Card>

      {/* Side by side only where the table keeps room for its reasons; below that the rejects come first, full width. */}
      <div className="flex flex-col gap-5 min-[1600px]:flex-row min-[1600px]:items-start">
        {rejects.length > 0 ? (
          <Card
            title={t`Rejects by reason`}
            description={t`${rejectedText} of ${totalText} rejected`}
            testId="check-rejects"
            className="order-1 min-[1600px]:order-2 min-[1600px]:w-[340px] min-[1600px]:shrink-0"
          >
            <ul className="!m-0 grid list-none grid-cols-1 gap-x-8 gap-y-3 p-0 md:grid-cols-2 min-[1600px]:grid-cols-1">
              {rejects.map((line) => (
                <li key={line.code} className="flex flex-col gap-1" data-testid="reject-line">
                  <div className="flex items-baseline justify-between gap-3 text-xs leading-[18px]">
                    <span className="flex items-center gap-2 text-[#1e1e1e]">
                      {reasonWords(line.code)}
                      {line.code === 'typo_domain' ? (
                        <span className="rounded border border-solid border-[#d9d9d9] px-1.5 text-xs text-[#5f6775]">
                          {t`fixable`}
                        </span>
                      ) : null}
                    </span>
                    <span className="shrink-0 tabular-nums">
                      <span className="font-semibold text-[#1e1e1e]">{formatCount(line.count)}</span>{' '}
                      <span className="text-[#5f6775]">{formatPercent(line.percent)}</span>
                    </span>
                  </div>
                  <div aria-hidden className="h-1 w-full rounded-sm bg-[#f0f0f0]">
                    <div className="h-1 rounded-sm bg-[#ff4d4f]" style={{ width: `${line.percent}%` }} />
                  </div>
                </li>
              ))}
            </ul>
          </Card>
        ) : null}

        <Card
          title={t`Results`}
          description={t`The addresses of this check and what became of each. They are here and in the report only.`}
          testId="check-results"
          className="order-2 min-w-0 min-[1600px]:order-1 min-[1600px]:flex-1"
        >
          <div className="flex flex-wrap items-center gap-3">
            <Segmented<RowFilter>
              aria-label={t`Show`}
              value={shownFilter}
              onChange={setFilter}
              options={filterOptions}
              disabled={!rowsEnabled}
            />
            {active && asked ? (
              <Button
                size="small"
                onClick={() =>
                  void queryClient.invalidateQueries({ queryKey: checkQueryKeys.rows(workspaceId, jobId) })
                }
                data-testid="refresh-results"
              >
                {t`Refresh results`}
              </Button>
            ) : null}
          </div>
          {!rowsEnabled ? (
            <div className="flex flex-col items-start gap-2" data-testid="results-on-request">
              <p className="!m-0 text-sm leading-[22px] text-[#4b5563]">
                {t`While the check runs, the counts above update by themselves. The addresses are read when you ask, and when the check ends.`}
              </p>
              <Button onClick={() => setAsked(true)} data-testid="show-results">
                {t`Show results so far`}
              </Button>
            </div>
          ) : (
            <CheckRowsTable workspaceId={workspaceId} jobId={jobId} filter={shownFilter} enabled={rowsEnabled} />
          )}
        </Card>
      </div>
    </div>
  )
}
