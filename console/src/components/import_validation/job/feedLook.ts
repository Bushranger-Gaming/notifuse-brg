import { useLingui } from '@lingui/react/macro'
import type { EmailValidationRow } from '../../../services/api/emailValidationJob'
import { NO_DATA } from '../../../lib/format'
import { feedTone, type BarKind, type FeedTone } from './jobPage'

/** The colour of each stretch of the bar. Shared with the bar of a check. */
export const SEGMENT: Record<BarKind, string> = {
  passed: 'bg-[#52c41a]',
  skipped: 'bg-[#bfbfbf]',
  notChecked: 'bg-[#69b1ff]',
  alreadyInCrm: 'bg-[#b37feb]',
  suppressed: 'bg-[#ff85c0]',
  rejected: 'bg-[#ff4d4f]',
  retrying: 'bg-[#fa8c16]'
}

/** The dot of each kind of entry. Shared with the results of a check, which are the same rows. */
export const DOT: Record<FeedTone, string> = {
  safe: 'bg-[#52c41a]',
  risky: 'bg-[#52c41a]',
  delivered: 'bg-[#bfbfbf]',
  leftAlone: 'bg-[#b37feb]',
  rejected: 'bg-[#ff4d4f]',
  retry: 'bg-[#fa8c16]',
  notChecked: 'bg-[#69b1ff]',
  other: 'bg-[#bfbfbf]'
}

/** The words of an entry's result. Shared with the results of a check. */
export function useResultLabel() {
  const { t } = useLingui()
  return (row: EmailValidationRow): string => {
    switch (feedTone(row)) {
      case 'safe':
        return t`Passed · safe`
      case 'risky':
        return t`Passed · risky`
      case 'delivered':
        return t`Skipped`
      case 'leftAlone':
        return t`Left alone`
      case 'rejected':
        return t`Rejected`
      case 'retry':
        return t`Unknown, retrying`
      case 'notChecked':
        // An upload's person without a check who is ready and has not joined yet.
        if (row.state === 'approved') return t`Ready, joins with the others`
        // A check adds nobody: its row says "not checked", an upload's says it was added.
        return row.outcome === 'not checked' ? t`Not checked` : t`Added, not checked`
      default:
        return row.outcome === 'cancelled' ? t`Cancelled` : t`Waiting`
    }
  }
}

/** The stage that decided an entry. Shared with the results of a check. */
export function useStageLabel() {
  const { t } = useLingui()
  return (row: EmailValidationRow): string => {
    if (feedTone(row) === 'delivered') return t`Delivery history`
    if (row.detail === 'recent_check') return t`Earlier check`
    if (row.stage === 'probe') return t`Mailbox check`
    if (row.stage === 'rules') return t`Free rules`
    return NO_DATA
  }
}
