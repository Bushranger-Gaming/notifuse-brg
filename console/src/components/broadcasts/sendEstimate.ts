import type { Broadcast } from '../../services/api/broadcast'
import type { SenderDomainView } from '../../services/api/senderDomains'
import type { Workspace } from '../../services/api/types'
import { findMarketingSender } from '../../utils/marketingSenders'
import { resolveVariationTestSender } from './variationSender'

const DAY_MS = 24 * 60 * 60 * 1000

/** One address a broadcast goes out from, and its share of the people, 0 to 1. */
export interface SendingAddress {
  email: string
  share: number
}

/**
 * The addresses a broadcast goes out from: the pool of a variation by its weights, else its sender,
 * else the template's, else the default one, as the send resolves them. Every variation counts for an
 * equal part of the people. Null when one of them has no sender: the send would fail or pause.
 */
export function sendingAddresses(
  broadcast: Broadcast,
  workspace: Workspace | undefined
): SendingAddress[] | null {
  const { enabled, variations = [] } = broadcast.test_settings ?? {}
  const used = enabled ? variations : variations.slice(0, 1)
  if (used.length === 0) return null

  const shares = new Map<string, number>()
  const add = (email: string, share: number) => shares.set(email, (shares.get(email) ?? 0) + share)
  for (const variation of used) {
    const part = 1 / used.length
    const members = (variation.sender_pool?.senders ?? []).flatMap((member) => {
      const found = findMarketingSender(workspace, member.sender_id)
      return found ? [{ email: found.sender.email, weight: member.weight }] : []
    })
    const total = members.reduce((sum, member) => sum + member.weight, 0)
    if (total > 0) {
      for (const member of members) add(member.email, (part * member.weight) / total)
      continue
    }
    const resolved = resolveVariationTestSender(variation, workspace)
    if (resolved.status !== 'ready') return null
    add(resolved.sender.email, part)
  }
  return [...shares].map(([email, share]) => ({ email, share }))
}

export const domainOf = (email: string): string =>
  email.slice(email.lastIndexOf('@') + 1).trim().toLowerCase()

export type SendEstimate =
  /** About when the last email leaves, and how many sending days after the first one that is. */
  | { status: 'day'; day: Date; days: number }
  /** A sender sends nothing now, so nobody can say when the last email leaves. */
  | { status: 'stopped'; domains: string[] }
  /** The server does not say how much a sender sends in a day. */
  | { status: 'unknown' }

/** The first turn of the sending day after `at`; `resetUtc` is "HH:MM" in UTC. */
function nextReset(at: Date, resetUtc: string): Date {
  const [hour, minute] = resetUtc.split(':').map(Number)
  const reset = new Date(at)
  reset.setUTCHours(hour, minute, 0, 0)
  return reset > at ? reset : new Date(reset.getTime() + DAY_MS)
}

/**
 * When the last email of a send is likely to leave: each domain's part of the people against what is
 * left of its day and what it sends in the days after, spread over the day as a warming domain sends,
 * the slowest domain deciding. An estimate on
 * the early side when other campaigns use the same domains, and on the late side while a warm-up still
 * raises the limit.
 */
export function estimateSend(
  people: number,
  addresses: SendingAddress[],
  domains: SenderDomainView[],
  startsAt: Date,
  now: Date,
  resetUtc: string
): SendEstimate {
  const parts = new Map<string, number>()
  for (const { email, share } of addresses) {
    const domain = domainOf(email)
    parts.set(domain, (parts.get(domain) ?? 0) + share)
  }

  const stopped: string[] = []
  let days = 0
  let last = startsAt.getTime()
  const firstTurn = nextReset(startsAt, resetUtc)
  // Only a send that starts in the sending day under way finds part of it used up
  const startsToday = firstTurn.getTime() === nextReset(now, resetUtc).getTime()
  for (const [domain, share] of parts) {
    const view = domains.find((candidate) => candidate.domain.toLowerCase() === domain)
    // A server from before this field names the limit in words only
    if (!view || view.binding_limit === undefined) return { status: 'unknown' }
    const pace = view.pace_per_day
    if (pace === undefined) {
      if (view.binding_limit !== 'none') return { status: 'unknown' }
      continue
    }
    if (pace <= 0) {
      stopped.push(domain)
      continue
    }
    const part = Math.ceil(people * share)
    const room = Math.max(0, pace - (startsToday ? (view.sent_today ?? 0) : 0))
    if (part <= room) {
      // Inside the day it starts in, whose end it cannot pass
      last = Math.max(last, Math.min(startsAt.getTime() + (part / pace) * DAY_MS, firstTurn.getTime() - 1))
    } else {
      last = Math.max(last, firstTurn.getTime() + ((part - room) / pace) * DAY_MS - 1)
      days = Math.max(days, Math.ceil((part - room) / pace))
    }
  }
  if (stopped.length > 0) return { status: 'stopped', domains: stopped }
  return { status: 'day', day: new Date(last), days }
}
