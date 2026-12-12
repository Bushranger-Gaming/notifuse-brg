import type { Automation, AutomationStatus } from '../../services/api/automation'

/** Why a flow is in the answer: the way its trigger can fire from an import. */
export type FlowTrigger = 'joins_list' | 'contact_created' | 'rejoins_list' | 'segment' | 'contact_updated'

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
 * Which flows an import starts, read from the workspace's automations and their triggers, nothing
 * else. The server writes a timeline entry when a contact is created and when one joins a list, and
 * a flow's trigger is compiled against those entries, so a LIVE flow whose trigger is "joined a
 * chosen list" or "contact created" starts for the people the import adds (not for people already
 * on the list: the same membership writes nothing). A live flow on "rejoined a list", "confirmed", a
 * segment, or (when existing people are updated) "contact updated" may start, depending on who is
 * already in the CRM and on segments, which the page cannot work out. A paused flow has no trigger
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
      case 'list.resubscribed':
      case 'list.confirmed':
        if (chosen) kind = 'rejoins_list'
        break
      case 'segment.joined':
        kind = 'segment'
        break
      case 'contact.updated':
        if (options.updatesExisting) kind = 'contact_updated'
        break
      default:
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
