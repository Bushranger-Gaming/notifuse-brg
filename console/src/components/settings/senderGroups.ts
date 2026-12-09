import type { Sender } from '../../services/api/types'

/** The most characters the route and the purpose of a sender may hold; the server refuses more. */
export const SENDER_NOTE_MAX_LENGTH = 200

/**
 * Senders that share the same "Leaves through" and "Used for" text, listed as one row of the
 * senders table. A group with neither text holds the senders nobody has described.
 */
export interface SenderGroup {
  /** The trimmed route the group's senders share; empty when they have none. */
  route: string
  /** The trimmed purpose the group's senders share; empty when they have none. */
  purpose: string
  senders: Sender[]
}

/** The two notes of a sender, trimmed. A sender saved before the fields existed has neither. */
const notesOf = (sender: Sender): { route: string; purpose: string } => ({
  route: (sender.route ?? '').trim(),
  purpose: (sender.purpose ?? '').trim()
})

/**
 * Groups senders by their route and purpose.
 *
 * Two senders are in one group when both texts are equal once trimmed (exactly, not ignoring
 * case). Groups come in the order their first sender appears, and so do the senders inside a
 * group. The group of senders with neither text always comes last, wherever its first sender
 * stood, so the described senders are not pushed below a pile of undescribed ones.
 */
export const groupSenders = (senders: readonly Sender[] | undefined): SenderGroup[] => {
  const groups = new Map<string, SenderGroup>()
  for (const sender of senders ?? []) {
    const { route, purpose } = notesOf(sender)
    // A key no text can forge: the pair as JSON, not the two strings joined by a separator.
    const key = JSON.stringify([route, purpose])
    const group = groups.get(key)
    if (group) {
      group.senders.push(sender)
    } else {
      groups.set(key, { route, purpose, senders: [sender] })
    }
  }
  const all = [...groups.values()]
  const described = all.filter((group) => group.route !== '' || group.purpose !== '')
  const undescribed = all.filter((group) => group.route === '' && group.purpose === '')
  return [...described, ...undescribed]
}

/**
 * The route and purpose to save with a sender: trimmed, and a key left out when its text is empty,
 * so that a sender with nothing to say is stored the way it was before the fields existed.
 */
export const senderNotesToSave = (values: {
  route?: string | null
  purpose?: string | null
}): Pick<Sender, 'route' | 'purpose'> => {
  const route = (values.route ?? '').trim()
  const purpose = (values.purpose ?? '').trim()
  return {
    ...(route ? { route } : {}),
    ...(purpose ? { purpose } : {})
  }
}
