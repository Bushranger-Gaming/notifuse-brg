import { useLingui } from '@lingui/react/macro'
import type { MessageHistory } from '../../services/api/messages_history'

/**
 * What became of the send itself. The server writes sent_at on every message before it asks the
 * provider, and failed_at when the provider did not take it or when we never asked, so "sent" is
 * said only of a message a provider took.
 */
export type SendOutcome = 'sent' | 'skipped' | 'refused' | 'none'

type Sent = Pick<
  MessageHistory,
  | 'sent_at'
  | 'failed_at'
  | 'status_info'
  | 'delivered_at'
  | 'opened_at'
  | 'clicked_at'
  | 'bounced_at'
  | 'complained_at'
>

/** Begins the reason of a message a check of ours stopped (internal/domain: MessageSkippedPrefix). */
const SKIPPED_PREFIX = 'skipped:'

export function sendOutcome(message: Sent): SendOutcome {
  if (!message.failed_at) return message.sent_at ? 'sent' : 'none'
  // A send the provider never confirmed is marked failed, and can still have arrived.
  const arrived =
    message.delivered_at || message.opened_at || message.clicked_at || message.bounced_at || message.complained_at
  if (arrived) return 'sent'
  return (message.status_info ?? '').startsWith(SKIPPED_PREFIX) ? 'skipped' : 'refused'
}

export type ReasonKind =
  | 'blocked_bounced'
  | 'blocked_complained'
  | 'blocked'
  | 'skipped'
  | 'unconfirmed'
  | 'quota'
  | 'slow_down'
  | 'sender_unknown'
  | 'login'
  | 'address_refused'
  | 'no_answer'
  | 'provider_trouble'
  | 'not_built'
  | 'refused'

/** What a mail server's answer about a bounced email says. */
export type BounceKind = 'no_mailbox' | 'full' | 'blocked' | 'other'

/** The text to read, without addresses: a number in one ("room.401@…") is no code of the provider. */
const readable = (raw: string): string => raw.toLowerCase().replace(/[^\s<>"'(),;:]+@[^\s<>"'(),;:]+/g, '[address]')

/** The three-digit code of an answer: after "code" or "HTTP", or standing on its own. */
const codeOf = (text: string): string | undefined =>
  /\b(?:code:?|http)\s*([1-5]\d\d)\b/.exec(text)?.[1] ?? /(?:^|[\s:(])([45]\d\d)(?=[\s:,)-]|$)/.exec(text)?.[1]

export function readBounce(raw: string): { kind: BounceKind; code?: string } {
  const text = readable(raw)
  const code = codeOf(text)
  if (/5\.2\.2|quota|(mailbox|inbox) (is )?full|full mailbox/.test(text)) return { kind: 'full', code }
  if (/5\.1\.[01]\b|user.?unknown|unknown user|no such|does ?n.t exist|does not exist|mailbox (unavailable|not found)|invalid recipient/.test(text)) {
    return { kind: 'no_mailbox', code }
  }
  if (/5\.7\.|block|blacklist|spam|reputation|policy|unsolicited/.test(text)) return { kind: 'blocked', code }
  return { kind: 'other', code }
}

/**
 * What a technical reason says, and the provider's code in it. The texts are the server's own
 * (smtp_service.go, worker.go) and the providers'. The order matters: a login refusal often names
 * a sender, and a quota often comes with a "slow down" code.
 */
export function readReason(raw: string): { kind: ReasonKind; code?: string } {
  const text = readable(raw)
  if (text.startsWith(SKIPPED_PREFIX)) {
    if (text.includes('suppressed (bounced)')) return { kind: 'blocked_bounced' }
    if (text.includes('suppressed (complained)')) return { kind: 'blocked_complained' }
    return { kind: text.includes('suppressed') ? 'blocked' : 'skipped' }
  }
  const code = codeOf(text)
  const found = (kind: ReasonKind) => ({ kind, code })
  if (text.includes('never confirmed')) return { kind: 'unconfirmed' }
  if (/template compilation|liquid|failed to (compile|render)/.test(text)) return { kind: 'not_built' }
  if (/quota|credits?\b|daily limit|sending limit/.test(text)) return found('quota')
  if (/too many|rate (limit|exceeded)|throttl|\b42[19]\b/.test(text)) return found('slow_down')
  if (
    /unauthorized_domain|not a sender of|sender not found|integration not found|domain (is )?not (verified|authorized|found)|is not verified|verified sender identity|sender address rejected/.test(
      text
    )
  ) {
    return found('sender_unknown')
  }
  if (/authentication|\bauth\b|accessdenied|access denied|unauthorized|invalid api key|\b(535|401|403)\b/.test(text)) {
    return found('login')
  }
  if (text.includes('rcpt to rejected')) return found('address_refused')
  if (/timed? ?out|deadline|connection|no such host|dial tcp|\beof\b|broken pipe|\btls\b/.test(text)) return { kind: 'no_answer' }
  if (code?.startsWith('5') && /\b(status|http)/.test(text)) return found('provider_trouble')
  return found('refused')
}

/**
 * Why a message was not sent, bounced or was complained about, in plain words; the technical text
 * belongs in a hover. Empty for a message with nothing to explain.
 */
export function useSendReason() {
  const { t } = useLingui()
  return (message: Sent): string => {
    if (message.complained_at) return t`The person marked it as spam`
    if (message.bounced_at) {
      const { kind, code } = readBounce(message.status_info ?? '')
      const words =
        kind === 'no_mailbox'
          ? t`The mailbox doesn't exist`
          : kind === 'full'
            ? t`The mailbox is full`
            : kind === 'blocked'
              ? t`The mail server blocked the email`
              : t`The mail server returned the email`
      return code ? `${words} (${code})` : words
    }
    // What a failed first answer said no longer matters once the email arrived.
    if (sendOutcome(message) === 'sent' || !message.failed_at) return ''
    if (!message.status_info) return t`The provider gave no reason`
    const { kind, code } = readReason(message.status_info)
    const words = (): string => {
      switch (kind) {
        case 'blocked_bounced':
          return t`On the block list (bounced before)`
        case 'blocked_complained':
          return t`On the block list (marked an email as spam)`
        case 'blocked':
          return t`On the block list`
        case 'skipped':
          return t`Stopped by a check before sending`
        case 'unconfirmed':
          return t`The provider never confirmed it, so it may have arrived`
        case 'quota':
          return t`Our limit at the provider is used up`
        case 'slow_down':
          return t`The provider asked us to send more slowly`
        case 'sender_unknown':
          return t`The provider doesn't accept this sender`
        case 'login':
          return t`The provider refused our login`
        case 'address_refused':
          return t`The provider refused this address`
        case 'no_answer':
          return t`The provider didn't answer`
        case 'provider_trouble':
          return t`The provider had a problem`
        case 'not_built':
          return t`The email could not be built from its template`
        default:
          return t`The provider refused the email`
      }
    }
    return code ? `${words()} (${code})` : words()
  }
}
