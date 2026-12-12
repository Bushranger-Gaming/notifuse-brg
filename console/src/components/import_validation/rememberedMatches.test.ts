import { describe, it, expect, beforeEach } from 'vitest'
import { rememberMatches, rememberedMatches } from './rememberedMatches'

const HEADERS = ['EmailNormalized', 'Email', 'FirstName', 'Surname', 'Brands', 'Marketable']
const FIELDS = new Set(['email', 'first_name', 'last_name', 'custom_string_6'])
const AUTOMATIC = { email: 'EmailNormalized', first_name: 'FirstName', last_name: 'Surname', custom_string_6: 'Brands' }
const BY_HAND = { email: 'Email', first_name: 'FirstName', custom_string_6: 'Brands' }

beforeEach(() => localStorage.clear())

describe('rememberedMatches', () => {
  it('has nothing for a set of headers it has not seen', () => {
    expect(rememberedMatches('ws1', HEADERS, FIELDS, AUTOMATIC)).toBeNull()
  })

  it('gives back the matching the person ended with for the same set of headers, in any order', () => {
    rememberMatches('ws1', HEADERS, BY_HAND, AUTOMATIC)
    expect(rememberedMatches('ws1', HEADERS, FIELDS, AUTOMATIC)).toEqual(BY_HAND)
    expect(rememberedMatches('ws1', [...HEADERS].reverse(), FIELDS, AUTOMATIC)).toEqual(BY_HAND)
    expect(rememberedMatches('ws1', HEADERS.slice(0, 5), FIELDS, AUTOMATIC)).toBeNull()
    expect(rememberedMatches('ws1', [...HEADERS, 'City'], FIELDS, AUTOMATIC)).toBeNull()
  })

  it('keeps each workspace apart', () => {
    rememberMatches('ws1', HEADERS, BY_HAND, AUTOMATIC)
    expect(rememberedMatches('ws2', HEADERS, FIELDS, AUTOMATIC)).toBeNull()
  })

  it('does not remember the automatic matching, and forgets an earlier one when the person goes back to it', () => {
    rememberMatches('ws1', HEADERS, AUTOMATIC, AUTOMATIC)
    expect(rememberedMatches('ws1', HEADERS, FIELDS, AUTOMATIC)).toBeNull()
    rememberMatches('ws1', HEADERS, BY_HAND, AUTOMATIC)
    rememberMatches('ws1', HEADERS, AUTOMATIC, AUTOMATIC)
    expect(rememberedMatches('ws1', HEADERS, FIELDS, AUTOMATIC)).toBeNull()
  })

  it('drops a remembered field that no longer exists, and keeps the rest', () => {
    rememberMatches('ws1', HEADERS, BY_HAND, AUTOMATIC)
    expect(rememberedMatches('ws1', HEADERS, new Set(['email', 'first_name']), AUTOMATIC)).toEqual({ email: 'Email', first_name: 'FirstName' })
  })

  it('has nothing when the email is not among what is left', () => {
    rememberMatches('ws1', HEADERS, { first_name: 'FirstName' }, AUTOMATIC)
    expect(rememberedMatches('ws1', HEADERS, FIELDS, AUTOMATIC)).toBeNull()
  })

  it('never gives back a column that only leaves people out', () => {
    rememberMatches('ws1', HEADERS, { ...BY_HAND, custom_string_7: 'Marketable' }, AUTOMATIC)
    expect(rememberedMatches('ws1', HEADERS, new Set([...FIELDS, 'custom_string_7']), AUTOMATIC)).toEqual(BY_HAND)
  })

  it('stores header names and field keys only, never a value or an address', () => {
    rememberMatches('ws1', HEADERS, BY_HAND, AUTOMATIC)
    const stored = localStorage.getItem('notifuse.import.matches.ws1') ?? ''
    expect(stored).toContain('first_name')
    expect(stored).not.toMatch(/@|example\.test|qa\+/)
  })

  it('keeps the latest thirty files of a workspace', () => {
    for (let n = 0; n < 35; n++) rememberMatches('ws1', [`Email${n}`, 'Other'], { email: `Email${n}` }, {})
    expect(rememberedMatches('ws1', ['Email0', 'Other'], new Set(['email']), {})).toBeNull()
    expect(rememberedMatches('ws1', ['Email34', 'Other'], new Set(['email']), {})).toEqual({ email: 'Email34' })
  })

  it('works when the browser holds something unreadable or will not store', () => {
    localStorage.setItem('notifuse.import.matches.ws1', '{not json')
    expect(rememberedMatches('ws1', HEADERS, FIELDS, AUTOMATIC)).toBeNull()
    localStorage.setItem('notifuse.import.matches.ws1', '[1,2]')
    expect(rememberedMatches('ws1', HEADERS, FIELDS, AUTOMATIC)).toBeNull()
    expect(() => rememberMatches('ws1', HEADERS, BY_HAND, AUTOMATIC)).not.toThrow()
  })
})
