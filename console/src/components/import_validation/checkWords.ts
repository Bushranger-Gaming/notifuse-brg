import { useLingui } from '@lingui/react/macro'
import type { EmailValidationJob } from '../../services/api/emailValidation'
import type { EmailValidationRow } from '../../services/api/emailValidationChecks'
import { NO_DATA } from '../../lib/format'
import { humanizeCode, isWords, rowTone, skipReason, type RowTone } from './checkDisplay'
import { jobStatus } from './jobDisplay'

/**
 * The words for a reason code: what the rejects by reason and the rows say. A code the page does
 * not know is made readable instead of shown raw.
 */
export function useReasonWords() {
  const { t } = useLingui()
  return (code: string): string => {
    switch (code) {
      case 'invalid':
        return t`Mailbox does not exist`
      case 'syntax':
        return t`Not a valid email address`
      case 'disposable':
        return t`Disposable email domain`
      case 'no_mail_domain':
        return t`The domain cannot receive email`
      case 'role':
        return t`Shared role address`
      case 'typo_domain':
        return t`The domain looks like a typo`
      case 'unknown':
        return t`Unknown after one retry`
      case 'suppressed_bounced':
        return t`An earlier email to this address bounced`
      case 'suppressed_complained':
        return t`This person reported an earlier email as spam`
      case 'dns_unavailable':
        return t`The domain's mail records could not be read`
      case 'mailbox_unknown':
        return t`The mailbox could not be confirmed`
      case 'already_contact':
        return t`Already in the CRM`
      case 'suppressed':
        return t`Not to be mailed (unsubscribed, complained or bounced)`
      case 'invalid_contact':
        return t`The contact's fields are not valid`
      case 'not_imported':
        return t`Passed, but the contact could not be added`
      default:
        return humanizeCode(code)
    }
  }
}

/** The probe's sub-reasons of a risky or refused address, in words. */
function useDetailWords() {
  const { t } = useLingui()
  return (detail: string): string | null => {
    switch (detail) {
      case 'catch_all':
        return t`Catch-all domain: the mailbox cannot be confirmed`
      case 'full_inbox':
        return t`The inbox is full`
      case 'disabled':
        return t`The mailbox is disabled`
      case 'no_mx':
        return t`The domain has no mail server`
      case 'role':
        return t`Shared role address`
      case 'disposable':
        return t`Disposable email domain`
      default:
        return null
    }
  }
}

/** The label of a row's result: "Passed · safe", "Rejected", "Not checked". */
export function useRowResultLabel() {
  const { t } = useLingui()
  return (row: Pick<EmailValidationRow, 'outcome' | 'result' | 'reason_code' | 'reason' | 'state'>): string => {
    const tone: RowTone = rowTone(row)
    switch (tone) {
      case 'passed':
        return row.result === 'risky' ? t`Passed · risky` : t`Passed · safe`
      case 'delivered':
        return t`Already delivered`
      case 'skipped':
        return t`Skipped`
      case 'rejected':
        return t`Rejected`
      case 'not_checked':
        return t`Not checked`
      case 'retry':
        return t`Retrying`
      case 'cancelled':
        return t`Cancelled`
      default:
        return t`Waiting`
    }
  }
}

/** Which stage decided a row, in words: the free rules, the mailbox probe, or the delivery history. */
export function useRowStage() {
  const { t } = useLingui()
  return (row: Pick<EmailValidationRow, 'outcome' | 'result' | 'reason_code' | 'reason' | 'state' | 'stage'>): string => {
    const tone = rowTone(row)
    if (tone === 'delivered') return t`Delivery history`
    if (tone === 'skipped') return ''
    if (tone === 'waiting' || tone === 'retry' || tone === 'cancelled') return ''
    if (row.stage === 'rules') return t`Free rules`
    if (row.stage === 'probe') return t`Mailbox probe`
    return ''
  }
}

/** The reason of a row in words: the server's own when it sent words, else the page's for the code. */
export function useRowReason() {
  const { t } = useLingui()
  const reasonWords = useReasonWords()
  const detailWords = useDetailWords()
  return (row: EmailValidationRow): string => {
    const tone = rowTone(row)
    if (tone === 'not_checked') {
      return isWords(row.reason) ? row.reason : t`The validator cannot judge this mail provider`
    }
    if (tone === 'delivered') return t`Already delivered, passes without a mailbox check`
    if (tone === 'skipped') {
      // Left out, not checked: already a contact, or not to be mailed. Never worded as a delivery.
      return skipReason(row) === 'suppressed'
        ? t`Not to be mailed (unsubscribed, complained or bounced)`
        : t`Already in the CRM`
    }
    if (tone === 'retry') return t`Mailbox not verified yet; asked again later`
    if (tone === 'waiting') return t`Waiting for its turn`
    if (isWords(row.reason)) return row.reason.trim()
    if (row.reason_code) return reasonWords(row.reason_code)
    const first = (row.detail ?? '').split(',').map((part) => part.trim()).find((part) => part !== '')
    const detail = first ? detailWords(first) : null
    if (detail) return detail
    if (tone === 'passed' && row.result !== 'risky') return t`Mailbox exists`
    return NO_DATA
  }
}

/** The words of a check's state, and of why a running check is not moving. */
export function useCheckStatusLabel() {
  const { t } = useLingui()
  return (job: Pick<EmailValidationJob, 'state' | 'waiting_reason'>): string => {
    const status = jobStatus(job)
    switch (status.kind) {
      case 'finished':
        return t`Finished`
      case 'cancelled':
        return t`Cancelled`
      case 'paused':
        return t`Paused`
      case 'running':
        return t`Running`
      default:
        switch (status.reason) {
          case 'validator_off':
            return t`Waiting: validator off`
          case 'validator_unreachable':
            return t`Waiting: validator not answering`
          case 'daily_cap':
            return t`Waiting for the daily cap`
          case 'queued':
            return t`Queued behind earlier work`
          default:
            return t`Waiting`
        }
    }
  }
}
