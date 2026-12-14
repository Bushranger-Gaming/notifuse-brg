// A sender pool spreads one email's recipients across several senders, in proportion to
// each sender's weight. It sits next to `sender_id` on a broadcast variation and on an
// automation email node config; when present it takes precedence over `sender_id`.
// The shape is the back end's contract, field for field.

import type { DestinationGroup } from './workspace'

export type SenderPoolMode = 'sequential' | 'random' | 'sticky'

export interface SenderPoolMember {
  sender_id: string
  // Integer percent, 1..100; the weights of one pool add up to exactly 100
  weight: number
  // The mailbox providers the sender is limited to, for a flow's email step only: the only
  // ones it sends to, or the ones it does not. At most one of the two; neither is all of them.
  only_groups?: DestinationGroup[]
  except_groups?: DestinationGroup[]
}

export interface SenderPool {
  mode: SenderPoolMode
  // 2..50 senders, no sender twice
  senders: SenderPoolMember[]
  // A sticky pool on a flow's email step only: 'wait' keeps a person on their own sender while
  // its domain is held or at its day cap, 'move' (or nothing) places them among the others
  when_full?: 'move' | 'wait'
}
