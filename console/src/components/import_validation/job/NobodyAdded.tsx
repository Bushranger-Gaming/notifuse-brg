import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import { Notice } from '../Notice'
import type { JobFigures } from './jobPage'

interface NobodyAddedProps {
  job: Pick<EmailValidationJob, 'list_ids' | 'existing_contacts'>
  figures: Pick<JobFigures, 'alreadyInCrm' | 'suppressed' | 'rejected'>
}

/**
 * On top of a finished import that added nobody: why, from the job's own counts, the biggest reason first,
 * and what to do next when the people already in the CRM were skipped.
 */
export function NobodyAdded({ job, figures }: NobodyAddedProps) {
  const { t } = useLingui()
  const reasons = [
    { count: figures.alreadyInCrm, text: t`${plural(figures.alreadyInCrm, { one: '# person was already in the CRM and was skipped', other: '# people were already in the CRM and were skipped' })}` },
    { count: figures.suppressed, text: t`${plural(figures.suppressed, { one: '# must not be mailed', other: '# must not be mailed' })}` },
    { count: figures.rejected, text: t`${plural(figures.rejected, { one: '# address was rejected', other: '# addresses were rejected' })}` }
  ]
    .filter((reason) => reason.count > 0)
    // The biggest first; equal ones stay in the order above.
    .sort((a, b) => b.count - a.count)
  const skipped = figures.alreadyInCrm > 0 && job.existing_contacts !== 'update'
  const several = job.list_ids.length > 1
  const next =
    skipped && job.list_ids.length > 0
      ? several
        ? t`To check them and add them to the lists, import the file again and choose Update them.`
        : t`To check them and add them to the list, import the file again and choose Update them.`
      : skipped
        ? t`To check them, import the file again and choose Update them.`
        : ''
  return (
    <Notice tone="warn" title={t`Nobody was added.`} data-testid="notice-nobody-added">
      {reasons.length > 0 ? `${reasons.map((reason) => reason.text).join(', ')}.` : ''}
      {reasons.length > 0 && next ? ' ' : ''}
      {next}
    </Notice>
  )
}
