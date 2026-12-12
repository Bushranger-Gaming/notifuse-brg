import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { formatCount } from '../../lib/format'
import { Notice } from './Notice'
import { LEFT_OUT_REASONS, type LeaveOutResult, type LeftOutReason } from './leaveOut'

interface LeftOutNoticeProps {
  /** What the safeguard left out of the file, and how many people the file holds. */
  result: LeaveOutResult
}

/**
 * Under the file: how many people are left out before anything is sent, and why, by number. Never
 * a name or an address, and no way to let them in.
 */
export function LeftOutNotice({ result }: LeftOutNoticeProps) {
  const { t } = useLingui()
  if (result.total === 0) return null

  // One line per reason, said the way the archive says it, with a number and nothing about who.
  const lines: Record<LeftOutReason, (count: number) => string> = {
    self_excluded: (count) =>
      t`${plural(count, { one: '# person marked as self-excluded in the archive is left out', other: '# people marked as self-excluded in the archive are left out' })}`,
    under_18: (count) =>
      t`${plural(count, { one: '# person recorded with an age under 18 in the archive is left out', other: '# people recorded with an age under 18 in the archive are left out' })}`,
    disabled: (count) =>
      t`${plural(count, { one: '# person marked as disabled in the archive is left out', other: '# people marked as disabled in the archive are left out' })}`,
    fraud: (count) =>
      t`${plural(count, { one: '# person flagged for fraud in the archive is left out', other: '# people flagged for fraud in the archive are left out' })}`,
    test_or_demo: (count) =>
      t`${plural(count, { one: '# person marked as a test or demo account in the archive is left out', other: '# people marked as a test or demo account in the archive are left out' })}`,
    not_marketable: (count) =>
      t`${plural(count, { one: '# person marked as not marketable in the archive is left out', other: '# people marked as not marketable in the archive are left out' })}`
  }
  const left = formatCount(result.total)
  const everybody = result.everybody
  const all = formatCount(everybody)
  const title =
    everybody === 1
      ? t`The only person in this file is left out before anything is sent.`
      : result.total === 1
        ? t`${left} of ${all} people is left out before anything is sent.`
        : t`${left} of ${all} people are left out before anything is sent.`

  return (
    <Notice tone="info" title={title} data-testid="left-out">
      <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
        {LEFT_OUT_REASONS.filter((reason) => result.counts[reason] > 0).map((reason) => (
          <li key={reason} data-testid={`left-out-${reason}`}>
            {lines[reason](result.counts[reason])}
          </li>
        ))}
      </ul>
    </Notice>
  )
}
