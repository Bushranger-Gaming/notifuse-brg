import type { Sender } from '../../services/api/types'

// The reply address of a sender (Sender.reply_to): what the form accepts, and what a save sends.
// Kept apart from the component so both can be read, and tested, without a form.

// What the server accepts (validReplyTo in internal/domain/email_provider.go): one plain address,
// printable ASCII only, no name part, no second address, no space. The server also refuses a quoted
// local part (the mail library hands it back without the quotes) and a trailing dot; so does this.
const ATOM = "[A-Za-z0-9!#$%&'*+\\-/=?^_`{|}~]+"
// No dot in here: the dots stand between the labels only. Matched in both places, a long wrong address would hold the page for minutes.
const DOMAIN_LABEL = '(?:[A-Za-z0-9]|[A-Za-z0-9][A-Za-z0-9\\-_~]*[A-Za-z0-9])'
const DOMAIN_END = '(?:[A-Za-z]|[A-Za-z][A-Za-z0-9\\-_~]*[A-Za-z])'
const PLAIN_ADDRESS = new RegExp(
  `^${ATOM}(?:\\.${ATOM})*@(?:${DOMAIN_LABEL}\\.)+${DOMAIN_END}$`
)

/** Whether the text, as typed, is empty or one plain address once trimmed. */
export const isValidReplyTo = (value: string | null | undefined): boolean => {
  const address = (value ?? '').trim()
  return address === '' || PLAIN_ADDRESS.test(address)
}

/** The reply address of every sender that has one, by the sender's id. */
export type ReplyToAtOpening = Record<string, string>

/**
 * What the senders had when the integration's form was opened. A save is compared with this, never
 * with the workspace as it is by then: another owner may have changed a reply address meanwhile,
 * and a save that never touched it must not put the old one back.
 */
export const replyToAtOpening = (senders: readonly Sender[] | undefined): ReplyToAtOpening => {
  const known: ReplyToAtOpening = {}
  for (const sender of senders ?? []) {
    if (sender.id) known[sender.id] = (sender.reply_to ?? '').trim()
  }
  return known
}

/**
 * The senders of an update. For the server a missing `reply_to` means "keep what is stored" and ""
 * clears it, so the key goes only where the person changed it in this form (compared trimmed, by
 * id, with what the sender had at opening):
 *  - changed to an address: the address; emptied: "";
 *  - a new sender (not there at opening): the address when there is one, else no key;
 *  - otherwise: no key.
 * Given no `atOpening` (a new integration) every sender counts as new.
 */
export const sendersToSave = (
  senders: readonly Sender[],
  atOpening: ReplyToAtOpening | undefined
): Sender[] =>
  senders.map((sender) => {
    const { reply_to: typed, ...rest } = sender
    const now = (typed ?? '').trim()
    const before = sender.id && atOpening ? atOpening[sender.id] : undefined
    if (before === undefined) return now ? { ...rest, reply_to: now } : rest
    return now === before ? rest : { ...rest, reply_to: now }
  })
