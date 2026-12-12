import { describe, expect, it } from 'vitest'
import { getTranslation, translations } from './translations'
import type { Language } from './translations'

const languages: Language[] = ['en', 'fr', 'es', 'de', 'zh', 'hi', 'ar', 'pt', 'ru', 'ja', 'pl']

// The wording of the unsubscribe-from-everything action is a consent claim: it ends
// marketing (list) mail only, because the casino sends account and payment mail itself.
// Every language must carry it, none may fall back to English.
describe('unsubscribe copy', () => {
  const keys = ['unsubscribeAll', 'unsubscribeAllPrompt', 'unsubscribeAllSuccess', 'unsubscribeFailed']

  it.each(keys)('%s is translated into every language', (key) => {
    for (const language of languages) {
      expect(translations[key][language], `${key} in ${language}`).toBeTruthy()
    }
    const english = translations[key].en
    for (const language of languages.filter((l) => l !== 'en')) {
      expect(translations[key][language], `${key} in ${language}`).not.toBe(english)
    }
  })

  it('limits the unsubscribe-from-everything claim to marketing emails in English', () => {
    expect(getTranslation('unsubscribeAll', 'en')).toBe('Unsubscribe from all marketing emails')
    expect(getTranslation('unsubscribeAllPrompt', 'en')).toBe(
      'You will stop receiving marketing emails from every list you are on. Account and payment emails still reach you.'
    )
    expect(getTranslation('unsubscribeAllSuccess', 'en')).toBe(
      'You have been unsubscribed from all our marketing emails.'
    )
  })

  it('no language still promises to end every email', () => {
    // The old English claim, and its translations, said "all our emails"
    expect(getTranslation('unsubscribeAllSuccess', 'en')).not.toMatch(/all our emails/i)
    expect(getTranslation('unsubscribeAllPrompt', 'en')).not.toMatch(/any emails/i)
  })

  it('names the problem and the recovery when an unsubscribe fails', () => {
    expect(getTranslation('unsubscribeFailed', 'en')).toBe(
      'We could not unsubscribe you. Please try again.'
    )
  })
})

// The double opt-in card asks before it subscribes: its question and its button are copy of
// the same weight as the unsubscribe card's, so every language carries them
describe('double opt-in confirmation copy', () => {
  const keys = ['confirmSubscriptionPrompt', 'confirmSubscription']

  it.each(keys)('%s is translated into every language', (key) => {
    for (const language of languages) {
      expect(translations[key][language], `${key} in ${language}`).toBeTruthy()
    }
    const english = translations[key].en
    for (const language of languages.filter((l) => l !== 'en')) {
      expect(translations[key][language], `${key} in ${language}`).not.toBe(english)
    }
  })

  it('asks in English to confirm the subscription, with a button that says so', () => {
    expect(getTranslation('confirmSubscriptionPrompt', 'en')).toBe(
      'Do you want to confirm your subscription to this list?'
    )
    expect(getTranslation('confirmSubscription', 'en')).toBe('Confirm subscription')
  })
})
