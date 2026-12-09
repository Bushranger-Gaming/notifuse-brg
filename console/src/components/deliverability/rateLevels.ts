// How worrying a day's complaint or hard-bounce rate is. Mailbox providers watch both:
// Gmail's bulk-sender guidance asks senders to keep complaints under 0.1% and never to
// reach 0.3%, and a hard-bounce rate above a few percent says the list is stale.
//
//   complaints:   Elevated above 0.1%, High from 0.3%
//   hard bounces: Elevated above 2%,   High above 5%
//
// The comparisons multiply instead of dividing, so a day sitting exactly on a limit is
// judged on whole numbers and never on a float that came out as 0.30000000000000004.

export type RateLevel = 'ok' | 'elevated' | 'high'

export function complaintLevel(complaints: number, sent: number): RateLevel {
  if (sent <= 0 || complaints <= 0) return 'ok'
  if (complaints * 1000 >= sent * 3) return 'high'
  if (complaints * 1000 > sent) return 'elevated'
  return 'ok'
}

export function hardBounceLevel(hardBounces: number, sent: number): RateLevel {
  if (sent <= 0 || hardBounces <= 0) return 'ok'
  if (hardBounces * 100 > sent * 5) return 'high'
  if (hardBounces * 100 > sent * 2) return 'elevated'
  return 'ok'
}
