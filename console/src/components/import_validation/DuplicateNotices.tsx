import { Button } from 'antd'
import { useLingui } from '@lingui/react/macro'
import type {
  EmailValidationJob,
  EmailValidationJobRef,
  EmailValidationStageResult
} from '../../services/api/emailValidation'
import { formatCount } from '../../lib/format'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import { Notice } from './Notice'
import { startedByName } from './jobDisplay'

interface DuplicateNoticesProps {
  split: EmailValidationStageResult
  /** The history, to say more about the earlier import than the stage answer does. */
  jobs: EmailValidationJob[] | undefined
  listNames: Map<string, string>
  timezone: string
  importAll: boolean
  onImportAll: (importAll: boolean) => void
  onOpenJob: (job: EmailValidationJobRef) => void
}

/**
 * What the dry run found, said before anything is staged: the same file imported before, and the
 * addresses that an earlier or running import already holds, with the choice of leaving them out
 * (the default) or importing everything anyway.
 */
export function DuplicateNotices({
  split,
  jobs,
  listNames,
  timezone,
  importAll,
  onImportAll,
  onOpenJob
}: DuplicateNoticesProps) {
  const { t } = useLingui()
  const total = split.new_rows + split.already_in_job
  const totalText = formatCount(total)
  const alreadyText = formatCount(split.already_in_job)
  const newText = formatCount(split.new_rows)
  // One address says it in the singular: "The address is already in an import", "1 of 5 addresses is", "the 1 that is".
  const oneAlready = split.already_in_job === 1
  const alreadyTitle =
    total === 1
      ? t`The address is already in an import`
      : oneAlready
        ? t`${alreadyText} of ${totalText} addresses is already in an import`
        : t`${alreadyText} of ${totalText} addresses are already in an import`
  const same = split.same_file_job
  const earlier = same ? jobs?.find((job) => job.id === same.id) : undefined

  let sameBody = ''
  if (same) {
    const jobName = same.name
    const when = formatInTimezone(same.created_at, timezone, 'ddd D MMM')
    if (earlier) {
      const by = startedByName(earlier.created_by)
      const added = formatCount(earlier.counts.inserted)
      const list = earlier.list_ids.map((id) => listNames.get(id) ?? id).join(', ')
      sameBody = list
        ? t`${jobName} has the same content as an import started on ${when} by ${by} (${added} added to ${list}).`
        : t`${jobName} has the same content as an import started on ${when} by ${by} (${added} added).`
    } else {
      sameBody = t`${jobName} has the same content as an import started on ${when}.`
    }
  }

  return (
    <div className="flex flex-col gap-3" data-testid="duplicate-notices">
      {same ? (
        <Notice
          tone="warn"
          title={t`This file was already imported`}
          data-testid="notice-same-file"
          actions={
            <>
              <Button onClick={() => onOpenJob(same)}>{t`Open that import`}</Button>
              {!importAll ? (
                <Button type="text" onClick={() => onImportAll(true)}>
                  {t`Import anyway`}
                </Button>
              ) : null}
            </>
          }
        >
          {sameBody}
        </Notice>
      ) : null}

      {split.already_in_job > 0 ? (
        <>
          <Notice
            tone="warn"
            title={alreadyTitle}
            data-testid="notice-already-in-job"
          >
            {t`They are in a running import or went through an earlier one. Sending them through again would only use up the validator's time.`}
          </Notice>
          <div role="radiogroup" aria-label={t`Addresses already in an import`} className="flex flex-col gap-2.5">
            <label className="flex cursor-pointer items-start gap-2.5">
              <input
                type="radio"
                name="import-all-anyway"
                checked={!importAll}
                onChange={() => onImportAll(false)}
                className="mt-[3px] size-4 shrink-0 cursor-pointer accent-[#7763f1]"
              />
              <span className="flex flex-col gap-0.5">
                <span className="text-sm leading-[22px] text-[#1e1e1e]">
                  {split.new_rows === 1 ? t`Import only the ${newText} new address` : t`Import only the ${newText} new addresses`}
                </span>
                <span className="text-xs leading-[18px] text-[#5f6775]">
                  {oneAlready ? t`The ${alreadyText} that is already in an import is left out.` : t`The ${alreadyText} that are already in an import are left out.`}
                </span>
              </span>
            </label>
            <label className="flex cursor-pointer items-start gap-2.5">
              <input
                type="radio"
                name="import-all-anyway"
                checked={importAll}
                onChange={() => onImportAll(true)}
                className="mt-[3px] size-4 shrink-0 cursor-pointer accent-[#7763f1]"
              />
              <span className="flex flex-col gap-0.5">
                <span className="text-sm leading-[22px] text-[#1e1e1e]">
                  {t`Import all anyway`}
                </span>
                <span className="text-xs leading-[18px] text-[#5f6775]">
                  {t`They go through the same steps as new people. People we already delivered to need no check.`}
                </span>
              </span>
            </label>
          </div>
        </>
      ) : null}
    </div>
  )
}
