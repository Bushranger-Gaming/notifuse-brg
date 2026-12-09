import { describe, it, expect } from 'vitest'
import { defaultParseSearch } from '@tanstack/react-router'
import { listPageText, listPageTags } from './listPageSearch'

// What the router makes of a query string: a bag of parsed values.
const parse = (query: string): Record<string, unknown> =>
  defaultParseSearch(query) as Record<string, unknown>

describe('listPageText', () => {
  it('trims strings and drops blanks', () => {
    expect(listPageText('  promo ')).toBe('promo')
    expect(listPageText('   ')).toBeUndefined()
    expect(listPageText(undefined)).toBeUndefined()
    expect(listPageText(null)).toBeUndefined()
  })

  it('takes the first of a repeated value', () => {
    expect(listPageText(['a', 'b'])).toBe('a')
  })

  it('refuses objects', () => {
    expect(listPageText({ a: 1 })).toBeUndefined()
    expect(listPageText([{ a: 1 }])).toBeUndefined()
  })

  // The router JSON-parses what it can: this is what a pasted ?q=2024 really looks like.
  it('keeps a value the router parsed into a number', () => {
    const search = parse('?q=2024&category=7&status=true')
    expect(typeof search.q).toBe('number')
    expect(listPageText(search.q)).toBe('2024')
    expect(listPageText(search.category)).toBe('7')
    expect(listPageText(search.status)).toBe('true')
  })
})

describe('listPageTags', () => {
  it('accepts one value or several, trimmed, without blanks', () => {
    expect(listPageTags('vip')).toEqual(['vip'])
    expect(listPageTags([' vip ', '', 'q4'])).toEqual(['vip', 'q4'])
    expect(listPageTags([])).toBeUndefined()
    expect(listPageTags(undefined)).toBeUndefined()
  })

  it('keeps tags the router parsed into numbers', () => {
    const search = parse('?tags=2024&tags=vip')
    expect(listPageTags(search.tags)).toEqual(['2024', 'vip'])
    expect(listPageTags(parse('?tags=2024').tags)).toEqual(['2024'])
  })

  it('refuses objects', () => {
    expect(listPageTags([{ a: 1 }, 'vip'])).toEqual(['vip'])
  })
})
