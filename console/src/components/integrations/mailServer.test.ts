import { describe, it, expect } from 'vitest'
import {
  advancedNonStandard,
  baseChecksPerMinute,
  checksInRange,
  firstRestInForce,
  laneInRange,
  laneShown,
  laneToSave,
  mailServerError,
  mailServerErrors,
  mailServersOn,
  mailServerToSave,
  rangeOf,
  readLane,
  readMailServer,
  REST_DEFAULTS,
  REST_FIELDS,
  restBounds,
  restInRange,
  settleNumber,
  specialTextOutsideBounds,
  type MailServerForm,
  type MailServerRead,
  type RestField
} from './mailServer'

const off: MailServerRead = {
  hotmail: false,
  others: false,
  checksPerMinute: 2,
  text: '',
  firstRest: 12,
  longestRest: 48,
  secondTry: 12,
  askAgain: 12,
  refusals: 6,
  controlEvery: 50,
  unconfirmed: 'leave_out'
}

describe('what a stored mail server object stands for', () => {
  it('reads a missing or empty one as everything off, no text and 2 a minute', () => {
    expect(readMailServer(undefined)).toEqual(off)
    expect(readMailServer({})).toEqual(off)
  })

  it('reads the two switches, the text and the number', () => {
    expect(
      readMailServer({ hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'x y', checks_per_minute: 3 })
    ).toEqual({ ...off, hotmail: true, others: true, checksPerMinute: 3, text: 'x y' })
  })

  it('reads the special switch as on only with others AND special_answer_exists', () => {
    expect(readMailServer({ others: true, special_answer_exists: true }).others).toBe(true)
    expect(readMailServer({ others: true }).others).toBe(false)
    expect(readMailServer({ others: true, special_answer_exists: false }).others).toBe(false)
    expect(readMailServer({ others: false, special_answer_exists: true }).others).toBe(false)
  })

  it('takes a stored number only when it is a whole number from 1 to 16, else 2', () => {
    for (const ok of [1, 2, 3, 4, 9, 16]) expect(baseChecksPerMinute({ checks_per_minute: ok })).toBe(ok)
    for (const bad of [0, 17, 2.5, -1, Number.NaN]) expect(baseChecksPerMinute({ checks_per_minute: bad })).toBe(2)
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

describe('a number when its field is left', () => {
  it('goes back to what the stored object reads as when emptied: its number, else the default', () => {
    expect(settleNumber(null, readMailServer({ checks_per_minute: 3 }).checksPerMinute)).toBe(3)
    expect(settleNumber(null, readMailServer(undefined).checksPerMinute)).toBe(2)
    expect(settleNumber(null, readMailServer({ checks_per_minute: 17 }).checksPerMinute)).toBe(2)
    expect(settleNumber(null, readMailServer({ first_rest_hours: 24 }).firstRest)).toBe(24)
    expect(settleNumber(null, readMailServer({ first_rest_hours: 99 }).firstRest)).toBe(12)
    expect(settleNumber(Number.NaN, 7)).toBe(7)
  })

  it('keeps a typed number as it was typed: one outside its range is refused by the save, not corrected here', () => {
    for (const typed of [3, 2.5, 0, 9]) expect(settleNumber(typed, 2)).toBe(typed)
  })
})

describe('what a save refuses', () => {
  it('takes a whole number from 1 to 16, the bounds included, and nothing else', () => {
    for (const ok of [1, 2, 3, 4, 16]) expect(checksInRange(ok)).toBe(true)
    for (const bad of [0, 17, 2.5, -1, Number.NaN]) expect(checksInRange(bad)).toBe(false)
  })

  it('refuses a number outside 1 to 16 only while a switch is on and the field holds one', () => {
    expect(mailServerError({ ...off, hotmail: true, checksPerMinute: 17 })).toBe('checks')
    expect(mailServerError({ ...off, others: true, checksPerMinute: 0.5 })).toBe('checks')
    // Both switches off: the number is not shown and never stops anything.
    expect(mailServerError({ ...off, checksPerMinute: 17 })).toBeNull()
    // An emptied field goes back on leaving; while it is empty there is nothing to refuse.
    expect(mailServerError({ ...off, hotmail: true, checksPerMinute: null })).toBeNull()
    // A whole number from 1 to 16 never stops anything.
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

  it('lets a stored text outside the bounds stop nothing while the text stays and the special switch stays on', () => {
    const stored = { others: true, special_answer_exists: true, special_answer_text: 'abc' }
    // Shown as it is stored, and a save with nothing touched sends nothing of the part.
    expect(mailServerError(readMailServer(stored), stored)).toBeNull()
    // The text changed: the bounds apply.
    expect(mailServerError({ ...readMailServer(stored), text: 'ab' }, stored)).toBe('text')
    expect(mailServerError({ ...readMailServer(stored), text: 'a'.repeat(201) }, stored)).toBe('text')
    // The part changed elsewhere: the text is not sent, so it stops nothing.
    expect(mailServerError({ ...readMailServer(stored), hotmail: true }, stored)).toBeNull()
    expect(mailServerError({ ...readMailServer(stored), checksPerMinute: 3 }, stored)).toBeNull()
    // The special switch being switched on sets the text, and the server refuses one outside the bounds.
    const half = { special_answer_text: 'abc' }
    expect(mailServerError({ ...readMailServer(half), others: true }, half)).toBe('text')
    expect(mailServerError({ ...readMailServer(half), others: true, text: 'long enough text' }, half)).toBeNull()
    expect(mailServerError({ ...readMailServer(half), hotmail: true }, half)).toBeNull()
    // Switched off, the text is not shown: nothing is refused.
    expect(mailServerError({ ...readMailServer(stored), others: false, text: 'ab' }, stored)).toBeNull()
    // A stored text with spaces around it goes on the wire trimmed: still nothing sent, still nothing stopped.
    const spaced = { others: true, special_answer_exists: true, special_answer_text: ' abc ' }
    expect(mailServerError(readMailServer(spaced), spaced)).toBeNull()
  })
})

describe('what the closed Advanced line names', () => {
  it('names the number only when it is not the standard 2 a minute', () => {
    expect(advancedNonStandard({ ...off, hotmail: true, checksPerMinute: 2 }, off)).toEqual({ checks: null, ownText: false, ownRest: false })
    expect(advancedNonStandard({ ...off, hotmail: true, checksPerMinute: 3 }, off)).toEqual({ checks: 3, ownText: false, ownRest: false })
    expect(advancedNonStandard({ ...off, hotmail: true, checksPerMinute: 1 }, off)).toEqual({ checks: 1, ownText: false, ownRest: false })
  })

  it('counts an emptied field as the number that applies: the stored one, or 2', () => {
    expect(advancedNonStandard({ ...off, hotmail: true, checksPerMinute: null }, { ...off, checksPerMinute: 3 })).toEqual({
      checks: 3,
      ownText: false,
      ownRest: false
    })
    expect(advancedNonStandard({ ...off, hotmail: true, checksPerMinute: null }, off)).toEqual({ checks: null, ownText: false, ownRest: false })
  })

  it('names the text only when it says something: empty stands for the standard text, and spaces around it are nothing', () => {
    expect(advancedNonStandard({ ...off, others: true, text: 'my words' }, off)).toEqual({ checks: null, ownText: true, ownRest: false })
    expect(advancedNonStandard({ ...off, others: true, text: '' }, off)).toEqual({ checks: null, ownText: false, ownRest: false })
    expect(advancedNonStandard({ ...off, others: true, text: '   ' }, off)).toEqual({ checks: null, ownText: false, ownRest: false })
  })

  it('names the rest and test settings when any one of the seven differs from its default', () => {
    for (const field of REST_FIELDS) {
      const changed = { ...off, hotmail: true, [field]: REST_DEFAULTS[field] + 1 }
      expect(advancedNonStandard(changed, off).ownRest).toBe(true)
    }
    expect(advancedNonStandard({ ...off, hotmail: true, unconfirmed: 'add_unchecked' }, off).ownRest).toBe(true)
    expect(advancedNonStandard({ ...off, hotmail: true }, off).ownRest).toBe(false)
  })

  it('counts an emptied number as the one that applies, and a stored one that is not the default as own', () => {
    const stored = readMailServer({ second_try_hours: 24 })
    expect(advancedNonStandard({ ...stored, hotmail: true, secondTry: null }, stored).ownRest).toBe(true)
    expect(advancedNonStandard({ ...stored, hotmail: true, secondTry: 12 }, stored).ownRest).toBe(false)
    expect(advancedNonStandard({ ...off, hotmail: true, firstRest: null }, off).ownRest).toBe(false)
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

  it('sends the hotmail switch alone when only it changed, on and off', () => {
    expect(mailServerToSave(undefined, { ...off, hotmail: true })).toEqual({ hotmail: true })
    const stored = { hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'abc', checks_per_minute: 3 }
    // false is a change like any other: it is sent, not dropped.
    expect(mailServerToSave(stored, { ...readMailServer(stored), hotmail: false })).toEqual({ hotmail: false })
  })

  it('sends others and special_answer_exists together, and only when the special switch changed', () => {
    expect(mailServerToSave(undefined, { ...off, others: true })).toEqual({ others: true, special_answer_exists: true })
    const stored = { others: true, special_answer_exists: true }
    expect(mailServerToSave(stored, { ...off })).toEqual({ others: false, special_answer_exists: false })
    // The other switch alone leaves both out.
    expect(mailServerToSave(stored, { ...readMailServer(stored), hotmail: true })).toEqual({ hotmail: true })
  })

  it('sends both for a stored half state when the special switch is switched on, as the form showed it off', () => {
    expect(mailServerToSave({ others: true }, { ...off, others: true })).toEqual({ others: true, special_answer_exists: true })
    // Something else saved: the half state is not touched.
    expect(mailServerToSave({ others: true }, { ...off, hotmail: true })).toEqual({ hotmail: true })
  })

  it('sends the checks a minute alone when only the number changed', () => {
    const stored = { hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'abc', checks_per_minute: 3 }
    expect(mailServerToSave(stored, { ...readMailServer(stored), checksPerMinute: 4 })).toEqual({ checks_per_minute: 4 })
    // Back to the default 2 is a change from 3.
    expect(mailServerToSave(stored, { ...readMailServer(stored), checksPerMinute: 2 })).toEqual({ checks_per_minute: 2 })
  })

  it('sends the text alone when only the trimmed text changed: trimmed, and empty as an empty string', () => {
    const stored = { others: true, special_answer_exists: true, special_answer_text: 'abc', checks_per_minute: 3 }
    const form = readMailServer(stored)
    expect(mailServerToSave(stored, { ...form, text: '  new words  ' })).toEqual({ special_answer_text: 'new words' })
    expect(mailServerToSave(stored, { ...form, text: '   ' })).toEqual({ special_answer_text: '' })
    // Spaces around the same text are no change.
    expect(mailServerToSave(stored, { ...form, text: '  abc ' })).toBeUndefined()
  })

  it('sends the text with the two when the special switch is switched on and the text typed', () => {
    expect(mailServerToSave(undefined, { ...off, others: true, text: 'some own words' })).toEqual({
      others: true,
      special_answer_exists: true,
      special_answer_text: 'some own words'
    })
  })

  it('takes an emptied number as the stored one, or 2', () => {
    expect(mailServerToSave({ hotmail: true, checks_per_minute: 3 }, { ...off, hotmail: true, checksPerMinute: null })).toBeUndefined()
    // Nothing stored: 2 is what it reads as, so the emptied number is no change.
    expect(mailServerToSave(undefined, { ...off, hotmail: true, checksPerMinute: null })).toEqual({ hotmail: true })
  })

  it('does not send what is not shown: the number with both switches off, the text with the special switch off', () => {
    const stored = { hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'abc', checks_per_minute: 3 }
    // Everything off: typed number and text are not shown and not sent.
    expect(mailServerToSave(stored, { ...off, hotmail: false, others: false, checksPerMinute: 1, text: 'zzz' })).toEqual({
      hotmail: false,
      others: false,
      special_answer_exists: false
    })
    // Only hotmail on: the number counts, the text does not.
    expect(mailServerToSave(stored, { ...off, hotmail: true, others: false, checksPerMinute: 1, text: 'zzz' })).toEqual({
      others: false,
      special_answer_exists: false,
      checks_per_minute: 1
    })
  })
})

/** The six numbers of "When Microsoft stops answering", by the name they have on the wire. */
const WIRE = {
  firstRest: 'first_rest_hours',
  longestRest: 'longest_rest_hours',
  secondTry: 'second_try_hours',
  askAgain: 'ask_again_hours',
  refusals: 'refusals_in_a_row',
  controlEvery: 'control_every'
} as const

const on: MailServerForm = { ...off, hotmail: true }

describe('the rest group: what a stored object stands for', () => {
  it('reads every number as its default, and the unconfirmed people as left out, for a missing or empty object', () => {
    for (const stored of [undefined, {}]) {
      expect(readMailServer(stored)).toMatchObject({
        firstRest: 12,
        longestRest: 48,
        secondTry: 12,
        askAgain: 12,
        refusals: 6,
        controlEvery: 50,
        unconfirmed: 'leave_out'
      })
    }
  })

  it('reads a stored number that is inside its range as it is', () => {
    expect(
      readMailServer({
        first_rest_hours: 24,
        longest_rest_hours: 100,
        second_try_hours: 3,
        ask_again_hours: 48,
        refusals_in_a_row: 20,
        control_every: 10,
        unconfirmed: 'add_unchecked'
      })
    ).toMatchObject({ firstRest: 24, longestRest: 100, secondTry: 3, askAgain: 48, refusals: 20, controlEvery: 10, unconfirmed: 'add_unchecked' })
  })

  it('reads a stored number that is 0, out of range, not whole or missing as its default', () => {
    for (const field of REST_FIELDS) {
      for (const bad of [0, -1, 1000, 2.5, Number.NaN]) {
        expect(readMailServer({ [WIRE[field]]: bad })[field]).toBe(REST_DEFAULTS[field])
      }
    }
  })

  it('reads a longest rest below the first rest as it reads as the default', () => {
    expect(readMailServer({ first_rest_hours: 24, longest_rest_hours: 12 }).longestRest).toBe(48)
    expect(readMailServer({ first_rest_hours: 24, longest_rest_hours: 24 }).longestRest).toBe(24)
    // A first rest that is out of range is the default 12, so the longest is held against 12.
    expect(readMailServer({ first_rest_hours: 99, longest_rest_hours: 12 }).longestRest).toBe(12)
    expect(readMailServer({ first_rest_hours: 99, longest_rest_hours: 11 }).longestRest).toBe(48)
  })

  it('reads anything but add_unchecked as left out', () => {
    expect(readMailServer({ unconfirmed: 'leave_out' }).unconfirmed).toBe('leave_out')
    expect(readMailServer({ unconfirmed: 'nonsense' as never }).unconfirmed).toBe('leave_out')
  })
})

describe('the rest group: each number\'s bounds', () => {
  const edges: Record<RestField, [number, number]> = {
    firstRest: [1, 48],
    longestRest: [12, 168],
    secondTry: [1, 48],
    askAgain: [12, 48],
    refusals: [3, 20],
    controlEvery: [10, 200]
  }

  it.each(REST_FIELDS)('takes %s from its lower to its upper bound, the bounds included, and nothing else', (field) => {
    const [min, max] = edges[field]
    expect(restInRange(field, min, 12)).toBe(true)
    expect(restInRange(field, max, 12)).toBe(true)
    expect(restInRange(field, min - 1, 12)).toBe(false)
    expect(restInRange(field, max + 1, 12)).toBe(false)
    expect(restInRange(field, min + 0.5, 12)).toBe(false)
    expect(restInRange(field, Number.NaN, 12)).toBe(false)
    expect(restBounds(field, 12)).toEqual({ min, max })
  })

  it('starts the longest rest at the first rest', () => {
    expect(restBounds('longestRest', 30)).toEqual({ min: 30, max: 168 })
    expect(restInRange('longestRest', 29, 30)).toBe(false)
    expect(restInRange('longestRest', 30, 30)).toBe(true)
    expect(rangeOf('longestRest', { ...on, firstRest: 30 }, undefined)).toEqual({ min: 30, max: 168 })
    expect(rangeOf('checksPerMinute', on, undefined)).toEqual({ min: 1, max: 16 })
  })

  it('holds the longest rest against the stored first rest while the first rest is empty or wrong', () => {
    const stored = { first_rest_hours: 24 }
    expect(rangeOf('longestRest', { ...on, firstRest: null }, stored)).toEqual({ min: 24, max: 168 })
    expect(rangeOf('longestRest', { ...on, firstRest: 60 }, stored)).toEqual({ min: 24, max: 168 })
    expect(firstRestInForce(30, readMailServer(stored))).toBe(30)
  })

  it('refuses each wrong number, in the order of the fields, only while a switch is on', () => {
    for (const field of REST_FIELDS) {
      const [min, max] = edges[field]
      expect(mailServerError({ ...on, [field]: max + 1 })).toBe(field)
      expect(mailServerError({ ...on, [field]: min - 1 })).toBe(field)
      expect(mailServerError({ ...on, [field]: max })).toBeNull()
      // Emptied: nothing to refuse while it is empty.
      expect(mailServerError({ ...on, [field]: null })).toBeNull()
      // Not shown with both switches off: it never stops anything.
      expect(mailServerError({ ...off, [field]: max + 1 })).toBeNull()
    }
    expect(mailServerErrors({ ...on, controlEvery: 5, firstRest: 99, checksPerMinute: 17 })).toEqual(['checks', 'firstRest', 'controlEvery'])
  })

  it('puts the longest rest in error at once when the first rest is typed above it', () => {
    expect(mailServerErrors({ ...on, firstRest: 24, longestRest: 20 })).toEqual(['longestRest'])
    expect(mailServerErrors({ ...on, firstRest: 24, longestRest: 24 })).toEqual([])
    // The first rest above its own range is the one in error, and the longest is held against the number in force.
    expect(mailServerErrors({ ...on, firstRest: 60, longestRest: 48 })).toEqual(['firstRest'])
    expect(mailServerErrors({ ...on, firstRest: 60, longestRest: 11 })).toEqual(['firstRest', 'longestRest'])
  })

  it('stops nothing for a stored number outside its range until it is changed: it reads as the default', () => {
    const stored = { hotmail: true, first_rest_hours: 99, control_every: 3 }
    expect(mailServerError(readMailServer(stored), stored)).toBeNull()
  })
})

describe('the time before a person is asked again', () => {
  it('stands right after the second try, between 1 and 48 hours, 12 without a number', () => {
    expect(REST_FIELDS.indexOf('askAgain')).toBe(REST_FIELDS.indexOf('secondTry') + 1)
    expect(readMailServer({ hotmail: true }).askAgain).toBe(12)
    expect(readMailServer({ ask_again_hours: 30 }).askAgain).toBe(30)
    expect(readMailServer({ ask_again_hours: 49 }).askAgain).toBe(12)
    expect(mailServerError({ ...on, askAgain: 49 })).toBe('askAgain')
    expect(mailServerError({ ...on, askAgain: 11 })).toBe('askAgain')
    expect(mailServerError({ ...on, askAgain: 48 })).toBeNull()
  })

  it('goes alone when it is the one that changed, by its own name', () => {
    expect(mailServerToSave({ hotmail: true }, { ...readMailServer({ hotmail: true }), askAgain: 14 })).toEqual({
      ask_again_hours: 14
    })
  })

  it('counts as an own rest setting on the closed Advanced line', () => {
    expect(advancedNonStandard({ ...off, hotmail: true, askAgain: 14 }, off).ownRest).toBe(true)
  })
})

describe('what the server owns of the object', () => {
  const stored = { hotmail: true, special_answer_on_since: '2026-12-13T10:00:00Z' }

  it('is no change when it is the only difference, and is never sent', () => {
    expect(mailServerToSave(stored, readMailServer(stored))).toBeUndefined()
    expect(mailServerToSave(stored, { ...readMailServer(stored), secondTry: 5 })).not.toHaveProperty('special_answer_on_since')
    expect(mailServerToSave(stored, { ...readMailServer(stored), hotmail: false })).not.toHaveProperty('special_answer_on_since')
  })
})

describe('the rest group: what a save sends', () => {
  it('sends none of the seven when the form is opened and saved, whatever is stored', () => {
    for (const stored of [
      undefined,
      { hotmail: true },
      { hotmail: true, first_rest_hours: 24, longest_rest_hours: 100, unconfirmed: 'add_unchecked' as const },
      { hotmail: true, first_rest_hours: 99, control_every: 0, refusals_in_a_row: 3 }
    ]) {
      expect(mailServerToSave(stored, { ...readMailServer(stored) })).toBeUndefined()
    }
    // A switch changed: it goes alone, none of the seven.
    const sent = mailServerToSave({ first_rest_hours: 24 }, { ...readMailServer({ first_rest_hours: 24 }), hotmail: true })
    expect(sent).toEqual({ hotmail: true })
  })

  it.each(REST_FIELDS)('sends %s alone when only that one changed, and nothing with both switches off', (field) => {
    const stored = undefined
    const value = field === 'longestRest' ? 60 : REST_DEFAULTS[field] + 1
    expect(mailServerToSave(stored, { ...off, [field]: value })).toBeUndefined()
    expect(mailServerToSave({ hotmail: true }, { ...on, [field]: value })).toEqual({ [WIRE[field]]: value })
  })

  it('sends the unconfirmed choice alone when only it changed', () => {
    const stored = { hotmail: true, others: true, special_answer_exists: true, special_answer_text: 'abc', checks_per_minute: 3 }
    expect(mailServerToSave(stored, { ...readMailServer(stored), unconfirmed: 'add_unchecked' })).toEqual({
      unconfirmed: 'add_unchecked'
    })
  })

  it('sends only the ones that changed when two did', () => {
    const stored = { hotmail: true, second_try_hours: 24 }
    expect(mailServerToSave(stored, { ...readMailServer(stored), refusals: 10, controlEvery: 100 })).toEqual({
      refusals_in_a_row: 10,
      control_every: 100
    })
  })

  it('sends the default itself to go back to it, and nothing when the stored one already reads as the default', () => {
    const stored = { hotmail: true, first_rest_hours: 24 }
    expect(mailServerToSave(stored, { ...readMailServer(stored), firstRest: 12 })).toMatchObject({ first_rest_hours: 12 })
    expect(mailServerToSave({ hotmail: true, first_rest_hours: 99 }, { ...readMailServer({ hotmail: true, first_rest_hours: 99 }), firstRest: 12 })).toBeUndefined()
    expect(
      mailServerToSave({ hotmail: true, unconfirmed: 'add_unchecked' }, { ...readMailServer({ hotmail: true }), unconfirmed: 'leave_out' })
    ).toMatchObject({ unconfirmed: 'leave_out' })
  })

  it('takes an emptied number as the one that applies: nothing is sent for it', () => {
    const stored = { hotmail: true, first_rest_hours: 24 }
    expect(mailServerToSave(stored, { ...readMailServer(stored), firstRest: null, secondTry: null })).toBeUndefined()
  })

  it('sends none of the seven with both switches off, and never a number outside its range', () => {
    const stored = { hotmail: true, first_rest_hours: 24 }
    const typed = { ...readMailServer(stored), firstRest: 30, unconfirmed: 'add_unchecked' as const }
    expect(mailServerToSave(stored, { ...typed, hotmail: false })).toEqual({ hotmail: false })
    expect(mailServerToSave(stored, { ...readMailServer(stored), firstRest: 99 })).toBeUndefined()
    // The longest rest is held against the first rest in the form.
    expect(mailServerToSave(stored, { ...readMailServer(stored), longestRest: 20 })).toBeUndefined()
    expect(mailServerToSave(stored, { ...readMailServer(stored), firstRest: 20, longestRest: 20 })).toMatchObject({
      first_rest_hours: 20,
      longest_rest_hours: 20
    })
  })
})

describe('the checks a minute in all', () => {
  it('takes a whole number from 1 to 16 and nothing else', () => {
    for (const ok of [1, 2, 3, 4, 16]) expect(laneInRange(ok)).toBe(true)
    for (const bad of [0, 17, 2.5, -1, Number.NaN, null, undefined]) expect(laneInRange(bad)).toBe(false)
  })

  it('reads a stored number that is missing, 0 or out of range as the default 4', () => {
    for (const ok of [1, 2, 3, 4, 16]) expect(readLane(ok)).toBe(ok)
    for (const bad of [undefined, 0, 17, 2.5, -1, Number.NaN]) expect(readLane(bad)).toBe(4)
  })

  it('shows the default in the texts while the field is empty or wrong', () => {
    expect(laneShown(2)).toBe(2)
    for (const bad of [null, undefined, 0, 17, 1.5]) expect(laneShown(bad)).toBe(4)
    // With the stored number as the fallback, it is the one in force that is said.
    expect(laneShown(3, 2)).toBe(3)
    for (const bad of [null, undefined, 0, 17, 1.5]) expect(laneShown(bad, 2)).toBe(2)
  })

  it('is sent only when it differs from what the stored one reads as', () => {
    expect(laneToSave(undefined, 4)).toBeUndefined()
    expect(laneToSave(0, 4)).toBeUndefined()
    expect(laneToSave(3, 3)).toBeUndefined()
    expect(laneToSave(3, 2)).toBe(2)
    // Back to the default: the default itself is sent.
    expect(laneToSave(3, 4)).toBe(4)
    expect(laneToSave(undefined, 1)).toBe(1)
    // Never a number that is wrong or empty.
    expect(laneToSave(3, null)).toBeUndefined()
    expect(laneToSave(3, 17)).toBeUndefined()
  })
})
