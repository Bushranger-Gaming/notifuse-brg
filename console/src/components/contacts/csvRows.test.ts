import { describe, it, expect } from 'vitest'
import { contentFingerprint, mapRowToContact, parseAmount, progressIsForThisImport } from './csvRows'

const HEADERS = ['email', 'first_name']
const ROWS = [
  ['a@example.test', 'Ava'],
  ['b@example.test', 'Noah']
]

describe('contentFingerprint', () => {
  it('is the same for the same content and keeps the rows out of it', () => {
    const one = contentFingerprint(HEADERS, ROWS)
    expect(contentFingerprint(HEADERS, ROWS.map((row) => [...row]))).toBe(one)
    expect(one).toMatch(/^2:[0-9a-f]+-[0-9a-f]+$/)
    expect(one).not.toContain('example')
  })

  it('differs when one cell, the order, the columns or the row count differ', () => {
    const one = contentFingerprint(HEADERS, ROWS)
    expect(contentFingerprint(HEADERS, [ROWS[0], ['b@example.test', 'Noah2']])).not.toBe(one)
    expect(contentFingerprint(HEADERS, [ROWS[1], ROWS[0]])).not.toBe(one)
    expect(contentFingerprint(['email', 'name'], ROWS)).not.toBe(one)
    expect(contentFingerprint(HEADERS, ROWS.slice(0, 1))).not.toBe(one)
    // A cell moved to its neighbour is not the same content.
    expect(contentFingerprint(HEADERS, [['a@example.test', ''], ['b@example.test', 'Noah']])).not.toBe(
      contentFingerprint(HEADERS, [['a@example.test'], ['', 'b@example.test', 'Noah']])
    )
    expect(contentFingerprint(HEADERS, [['ab', 'c']])).not.toBe(contentFingerprint(HEADERS, [['a', 'bc']]))
  })
})

describe('progressIsForThisImport', () => {
  const page = {
    fingerprint: contentFingerprint(HEADERS, ROWS),
    totalRows: 2,
    listIds: ['l1', 'l2'],
    mappings: { email: 'email', first_name: 'first_name' }
  }
  const saved = { fingerprint: page.fingerprint, totalRows: 2, selectedListIds: ['l2', 'l1'], mappings: { first_name: 'first_name', email: 'email' } }

  it('takes the same content, lists (any order) and matches (any order)', () => {
    expect(progressIsForThisImport(saved, page)).toBe(true)
  })

  it('refuses another content, another list, another match, another row count and a progress with no fingerprint', () => {
    expect(progressIsForThisImport({ ...saved, fingerprint: contentFingerprint(HEADERS, ROWS.slice().reverse()) }, page)).toBe(false)
    expect(progressIsForThisImport({ ...saved, selectedListIds: ['l1'] }, page)).toBe(false)
    expect(progressIsForThisImport({ ...saved, selectedListIds: ['l1', 'l3'] }, page)).toBe(false)
    expect(progressIsForThisImport({ ...saved, mappings: { email: 'email' } }, page)).toBe(false)
    expect(progressIsForThisImport({ ...saved, mappings: { email: 'first_name', first_name: 'email' } }, page)).toBe(false)
    expect(progressIsForThisImport({ ...saved, totalRows: 3 }, page)).toBe(false)
    expect(progressIsForThisImport({ ...saved, fingerprint: undefined }, page)).toBe(false)
  })
})

describe('parseAmount', () => {
  it('reads plain numbers as it always did', () => {
    expect(parseAmount('49998.75')).toBe(49998.75)
    expect(parseAmount(' 12 ')).toBe(12)
    expect(parseAmount('0')).toBe(0)
    expect(parseAmount('-3.5')).toBe(-3.5)
  })

  it('reads thousands commas in well-formed groups of three', () => {
    expect(parseAmount('49,998.75')).toBe(49998.75)
    expect(parseAmount('1,500')).toBe(1500)
    expect(parseAmount('1,234,567')).toBe(1234567)
    expect(parseAmount('-12,345.5')).toBe(-12345.5)
    expect(parseAmount(' 1,000 ')).toBe(1000)
  })

  it('does not read a comma that is not a thousands comma', () => {
    for (const text of ['1,5', '12,34', '1,23,456', '1,2345', ',500', '1,500,', '1,500.', '1,5000.5', '1.500,25', '49,998.75.1', 'abc', '1,abc']) {
      expect(parseAmount(text), text).toBeNull()
    }
  })
})

describe('mapRowToContact: number fields', () => {
  const headers = ['Deposits ($)', 'DepositCount', 'Ggr ($)']
  const mappings = { custom_number_6: 'Deposits ($)', custom_number_7: 'DepositCount', custom_number_8: 'Ggr ($)' }

  it('sends an amount with thousands commas as a number, in every number field', () => {
    expect(mapRowToContact(['49,998.75', '1,204', '-1,000.5'], headers, mappings)).toEqual({
      custom_number_6: 49998.75,
      custom_number_7: 1204,
      custom_number_8: -1000.5
    })
  })

  it('sends null for a comma that is not a thousands comma and for an empty cell, never a wrong number', () => {
    expect(mapRowToContact(['1,5', '', 'n/a'], headers, mappings)).toEqual({
      custom_number_6: null,
      custom_number_7: null,
      custom_number_8: null
    })
  })
})

describe('mapRowToContact: language and country', () => {
  const headers = ['Language', 'CountryCode']
  const mappings = { language: 'Language', country: 'CountryCode' }

  it('stores a language written out the way the CRM holds languages', () => {
    expect(mapRowToContact(['English', 'AU'], headers, mappings)).toEqual({ language: 'en', country: 'AU' })
    expect(mapRowToContact([' german ', 'au'], headers, mappings)).toEqual({ language: 'de', country: 'AU' })
    expect(mapRowToContact(['en', 'NZ'], headers, mappings)).toEqual({ language: 'en', country: 'NZ' })
    expect(mapRowToContact(['EN', 'NZ'], headers, mappings)).toEqual({ language: 'en', country: 'NZ' })
  })

  it('leaves out a language or a country it cannot read, and keeps an empty cell empty', () => {
    expect(mapRowToContact(['Klingon', 'Atlantis'], headers, mappings)).toEqual({})
    expect(mapRowToContact(['', ''], headers, mappings)).toEqual({ language: null, country: null })
  })

  it('turns a country written out into its two letters, as the browser names countries in English', () => {
    const code = (name: string) => mapRowToContact(['en', name], headers, mappings).country
    expect(code('Australia')).toBe('AU')
    expect(code(' new zealand ')).toBe('NZ')
    expect(code('Germany')).toBe('DE')
    expect(code('United States')).toBe('US')
    expect(code('United Kingdom')).toBe('GB')
    expect(code('UK')).toBe('GB')
    expect(code('USA')).toBe('US')
    expect(code('usa')).toBe('US')
  })

  it('leaves out a country it cannot read: a name that is not one, a region that is not its own code, an empty-looking name', () => {
    for (const name of ['Atlantis', 'East Germany', 'Australia!', 'AUS']) {
      expect(mapRowToContact(['en', name], headers, mappings), name).toEqual({ language: 'en' })
    }
  })
})
