import type { SenderPool, SenderPoolMember, SenderPoolMode } from '../services/api/senderPool'
import type { DestinationGroup } from '../services/api/workspace'
import type { SenderOption, SenderOptionGroup, SenderSelectOption } from './marketingSenders'

// The bounds and the shape rules of a sender pool, mirroring the back end's validation so
// the console says what is wrong before the request, and never sends a pool the server
// would refuse for its shape. Whether each sender exists is for the server to say.
export const SENDER_POOL_MIN_SENDERS = 2
export const SENDER_POOL_MAX_SENDERS = 50
export const SENDER_POOL_MODES: readonly SenderPoolMode[] = ['sequential', 'random', 'sticky']

// Whole percents that add up to 100 across `count` senders; the first `100 % count`
// senders carry the extra point, so three senders split 34, 33 and 33.
export const evenWeights = (count: number): number[] => {
  if (count <= 0) return []
  const base = Math.floor(100 / count)
  const extra = 100 % count
  return Array.from({ length: count }, (_, index) => base + (index < extra ? 1 : 0))
}

// How a weight shows in its input: with its percent sign, and as nothing at all while the
// input holds no number (a cleared box is not "undefined%").
export const formatWeight = (value: string | number | null | undefined): string =>
  value === undefined || value === null || value === '' ? '' : `${value}%`

// What a weight input holds as a number: the whole number typed, without its percent sign;
// 0 (a weight the shape check refuses) for a box with no number in it, never NaN.
export const parseWeight = (text: string | undefined): number => {
  const parsed = parseInt((text ?? '').replace('%', ''), 10)
  return Number.isNaN(parsed) ? 0 : parsed
}

export const senderPoolTotal = (pool: SenderPool): number =>
  pool.senders.reduce((sum, member) => sum + (Number.isFinite(member.weight) ? member.weight : 0), 0)

export const splitPoolEvenly = (pool: SenderPool): SenderPool => {
  const weights = evenWeights(pool.senders.length)
  return {
    ...pool,
    senders: pool.senders.map((member, index) => ({ ...member, weight: weights[index] }))
  }
}

// Whether the weights are exactly the even split of their count: a pool nobody tuned by
// hand, which can follow its senders being added or removed.
const isEvenSplit = (pool: SenderPool): boolean => {
  const weights = evenWeights(pool.senders.length)
  return pool.senders.every((member, index) => member.weight === weights[index])
}

// Adds a sender to the pool. An evenly split pool stays evenly split; a hand-tuned one
// keeps its weights and the new sender takes what is left of the 100 (at least 1), so the
// total indicator, not a silent rebalance, tells the user what to adjust.
export const addPoolSender = (pool: SenderPool, senderId: string): SenderPool => {
  if (
    pool.senders.length >= SENDER_POOL_MAX_SENDERS ||
    pool.senders.some((member) => member.sender_id === senderId)
  ) {
    return pool
  }
  if (isEvenSplit(pool)) {
    return splitPoolEvenly({
      ...pool,
      senders: [...pool.senders, { sender_id: senderId, weight: 0 }]
    })
  }
  const room = 100 - senderPoolTotal(pool)
  const weight = Math.min(100, Math.max(1, room))
  return { ...pool, senders: [...pool.senders, { sender_id: senderId, weight }] }
}

// Removes a sender from the pool; an evenly split pool is split evenly again.
export const removePoolSender = (pool: SenderPool, senderId: string): SenderPool => {
  const remaining = {
    ...pool,
    senders: pool.senders.filter((member) => member.sender_id !== senderId)
  }
  return isEvenSplit(pool) ? splitPoolEvenly(remaining) : remaining
}

export const setPoolWeight = (pool: SenderPool, senderId: string, weight: number): SenderPool => ({
  ...pool,
  senders: pool.senders.map((member) =>
    member.sender_id === senderId ? { ...member, weight } : member
  )
})

/** Who a sender of a pool sends to, as the one select beside it offers it. */
export type PoolProviders = 'all' | 'only-microsoft' | 'not-microsoft'

const isJustMicrosoft = (groups: readonly DestinationGroup[] | undefined): boolean =>
  groups?.length === 1 && groups[0] === 'microsoft'

// The choice a sender's lists stand for; 'custom' for lists only the API writes (Gmail and
// Yahoo, say), which the select shows as they are and keeps until the user picks another.
export const poolProvidersOf = (member: SenderPoolMember): PoolProviders | 'custom' => {
  const only = member.only_groups ?? []
  const except = member.except_groups ?? []
  if (only.length === 0 && except.length === 0) return 'all'
  if (except.length === 0 && isJustMicrosoft(only)) return 'only-microsoft'
  if (only.length === 0 && isJustMicrosoft(except)) return 'not-microsoft'
  return 'custom'
}

// Sets who a sender sends to. Both lists are dropped first: the server refuses an entry with
// both, and an entry for all providers names neither.
export const setPoolProviders = (
  pool: SenderPool,
  senderId: string,
  providers: PoolProviders
): SenderPool => ({
  ...pool,
  senders: pool.senders.map((member) => {
    if (member.sender_id !== senderId) return member
    const { only_groups, except_groups, ...rest } = member
    void only_groups
    void except_groups
    if (providers === 'only-microsoft') return { ...rest, only_groups: ['microsoft'] }
    if (providers === 'not-microsoft') return { ...rest, except_groups: ['microsoft'] }
    return rest
  })
})

// Whether the server may pick the sender for an address of the group (its own rule, ServesGroup).
const servesGroup = (member: SenderPoolMember, group: DestinationGroup): boolean =>
  (!member.only_groups?.length || member.only_groups.includes(group)) &&
  !member.except_groups?.includes(group)

// Whether a pool with senders leaves Microsoft addresses to none of them. The server then
// sends to those people from the whole pool, which the user should hear of.
export const leavesOutMicrosoft = (pool: SenderPool): boolean =>
  pool.senders.length > 0 && !pool.senders.some((member) => servesGroup(member, 'microsoft'))

export type SenderPoolIssue =
  | { kind: 'too-few' }
  | { kind: 'too-many' }
  | { kind: 'duplicate' }
  | { kind: 'weight' }
  | { kind: 'total'; total: number }

const isValidWeight = (weight: number): boolean =>
  Number.isInteger(weight) && weight >= 1 && weight <= 100

// Everything wrong with the shape of a pool, in the order the user should fix it: the
// senders first, then their weights. A pool with no issue is one the server accepts as to
// shape. An absent pool (one sender) has none.
export const senderPoolIssues = (pool: SenderPool | undefined): SenderPoolIssue[] => {
  if (!pool) return []
  const issues: SenderPoolIssue[] = []
  const count = pool.senders.length
  if (count < SENDER_POOL_MIN_SENDERS) issues.push({ kind: 'too-few' })
  if (count > SENDER_POOL_MAX_SENDERS) issues.push({ kind: 'too-many' })
  if (new Set(pool.senders.map((member) => member.sender_id)).size !== count) {
    issues.push({ kind: 'duplicate' })
  }
  if (!pool.senders.every((member) => isValidWeight(member.weight))) {
    issues.push({ kind: 'weight' })
  }
  const total = senderPoolTotal(pool)
  if (total !== 100) issues.push({ kind: 'total', total })
  return issues
}

// Plain-English message of an issue, for the places that are not translated (the
// automation flow validation, whose messages are all English).
export const describeSenderPoolIssue = (issue: SenderPoolIssue): string => {
  switch (issue.kind) {
    case 'too-few':
      return `Sender pool needs at least ${SENDER_POOL_MIN_SENDERS} senders`
    case 'too-many':
      return `Sender pool can have at most ${SENDER_POOL_MAX_SENDERS} senders`
    case 'duplicate':
      return 'Sender pool lists a sender more than once'
    case 'weight':
      return 'Sender pool weights must be whole numbers from 1 to 100'
    case 'total':
      return `Sender pool weights must sum to 100 (currently ${issue.total})`
  }
}

const isOptionGroup = (option: SenderSelectOption): option is SenderOptionGroup =>
  'options' in option

// The sender options of a picker, groups flattened, to look a sender's label up by id.
export const flattenSenderOptions = (options: SenderSelectOption[]): SenderOption[] =>
  options.flatMap((option) => (isOptionGroup(option) ? option.options : [option]))

// The options of a picker without the senders already chosen; a group left empty is
// dropped, and a picker that was flat stays flat.
export const withoutSenderOptions = (
  options: SenderSelectOption[],
  excluded: ReadonlySet<string>
): SenderSelectOption[] =>
  options.flatMap((option): SenderSelectOption[] => {
    if (!isOptionGroup(option)) return excluded.has(option.value) ? [] : [option]
    const kept = option.options.filter((entry) => !excluded.has(entry.value))
    return kept.length > 0 ? [{ ...option, options: kept }] : []
  })
