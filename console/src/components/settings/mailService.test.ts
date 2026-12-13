import { describe, it, expect } from 'vitest'
import {
  mailServiceAtOpening,
  mailServiceChanged,
  mailServiceHasTracking,
  mailServiceNotes,
  mailServiceToSave,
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

  describe('what the form was opened with', () => {
    it('takes a missing platform and a missing tracking as ""', () => {
      expect(mailServiceAtOpening({})).toEqual({ platform: '', tracking: '' })
      expect(mailServiceAtOpening({ platform: 'unione', provider_tracking: 'off' })).toEqual({
        platform: 'unione',
        tracking: 'off'
      })
    })

    it('says the mail service changed only when it differs from the one at opening', () => {
      const none = mailServiceAtOpening({})
      expect(mailServiceChanged(none, undefined)).toBe(false)
      expect(mailServiceChanged(none, '')).toBe(false)
      expect(mailServiceChanged(none, 'unione')).toBe(true)
      expect(mailServiceChanged(mailServiceAtOpening({ platform: 'sendpulse' }), 'sendpulse')).toBe(false)
    })
  })

  describe('mailServiceToSave', () => {
    const at = (platform?: string, provider_tracking?: string) =>
      mailServiceAtOpening({ platform, provider_tracking })

    it('sends both for a new integration, whatever they are', () => {
      expect(mailServiceToSave({ atOpening: undefined, platform: '', tracking: '' })).toEqual({
        platform: '',
        provider_tracking: ''
      })
      expect(mailServiceToSave({ atOpening: undefined, platform: 'unione', tracking: 'off' })).toEqual({
        platform: 'unione',
        provider_tracking: 'off'
      })
    })

    it('sends both when the mail service changed, the tracking as it would be sent', () => {
      expect(
        mailServiceToSave({ atOpening: at(), platform: 'unione', tracking: 'off' })
      ).toEqual({ platform: 'unione', provider_tracking: 'off' })
      // "off" does not follow the person to a mail service that cannot track.
      expect(
        mailServiceToSave({ atOpening: at('unione', 'off'), platform: 'postal', tracking: 'off' })
      ).toEqual({ platform: 'postal', provider_tracking: '' })
      expect(
        mailServiceToSave({ atOpening: at('unione', 'off'), platform: '', tracking: '' })
      ).toEqual({ platform: '', provider_tracking: '' })
    })

    it('sends the tracking alone when only the tracking changed', () => {
      expect(
        mailServiceToSave({ atOpening: at('unione'), platform: 'unione', tracking: 'off' })
      ).toEqual({ provider_tracking: 'off' })
      expect(
        mailServiceToSave({ atOpening: at('maileroo', 'off'), platform: 'maileroo', tracking: '' })
      ).toEqual({ provider_tracking: '' })
    })

    it('sends neither when nothing changed, however the stored tracking is written', () => {
      for (const stored of [undefined, '', 'off']) {
        expect(
          mailServiceToSave({ atOpening: at('unione', stored), platform: 'unione', tracking: stored })
        ).toEqual({})
      }
      expect(mailServiceToSave({ atOpening: at(), platform: undefined, tracking: undefined })).toEqual({})
      expect(mailServiceToSave({ atOpening: at(), platform: '', tracking: 'off' })).toEqual({})
    })

    it('leaves a stored word the form does not know alone, as it stands', () => {
      expect(
        mailServiceToSave({ atOpening: at('sendpulse', 'x'), platform: 'sendpulse', tracking: 'x' })
      ).toEqual({})
      expect(
        mailServiceToSave({ atOpening: at('sendpulse'), platform: 'sendpulse', tracking: undefined })
      ).toEqual({})
    })

    it('counts a change and a change back as no change', () => {
      // None, UniOne, None: the form ends where it began.
      expect(mailServiceToSave({ atOpening: at(), platform: '', tracking: '' })).toEqual({})
      // UniOne with "off", Postal, back to UniOne: the tracking started over on the way, "" is a
      // change from "off".
      expect(
        mailServiceToSave({ atOpening: at('unione', 'off'), platform: 'unione', tracking: '' })
      ).toEqual({ provider_tracking: '' })
    })

    it('does not take a tracking nobody can see for a change', () => {
      // Opened with Postal and a tracking word the field never showed.
      expect(
        mailServiceToSave({ atOpening: at('postal', 'off'), platform: 'postal', tracking: 'off' })
      ).toEqual({})
    })
  })
})
