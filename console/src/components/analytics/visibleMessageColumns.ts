import type { MessageHistory } from '../../services/api/messages_history'

/**
 * Which columns of the message table have something in them for these messages, as the
 * `visibleColumns` map the table reads: false hides the column. A failed send rarely has an external id, a
 * broadcast or flow, a list or metadata, and the card is too narrow to spend a column on a row of dashes.
 * The integration column is always empty here: the dashboard does not load the integrations
 * that would name it.
 */
export function visibleMessageColumns(messages: MessageHistory[]): Record<string, boolean> {
  const anyHas = (has: (message: MessageHistory) => boolean) => messages.some(has)
  return {
    external_id: anyHas((m) => Boolean(m.external_id)),
    metadata: anyHas((m) => Object.keys(m.message_data?.metadata || {}).length > 0),
    broadcast_id: anyHas((m) => Boolean(m.broadcast_id || m.automation_id)),
    list_id: anyHas((m) => Boolean(m.list_id)),
    sender: anyHas((m) => Boolean(m.channel_options?.from_address)),
    integration: false
  }
}
