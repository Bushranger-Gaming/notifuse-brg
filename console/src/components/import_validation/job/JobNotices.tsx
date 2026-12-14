import { useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Button, message } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import { testEmailValidationConnection } from '../../../services/api/emailValidation'
import type { EmailValidationValidatorSummary } from '../../../services/api/emailValidationJob'
import { useAuth } from '../../../contexts/AuthContext'
import { formatCount } from '../../../lib/format'
import { Notice } from '../Notice'
import { jobStatus } from '../jobDisplay'
import { ProblemDetails } from '../ProblemDetails'
import { SettingsLink } from '../SettingsLink'
import { usePlainProblem } from '../validatorProblem'
import { formatClock, formatDayAndClock } from '../time'
import { BrakesNotice } from './Brakes'
import { MicrosoftMailStopNotice, MicrosoftRestartedLine, MicrosoftStopNotice } from './MicrosoftStop'
import { PausedProviderLines, PausedProviderNotices } from './PausedProviders'
import { SlowProviders } from './SlowProviders'
import {
  isCheckingRules,
  jobEstimate,
  laneStopped,
  mailServerGoesOn,
  microsoftMailWaiting,
  microsoftOtherWaiting,
  microsoftWaiting,
  onlyMailWayStopped,
  onlyMicrosoftLeft,
  otherProvidersLeft,
  showWebStop
} from './jobPage'
import { jobQueryKeys } from './jobHooks'

export interface JobNoticesProps {
  workspaceId: string
  job: EmailValidationJob
  validator: EmailValidationValidatorSummary | undefined
  timezone: string
  /** False where the page says the same per slow provider elsewhere (the "By mail provider" card). */
  slowLines?: boolean
}

/**
 * Why a job that is not finished is not moving, in plain words, with what to do about it. A job
 * that moves has none. Nothing here is a time of the page's own: the next check is the server's.
 */
export function WaitingNotice({ workspaceId, job, validator, timezone }: JobNoticesProps) {
  const { t } = useLingui()
  const queryClient = useQueryClient()
  const { workspaces } = useAuth()
  const [testing, setTesting] = useState(false)
  const status = jobStatus(job)
  const estimate = jobEstimate(job)

  // The server's words about a failure, said in plain words (part 1's sorting); what it said stays behind Details.
  const plainProblem = usePlainProblem()

  const testConnection = async () => {
    setTesting(true)
    try {
      const workspace = workspaces.find((candidate) => candidate.id === workspaceId)
      const integration = (workspace?.integrations ?? []).find(
        (candidate) => candidate.type === 'email_validation'
      )
      const result = await testEmailValidationConnection({
        workspace_id: workspaceId,
        integration_id: integration?.id
      })
      if (result.reachable) {
        message.success(t`The validator answered. The import goes on by itself.`)
      } else {
        message.error(plainProblem(result.error, true))
      }
      await queryClient.invalidateQueries({ queryKey: jobQueryKeys.job(workspaceId, job.id) })
    } catch (failure) {
      message.error(failure instanceof Error ? failure.message : t`The test could not be run.`)
    } finally {
      setTesting(false)
    }
  }

  if (status.kind === 'paused') {
    return (
      <Notice tone="warn" title={t`Paused`} data-testid="notice-paused">
        {job.kind === 'check'
          ? t`Nothing is checked until you resume. The results so far stay.`
          : t`Nothing is checked until you resume. The people already added stay in the list.`}
      </Notice>
    )
  }
  if (isCheckingRules(job)) {
    return (
      <Notice tone="info" title={t`Checking the free rules first`} data-testid="notice-checking-rules">
        {t`The free rules need no mailbox check, so they run first. The mailbox checks follow.`}
      </Notice>
    )
  }
  if (status.kind !== 'waiting') return null

  switch (status.reason) {
    case 'validator_off':
      return (
        <Notice
          tone="warn"
          title={t`Waiting: the validator is switched off`}
          data-testid="notice-validator-off"
          actions={<SettingsLink workspaceId={workspaceId}>{t`Email validation settings`}</SettingsLink>}
        >
          {job.kind === 'check'
            ? t`Nothing is checked until it is switched on again. The check goes on by itself when it is.`
            : t`Nothing is checked until it is switched on again. The import goes on by itself when it is.`}
        </Notice>
      )
    case 'validator_unreachable': {
      const lastTest = validator?.last_test
      const when = lastTest?.at ? formatClock(lastTest.at, timezone) : ''
      // The worker stopped on purpose (an answer came by a method that was not chosen): only a passing test clears it.
      const blocked = validator?.blocked ?? ''
      const raw = blocked || validator?.last_error || validator?.last_test?.error || ''
      const plain = blocked
        ? t`The validator answered by a method other than the one chosen in its settings`
        : plainProblem(raw)
      return (
        <Notice
          tone="error"
          title={t`Waiting: the validator is not answering`}
          data-testid="notice-validator-unreachable"
          actions={
            <>
              <Button size="small" loading={testing} onClick={() => void testConnection()} data-testid="test-connection">
                {t`Test connection`}
              </Button>
              <SettingsLink workspaceId={workspaceId}>{t`Email validation settings`}</SettingsLink>
            </>
          }
        >
          {plain}.{' '}
          {blocked
            ? job.kind === 'check'
              ? t`Nothing is asked until a test of the connection passes. The results so far stay.`
              : t`Nothing is asked until a test of the connection passes. The people already added stay in the list.`
            : job.kind === 'check'
              ? t`The check goes on by itself as soon as the validator answers. The results so far stay.`
              : t`The import goes on by itself as soon as the validator answers. The people already added stay in the list.`}
          {when ? ` ${t`Last test at ${when}.`}` : ''}
          <ProblemDetails raw={raw} testId="validator-details" className="mt-1" />
        </Notice>
      )
    }
    case 'daily_cap': {
      const used = formatCount(validator?.probes_today)
      // The server's next check; where it gives none, the midnight the cap starts again (also the server's).
      const next = estimate.nextCheckAt ?? estimate.capResetsAt
      const at = next ? formatDayAndClock(next, timezone) : ''
      return (
        <Notice
          tone="info"
          title={t`Daily cap reached: ${used} checks used today`}
          data-testid="notice-daily-cap"
          actions={<SettingsLink workspaceId={workspaceId}>{t`Email validation settings`}</SettingsLink>}
        >
          {at ? t`Checking continues at ${at} (${timezone}). Nothing is lost.` : t`Checking continues when the day turns over. Nothing is lost.`}{' '}
          {t`The cap is set in Email validation settings.`}
        </Notice>
      )
    }
    case 'microsoft_stopped':
      // Told by the stop notice, which says more than a waiting reason can.
      return null
    case 'provider_paused':
      return <PausedProviderNotices workspaceId={workspaceId} job={job} />
    case 'probe_ip_listed':
      return (
        <Notice tone="warn" title={t`Waiting: the validator's server is on a block list`} data-testid="notice-probe-ip-listed">
          {job.kind === 'check'
            ? t`A block list names the validator's server, so nothing new is asked while it stays there. The check goes on by itself when it is taken off. Nobody is rejected because of it.`
            : t`A block list names the validator's server, so nothing new is asked while it stays there. The import goes on by itself when it is taken off. Nobody is rejected because of it.`}
        </Notice>
      )
    case 'control_inbox_failed': {
      const until = validator?.hold_until ? formatDayAndClock(validator.hold_until, timezone) : ''
      return (
        <Notice tone="warn" title={t`Waiting: the validator failed our own test address`} data-testid="notice-control-inbox-failed">
          {t`Before it asks about anyone new, the validator is tested with an address of ours, and that test failed. Nothing new is asked until it passes.`}{' '}
          {until ? t`It is tried again at ${until} (${timezone}).` : t`It is tried again soon.`}
        </Notice>
      )
    }
    case 'port_25_stalls':
      return (
        <Notice tone="warn" title={t`Waiting: the checker's servers are resting`} data-testid="notice-port-25-stalls">
          {t`None of the servers that are on can check now, and at least one of them rests because it got no answer in time from the mail servers. It tries again by itself. Nothing new is asked until one of them can. Nobody is rejected because of it.`}{' '}
          {job.kind === 'check' ? t`The results so far stay.` : t`The people already added stay in the list.`}
        </Notice>
      )
    case 'waiting_for_retry': {
      const at = estimate.nextCheckAt ? formatDayAndClock(estimate.nextCheckAt, timezone) : ''
      return (
        <Notice tone="info" title={t`Waiting for the next try`} data-testid="notice-waiting-for-retry">
          {t`Every address left is waiting for its turn: a second try, or an answer we doubted and ask again later. Nothing is lost.`}{' '}
          {at ? t`The next one is asked at ${at} (${timezone}).` : ''}
        </Notice>
      )
    }
    case 'queued':
      return (
        <Notice tone="info" title={t`Queued behind another import`} data-testid="notice-queued">
          {estimate.rowsAhead > 0
            ? t`${plural(estimate.rowsAhead, {
                one: '# address of an earlier import is checked first.',
                other: '# addresses of earlier imports are checked first.'
              })}`
            : t`Earlier imports are checked first.`}
        </Notice>
      )
    default:
      return (
        <Notice tone="info" title={t`Waiting`} data-testid="notice-waiting">
          {t`The server reports this import as waiting.`}
        </Notice>
      )
  }
}

/**
 * What holds a part of a job that otherwise moves: a stop of the Microsoft checks (with the owner's way to start
 * them again), a provider whose answers are not trusted for now, a provider that is asked slowly and a provider an
 * owner paused. The import page and the check page both show it.
 */
export function JobHolds({ workspaceId, job, validator, timezone, slowLines = true }: JobNoticesProps) {
  const lane = validator?.microsoft_lane
  const stopHolds = showWebStop(job, validator)
  // The mail server's stop has a notice of its own only where it is all that holds the job; otherwise the card says it.
  const mailLane = validator?.microsoft_mail_lane
  const mailStopHolds = Boolean(mailLane) && onlyMailWayStopped(job, validator)
  const showRestarted = Boolean(lane && !laneStopped(lane) && lane.restarted_at) && microsoftWaiting(job) > 0
  const brakes = (validator?.brakes ?? []).filter((brake) => brake.invalid > 0 && brake.of > 0)

  // After the owner's answer the stop notice is gone and the quiet line takes its place: focus goes
  // there, so a keyboard user is not left on a button that no longer exists.
  const restartedLine = useRef<HTMLParagraphElement>(null)
  const focusLine = useRef(false)
  useEffect(() => {
    if (!focusLine.current || laneStopped(lane)) return
    focusLine.current = false
    restartedLine.current?.focus()
  })

  return (
    <>
      {stopHolds ? (
        <MicrosoftStopNotice
          workspaceId={workspaceId}
          jobId={job.id}
          lane={lane ?? { stopped: true }}
          waiting={microsoftWaiting(job)}
          kind={job.kind}
          pausedByHand={(job.eta?.paused_by_group?.microsoft ?? 0) > 0}
          onlyMicrosoft={onlyMicrosoftLeft(job)}
          otherProvidersGo={jobStatus(job).kind === 'running'}
          otherProvidersLeft={otherProvidersLeft(job)}
          webPage={microsoftMailWaiting(job) + microsoftOtherWaiting(job) > 0}
          mailServerGoes={mailServerGoesOn(job, validator)}
          timezone={timezone}
          onSettled={() => {
            focusLine.current = true
          }}
        />
      ) : null}
      {mailStopHolds && mailLane ? (
        <MicrosoftMailStopNotice
          lane={mailLane}
          waiting={microsoftMailWaiting(job)}
          kind={job.kind}
          timezone={timezone}
          testId="notice-microsoft-mail-stopped"
        />
      ) : null}
      {brakes.length > 0 ? <BrakesNotice brakes={brakes} timezone={timezone} /> : null}
      {slowLines ? <SlowProviders job={job} validator={validator} /> : null}
      <PausedProviderLines workspaceId={workspaceId} job={job} />
      {showRestarted && lane ? <MicrosoftRestartedLine lane={lane} timezone={timezone} lineRef={restartedLine} /> : null}
    </>
  )
}

/**
 * What the page says about an import that is not finished: the one reason it is not moving, and
 * the two things that hold only a part of a job that otherwise moves: a stop of the Microsoft
 * checks (with the owner's way to start them again) and a provider whose answers are not trusted
 * for now.
 */
export function JobNotices(props: JobNoticesProps) {
  return (
    <div className="flex flex-col gap-3 empty:hidden" data-testid="job-notices">
      <WaitingNotice {...props} />
      <JobHolds {...props} />
    </div>
  )
}
