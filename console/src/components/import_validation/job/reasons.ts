import { useLingui } from '@lingui/react/macro'
import { useEmailCheckReasonLabel } from '../../contacts/emailCheckLabels'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import type { EmailValidationRow } from '../../../services/api/emailValidationJob'
import dayjs from '../../../lib/dayjs'
import { formatDayAndClock } from '../time'
import { feedTone } from './jobPage'

/**
 * A reason code in plain words: the rules' codes the console already words, the probe's, and the
 * caveats of a risky pass. A code the console does not know is shown as the server sent it, with
 * its underscores as spaces.
 */
export function useReasonLabel() {
  const { t } = useLingui()
  const ruleLabel = useEmailCheckReasonLabel()
  return (code: string | undefined): string => {
    switch (code) {
      case undefined:
      case '':
        return ''
      case 'invalid':
        return t`The mailbox does not exist`
      case 'unknown':
        return t`Unknown after one retry`
      case 'not_imported':
        return t`Passed, but could not be added to the list`
      case 'invalid_contact':
        return t`The contact's details are not valid`
      case 'catch_all':
      case 'accepts_all':
        return t`Catch-all domain, mailbox cannot be confirmed`
      case 'full_inbox':
      case 'full_mailbox':
        return t`The mailbox is full`
      case 'not_checked':
        return t`Added without a mailbox check`
      case 'already_contact':
        return t`Already in the CRM, left alone`
      case 'suppressed':
        return t`Not to be mailed (unsubscribed, complained or bounced)`
      case 'no_answer':
        return t`No answer, asked twice`
      case 'insert_failed':
        return t`The CRM could not save this contact`
      case 'in_doubt':
        return t`The validator said invalid, but we could not confirm it`
      case 'syntax':
      case 'suppressed_bounced':
      case 'suppressed_complained':
      case 'typo_domain':
      case 'disposable':
      case 'no_mail_domain':
      case 'dns_unavailable':
      case 'role':
      case 'mailbox_unknown':
        return ruleLabel(code)
      default:
        return code.replace(/_/g, ' ')
    }
  }
}

/**
 * When a row that waits is asked again, as a line of its own: "Asked again about Sun 13 Dec, 18:00" on the workspace's clock.
 * Empty when the server sent no time (only a row in state retry has one), when the time is over (the row waits for its turn,
 * and a time in the past would be a promise nobody keeps), and unless the job is running: a paused job asks nobody, and a
 * cancelled or finished one never asks again.
 */
export function useAskedAgain() {
  const { t } = useLingui()
  return (
    row: Pick<EmailValidationRow, 'state' | 'asked_again_at'>,
    job: Pick<EmailValidationJob, 'state' | 'waiting_reason'>,
    timezone: string,
    now: Date = new Date()
  ): string => {
    if (row.state !== 'retry' || !row.asked_again_at) return ''
    if (job.state !== 'running' || job.waiting_reason === 'paused') return ''
    const at = dayjs(row.asked_again_at)
    if (!at.isValid() || !at.isAfter(now)) return ''
    const when = formatDayAndClock(row.asked_again_at, timezone)
    return t`Asked again about ${when}`
  }
}

/** The reason a feed entry reads with: in the console's words where it knows the code, else the server's. */
export function useFeedReason() {
  const { t } = useLingui()
  const label = useReasonLabel()
  return (row: EmailValidationRow): string => {
    const tone = feedTone(row)
    // A check adds nobody to any list: its row is "not checked" (an upload's is "added, not checked").
    const known = row.reason_code === 'not_checked' && row.outcome === 'not checked' ? t`No mailbox check was made` : label(row.reason_code)
    const suggestion = row.suggestion ?? ''
    let text: string
    switch (tone) {
      case 'safe':
        text = t`Mailbox exists`
        break
      case 'delivered':
        text = t`Already delivered, passes without a probe`
        break
      case 'retry':
        text = t`Not answered yet; it is asked once more later`
        break
      default:
        text = known || row.reason || row.detail || ''
    }
    return suggestion ? t`${text} (did you mean ${suggestion}?)` : text
  }
}
