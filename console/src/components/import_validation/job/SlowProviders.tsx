import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import type { EmailValidationValidatorSummary } from '../../../services/api/emailValidationJob'
import { useProviderName } from './labels'
import { laneStopped, microsoftWaiting, validatorAsksNothing } from './jobPage'

interface SlowProvidersProps {
  job: Pick<EmailValidationJob, 'state' | 'waiting_reason' | 'eta'>
  validator: Pick<EmailValidationValidatorSummary, 'configured' | 'on' | 'microsoft_lane'> | undefined
}

/**
 * One line for each provider that is asked slowly (less than once a minute) and has people of this job waiting: how
 * slowly, and how many wait for it. Not while the job is paused or over, the validator is off, or the Microsoft checks
 * are stopped (the stop has its own notice): then nothing is being asked at that pace.
 */
export function SlowProviders({ job, validator }: SlowProvidersProps) {
  const { t } = useLingui()
  const nameOf = useProviderName()
  if (job.state !== 'running' || validatorAsksNothing(job, validator)) return null

  const lines = Object.entries(job.eta?.seconds_between_checks ?? {}).flatMap(([group, seconds]) => {
    // Microsoft's pace is the web page's: where the ways are told, its people are those of the web page only.
    const waiting = group === 'microsoft' ? microsoftWaiting(job) : (job.eta?.pending_by_group?.[group] ?? 0)
    if (group === 'other' || waiting <= 0 || seconds <= 0) return []
    if (group === 'microsoft' && laneStopped(validator?.microsoft_lane)) return []
    const name = nameOf(group)
    const minutes = seconds / 60
    const pace = Number.isInteger(minutes)
      ? t`${plural(minutes, {
          one: `${name} is asked slowly: 1 check every minute.`,
          other: `${name} is asked slowly: 1 check every # minutes.`
        })}`
      : t`${name} is asked slowly: 1 check every ${seconds} seconds.`
    const people = t`${plural(waiting, {
      one: '# person is waiting for it.',
      other: '# people are waiting for it.'
    })}`
    return [{ group, text: `${pace} ${people}` }]
  })

  return (
    <>
      {lines.map(({ group, text }) => (
        <p key={group} className="!m-0 text-xs leading-[18px] text-[#5f6775]" data-testid={`slow-${group}`}>
          {text}
        </p>
      ))}
    </>
  )
}
