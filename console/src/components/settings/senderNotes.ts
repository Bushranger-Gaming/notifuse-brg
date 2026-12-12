import type { Sender } from '../../services/api/types'

/** The most characters the route and the purpose of a sender may hold; the server refuses more. */
export const SENDER_NOTE_MAX_LENGTH = 200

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
