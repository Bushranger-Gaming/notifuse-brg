import { useLingui } from '@lingui/react/macro'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import { formatCount } from '../../../lib/format'
import { rejectLines, type JobFigures } from './jobPage'
import { useReasonLabel } from './reasons'

interface RejectsByReasonProps {
  job: EmailValidationJob
  figures: JobFigures
  /** True while the job moves: more may be rejected. */
  active: boolean
}

/** Why addresses were rejected, in plain words, the largest reason first. Counts only, no address. */
export function RejectsByReason({ job, figures, active }: RejectsByReasonProps) {
  const { t } = useLingui()
  const label = useReasonLabel()
  const lines = rejectLines(job)
  // The list adds up to what it says: when the server lists people under a reason its rejected counter
  // leaves out (already in the CRM, suppressed), the headline is the list's total.
  const rejected = formatCount(Math.max(figures.rejected, lines.reduce((sum, line) => sum + line.count, 0)))
  const total = formatCount(figures.total)

  return (
    <section aria-labelledby="rejects-title" className="flex flex-col gap-3" data-testid="rejects-by-reason">
      <div className="flex flex-col gap-0.5">
        <h2 id="rejects-title" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
          {t`Rejects by reason`}
        </h2>
        <p className="!m-0 text-xs leading-[18px] text-[#5f6775]">
          {active ? t`${rejected} of ${total} rejected so far` : t`${rejected} of ${total} rejected`}
        </p>
      </div>
      {lines.length === 0 ? (
        <p className="!m-0 text-sm leading-[22px] text-[#5f6775]" data-testid="rejects-empty">
          {t`Nothing has been rejected.`}
        </p>
      ) : (
        <ul className="!m-0 flex list-none flex-col gap-3 p-0">
          {lines.map((line) => (
            <li key={line.code} className="flex flex-col gap-1" data-testid={`reject-${line.code}`}>
              <div className="flex items-center justify-between gap-3 text-xs leading-[18px]">
                <span className="flex min-w-0 items-center gap-2 text-[#1e1e1e]">
                  <span className="min-w-0">{label(line.code) || line.code}</span>
                  {line.code === 'typo_domain' ? (
                    <span className="inline-flex shrink-0 items-center rounded-[4px] border border-solid border-[#d9d9d9] bg-white px-1.5 text-xs leading-[20px] text-[#1e1e1e]">
                      {t`fixable`}
                    </span>
                  ) : null}
                  {line.code === 'in_doubt' ? (
                    <span className="inline-flex shrink-0 items-center rounded-[4px] border border-solid border-[#d9d9d9] bg-white px-1.5 text-xs leading-[20px] text-[#1e1e1e]">
                      {t`can be uploaded again`}
                    </span>
                  ) : null}
                </span>
                <span className="shrink-0 tabular-nums">
                  <span className="font-semibold text-[#1e1e1e]">{formatCount(line.count)}</span>{' '}
                  <span className="text-[#5f6775]">{line.share}%</span>
                </span>
              </div>
              <div aria-hidden className="h-1.5 w-full rounded-[3px] bg-[#f0f0f0]">
                <div className="h-1.5 rounded-[3px] bg-[#ff4d4f]" style={{ width: `${line.bar}%` }} />
              </div>
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
