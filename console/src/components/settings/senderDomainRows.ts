import { inTimezone, nowInTimezone } from '../../lib/workspaceTimezone'
import type { SenderDomainView } from '../../services/api/senderDomains'
import type { WorkspaceMember } from '../../services/api/workspace'

/** The share of bounced sends, in percent, above which a domain is flagged: the bounce gate's. */
export const BOUNCE_GATE_PERCENT = 5

/** The gate judges nothing on fewer sends than this: three bounces of twenty say little. */
export const BOUNCE_GATE_MIN_SENDS = 100

/** Whether the domain's mail is held, whoever holds it. */
export const isSenderDomainHeld = (view: SenderDomainView): boolean =>
  view.state.startsWith('held_')

/** Bounced as a percentage of sent over the last 24 hours; undefined when nothing was sent. */
export function bouncePercent(view: SenderDomainView): number | undefined {
  const { sent, bounced } = view.last_24h
  return sent > 0 ? (bounced / sent) * 100 : undefined
}

export function isAboveBounceGate(view: SenderDomainView): boolean {
  const percent = bouncePercent(view)
  return (
    percent !== undefined &&
    view.last_24h.sent >= BOUNCE_GATE_MIN_SENDS &&
    percent > BOUNCE_GATE_PERCENT
  )
}

/** "11 Dec", on the workspace's clock. */
export const dayOf = (raw: string, timezone: string): string =>
  inTimezone(raw, timezone).format('D MMM')

/** "09:12" for a moment of today on the workspace's clock, undefined for any other day. */
export function timeIfToday(raw: string, timezone: string, now?: Date): string | undefined {
  const at = inTimezone(raw, timezone)
  return at.format('YYYY-MM-DD') === nowInTimezone(timezone, now).format('YYYY-MM-DD')
    ? at.format('HH:mm')
    : undefined
}

/**
 * Who a stored writer id is. The records keep the id of a user or of an API key; the members
 * list knows both, by email, and the part before the "@" is the name people go by. Undefined
 * for an id the list does not hold (a member who left, the migration): an id says nothing to
 * a reader.
 */
export function writerName(
  id: string | undefined,
  members: readonly WorkspaceMember[]
): string | undefined {
  if (!id) return undefined
  const email = members.find((member) => member.user_id === id)?.email
  return email ? email.split('@')[0] : undefined
}
