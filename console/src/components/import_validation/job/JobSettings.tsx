import { useLingui } from '@lingui/react/macro'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import type { EmailValidationValidatorSummary } from '../../../services/api/emailValidationJob'
import { formatCount } from '../../../lib/format'
import { formatDayAndClock } from '../time'

interface JobSettingsProps {
  job: EmailValidationJob
  validator: EmailValidationValidatorSummary | undefined
  timezone: string
  /** The lists the people are added to, as a sentence; empty while the page does not know them. */
  listsText: string
}

/** What the import was set up with, in a few lines. */
export function JobSettings({ job, validator, timezone, listsText }: JobSettingsProps) {
  const { t } = useLingui()
  const check = job.kind === 'check'
  const rows: Array<[string, string, string]> = [['mode', t`Mode`, check ? t`Check a list` : t`Cold (verified)`]]
  if (!check && listsText !== '') {
    rows.push(['list', job.list_ids.length > 1 ? t`Lists` : t`List`, listsText])
  }
  if (validator?.configured) {
    const used = formatCount(validator.probes_today)
    // With a cap the line says how much of it is used; without one (null or missing) it says what is used.
    const cap = typeof validator.daily_cap === 'number' && validator.daily_cap > 0 ? formatCount(validator.daily_cap) : ''
    rows.push([
      'checks',
      t`Checks today`,
      cap !== '' ? t`${used} of ${cap}, all imports together` : t`${used} used, all imports together`
    ])
  }
  rows.push(['started', t`Started`, formatDayAndClock(job.created_at, timezone)])

  return (
    <section aria-labelledby="settings-title" className="flex flex-col gap-3" data-testid="job-settings">
      <h2 id="settings-title" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
        {t`Settings of this import`}
      </h2>
      <dl className="!m-0 flex flex-col gap-2.5">
        {rows.map(([key, label, value]) => (
          <div key={key} className="flex items-start justify-between gap-4 text-xs leading-[18px]">
            <dt className="shrink-0 text-[#5f6775]">{label}</dt>
            <dd className="!m-0 min-w-0 break-words text-right text-[#1e1e1e]">{value}</dd>
          </div>
        ))}
      </dl>
    </section>
  )
}
