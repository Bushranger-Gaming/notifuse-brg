import type { Automation, AutomationStatus } from '../../services/api/automation'

/** Why a flow is in the answer: the way its trigger can fire from an import. */
export type FlowTrigger =
  | 'joins_list'
  | 'contact_created'
  | 'confirms_list'
  | 'segment'
  | 'contact_updated'
  | 'other'

export interface ImportFlow {
  id: string
  name: string
  status: AutomationStatus
  trigger: FlowTrigger
  /** The chosen list whose joining starts it; set for the list triggers. */
  listId?: string
}

/** The flows an import touches, sorted into what the page says about each. */
export interface ImportFlows {
  /** Live flows that start for people who join a chosen list or whose contact is created. */
  starts: ImportFlow[]
  /** Live flows that may start: who is already in the CRM and which segments they fall in decide. */
  mayStart: ImportFlow[]
  /** Flows on a chosen list (or on a contact being created) that are paused: people added now do not get them. */
  paused: ImportFlow[]
  /** Drafts on the same triggers: they start nobody. */
  drafts: ImportFlow[]
}

const byName = (a: ImportFlow, b: ImportFlow) => a.name.localeCompare(b.name)

/**
 * The trigger kinds an import cannot cause, each checked in the server code (the DB triggers that
 * write contact_timeline, which is what an automation's trigger is compiled against):
 *
 * - contact.deleted, list.removed: an import never deletes a contact or sets a list row's
 *   deleted_at; it only clears it.
 * - list.unsubscribed, list.bounced, list.complained, list.pending, list.resubscribed: the import
 *   subscribes with status active, and its upsert (`BulkAddContactsToLists`) leaves a row whose
 *   status is unsubscribed, bounced or complained exactly as it is (`WHERE contact_lists.status NOT
 *   IN (...)`), so no such status is ever written and a person who left is never brought back.
 * - email.*: written by message history (opens, clicks, bounces), never by a contact write.
 * - custom_event: written by the events API.
 *
 * Any other kind, including one a later server adds, may start from an import and is said so.
 */
const NEVER_FROM_AN_IMPORT: ReadonlySet<string> = new Set([
  'contact.deleted',
  'list.removed',
  'list.unsubscribed',
  'list.bounced',
  'list.complained',
  'list.pending',
  'list.resubscribed',
  'email.opened',
  'email.clicked',
  'email.bounced',
  'email.complained',
  'email.unsubscribed',
  'custom_event'
])

/**
 * Which flows an import starts, read from the workspace's automations and their triggers, nothing
 * else. The server writes a timeline entry when a contact is created (contact.created) and when one
 * is newly added to a list (list.subscribed), and a flow's trigger is compiled against those
 * entries, so a LIVE flow whose trigger is "joined a chosen list" or "contact created" starts for
 * the people the import adds (not for people already on the list: the same membership writes
 * nothing). Writing the check results onto the contact afterwards (email_check_*) is not a tracked
 * change and writes no contact.updated. A live flow that may start, depending on who is already in
 * the CRM and on segments, which the page cannot work out: "confirmed" on a chosen list (a pending
 * member the import activates), a segment joined or left, "contact updated" (only when existing
 * people are updated), and any kind this code does not know. A paused flow has no trigger
 * installed: people added now never get it, not even after it is resumed.
 */
export function flowsForImport(
  automations: ReadonlyArray<Automation>,
  listIds: ReadonlyArray<string>,
  options: { updatesExisting: boolean }
): ImportFlows {
  const result: ImportFlows = { starts: [], mayStart: [], paused: [], drafts: [] }
  for (const automation of automations) {
    const trigger = automation.trigger
    if (!trigger || automation.deleted_at) continue
    const chosen = Boolean(trigger.list_id) && listIds.includes(trigger.list_id as string)
    let kind: FlowTrigger | null = null
    let certain = false
    switch (trigger.event_kind) {
      case 'list.subscribed':
        if (chosen) {
          kind = 'joins_list'
          certain = true
        }
        break
      case 'contact.created':
        kind = 'contact_created'
        certain = true
        break
      case 'list.confirmed':
        if (chosen) kind = 'confirms_list'
        break
      case 'segment.joined':
      case 'segment.left':
        kind = 'segment'
        break
      case 'contact.updated':
        if (options.updatesExisting) kind = 'contact_updated'
        break
      default:
        // A kind that cannot come from an import is left out; every other one may start.
        if (!NEVER_FROM_AN_IMPORT.has(trigger.event_kind)) kind = 'other'
        break
    }
    if (!kind) continue
    const flow: ImportFlow = {
      id: automation.id,
      name: automation.name,
      status: automation.status,
      trigger: kind,
      listId: chosen ? (trigger.list_id as string) : undefined
    }
    if (automation.status === 'live') {
      ;(certain ? result.starts : result.mayStart).push(flow)
    } else if (certain) {
      // Only the triggers that fire for sure are worth naming when the flow is off.
      ;(automation.status === 'paused' ? result.paused : result.drafts).push(flow)
    }
  }
  result.starts.sort(byName)
  result.mayStart.sort(byName)
  result.paused.sort(byName)
  result.drafts.sort(byName)
  return result
}

/** True when the import starts, or may start, a live flow: people will get emails because of it. */
export function startsLiveFlows(flows: ImportFlows | null): boolean {
  return Boolean(flows && (flows.starts.length > 0 || flows.mayStart.length > 0))
}
