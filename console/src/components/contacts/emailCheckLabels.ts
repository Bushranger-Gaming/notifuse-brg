import { useLingui } from '@lingui/react/macro'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import type { Contact } from '../../services/api/contacts'

/** The reason of a check in plain words. A code the console does not know (a validator's) is shown as it is. */
export function useEmailCheckReasonLabel() {
  const { t } = useLingui()
  return (reason?: string) => {
    switch (reason) {
      case 'syntax':
        return t`Not a valid email address`
      case 'suppressed_bounced':
        return t`Suppressed: hard bounce`
      case 'suppressed_complained':
        return t`Suppressed: complaint`
      case 'typo_domain':
        return t`The domain looks like a typo`
      case 'disposable':
        return t`Disposable email domain`
      case 'no_mail_domain':
        return t`The domain cannot receive email`
      case 'dns_unavailable':
        return t`The domain could not be checked`
      case 'role':
        return t`Shared role address`
      case 'mailbox_unknown':
        return t`Mailbox not verified yet`
      default:
        return reason || '-'
    }
  }
}

/** Where a check result came from. */
export function useEmailCheckSourceLabel() {
  const { t } = useLingui()
  return (source?: string) => {
    switch (source) {
      case 'import_rules':
        return t`Import rules`
      case 'delivery_history':
        return t`Delivery history`
      case 'unione_validation':
        return t`UniOne validation`
      case 'bouncezero':
        return t`BounceZero`
      case 'smtp_probe':
        return t`Mailbox check`
      default:
        return source || '-'
    }
  }
}

const YAHOO = /@(yahoo|yahoo7|ymail|rocketmail)\./i
const AOL = /@(aol|aim)\./i
const MICROSOFT = /@(outlook|hotmail|live|msn)\./i

type CheckedContact = Pick<
  Contact,
  'email' | 'email_check_status' | 'email_check_reason' | 'email_check_source' | 'email_check_at'
>

/**
 * What is known about a contact's address, in one line with its date: "Checked 12 Dec 2026:
 * mailbox works". An address nobody could ask about says so, so that it is never taken for a good one.
 */
export function useEmailCheckSentence() {
  const { t } = useLingui()
  const reasonLabel = useEmailCheckReasonLabel()
  return (contact: CheckedContact, timezone: string | null | undefined): string => {
    const { email, email_check_status: status, email_check_reason: reason, email_check_source: source, email_check_at: at } = contact
    const date = at ? formatInTimezone(at, timezone, 'D MMM YYYY') : ''
    const checked = (result: string) => (date ? t`Checked ${date}: ${result}` : result)

    // The rules of an import never asked the mailbox: "mailbox_unknown" is their word for that.
    if (!status || status === 'unchecked' || reason === 'mailbox_unknown') {
      if (YAHOO.test(email)) return t`Yahoo can't be checked`
      if (AOL.test(email)) return t`AOL can't be checked`
      if (reason !== 'no_answer') return t`Not checked yet`
      return checked(MICROSOFT.test(email) ? t`Microsoft gave no answer` : t`the mail server gave no answer`)
    }
    if (status === 'valid') {
      if (source === 'smtp_probe') return checked(t`mailbox works`)
      if (source === 'delivery_history') return checked(t`an email was delivered to it before`)
      return checked(t`the address is valid`)
    }
    switch (reason) {
      case 'mailbox_missing':
      case 'invalid':
        return checked(t`mailbox doesn't exist`)
      case 'full_mailbox':
      case 'full_inbox':
        return checked(t`mailbox is full`)
      case 'accepts_all':
      case 'catch_all':
        return checked(t`the mail server accepts every address, so we can't be sure`)
      case 'disabled':
        return checked(t`mailbox is switched off`)
      default:
        return checked(reasonLabel(reason))
    }
  }
}

/** Whether a contact may have a suppression to lift: its check says so, or a list says it bounced or complained. */
export function mayHaveSuppression(contact: Pick<Contact, 'email_check_reason' | 'contact_lists'>): boolean {
  if (contact.email_check_reason?.startsWith('suppressed_')) return true
  return (contact.contact_lists || []).some(
    (list) => list.status === 'bounced' || list.status === 'complained'
  )
}
