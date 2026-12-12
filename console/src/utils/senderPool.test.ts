import { describe, it, expect } from 'vitest'
import type { SenderPool, SenderPoolMember } from '../services/api/senderPool'
import type { SenderSelectOption } from './marketingSenders'
import {
  addPoolSender,
  describeSenderPoolIssue,
  evenWeights,
  flattenSenderOptions,
  formatWeight,
  leavesOutMicrosoft,
  parseWeight,
  poolProvidersOf,
  removePoolSender,
  senderPoolIssues,
  senderPoolTotal,
  setPoolProviders,
  setPoolWeight,
  splitPoolEvenly,
  withoutSenderOptions
} from './senderPool'

const pool = (weights: number[], mode: SenderPool['mode'] = 'sequential'): SenderPool => ({
  mode,
  senders: weights.map((weight, index) => ({ sender_id: `s${index + 1}`, weight }))
})

const weightsOf = (p: SenderPool) => p.senders.map((member) => member.weight)

describe('evenWeights', () => {
  it('gives the first senders the extra points, so three senders split 34, 33 and 33', () => {
    expect(evenWeights(3)).toEqual([34, 33, 33])
  })

  it('splits what divides evenly evenly, and one sender takes it all', () => {
    expect(evenWeights(1)).toEqual([100])
    expect(evenWeights(2)).toEqual([50, 50])
    expect(evenWeights(4)).toEqual([25, 25, 25, 25])
    expect(evenWeights(50)).toEqual(Array(50).fill(2))
  })

  it('adds up to 100 for every pool size the server accepts', () => {
    for (let count = 2; count <= 50; count += 1) {
      const weights = evenWeights(count)
      expect(weights.reduce((a, b) => a + b, 0), `${count} senders`).toBe(100)
      expect(Math.min(...weights), `${count} senders`).toBeGreaterThanOrEqual(1)
    }
  })

  it('has nothing to split among no senders', () => {
    expect(evenWeights(0)).toEqual([])
  })
})

describe('splitPoolEvenly', () => {
  it('replaces the weights and keeps the senders, their order and the mode', () => {
    const split = splitPoolEvenly(pool([10, 20, 70], 'sticky'))

    expect(split.mode).toBe('sticky')
    expect(split.senders.map((member) => member.sender_id)).toEqual(['s1', 's2', 's3'])
    expect(weightsOf(split)).toEqual([34, 33, 33])
  })
})

describe('addPoolSender', () => {
  it('starts an empty pool with the sender at 100', () => {
    expect(weightsOf(addPoolSender(pool([]), 's1'))).toEqual([100])
  })

  it('keeps an evenly split pool evenly split', () => {
    const two = addPoolSender(pool([100]), 's2')
    expect(weightsOf(two)).toEqual([50, 50])

    const three = addPoolSender(two, 's3')
    expect(three.senders.map((member) => member.sender_id)).toEqual(['s1', 's2', 's3'])
    expect(weightsOf(three)).toEqual([34, 33, 33])
  })

  it('leaves a hand-tuned pool alone and gives the new sender what is left, at least 1', () => {
    expect(weightsOf(addPoolSender(pool([40, 40]), 's3'))).toEqual([40, 40, 20])
    expect(weightsOf(addPoolSender(pool([40, 60]), 's3'))).toEqual([40, 60, 1])
  })

  it('does not add a sender twice or past 50 senders', () => {
    const two = pool([50, 50])
    expect(addPoolSender(two, 's1')).toBe(two)

    const full: SenderPool = {
      mode: 'random',
      senders: evenWeights(50).map((weight, index) => ({ sender_id: `x${index}`, weight }))
    }
    expect(addPoolSender(full, 'extra')).toBe(full)
  })
})

describe('removePoolSender', () => {
  it('splits an evenly split pool evenly again', () => {
    const removed = removePoolSender(pool([34, 33, 33]), 's2')

    expect(removed.senders.map((member) => member.sender_id)).toEqual(['s1', 's3'])
    expect(weightsOf(removed)).toEqual([50, 50])
  })

  it('leaves the weights of a hand-tuned pool alone, for the total indicator to flag', () => {
    const removed = removePoolSender(pool([50, 30, 20]), 's3')

    expect(weightsOf(removed)).toEqual([50, 30])
    expect(senderPoolTotal(removed)).toBe(80)
  })
})

describe('setPoolWeight', () => {
  it('changes the weight of one sender only', () => {
    expect(weightsOf(setPoolWeight(pool([50, 50]), 's2', 70))).toEqual([50, 70])
  })
})

describe('senderPoolIssues', () => {
  it('finds nothing wrong with no pool, or with a pool the server accepts', () => {
    expect(senderPoolIssues(undefined)).toEqual([])
    expect(senderPoolIssues(pool([40, 60]))).toEqual([])
    expect(senderPoolIssues({ mode: 'sticky', senders: pool(evenWeights(50)).senders })).toEqual([])
  })

  it('wants at least 2 senders', () => {
    expect(senderPoolIssues(pool([]))).toContainEqual({ kind: 'too-few' })
    expect(senderPoolIssues(pool([100]))).toEqual([{ kind: 'too-few' }])
  })

  it('wants at most 50 senders', () => {
    const weights = Array(51).fill(1)
    expect(senderPoolIssues(pool(weights))).toContainEqual({ kind: 'too-many' })
  })

  it('refuses a sender listed twice', () => {
    const twice: SenderPool = {
      mode: 'random',
      senders: [
        { sender_id: 's1', weight: 50 },
        { sender_id: 's1', weight: 50 }
      ]
    }
    expect(senderPoolIssues(twice)).toEqual([{ kind: 'duplicate' }])
  })

  it('refuses a weight that is not a whole number from 1 to 100', () => {
    for (const bad of [0, -5, 101, 12.5, Number.NaN]) {
      const issues = senderPoolIssues(pool([bad, 100 - (Number.isFinite(bad) ? bad : 0)]))
      expect(issues, String(bad)).toContainEqual({ kind: 'weight' })
    }
  })

  it('refuses weights that do not add up to 100 and says what they add up to', () => {
    expect(senderPoolIssues(pool([40, 50]))).toEqual([{ kind: 'total', total: 90 }])
    expect(senderPoolIssues(pool([60, 60]))).toEqual([{ kind: 'total', total: 120 }])
  })

  it('lists the issues in the order to fix them: senders first, then weights', () => {
    expect(senderPoolIssues(pool([30])).map((issue) => issue.kind)).toEqual(['too-few', 'total'])
  })
})

describe('describeSenderPoolIssue', () => {
  it('says what is wrong in plain words, with the total where it matters', () => {
    expect(describeSenderPoolIssue({ kind: 'total', total: 90 })).toBe(
      'Sender pool weights must sum to 100 (currently 90)'
    )
    expect(describeSenderPoolIssue({ kind: 'too-few' })).toBe(
      'Sender pool needs at least 2 senders'
    )
    expect(describeSenderPoolIssue({ kind: 'too-many' })).toBe(
      'Sender pool can have at most 50 senders'
    )
    expect(describeSenderPoolIssue({ kind: 'duplicate' })).toBe(
      'Sender pool lists a sender more than once'
    )
    expect(describeSenderPoolIssue({ kind: 'weight' })).toBe(
      'Sender pool weights must be whole numbers from 1 to 100'
    )
  })
})

describe('sender options', () => {
  const grouped: SenderSelectOption[] = [
    {
      label: 'Marketing',
      options: [
        { value: 'a', label: 'A' },
        { value: 'b', label: 'B' }
      ]
    },
    { label: 'Other', options: [{ value: 'c', label: 'C' }] }
  ]
  const flat: SenderSelectOption[] = [
    { value: 'a', label: 'A' },
    { value: 'b', label: 'B' }
  ]

  it('flattens groups, and leaves a flat list as it is', () => {
    expect(flattenSenderOptions(grouped).map((option) => option.value)).toEqual(['a', 'b', 'c'])
    expect(flattenSenderOptions(flat)).toEqual(flat)
  })

  it('leaves out the senders already chosen, and a group left empty with them', () => {
    expect(withoutSenderOptions(grouped, new Set(['a', 'c']))).toEqual([
      { label: 'Marketing', options: [{ value: 'b', label: 'B' }] }
    ])
  })

  it('keeps a flat list flat', () => {
    expect(withoutSenderOptions(flat, new Set(['a']))).toEqual([{ value: 'b', label: 'B' }])
  })
})

describe('who a sender of a pool sends to', () => {
  const member = (over: Partial<SenderPoolMember> = {}): SenderPoolMember => ({
    sender_id: 'a',
    weight: 50,
    ...over
  })
  const poolOf = (a: Partial<SenderPoolMember>, b: Partial<SenderPoolMember> = {}): SenderPool => ({
    mode: 'sequential',
    senders: [member(a), member({ sender_id: 'b', ...b })]
  })

  it('reads the lists the server stores as the one choice they stand for', () => {
    expect(poolProvidersOf(member())).toBe('all')
    expect(poolProvidersOf(member({ only_groups: [], except_groups: [] }))).toBe('all')
    expect(poolProvidersOf(member({ only_groups: ['microsoft'] }))).toBe('only-microsoft')
    expect(poolProvidersOf(member({ except_groups: ['microsoft'] }))).toBe('not-microsoft')
    expect(poolProvidersOf(member({ only_groups: ['gmail', 'microsoft'] }))).toBe('custom')
    expect(poolProvidersOf(member({ except_groups: ['yahoo'] }))).toBe('custom')
  })

  it('never leaves both lists on a sender, and none for all providers', () => {
    const start = poolOf({ only_groups: ['microsoft'] }, { except_groups: ['yahoo'] })
    const not = setPoolProviders(start, 'a', 'not-microsoft')
    expect(not.senders[0]).toEqual({ sender_id: 'a', weight: 50, except_groups: ['microsoft'] })
    expect(not.senders[1]).toEqual(start.senders[1])
    expect(setPoolProviders(not, 'a', 'all').senders[0]).toEqual({ sender_id: 'a', weight: 50 })
    expect(setPoolProviders(not, 'a', 'only-microsoft').senders[0]).toEqual({
      sender_id: 'a',
      weight: 50,
      only_groups: ['microsoft']
    })
  })

  it('keeps the choice through a new weight, an even split and another sender', () => {
    const start = poolOf({ only_groups: ['microsoft'] })
    for (const next of [
      setPoolWeight(start, 'a', 30),
      splitPoolEvenly(start),
      addPoolSender(start, 'c'),
      removePoolSender(start, 'b')
    ]) {
      expect(next.senders[0].only_groups).toEqual(['microsoft'])
    }
  })

  it('finds a pool that leaves Microsoft addresses to no sender', () => {
    expect(leavesOutMicrosoft(poolOf({}))).toBe(false)
    expect(leavesOutMicrosoft(poolOf({ except_groups: ['microsoft'] }))).toBe(false)
    expect(leavesOutMicrosoft(poolOf({ only_groups: ['microsoft'] }, { except_groups: ['microsoft'] }))).toBe(false)
    expect(
      leavesOutMicrosoft(poolOf({ except_groups: ['microsoft'] }, { except_groups: ['microsoft'] }))
    ).toBe(true)
    expect(leavesOutMicrosoft(poolOf({ only_groups: ['gmail'] }, { except_groups: ['microsoft'] }))).toBe(true)
    expect(leavesOutMicrosoft({ mode: 'sequential', senders: [] })).toBe(false)
  })
})

describe('weight input text', () => {
  it('shows a weight with its percent sign', () => {
    expect(formatWeight(40)).toBe('40%')
    expect(formatWeight('7')).toBe('7%')
  })

  it('shows nothing, not "undefined%", for a box with no number in it', () => {
    expect(formatWeight(undefined)).toBe('')
    expect(formatWeight(null)).toBe('')
    expect(formatWeight('')).toBe('')
  })

  it('reads the number typed, with or without the percent sign', () => {
    expect(parseWeight('40%')).toBe(40)
    expect(parseWeight('40')).toBe(40)
    expect(parseWeight('100%')).toBe(100)
  })

  it('reads a box with no number in it as 0, a weight the shape check refuses, never NaN', () => {
    for (const text of [undefined, '', '%', 'abc', '-', ' ']) {
      const parsed = parseWeight(text)
      expect(Number.isNaN(parsed), JSON.stringify(text)).toBe(false)
      expect(parsed, JSON.stringify(text)).toBe(0)
    }
  })
})
