import { describe, it, expect } from 'vitest'
import type { Sender } from '../../services/api/types'
import { isValidReplyTo, replyToAtOpening, sendersToSave } from './senderReplyTo'

describe('isValidReplyTo', () => {
  it.each([
    ['a plain address', 'support@example.com'],
    ['a plus sign', 'support+flows@example.com'],
    ['upper case', 'Support@EXAMPLE.com'],
    ['spaces around', '  support@example.com \n'],
    ['nothing', ''],
    ['only spaces', '   ']
  ])('accepts %s', (_name, value) => {
    expect(isValidReplyTo(value)).toBe(true)
  })

  it('accepts a missing value', () => {
    expect(isValidReplyTo(undefined)).toBe(true)
    expect(isValidReplyTo(null)).toBe(true)
  })

  it.each([
    ['a name part', 'Support <support@example.com>'],
    ['angle brackets only', '<support@example.com>'],
    ['a second address', 'a@b.com, c@d.com'],
    ['a second address after a semicolon', 'a@b.com;c@d.com'],
    ['an umlaut in the local part', 'sü@example.com'],
    ['an umlaut in the domain', 'support@bücher.de'],
    ['no domain', 'support@'],
    ['no at sign', 'support'],
    ['no dot in the domain', 'support@example'],
    ['a space inside', 'sup port@example.com'],
    ['a quoted local part', '"support"@example.com'],
    ['a trailing dot', 'support@example.com.'],
    ['two at signs', 'a@@example.com']
  ])('refuses %s', (_name, value) => {
    expect(isValidReplyTo(value)).toBe(false)
  })

  it('refuses a long wrong domain at once', () => {
    const start = performance.now()
    expect(isValidReplyTo(`support@${'a.'.repeat(200)}!`)).toBe(false)
    expect(performance.now() - start).toBeLessThan(500)
  })
})

const sender = (id: string, reply_to?: string): Sender => ({
  id,
  email: `${id}@example.com`,
  name: id,
  is_default: false,
  ...(reply_to === undefined ? {} : { reply_to })
})

describe('replyToAtOpening', () => {
  it('has the trimmed address of every sender by id, and "" for one without', () => {
    expect(replyToAtOpening([sender('a', ' x@y.com '), sender('b')])).toEqual({
      a: 'x@y.com',
      b: ''
    })
    expect(replyToAtOpening(undefined)).toEqual({})
  })
})

describe('sendersToSave', () => {
  const opened = replyToAtOpening([sender('a', 'old@y.com'), sender('b')])

  it('leaves the key out where nothing changed', () => {
    const [a, b] = sendersToSave([sender('a', 'old@y.com'), sender('b')], opened)
    expect(a).not.toHaveProperty('reply_to')
    expect(b).not.toHaveProperty('reply_to')
  })

  it('compares trimmed', () => {
    const [a] = sendersToSave([sender('a', '  old@y.com ')], opened)
    expect(a).not.toHaveProperty('reply_to')
  })

  it('sends the new address, trimmed, where it changed', () => {
    const [a, b] = sendersToSave([sender('a', ' new@y.com '), sender('b', 'b@y.com')], opened)
    expect(a.reply_to).toBe('new@y.com')
    expect(b.reply_to).toBe('b@y.com')
  })

  it('sends "" for one that was emptied', () => {
    expect(sendersToSave([sender('a', '')], opened)[0].reply_to).toBe('')
    expect(sendersToSave([sender('a')], opened)[0].reply_to).toBe('')
    expect(sendersToSave([sender('a', '   ')], opened)[0].reply_to).toBe('')
  })

  it('sends the address of a new sender when there is one, else no key', () => {
    const [withOne, without, blank] = sendersToSave(
      [sender('n1', 'n@y.com'), sender('n2'), sender('n3', ' ')],
      opened
    )
    expect(withOne.reply_to).toBe('n@y.com')
    expect(without).not.toHaveProperty('reply_to')
    expect(blank).not.toHaveProperty('reply_to')
  })

  it('treats every sender as new without an opening state', () => {
    const [a, b] = sendersToSave([sender('a', 'x@y.com'), sender('b')], undefined)
    expect(a.reply_to).toBe('x@y.com')
    expect(b).not.toHaveProperty('reply_to')
  })

  it('does not change the senders it is given, and keeps the other fields', () => {
    const given = [sender('a', 'new@y.com')]
    const [a] = sendersToSave(given, opened)
    expect(given[0].reply_to).toBe('new@y.com')
    expect(a).toMatchObject({ id: 'a', email: 'a@example.com', name: 'a', is_default: false })
  })
})
