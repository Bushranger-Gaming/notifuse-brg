import { describe, it, expect } from 'vitest'
import {
  advancedNonStandard,
  baseChecksPerMinute,
  checksInRange,
  mailServerError,
  mailServersOn,
  mailServerToSave,
  readMailServer,
  settleChecks,
  specialTextOutsideBounds,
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

  it('keeps a typed number as it was typed: one outside 1 to 4 is refused by the save, not corrected here', () => {
    expect(settleChecks(3, undefined)).toBe(3)
    expect(settleChecks(2.5, undefined)).toBe(2.5)
    expect(settleChecks(0, undefined)).toBe(0)
    expect(settleChecks(9, undefined)).toBe(9)
  })
})

describe('what a save refuses', () => {
  it('takes a whole number from 1 to 4, the bounds included, and nothing else', () => {
    for (const ok of [1, 2, 3, 4]) expect(checksInRange(ok)).toBe(true)
    for (const bad of [0, 5, 2.5, -1, Number.NaN]) expect(checksInRange(bad)).toBe(false)
  })

  it('refuses a number outside 1 to 4 only while a switch is on and the field holds one', () => {
    expect(mailServerError({ ...off, hotmail: true, checksPerMinute: 9 })).toBe('checks')
    expect(mailServerError({ ...off, others: true, checksPerMinute: 0.5 })).toBe('checks')
    // Both switches off: the number is not shown and never stops anything.
    expect(mailServerError({ ...off, checksPerMinute: 9 })).toBeNull()
    // An emptied field goes back on leaving; while it is empty there is nothing to refuse.
    expect(mailServerError({ ...off, hotmail: true, checksPerMinute: null })).toBeNull()
    // A whole number from 1 to 4 never stops anything.
    expect(mailServerError({ ...off, hotmail: true, checksPerMinute: 4 })).toBeNull()
  })

  it('refuses a text outside 10 to 200 characters, trimmed and counted in characters: the edges 9, 10, 200 and 201', () => {
    expect(specialTextOutsideBounds('a'.repeat(9))).toBe(true)
    expect(specialTextOutsideBounds('a'.repeat(10))).toBe(false)
    expect(specialTextOutsideBounds('a'.repeat(200))).toBe(false)
    expect(specialTextOutsideBounds('a'.repeat(201))).toBe(true)
    // Spaces around it are nothing: trimmed first, then counted.
    expect(specialTextOutsideBounds(`  ${'a'.repeat(9)}  `)).toBe(true)
    expect(specialTextOutsideBounds(`  ${'a'.repeat(10)}  `)).toBe(false)
    // Counted in characters, not UTF-16 units: five of this letter are ten units but five characters.
    const wide = '𝐀'
    expect(`${wide}${wide}${wide}${wide}${wide}`.length).toBe(10)
    expect(specialTextOutsideBounds(wide.repeat(5))).toBe(true)
    expect(specialTextOutsideBounds(wide.repeat(10))).toBe(false)
    // Empty stands for the standard text and is always allowed.
    expect(specialTextOutsideBounds('')).toBe(false)
    expect(specialTextOutsideBounds('   ')).toBe(false)
  })

  it('refuses such a text only while the special switch is on', () => {
    const long = 'a'.repeat(201)
    expect(mailServerError({ ...off, others: true, text: long })).toBe('text')
    expect(mailServerError({ ...off, hotmail: true, text: long })).toBeNull()
    expect(mailServerError({ ...off, others: true, text: 'a'.repeat(200) })).toBeNull()
    expect(mailServerError({ ...off, others: true, text: 'a'.repeat(9) })).toBe('text')
  })

  it('lets a stored text outside the bounds stop nothing until it or the part is changed', () => {
    const stored = { others: true, special_answer_exists: true, special_answer_text: 'abc' }
    // Shown as it is stored, and a save with nothing touched sends nothing of the part.
    expect(mailServerError(readMailServer(stored), stored)).toBeNull()
    // The text changed: the bounds apply.
    expect(mailServerError({ ...readMailServer(stored), text: 'ab' }, stored)).toBe('text')
    expect(mailServerError({ ...readMailServer(stored), text: 'a'.repeat(201) }, stored)).toBe('text')
    // The part changed elsewhere: the save would send the stored text, and the server refuses a set text outside the bounds.
    expect(mailServerError({ ...readMailServer(stored), hotmail: true }, stored)).toBe('text')
    // A stored text with spaces around it goes on the wire trimmed: still nothing sent, still nothing stopped.
    const spaced = { others: true, special_answer_exists: true, special_answer_text: ' abc ' }
    expect(mailServerError(readMailServer(spaced), spaced)).toBeNull()
  })
})

describe('what the closed Advanced line names', () => {
  it('names the number only when it is not the standard 2 a minute', () => {
    expect(advancedNonStandard({ ...off, hotmail: true, checksPerMinute: 2 }, 2)).toEqual({ checks: null, ownText: false })
    expect(advancedNonStandard({ ...off, hotmail: true, checksPerMinute: 3 }, 2)).toEqual({ checks: 3, ownText: false })
    expect(advancedNonStandard({ ...off, hotmail: true, checksPerMinute: 1 }, 2)).toEqual({ checks: 1, ownText: false })
  })

  it('counts an emptied field as the number that applies: the stored one, or 2', () => {
    expect(advancedNonStandard({ ...off, hotmail: true, checksPerMinute: null }, 3)).toEqual({ checks: 3, ownText: false })
    expect(advancedNonStandard({ ...off, hotmail: true, checksPerMinute: null }, 2)).toEqual({ checks: null, ownText: false })
  })

  it('names the text only when it says something: empty stands for the standard text, and spaces around it are nothing', () => {
    expect(advancedNonStandard({ ...off, others: true, text: 'my words' }, 2)).toEqual({ checks: null, ownText: true })
    expect(advancedNonStandard({ ...off, others: true, text: '' }, 2)).toEqual({ checks: null, ownText: false })
    expect(advancedNonStandard({ ...off, others: true, text: '   ' }, 2)).toEqual({ checks: null, ownText: false })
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
