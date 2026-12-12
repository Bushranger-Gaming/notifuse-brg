import { describe, it, expect } from 'vitest'
import { contentFingerprint, progressIsForThisImport } from './csvRows'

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
