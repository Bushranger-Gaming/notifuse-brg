import { useLingui } from '@lingui/react/macro'
import type { EmailValidationJob } from '../../services/api/emailValidation'
import type { EmailValidationRow } from '../../services/api/emailValidationJob'
import { isWords } from './checkDisplay'
import { jobStatus } from './jobDisplay'
import { feedTone } from './job/jobPage'
import { useResultLabel } from './job/feedLook'
import { useStatusLabel } from './job/labels'
import { useFeedReason, useReasonLabel } from './job/reasons'

// The words of a row, of a reason and of a state are the import page's own (`job/`): the rows of a check
// are the same rows as its live feed. What differs for a check is said here, and only that: nothing is
// added to any list, so an address nobody could check is "Not checked", not "Added, not checked"; and the
// results also hold the rows that wait and the ones a cancel left.

/** The label of a row's result: "Passed · safe", "Rejected", "Not checked". */
export function useRowResultLabel() {
  const { t } = useLingui()
  const result = useResultLabel()
  return (row: EmailValidationRow): string => (feedTone(row) === 'notChecked' ? t`Not checked` : result(row))
}

/** The reason of a row in words: the console's for a code it knows, else the server's. */
export function useRowReason() {
  const { t } = useLingui()
  const feedReason = useFeedReason()
  const reasonLabel = useReasonLabel()
  return (row: EmailValidationRow): string => {
    const tone = feedTone(row)
    if (tone === 'notChecked') {
      return isWords(row.reason) ? row.reason : t`The validator cannot judge this mail provider`
    }
    if (tone === 'other') return row.outcome === 'cancelled' ? '' : t`Waiting for its turn`
    // A risky pass whose caveat is only in the probe's sub-reasons (catch-all, full inbox).
    if (tone === 'risky' && !row.reason_code && !isWords(row.reason)) {
      const first = (row.detail ?? '')
        .split(',')
        .map((part) => part.trim())
        .find((part) => part !== '')
      if (first) return reasonLabel(first)
    }
    return feedReason(row)
  }
}

/**
 * The words of a check's state: the import page's, except where a check queues: it waits behind
 * earlier checks and imports alike, not behind "another import".
 */
export function useCheckStatusLabel() {
  const { t } = useLingui()
  const label = useStatusLabel()
  return (job: Pick<EmailValidationJob, 'state' | 'waiting_reason'>): string => {
    const status = jobStatus(job)
    return status.kind === 'waiting' && status.reason === 'queued' ? t`Queued behind earlier work` : label(job)
  }
}
