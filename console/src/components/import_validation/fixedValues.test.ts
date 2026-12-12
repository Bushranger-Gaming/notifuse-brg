import { describe, it, expect } from 'vitest'
import { flowValuesMissing } from './fixedValues'

const FIELDS = [
  { key: 'email', label: 'Email', required: true },
  { key: 'custom_string_3', label: 'Self-excluded' },
  { key: 'custom_string_4', label: 'Marketing allowed' },
  { key: 'custom_string_5', label: 'Account disabled' },
  { key: 'custom_string_6', label: 'Archive brand' }
]

describe('flowValuesMissing', () => {
  it('sets the three values the flows read when the file has no column for any of them', () => {
    expect(flowValuesMissing(FIELDS, { email: 'Email' })).toEqual([
      { key: 'custom_string_3', label: 'Self-excluded', value: 'false' },
      { key: 'custom_string_4', label: 'Marketing allowed', value: 'true' },
      { key: 'custom_string_5', label: 'Account disabled', value: 'false' }
    ])
  })

  it('lists only those the file has no column matched to', () => {
    expect(flowValuesMissing(FIELDS, { email: 'Email', custom_string_4: 'Wants mail' })).toEqual([
      { key: 'custom_string_3', label: 'Self-excluded', value: 'false' },
      { key: 'custom_string_5', label: 'Account disabled', value: 'false' }
    ])
    expect(flowValuesMissing(FIELDS, { email: 'Email', custom_string_3: 'a', custom_string_4: 'b', custom_string_5: 'c' })).toEqual([])
  })

  it('finds the fields by the workspace labels in any spelling, and has nothing for a workspace without them', () => {
    const fields = [{ key: 'custom_string_9', label: ' account  DISABLED ' }, { key: 'custom_string_8', label: 'self_excluded' }]
    expect(flowValuesMissing(fields, {}).map((value) => [value.key, value.value])).toEqual([
      ['custom_string_8', 'false'],
      ['custom_string_9', 'false']
    ])
    expect(flowValuesMissing([{ key: 'email', label: 'Email' }, { key: 'custom_string_6', label: 'Archive brand' }], {})).toEqual([])
  })

  it('sets text fields only: a number or a date field with such a label is left alone', () => {
    expect(flowValuesMissing([{ key: 'custom_number_1', label: 'Self-excluded' }, { key: 'custom_datetime_1', label: 'Account disabled' }], {})).toEqual([])
  })
})
