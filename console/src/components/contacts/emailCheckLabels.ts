import { useLingui } from '@lingui/react/macro'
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
      default:
        return source || '-'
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
