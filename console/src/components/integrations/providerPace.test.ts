import { describe, it, expect } from 'vitest'
import type { EmailValidationGroupSettings } from '../../services/api/workspace'
import type { Waiting } from './useWaitingPeople'
import {
  firstWrongPace,
  groupPaceInRange,
  paceRefusalOf,
  paceRows,
  pacesToSave,
  readGroupPace
} from './providerPace'

const ready = (byGroup: Record<string, number>): Waiting => ({ kind: 'ready', byGroup })
const ALL = { gmail: 0, apple: 0, microsoft: 0, yahoo: 0, other: 0 }
const groups = (row: Record<string, number>): Record<string, EmailValidationGroupSettings> =>
  Object.fromEntries(Object.entries(row).map(([group, pace]) => [group, { pace_per_minute: pace }]))

const rowGroups = (rows: readonly { group: string }[]): string[] => rows.map((row) => row.group)

describe('the rows of the groups', () => {
  it('are every group the status names, in order: Gmail, Apple, Microsoft, unknowns alphabetically, other last', () => {
    const rows = paceRows(ready({ ...ALL, proton_mail: 0, gmx: 0 }), undefined, {})
    expect(rowGroups(rows)).toEqual(['gmail', 'apple', 'microsoft', 'gmx', 'proton_mail', 'other'])
    // Microsoft is the one line without a field; every other group gets one.
    expect(rows.find((row) => row.group === 'microsoft')?.field).toBe(false)
    for (const row of rows) if (row.group !== 'microsoft') expect(row.field).toBe(true)
  })

  it('leave Yahoo out entirely: it cannot be checked', () => {
    expect(rowGroups(paceRows(ready(ALL), undefined, {}))).not.toContain('yahoo')
    expect(rowGroups(paceRows(ready(ALL), { yahoo: { paused: true } }, {}))).not.toContain('yahoo')
  })

  it('join the groups of the status with the stored ones, and keep a group somebody typed in', () => {
    expect(rowGroups(paceRows(ready({ microsoft: 0 }), groups({ proton_mail: 5 }), {}))).toEqual([
      'microsoft',
      'proton_mail'
    ])
    // Typed into a stand-in that the status then does not name: it keeps its field.
    expect(rowGroups(paceRows(ready({ gmail: 0, apple: 0, other: 0 }), undefined, { proton_mail: 4 }))).toContain(
      'proton_mail'
    )
  })

  it('stand in with Gmail, Apple, the Microsoft line and other while the status loads, cannot be read, or names nothing', () => {
    for (const waiting of [{ kind: 'loading' }, { kind: 'failed' }, ready({})] as const) {
      expect(rowGroups(paceRows(waiting, undefined, {}))).toEqual(['gmail', 'apple', 'microsoft', 'other'])
    }
    // A stored group is a row of its own beside the stand-ins.
    expect(rowGroups(paceRows({ kind: 'failed' }, groups({ proton_mail: 5 }), {}))).toEqual([
      'gmail',
      'apple',
      'microsoft',
      'proton_mail',
      'other'
    ])
  })
})

describe('the number of a group', () => {
  it('in force is the stored one, and 2 for missing, 0 or out of range', () => {
    expect(readGroupPace({ pace_per_minute: 5 })).toBe(5)
    expect(readGroupPace({ pace_per_minute: 1 })).toBe(1)
    expect(readGroupPace({ pace_per_minute: 0 })).toBe(2)
    expect(readGroupPace({})).toBe(2)
    expect(readGroupPace(undefined)).toBe(2)
    expect(readGroupPace({ pace_per_minute: 61 })).toBe(2)
    expect(readGroupPace({ pace_per_minute: -3 })).toBe(2)
    expect(readGroupPace({ pace_per_minute: 2.5 })).toBe(2)
  })

  it('takes a whole number from 1 to 60 and nothing else', () => {
    for (const good of [1, 2, 60]) expect(groupPaceInRange(good)).toBe(true)
    for (const bad of [0, -1, 61, 2.5, Number.NaN, null, undefined]) expect(groupPaceInRange(bad)).toBe(false)
  })

  it('names the first row whose typed number is outside that, and nothing when all are well', () => {
    const rows = paceRows(ready(ALL), undefined, {})
    expect(firstWrongPace(rows, { gmail: 61, apple: 0 })).toBe('gmail')
    expect(firstWrongPace(rows, { apple: 0, gmail: 61 })).toBe('gmail')
    expect(firstWrongPace(rows, { gmail: 4, apple: 3, other: 2.5 })).toBe('other')
    expect(firstWrongPace(rows, { gmail: 4, apple: null })).toBeNull()
    expect(firstWrongPace(rows, {})).toBeNull()
  })
})

describe('what a save sends for the paces', () => {
  it('sends only the group whose number was changed, against what the stored one reads as', () => {
    expect(pacesToSave(groups({ gmail: 2, apple: 3 }), { gmail: 4 })).toEqual({ gmail: { pace_per_minute: 4 } })
    expect(pacesToSave(groups({ gmail: 2 }), { gmail: 2 })).toBeUndefined()
    expect(pacesToSave(groups({ gmail: 2 }), {})).toBeUndefined()
    // Nothing stored reads as 2, so 2 is no change and 3 is one.
    expect(pacesToSave(undefined, { gmail: 2 })).toBeUndefined()
    expect(pacesToSave(undefined, { gmail: 3 })).toEqual({ gmail: { pace_per_minute: 3 } })
    // A stored number out of range reads as 2, but the server refuses every save that carries it over: typing 2 repairs it.
    expect(pacesToSave(groups({ gmail: 99 }), { gmail: 2 })).toEqual({ gmail: { pace_per_minute: 2 } })
    expect(pacesToSave(groups({ gmail: 99 }), {})).toBeUndefined()
  })

  it('sends several groups at once, and never an emptied or out-of-range field', () => {
    expect(pacesToSave(groups({ gmail: 2, apple: 3, other: 2 }), { gmail: 5, apple: 3, other: 6 })).toEqual({
      gmail: { pace_per_minute: 5 },
      other: { pace_per_minute: 6 }
    })
    expect(pacesToSave(groups({ gmail: 2 }), { gmail: null })).toBeUndefined()
    expect(pacesToSave(groups({ gmail: 2 }), { gmail: 61 })).toBeUndefined()
    expect(pacesToSave(groups({ gmail: 2 }), { gmail: 0 })).toBeUndefined()
    expect(pacesToSave(groups({ gmail: 2 }), { gmail: 2.5 })).toBeUndefined()
  })
})

describe('a save the server refused over one group', () => {
  const SENTENCE = 'the pace of provider group gmail must be between 0 and 60'

  it('is read out of the error, with and without the settings wrapper', () => {
    expect(paceRefusalOf(new Error(`invalid email validation settings: ${SENTENCE}`))).toEqual({
      group: 'gmail',
      sentence: SENTENCE
    })
    expect(paceRefusalOf(new Error(SENTENCE))).toEqual({ group: 'gmail', sentence: SENTENCE })
  })

  it('stays away for every other error, and for no error at all', () => {
    expect(paceRefusalOf(new Error('invalid email validation settings: the method of provider group gmail must be off, smtp or browser'))).toBeNull()
    expect(paceRefusalOf(new Error('Failed to fetch'))).toBeNull()
    expect(paceRefusalOf(new Error(''))).toBeNull()
    expect(paceRefusalOf('not an error')).toBeNull()
    expect(paceRefusalOf(undefined)).toBeNull()
  })
})
