import { describe, it, expect } from 'vitest'
import type { Sender } from '../../services/api/types'
import { groupSenders, senderNotesToSave } from './senderGroups'

let counter = 0
const sender = (email: string, notes: Partial<Sender> = {}): Sender => {
  counter += 1
  return { id: `sender_${counter}`, email, name: email.split('@')[0], is_default: false, ...notes }
}

const emails = (senders: Sender[]) => senders.map((s) => s.email)

describe('groupSenders', () => {
  it('collapses senders that share both texts into one group, in the order they were given', () => {
    const groups = groupSenders([
      sender('a@x.com', { route: 'Postal', purpose: 'Archive players' }),
      sender('b@x.com', { route: 'Postal', purpose: 'Archive players' }),
      sender('c@x.com', { route: 'Postal', purpose: 'Archive players' })
    ])

    expect(groups).toHaveLength(1)
    expect(groups[0].route).toBe('Postal')
    expect(groups[0].purpose).toBe('Archive players')
    expect(emails(groups[0].senders)).toEqual(['a@x.com', 'b@x.com', 'c@x.com'])
  })

  it('orders groups by the first sender of each, not by their text', () => {
    const groups = groupSenders([
      sender('z@x.com', { route: 'Zeta', purpose: 'Z' }),
      sender('a@x.com', { route: 'Alpha', purpose: 'A' }),
      sender('z2@x.com', { route: 'Zeta', purpose: 'Z' }),
      sender('m@x.com', { route: 'Mid', purpose: 'M' })
    ])

    expect(groups.map((g) => g.route)).toEqual(['Zeta', 'Alpha', 'Mid'])
    expect(emails(groups[0].senders)).toEqual(['z@x.com', 'z2@x.com'])
  })

  it('puts the group with neither text last, wherever its first sender stood', () => {
    const groups = groupSenders([
      sender('plain1@x.com'),
      sender('promo@x.com', { route: 'UniOne EU1', purpose: 'Official domain' }),
      sender('plain2@x.com', { route: '', purpose: '' }),
      sender('old@x.com', { route: 'Postal', purpose: 'Old brands' })
    ])

    expect(groups.map((g) => [g.route, g.purpose])).toEqual([
      ['UniOne EU1', 'Official domain'],
      ['Postal', 'Old brands'],
      ['', '']
    ])
    expect(emails(groups[2].senders)).toEqual(['plain1@x.com', 'plain2@x.com'])
  })

  it('treats a missing key, an empty text and a blank text alike', () => {
    const groups = groupSenders([
      sender('none@x.com'),
      sender('empty@x.com', { route: '', purpose: '' }),
      sender('blank@x.com', { route: '   ', purpose: '\t' })
    ])

    expect(groups).toHaveLength(1)
    expect(emails(groups[0].senders)).toEqual(['none@x.com', 'empty@x.com', 'blank@x.com'])
  })

  it('ignores the spaces around a text, so a stored " Postal " joins the "Postal" group', () => {
    const groups = groupSenders([
      sender('a@x.com', { route: 'Postal', purpose: 'Old' }),
      sender('b@x.com', { route: ' Postal ', purpose: 'Old\n' })
    ])

    expect(groups).toHaveLength(1)
    expect(groups[0].route).toBe('Postal')
    expect(groups[0].purpose).toBe('Old')
  })

  it('keeps senders apart when either text differs, and does not ignore case', () => {
    const groups = groupSenders([
      sender('a@x.com', { route: 'Postal', purpose: 'Old' }),
      sender('b@x.com', { route: 'Postal', purpose: 'New' }),
      sender('c@x.com', { route: 'postal', purpose: 'Old' })
    ])

    expect(groups).toHaveLength(3)
  })

  it('groups a sender with only one text by that text, apart from the undescribed ones', () => {
    const groups = groupSenders([
      sender('a@x.com', { route: 'Postal' }),
      sender('b@x.com', { purpose: 'Archive' }),
      sender('c@x.com', { route: 'Postal' }),
      sender('d@x.com')
    ])

    expect(groups.map((g) => [g.route, g.purpose])).toEqual([
      ['Postal', ''],
      ['', 'Archive'],
      ['', '']
    ])
    expect(emails(groups[0].senders)).toEqual(['a@x.com', 'c@x.com'])
  })

  it('cannot be fooled by a text that looks like two texts joined', () => {
    const groups = groupSenders([
      sender('a@x.com', { route: 'a|b', purpose: '' }),
      sender('b@x.com', { route: 'a', purpose: 'b' }),
      sender('c@x.com', { route: 'a', purpose: '|b' })
    ])

    expect(groups).toHaveLength(3)
  })

  it('answers nothing for no senders', () => {
    expect(groupSenders([])).toEqual([])
    expect(groupSenders(undefined)).toEqual([])
  })

  it('leaves the senders it was given as they were', () => {
    const given = [sender('a@x.com', { route: ' Postal ' }), sender('b@x.com')]
    const before = JSON.stringify(given)

    groupSenders(given)

    expect(JSON.stringify(given)).toBe(before)
  })

  it('keeps 17 senders in a handful of groups', () => {
    const many = Array.from({ length: 17 }, (_, i) =>
      i === 0
        ? sender('promo@kangapokies1.com', { route: 'UniOne EU1', purpose: "Kanga's official domain" })
        : i < 15
          ? sender(`n${i}@mail.example.com`, { route: 'Postal, mail-dispatch.org', purpose: 'Old-brand domains' })
          : sender(`plain${i}@example.com`)
    )

    const groups = groupSenders(many)

    expect(groups.map((g) => g.senders.length)).toEqual([1, 14, 2])
  })
})

describe('senderNotesToSave', () => {
  it('trims both texts', () => {
    expect(senderNotesToSave({ route: '  Postal ', purpose: '\nArchive  ' })).toEqual({
      route: 'Postal',
      purpose: 'Archive'
    })
  })

  it('leaves a key out when its text is empty, blank, null or missing', () => {
    expect(senderNotesToSave({ route: '', purpose: '   ' })).toEqual({})
    expect(senderNotesToSave({ route: null, purpose: undefined })).toEqual({})
    expect(senderNotesToSave({})).toEqual({})
    expect(Object.keys(senderNotesToSave({ route: 'Postal', purpose: '' }))).toEqual(['route'])
  })
})
