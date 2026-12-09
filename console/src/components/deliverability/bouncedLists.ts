import type { SuppressedAddress, SuppressedContact } from '../../services/api/deliverability'

/** The lists of an address a hard bounce took it out of: only bounced ones can be
 * re-enabled by hand, a complaint is the recipient's own verdict. */
export function bouncedLists(address: SuppressedAddress): SuppressedContact[] {
  return (address.lists ?? []).filter((list) => list.status === 'bounced')
}

/** The bounced lists that re-enabling can bring back: the history of the rest does not show the
 * contact was subscribed (or awaiting confirmation) before the bounce, so the server refuses
 * them rather than risk subscribing someone who opted out. */
export function restorableLists(address: SuppressedAddress): SuppressedContact[] {
  return bouncedLists(address).filter((list) => list.restore_status !== undefined)
}
