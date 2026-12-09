import { describe, it, expect } from 'vitest'
import { complaintLevel, hardBounceLevel } from './rateLevels'

describe('complaintLevel', () => {
  it.each([
    // [complaints, sent, level]: 0.1% and 0.3% of 10,000 sent are 10 and 30
    [0, 10000, 'ok'],
    [9, 10000, 'ok'],
    [10, 10000, 'ok'], // exactly 0.1% is not above it
    [11, 10000, 'elevated'],
    [29, 10000, 'elevated'],
    [30, 10000, 'high'], // exactly 0.3% is high
    [500, 10000, 'high']
  ] as const)('%i complaints in %i sent is %s', (complaints, sent, level) => {
    expect(complaintLevel(complaints, sent)).toBe(level)
  })

  it('is never worrying for a day that sent nothing', () => {
    expect(complaintLevel(0, 0)).toBe('ok')
    expect(complaintLevel(3, 0)).toBe('ok')
  })

  it('judges the boundary on whole numbers, not on a float', () => {
    // 3 / 1000 * 100 is 0.30000000000000004 in floating point
    expect(complaintLevel(3, 1000)).toBe('high')
    expect(complaintLevel(1, 1000)).toBe('ok')
  })
})

describe('hardBounceLevel', () => {
  it.each([
    // 2% and 5% of 1,000 sent are 20 and 50
    [0, 1000, 'ok'],
    [20, 1000, 'ok'], // exactly 2% is not above it
    [21, 1000, 'elevated'],
    [50, 1000, 'elevated'], // exactly 5% is not above it
    [51, 1000, 'high'],
    [400, 1000, 'high']
  ] as const)('%i hard bounces in %i sent is %s', (hardBounces, sent, level) => {
    expect(hardBounceLevel(hardBounces, sent)).toBe(level)
  })

  it('is never worrying for a day that sent nothing', () => {
    expect(hardBounceLevel(5, 0)).toBe('ok')
  })
})
