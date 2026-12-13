import { describe, it, expect } from 'vitest'
import {
  mailServiceHasTracking,
  mailServiceNotes,
  platformToSave,
  trackingToSave
} from './mailService'

describe('mailService', () => {
  it('names a platform on every save, "" for none', () => {
    expect(platformToSave(undefined)).toBe('')
    expect(platformToSave('')).toBe('')
    expect(platformToSave('unione')).toBe('unione')
    // A word the form does not know goes back as it came.
    expect(platformToSave('sendpulse')).toBe('sendpulse')
  })

  it('has the tracking field only for UniOne and Maileroo', () => {
    expect(['unione', 'maileroo', 'postal', '', undefined, 'sendpulse'].map(mailServiceHasTracking)).toEqual([
      true,
      true,
      false,
      false,
      false,
      false
    ])
  })

  it('sends tracking "off" only with a mail service that can track', () => {
    expect(trackingToSave('unione', 'off')).toBe('off')
    expect(trackingToSave('maileroo', 'off')).toBe('off')
    expect(trackingToSave('unione', undefined)).toBe('')
    // Whatever was chosen before, the server would answer 400 for these.
    expect(trackingToSave('postal', 'off')).toBe('')
    expect(trackingToSave('', 'off')).toBe('')
    expect(trackingToSave(undefined, 'off')).toBe('')
    expect(trackingToSave('sendpulse', 'off')).toBe('')
  })

  it('has no note for a mail service that does not change in a way worth saying', () => {
    expect(
      mailServiceNotes({ from: undefined, to: '', storedTracking: undefined, newTracking: '' })
    ).toEqual([])
  })
})
