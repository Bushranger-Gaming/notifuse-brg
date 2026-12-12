import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import { Notice } from '../Notice'
import { SettingsLink } from '../SettingsLink'
import { useProviderName } from './labels'

type Paused = Pick<EmailValidationJob, 'kind' | 'state' | 'waiting_reason' | 'eta'>

/** The providers an owner paused (only Microsoft and Yahoo can be) with the people of this job who wait at each. */
function pausedPeople(job: Paused): Array<{ group: string; people: number }> {
  return Object.entries(job.eta?.paused_by_group ?? {})
    .filter(([group, people]) => (group === 'microsoft' || group === 'yahoo') && people > 0)
    .map(([group, people]) => ({ group, people }))
}

/** What to say about one paused provider: how many wait, and how an owner lets them go on. */
function usePausedWords() {
  const { t } = useLingui()
  const nameOf = useProviderName()
  return (job: Paused, group: string, people: number) => {
    const name = nameOf(group)
    const how =
      group === 'microsoft'
        ? t`A workspace owner can set it back to Check in the Email validation settings.`
        : t`They wait until a workspace owner chooses Off in the Email validation settings.`
    const who =
      job.kind === 'check'
        ? t`${plural(people, {
            one: `${name} is paused: # person of this check waits.`,
            other: `${name} is paused: # people of this check wait.`
          })}`
        : t`${plural(people, {
            one: `${name} is paused: # person waits.`,
            other: `${name} is paused: # people wait.`
          })}`
    return { who, how }
  }
}

/**
 * Everything still to check waits at a provider an owner paused: one notice for each, with the way to the settings.
 * Nobody is decided, so no time is promised.
 */
export function PausedProviderNotices({ workspaceId, job }: { workspaceId: string; job: Paused }) {
  const { t } = useLingui()
  const words = usePausedWords()
  return (
    <>
      {pausedPeople(job).map(({ group, people }) => {
        const { who, how } = words(job, group, people)
        return (
          <Notice
            key={group}
            tone="warn"
            title={who}
            data-testid={`notice-paused-${group}`}
            actions={<SettingsLink workspaceId={workspaceId}>{t`Email validation settings`}</SettingsLink>}
          >
            {how}
          </Notice>
        )
      })}
    </>
  )
}

/**
 * While other providers still go on, a paused one is a quiet line: how many wait, and how an owner lets them go on.
 * Not while the whole job waits for it (its notice says it), and not for a job that is not running.
 */
export function PausedProviderLines({ workspaceId, job }: { workspaceId: string; job: Paused }) {
  const { t } = useLingui()
  const words = usePausedWords()
  if (job.state !== 'running' || job.waiting_reason === 'provider_paused') return null
  return (
    <>
      {pausedPeople(job).map(({ group, people }) => {
        const { who, how } = words(job, group, people)
        return (
          <p key={group} className="!m-0 text-xs leading-[18px] text-[#5f6775]" data-testid={`paused-${group}`}>
            {who} {how}{' '}
            <SettingsLink workspaceId={workspaceId}>{t`Email validation settings`}</SettingsLink>
          </p>
        )
      })}
    </>
  )
}
