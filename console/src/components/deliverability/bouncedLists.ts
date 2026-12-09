import type { SuppressedAddress, SuppressedContact } from '../../services/api/deliverability'

/** The lists of an address a hard bounce took it out of: only bounced ones can be
 * re-enabled by hand, a complaint is the recipient's own verdict. */
export function bouncedLists(address: SuppressedAddress): SuppressedContact[] {
  return address.lists.filter((list) => list.status === 'bounced')
}
