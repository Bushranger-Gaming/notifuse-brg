// What the SMTP form knows about the mail service behind an integration (EmailProvider.platform)
// and whether its own tracking of links and opens is switched off (EmailProvider.provider_tracking).
// Kept apart from the component so the rules about what is saved and what is asked can be read,
// and tested, without a form.

export const MAIL_SERVICES = ['unione', 'maileroo', 'postal'] as const

// The mail services that can track links and opens themselves. The server refuses
// provider_tracking "off" for any other word, so the field only exists for these.
const TRACKING_SERVICES = ['unione', 'maileroo']

export const mailServiceHasTracking = (platform: string | undefined): boolean =>
  platform !== undefined && TRACKING_SERVICES.includes(platform)

// A missing field and "" are the same thing in the form. They are not on the wire, which is why
// the save always sends the word: a missing field means "keep what is stored", "" clears it.
export const platformToSave = (platform: string | undefined): string => platform ?? ''

// "off" travels only with a mail service that can track. For None, Postal or a word the form does
// not know it is "" whatever was chosen before, so a choice left behind by switching the mail
// service can never reach the server.
export const trackingToSave = (
  platform: string | undefined,
  tracking: string | undefined
): string => (mailServiceHasTracking(platform) ? (tracking ?? '') : '')

// The mail service and the tracking an integration had when its form was opened. The form is
// compared with these, not with the workspace as it is at the save: somebody else may have changed
// the integration meanwhile, and that must not be undone by a save that never touched it.
export interface MailServiceAtOpening {
  // "" for no mail service.
  platform: string
  // "" for as set in the account. Stored missing and "" are the same.
  tracking: string
}

export const mailServiceAtOpening = (stored: {
  platform?: string
  provider_tracking?: string
}): MailServiceAtOpening => ({
  platform: platformToSave(stored.platform),
  tracking: stored.provider_tracking ?? ''
})

export const mailServiceChanged = (
  atOpening: MailServiceAtOpening,
  platform: string | undefined
): boolean => platformToSave(platform) !== atOpening.platform

// What a save of an SMTP form sends of the two fields. The server keeps a field a save leaves out
// and clears one that is "", so only what the person changed goes, and a new integration (nothing
// at opening) sends both.
//  - the mail service changed: both, as the tracking belongs to it;
//  - only the tracking changed: the tracking alone, the server checks "off" against the stored
//    mail service;
//  - neither: nothing, so a word stored by somebody else, or a change made while the form was
//    open, is not cleared by a save of the name.
// The tracking is compared as it would be sent. Choosing another mail service starts the tracking
// over (""), so UniOne with "off", then Maileroo, then UniOne again is a changed tracking.
export const mailServiceToSave = ({
  atOpening,
  platform,
  tracking
}: {
  atOpening: MailServiceAtOpening | undefined
  platform: string | undefined
  tracking: string | undefined
}): { platform?: string; provider_tracking?: string } => {
  const toSend = {
    platform: platformToSave(platform),
    provider_tracking: trackingToSave(platform, tracking)
  }
  if (!atOpening || mailServiceChanged(atOpening, platform)) return toSend
  if (toSend.provider_tracking !== trackingToSave(atOpening.platform, atOpening.tracking)) {
    return { provider_tracking: toSend.provider_tracking }
  }
  return {}
}

// The sentences the question may carry, one per thing that happens. The component owns the words.
export type MailServiceNote =
  | 'to_unione'
  | 'unione_told_not_to_track'
  | 'from_unione'
  | 'to_maileroo'
  | 'maileroo_told_not_to_track'
  | 'tracking_ends'
  | 'to_postal'
  | 'from_postal'

interface MailServiceChange {
  // What is stored now, and what the form would save.
  from: string | undefined
  to: string
  // The stored tracking, and the tracking this save would send.
  storedTracking: string | undefined
  newTracking: string
}

export const mailServiceNotes = ({
  from: storedFrom,
  to,
  storedTracking,
  newTracking
}: MailServiceChange): MailServiceNote[] => {
  const from = platformToSave(storedFrom)
  const notes: MailServiceNote[] = []

  if (to === 'unione') {
    notes.push('to_unione')
    if (newTracking === 'off') notes.push('unione_told_not_to_track')
  }
  if (from === 'unione') notes.push('from_unione')
  if (to === 'maileroo') {
    notes.push(newTracking === 'off' ? 'maileroo_told_not_to_track' : 'to_maileroo')
  }
  // Also from UniOne to Maileroo and back: the choice starts over with the mail service.
  if (storedTracking === 'off' && newTracking !== 'off') {
    notes.push('tracking_ends')
  }
  if (to === 'postal') notes.push('to_postal')
  if (from === 'postal') notes.push('from_postal')

  return notes
}
