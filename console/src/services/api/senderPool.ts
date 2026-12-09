// A sender pool spreads one email's recipients across several senders, in proportion to
// each sender's weight. It sits next to `sender_id` on a broadcast variation and on an
// automation email node config; when present it takes precedence over `sender_id`.
// The shape is the back end's contract, field for field.

export type SenderPoolMode = 'sequential' | 'random' | 'sticky'

export interface SenderPoolMember {
  sender_id: string
  // Integer percent, 1..100; the weights of one pool add up to exactly 100
  weight: number
}

export interface SenderPool {
  mode: SenderPoolMode
  // 2..50 senders, no sender twice
  senders: SenderPoolMember[]
}
