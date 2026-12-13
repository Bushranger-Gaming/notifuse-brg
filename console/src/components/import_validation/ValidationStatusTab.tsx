import { useEffect, useRef, type ReactNode } from 'react'
import { useParams } from '@tanstack/react-router'
import { Button, Empty, Skeleton } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { RefreshCw } from 'lucide-react'
import type { EmailValidationStatusBlock } from '../../services/api/emailValidation'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { formatCount } from '../../lib/format'
import { Notice } from './Notice'
import { Card, Figure } from './CheckParts'
import { SettingsLink } from './SettingsLink'
import { StatusDot } from './ValidatorStatusChip'
import { ProblemDetails } from './ProblemDetails'
import { usePlainProblem } from './validatorProblem'
import { blocklistVerdict, capacityPercent, type BlocklistVerdict } from './checkDisplay'
import { useValidationTotals } from './checkHooks'
import { SEGMENT } from './job/feedLook'
import { BrakesNotice } from './job/Brakes'
import { MicrosoftMailStopNotice, MicrosoftRestartedLine } from './job/MicrosoftStop'
import { useLaneResumes, useLaneWhy } from './job/microsoftLane'
import { laneStopped, rejectLines } from './job/jobPage'
import { useReasonLabel } from './job/reasons'
import { useValidatorStatus } from './hooks'
import { validatorState } from './jobDisplay'
import { formatClock, formatStarted, isSameDay } from './time'

/** A moment as it reads in a sentence: the clock time for today, the day and time for an earlier day. */
function useWhen(timezone: string) {
  const { t } = useLingui()
  return (value: string | undefined): string => {
    if (!value) return ''
    const clock = formatClock(value, timezone)
    return isSameDay(value, new Date(), timezone) ? t`today ${clock}` : formatStarted(value, timezone)
  }
}

const VERDICT_DOT: Record<BlocklistVerdict, string> = {
  not_listed: 'bg-[#52c41a]',
  listed: 'bg-[#ff4d4f]',
  cant_tell: 'bg-[#bfbfbf]'
}

/** One labelled line of a card: a small grey label over its value. */
function Line({ label, children, testId }: { label: string; children: ReactNode; testId?: string }) {
  return (
    <div className="flex flex-col gap-0.5" data-testid={testId}>
      <span className="text-xs font-semibold leading-[18px] text-[#5f6775]">{label}</span>
      <div className="text-sm leading-[22px] text-[#1e1e1e]">{children}</div>
    </div>
  )
}

function ValidatorCard({
  workspaceId,
  status,
  when
}: {
  workspaceId: string
  status: EmailValidationStatusBlock
  when: (value: string | undefined) => string
}) {
  const { t } = useLingui()
  const plainProblem = usePlainProblem()
  const state = validatorState(status)
  let title: string
  switch (state) {
    case 'ok':
      title = t`On and answering`
      break
    case 'off':
      title = t`Switched off`
      break
    case 'not_configured':
      title = t`Not set up`
      break
    case 'test_failed':
      title = t`The last connection test failed`
      break
    default:
      title = t`Not answering`
  }
  const asked = when(status.checked_at)
  const lastSuccess = when(status.last_success_at)
  const version = status.reacher_version ?? ''
  // The server's own words about why it does not answer stay behind Details; the page says it plainly.
  // A worker that stopped on purpose (an answer came by a method that was not chosen) says so first.
  const blocked = status.blocked ?? ''
  const rawProblem =
    blocked ||
    (state === 'unreachable' ? status.reachable_error : state === 'test_failed' ? status.last_test?.error : undefined)
  return (
    <Card title={t`Validator`} description={t`The validator that every check and every cold import asks.`} testId="status-validator">
      <div className="flex items-center gap-2">
        <StatusDot state={state} />
        <span className="text-base font-medium leading-6 text-[#1e1e1e]" data-testid="validator-state">
          {title}
        </span>
      </div>
      {rawProblem ? (
        <div className="flex flex-col gap-1" data-testid="validator-problem">
          <p className="!m-0 text-xs leading-[18px] text-[#4b5563]">
            {blocked ? t`The validator answered by a method other than the one chosen in its settings` : plainProblem(rawProblem)}
          </p>
          <ProblemDetails raw={rawProblem} testId="validator-problem-details" />
        </div>
      ) : null}
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        {version ? <Line label={t`Version`}>{version}</Line> : null}
        {asked ? <Line label={t`Asked`}>{asked}</Line> : null}
        <Line label={t`Last successful check`} testId="last-success">
          {lastSuccess || t`None yet`}
        </Line>
      </div>
      <SettingsLink workspaceId={workspaceId}>{t`Email validation settings`}</SettingsLink>
    </Card>
  )
}

/**
 * What holds part of the validator's work, said once for the whole workspace: the Microsoft checks that stopped
 * themselves (the import page's own words, read by its `readLane`), the providers whose answers are not trusted
 * for now (the import page's notice), and, after an owner started the Microsoft checks again, who and when.
 */
function StatusHolds({ status, timezone }: { status: EmailValidationStatusBlock; timezone: string }) {
  const { t } = useLingui()
  const laneWhy = useLaneWhy()
  const laneResumes = useLaneResumes()
  const restartedLine = useRef<HTMLParagraphElement>(null)
  const lane = status.microsoft_lane
  const stopped = laneStopped(lane)
  const mailLane = status.microsoft_mail_lane
  const mailStopped = laneStopped(mailLane)
  const restarted = Boolean(lane && !stopped && lane.restarted_at)
  const brakes = (status.brakes ?? []).filter((brake) => brake.invalid > 0 && brake.of > 0)
  if (!stopped && !mailStopped && !restarted && brakes.length === 0) return null
  return (
    <div className="flex flex-col gap-3" data-testid="status-holds">
      {stopped && lane ? (
        <Notice
          tone="warn"
          title={mailStopped ? t`The Microsoft checks through the web page stopped` : t`The Microsoft checks stopped`}
          data-testid="status-microsoft-stopped"
        >
          <p className="!m-0">{laneWhy(lane, timezone, mailStopped)}</p>
          <p className="!m-0 mt-1">
            {t`Nobody is lost or rejected because of this.`} {laneResumes(lane, timezone, (status.paused_groups ?? []).includes('microsoft'))}{' '}
            {t`The button is on the page of an import or a check that waits for them.`}
          </p>
        </Notice>
      ) : null}
      {mailStopped && mailLane ? (
        <MicrosoftMailStopNotice lane={mailLane} timezone={timezone} testId="status-microsoft-mail-stopped" />
      ) : null}
      {brakes.length > 0 ? <BrakesNotice brakes={brakes} timezone={timezone} /> : null}
      {restarted && lane ? <MicrosoftRestartedLine lane={lane} timezone={timezone} lineRef={restartedLine} /> : null}
    </div>
  )
}

function BlocklistCard({ status }: { status: EmailValidationStatusBlock }) {
  const { t } = useLingui()
  const lists = status.dnsbl ?? []
  const verdictWords: Record<BlocklistVerdict, string> = {
    not_listed: t`Not listed`,
    listed: t`Listed`,
    cant_tell: t`Can't tell`
  }
  const address = status.probe_ip ?? ''
  return (
    <Card
      title={t`The validator's server on block lists`}
      description={t`Whether the server the validator connects from is on a public block list.`}
      testId="status-blocklists"
    >
      {address ? (
        <Line label={t`Server address`} testId="probe-ip">
          {address}
        </Line>
      ) : null}
      {lists.length === 0 ? (
        <p className="!m-0 text-sm leading-[22px] text-[#5f6775]" data-testid="blocklists-none">
          {t`No block list has been asked yet.`}
        </p>
      ) : (
        <ul className="!m-0 flex list-none flex-col gap-2.5 p-0">
          {lists.map((list) => {
            const verdict = blocklistVerdict(list)
            return (
              <li key={list.zone} className="flex flex-col gap-0.5" data-testid={`blocklist-${list.zone}`}>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-sm leading-[22px] text-[#1e1e1e]">{list.zone}</span>
                  <span className="inline-flex items-center gap-1.5 text-sm font-medium leading-[22px] text-[#1e1e1e]" data-testid="blocklist-verdict">
                    <span aria-hidden className={`inline-block size-2 shrink-0 rounded-full ${VERDICT_DOT[verdict]}`} />
                    {verdictWords[verdict]}
                  </span>
                </div>
                {verdict === 'cant_tell' && list.detail ? (
                  <span className="text-xs leading-[18px] text-[#5f6775]">{list.detail}</span>
                ) : null}
              </li>
            )
          })}
        </ul>
      )}
      <p className="!m-0 text-xs leading-[18px] text-[#5f6775]">
        {t`Can't tell means the list gave no answer we can trust. It does not mean the server is not listed.`}
      </p>
    </Card>
  )
}

function TodayCard({
  status,
  when
}: {
  status: EmailValidationStatusBlock
  when: (value: string | undefined) => string
}) {
  const { t } = useLingui()
  const used = status.probes_today ?? 0
  const capacity = status.daily_capacity ?? 0
  const percent = capacityPercent(used, capacity)
  const usedText = formatCount(used)
  const capacityText = formatCount(capacity)
  const cap = status.daily_cap ?? 0
  const capText = formatCount(cap)
  const resets = status.cap_resets_at ? when(status.cap_resets_at) : ''
  const zone = status.timezone ?? ''
  return (
    <Card title={t`Checks today`} description={t`Mailbox checks started today, against what today allows.`} testId="status-today">
      <div className="flex flex-wrap items-baseline gap-x-2" data-testid="today-figure">
        <span className="text-[24px] font-medium leading-8 tabular-nums text-[#1e1e1e]">{usedText}</span>
        {percent !== null ? (
          <span className="text-sm leading-[22px] text-[#5f6775]">{t`of ${capacityText} today`}</span>
        ) : (
          <span className="text-sm leading-[22px] text-[#5f6775]">{t`today`}</span>
        )}
      </div>
      {percent !== null ? (
        <div
          role="progressbar"
          aria-label={t`Checks used today`}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={percent}
          className="flex h-2 w-full items-start overflow-hidden rounded-sm bg-[#f0f0f0]"
        >
          <div className="h-2 rounded-sm bg-[#7763f1]" style={{ width: `${percent}%` }} />
        </div>
      ) : (
        <p className="!m-0 text-xs leading-[18px] text-[#5f6775]" data-testid="today-no-capacity">
          {t`There is no capacity to measure against: the validator is not set up or is switched off.`}
        </p>
      )}
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <Line label={t`Daily cap`} testId="daily-cap">
          {cap > 0 ? capText : t`No daily cap`}
        </Line>
        {resets ? (
          <Line label={t`The count starts again`} testId="cap-resets">
            {resets}
            {zone ? <span className="text-xs text-[#5f6775]"> · {zone}</span> : null}
          </Line>
        ) : null}
      </div>
    </Card>
  )
}

function LastCard({
  workspaceId,
  status,
  when
}: {
  workspaceId: string
  status: EmailValidationStatusBlock
  when: (value: string | undefined) => string
}) {
  const { t } = useLingui()
  const plainProblem = usePlainProblem()
  const lastTest = status.last_test
  const errorWhen = when(status.last_error_at)
  const testWhen = when(lastTest?.at)
  const lastError = status.last_error ?? ''
  const testStatus = lastTest?.status ?? ''
  // What went wrong is said in plain words; the server's own words are behind Details.
  const problem = lastTest && !lastTest.ok ? plainProblem(lastTest.error) : ''
  const lastErrorPlain = lastError ? plainProblem(lastError) : ''
  return (
    <Card title={t`Last error and last test`} description={t`What went wrong most recently, and how the last connection test ended.`} testId="status-last">
      <Line label={t`Last error`} testId="last-error">
        {lastError ? (
          <span className="flex flex-col gap-0.5">
            <span className="break-words">{lastErrorPlain}</span>
            {errorWhen ? <span className="text-xs text-[#5f6775]">{errorWhen}</span> : null}
            <ProblemDetails raw={lastError} testId="last-error-details" />
          </span>
        ) : (
          <span className="flex items-center gap-2">
            <span aria-hidden className="inline-block size-2 shrink-0 rounded-full bg-[#52c41a]" />
            {t`No error recorded`}
          </span>
        )}
      </Line>
      <div className="h-px w-full bg-[#f0f0f0]" />
      <Line label={t`Last connection test`} testId="last-test">
        {lastTest ? (
          <span className="flex flex-col gap-0.5">
            <span className="flex items-start gap-2">
              <span aria-hidden className={`mt-2 inline-block size-2 shrink-0 rounded-full ${lastTest.ok ? 'bg-[#52c41a]' : 'bg-[#ff4d4f]'}`} />
              {lastTest.ok
                ? testStatus
                  ? t`Passed · ${testStatus}`
                  : t`Passed`
                : t`Failed: ${problem}`}
            </span>
            {testWhen ? <span className="text-xs text-[#5f6775]">{testWhen}</span> : null}
            {!lastTest.ok ? <ProblemDetails raw={lastTest.error} testId="last-test-details" /> : null}
          </span>
        ) : (
          <span className="flex items-center gap-2">
            <span aria-hidden className="inline-block size-2 shrink-0 rounded-full bg-[#bfbfbf]" />
            {t`Never run`}
          </span>
        )}
      </Line>
      <SettingsLink workspaceId={workspaceId}>{t`Test the connection in Email validation settings`}</SettingsLink>
    </Card>
  )
}

function TotalsCard({ workspaceId }: { workspaceId: string }) {
  const { t } = useLingui()
  const reasonLabel = useReasonLabel()
  const { data: totals, isLoading, isError, error, refetch } = useValidationTotals(workspaceId)
  const days = totals?.days ?? 30

  const heading = t`Last ${days} days`
  const description = t`What the validator decided for checks and imports together. Counts only: no address is kept here.`

  if (isLoading) {
    return (
      <Card title={heading} description={description} testId="status-totals">
        <div data-testid="totals-loading" aria-busy="true">
          <Skeleton active paragraph={{ rows: 3 }} />
        </div>
      </Card>
    )
  }
  if (isError || !totals) {
    return (
      <Card title={heading} description={description} testId="status-totals">
        <Notice
          tone="error"
          title={t`The totals could not be loaded`}
          actions={
            <Button size="small" onClick={() => void refetch()}>
              {t`Try again`}
            </Button>
          }
        >
          {error instanceof Error ? error.message : null}
        </Notice>
      </Card>
    )
  }

  const safe = totals.passed_safe ?? 0
  const risky = totals.passed_risky ?? 0
  const delivered = totals.skipped_delivered ?? 0
  const passed = totals.passed ?? safe + risky + delivered
  const notChecked = totals.not_checked ?? 0
  const alreadyInCrm = totals.already_in_crm ?? 0
  const suppressed = totals.suppressed ?? 0
  const rejected = totals.rejected ?? 0
  // The same list as the import page's: the 30 days are read as a job that only has counts.
  const lines = rejectLines({ counts: { rejected }, rejects: totals.rejects_by_reason })
  const safeText = formatCount(safe)
  const riskyText = formatCount(risky)
  const deliveredText = formatCount(delivered)
  const nothing = passed + rejected + notChecked + alreadyInCrm + suppressed === 0

  return (
    <Card title={heading} description={description} testId="status-totals">
      {nothing ? (
        <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t`Nothing was checked in this time.`} data-testid="totals-empty" />
      ) : (
        <>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-3">
            <Figure
              label={t`Passed`}
              value={formatCount(passed)}
              sub={t`${safeText} safe · ${riskyText} risky · ${deliveredText} already delivered`}
              dot={SEGMENT.passed}
              testId="totals-passed"
            />
            {notChecked > 0 ? (
              <Figure
                label={t`Not checked`}
                value={formatCount(notChecked)}
                sub={t`Their provider can't be checked, its checks were off, or it gave no answer twice`}
                dot={SEGMENT.notChecked}
                testId="totals-not-checked"
              />
            ) : null}
            {alreadyInCrm > 0 ? (
              <Figure
                label={t`Already in CRM`}
                value={formatCount(alreadyInCrm)}
                sub={t`Left alone`}
                dot={SEGMENT.alreadyInCrm}
                testId="totals-already-in-crm"
              />
            ) : null}
            {suppressed > 0 ? (
              <Figure
                label={t`Suppressed`}
                value={formatCount(suppressed)}
                sub={t`Not to be mailed`}
                dot={SEGMENT.suppressed}
                testId="totals-suppressed"
              />
            ) : null}
            <Figure label={t`Rejected`} value={formatCount(rejected)} sub={t`Not safe to send to`} dot={SEGMENT.rejected} testId="totals-rejected" />
          </div>
          {lines.length > 0 ? (
            <div className="flex flex-col gap-3" data-testid="totals-rejects">
              <h3 className="!m-0 text-sm font-medium leading-[22px] text-[#1e1e1e]">{t`Rejected by reason`}</h3>
              <ul className="!m-0 grid list-none grid-cols-1 gap-x-8 gap-y-3 p-0 lg:grid-cols-2">
                {lines.map((line) => (
                  <li key={line.code} className="flex flex-col gap-1" data-testid="totals-reject-line">
                    <div className="flex items-baseline justify-between gap-3 text-xs leading-[18px]">
                      <span className="text-[#1e1e1e]">{reasonLabel(line.code) || line.code}</span>
                      <span className="shrink-0 tabular-nums">
                        <span className="font-semibold text-[#1e1e1e]">{formatCount(line.count)}</span>{' '}
                        <span className="text-[#5f6775]">{line.share}%</span>
                      </span>
                    </div>
                    <div aria-hidden className="h-1 w-full rounded-sm bg-[#f0f0f0]">
                      <div className="h-1 rounded-sm bg-[#ff4d4f]" style={{ width: `${line.bar}%` }} />
                    </div>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
        </>
      )}
    </Card>
  )
}

/**
 * The Validation status tab: whether the validator is on and answering, whether its server is on a
 * block list, how much of today it has used, its last error and last connection test, and what it
 * decided over the last 30 days. It holds no address. The connection test itself is in the
 * integration's settings, which this page links to. Read when the tab opens and when asked, never
 * on a timer.
 */
export function ValidationStatusTab() {
  const { t } = useLingui()
  const { workspaceId } = useParams({ from: '/console/workspace/$workspaceId' })
  const timezone = useWorkspaceTimezone(workspaceId)
  const when = useWhen(timezone)
  const statusQuery = useValidatorStatus(workspaceId)
  const totalsQuery = useValidationTotals(workspaceId)
  const { refetch: refetchStatus, dataUpdatedAt } = statusQuery
  const { refetch: refetchTotals } = totalsQuery

  // A status page is read fresh when it opens. The chip above has usually just read it: then this
  // joins that read (or leaves it be) instead of asking twice.
  useEffect(() => {
    if (Date.now() - dataUpdatedAt > 5000) void refetchStatus({ cancelRefetch: false })
    // Only when the tab opens.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const refreshing = statusQuery.isFetching || totalsQuery.isFetching
  const status = statusQuery.data

  return (
    <div className="flex flex-col gap-4" data-testid="validation-status-tab">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="!m-0 max-w-[720px] text-sm leading-[22px] text-[#5f6775]">
          {t`Whether the validator is on and answering, how much of today it has used, and what it decided in the last 30 days.`}
        </p>
        <Button
          size="small"
          icon={<RefreshCw aria-hidden size={14} strokeWidth={2} />}
          loading={refreshing}
          onClick={() => {
            void refetchStatus()
            void refetchTotals()
          }}
          data-testid="status-refresh"
        >
          {t`Refresh`}
        </Button>
      </div>

      {statusQuery.isLoading ? (
        <div data-testid="status-loading" aria-busy="true">
          <Skeleton active paragraph={{ rows: 6 }} />
        </div>
      ) : statusQuery.isError || !status ? (
        <Notice
          tone="error"
          title={t`The validator's status could not be read`}
          data-testid="status-failed"
          actions={
            <Button size="small" onClick={() => void refetchStatus()}>
              {t`Try again`}
            </Button>
          }
        >
          {statusQuery.error instanceof Error ? statusQuery.error.message : null}
        </Notice>
      ) : (
        <>
          <StatusHolds status={status} timezone={timezone} />
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
            <ValidatorCard workspaceId={workspaceId} status={status} when={when} />
            <BlocklistCard status={status} />
            <TodayCard status={status} when={when} />
            <LastCard workspaceId={workspaceId} status={status} when={when} />
          </div>
        </>
      )}

      <TotalsCard workspaceId={workspaceId} />
    </div>
  )
}
