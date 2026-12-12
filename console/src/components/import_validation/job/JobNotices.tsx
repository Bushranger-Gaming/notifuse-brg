import { useState, type ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { useQueryClient } from '@tanstack/react-query'
import { Button, message } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { ExternalLink } from 'lucide-react'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import { testEmailValidationConnection } from '../../../services/api/emailValidation'
import type { EmailValidationValidatorSummary } from '../../../services/api/emailValidationJob'
import { useAuth } from '../../../contexts/AuthContext'
import { formatCount } from '../../../lib/format'
import { Notice } from '../Notice'
import { classifyValidatorProblem, jobStatus } from '../jobDisplay'
import { formatClock, formatDayAndClock } from '../time'
import { isCheckingRules, jobEstimate } from './jobPage'
import { jobQueryKeys } from './jobHooks'

function SettingsLink({ workspaceId, children }: { workspaceId: string; children: ReactNode }) {
  return (
    <Link
      to="/console/workspace/$workspaceId/settings/$section"
      params={{ workspaceId, section: 'integrations' }}
      target="_blank"
      rel="noopener noreferrer"
      className="inline-flex items-center gap-1 text-xs leading-[18px] !font-normal !text-[#7763f1]"
    >
      {children}
      <ExternalLink aria-hidden size={12} strokeWidth={2} />
    </Link>
  )
}

interface JobNoticesProps {
  workspaceId: string
  job: EmailValidationJob
  validator: EmailValidationValidatorSummary | undefined
  timezone: string
}

/**
 * Why a job that is not finished is not moving, in plain words, with what to do about it. A job
 * that moves has none. Nothing here is a time of the page's own: the next check is the server's.
 */
export function JobNotices({ workspaceId, job, validator, timezone }: JobNoticesProps) {
  const { t } = useLingui()
  const queryClient = useQueryClient()
  const { workspaces } = useAuth()
  const [testing, setTesting] = useState(false)
  const status = jobStatus(job)
  const estimate = jobEstimate(job)

  // The server's words about a failure, said in plain words (part 1's sorting); what it said stays behind Details.
  const plainProblem = (raw: string | undefined, rawIfUnsorted = false): string => {
    switch (classifyValidatorProblem(raw)) {
      case 'unreachable':
        return t`The validator's address can't be reached`
      case 'refused':
        return t`The validator refused the access token`
      default:
        return rawIfUnsorted && raw ? raw : t`The validator did not answer`
    }
  }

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
        {t`Nothing is checked until you resume. The people already added stay in the list.`}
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
          {t`Nothing is checked until it is switched on again. The import goes on by itself when it is.`}
        </Notice>
      )
    case 'validator_unreachable': {
      const lastTest = validator?.last_test
      const when = lastTest?.at ? formatClock(lastTest.at, timezone) : ''
      const raw = validator?.last_error || validator?.last_test?.error || ''
      const plain = plainProblem(raw)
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
          {plain}. {t`The import goes on by itself as soon as the validator answers. The people already added stay in the list.`}
          {when ? ` ${t`Last test at ${when}.`}` : ''}
          {raw ? (
            <details className="mt-1 text-xs leading-[18px] text-[#5f6775]" data-testid="validator-details">
              <summary className="cursor-pointer text-[#7763f1]">{t`Details`}</summary>
              <code className="mt-1 block break-words rounded bg-[#f3f4f6] px-2 py-1 text-[11px] leading-4 text-[#4b5563]">
                {raw}
              </code>
            </details>
          ) : null}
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
