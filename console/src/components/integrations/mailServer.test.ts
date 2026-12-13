import { describe, it, expect } from 'vitest'
import {
  baseChecksPerMinute,
  mailServersOn,
  mailServerToSave,
  readMailServer,
  settleChecks,
  type MailServerForm
} from './mailServer'

const off: MailServerForm = { hotmail: false, others: false, checksPerMinute: 2, text: '' }

describe('what a stored mail server object stands for', () => {
  it('reads a missing or empty one as everything off, no text and 2 a minute', () => {
    expect(readMailServer(undefined)).toEqual(off)
    expect(readMailServer({})).toEqual(off)
  })

  it('reads the two switches, the text and the number', () => {
    expect(
      readMailServer({ hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'x y', checks_per_minute: 3 })
    ).toEqual({ hotmail: true, others: true, checksPerMinute: 3, text: 'x y' })
  })

  it('reads the special switch as on only with others AND special_answer_exists', () => {
    expect(readMailServer({ others: true, special_answer_exists: true }).others).toBe(true)
    expect(readMailServer({ others: true }).others).toBe(false)
    expect(readMailServer({ others: true, special_answer_exists: false }).others).toBe(false)
    expect(readMailServer({ others: false, special_answer_exists: true }).others).toBe(false)
  })

  it('takes a stored number only when it is a whole number from 1 to 4, else 2', () => {
    for (const ok of [1, 2, 3, 4]) expect(baseChecksPerMinute({ checks_per_minute: ok })).toBe(ok)
    for (const bad of [0, 5, 2.5, -1, Number.NaN]) expect(baseChecksPerMinute({ checks_per_minute: bad })).toBe(2)
    expect(baseChecksPerMinute(undefined)).toBe(2)
  })
})

describe('how many switches are on', () => {
  it('counts none, one (either) and both', () => {
    expect(mailServersOn(off)).toBe(0)
    expect(mailServersOn({ hotmail: true, others: false })).toBe(1)
    expect(mailServersOn({ hotmail: false, others: true })).toBe(1)
    expect(mailServersOn({ hotmail: true, others: true })).toBe(2)
  })
})

describe('the number of checks a minute when its field is left', () => {
  it('goes back to the stored number, or 2, when emptied', () => {
    expect(settleChecks(null, { checks_per_minute: 3 })).toBe(3)
    expect(settleChecks(null, undefined)).toBe(2)
    expect(settleChecks(null, { checks_per_minute: 9 })).toBe(2)
  })

  it('makes a typed number whole and keeps it from 1 to 4', () => {
    expect(settleChecks(3, undefined)).toBe(3)
    expect(settleChecks(2.6, undefined)).toBe(3)
    expect(settleChecks(0, undefined)).toBe(1)
    expect(settleChecks(9, undefined)).toBe(4)
  })
})

describe('what a save sends', () => {
  it('sends nothing when nothing changed, whatever is stored', () => {
    expect(mailServerToSave(undefined, off)).toBeUndefined()
    expect(mailServerToSave({}, off)).toBeUndefined()
    const stored = { hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'abc', checks_per_minute: 4 }
    expect(mailServerToSave(stored, readMailServer(stored))).toBeUndefined()
    // A half state shows as off; left alone it is not a change.
    expect(mailServerToSave({ others: true }, readMailServer({ others: true }))).toBeUndefined()
    // Text with spaces around it that was stored as it is: not a change either.
    const spaced = { others: true, special_answer_exists: true, special_answer_text: ' abc ' }
    expect(mailServerToSave(spaced, readMailServer(spaced))).toBeUndefined()
  })

  it('sends the whole object when the hotmail switch changed', () => {
    expect(mailServerToSave(undefined, { ...off, hotmail: true })).toEqual({
      hotmail: true,
      others: false,
      special_answer_exists: false,
      special_answer_text: '',
      checks_per_minute: 2
    })
  })

  it('sets others and special_answer_exists together, and clears both together', () => {
    expect(mailServerToSave(undefined, { ...off, others: true })).toMatchObject({ others: true, special_answer_exists: true })
    const stored = { others: true, special_answer_exists: true }
    expect(mailServerToSave(stored, { ...off })).toMatchObject({ others: false, special_answer_exists: false })
  })

  it('sends a stored half state as both false once something else is saved, as the form showed it', () => {
    expect(mailServerToSave({ others: true }, { ...off, hotmail: true })).toMatchObject({
      hotmail: true,
      others: false,
      special_answer_exists: false
    })
  })

  it('sends a changed number and a changed text, the text trimmed and empty as an empty string', () => {
    const stored = { others: true, special_answer_exists: true, special_answer_text: 'abc', checks_per_minute: 3 }
    const form = readMailServer(stored)
    expect(mailServerToSave(stored, { ...form, checksPerMinute: 4 })).toMatchObject({ checks_per_minute: 4, special_answer_text: 'abc' })
    expect(mailServerToSave(stored, { ...form, text: '  new words  ' })).toMatchObject({ special_answer_text: 'new words' })
    expect(mailServerToSave(stored, { ...form, text: '   ' })).toMatchObject({ special_answer_text: '' })
  })

  it('keeps the text to 200 characters and the number from 1 to 4', () => {
    const sent = mailServerToSave(undefined, { hotmail: true, others: true, checksPerMinute: 9, text: 'a'.repeat(250) })
    expect(sent?.special_answer_text).toHaveLength(200)
    expect(sent?.checks_per_minute).toBe(4)
  })

  it('takes an emptied number as the stored one, or 2', () => {
    expect(mailServerToSave({ hotmail: true, checks_per_minute: 3 }, { ...off, hotmail: true, checksPerMinute: null })).toBeUndefined()
    expect(mailServerToSave(undefined, { ...off, hotmail: true, checksPerMinute: null })).toMatchObject({ checks_per_minute: 2 })
  })

  it('keeps what is not shown as it is stored: the number with both switches off, the text with the special switch off', () => {
    const stored = { hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'abc', checks_per_minute: 3 }
    // Everything off: typed number and text are not shown and not sent.
    expect(mailServerToSave(stored, { hotmail: false, others: false, checksPerMinute: 1, text: 'zzz' })).toEqual({
      hotmail: false,
      others: false,
      special_answer_exists: false,
      special_answer_text: 'abc',
      checks_per_minute: 3
    })
    // Only hotmail on: the number counts, the text does not.
    expect(mailServerToSave(stored, { hotmail: true, others: false, checksPerMinute: 1, text: 'zzz' })).toMatchObject({
      special_answer_text: 'abc',
      checks_per_minute: 1
    })
  })
})
