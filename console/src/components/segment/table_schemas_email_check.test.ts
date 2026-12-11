import { describe, it, expect } from 'vitest'
import { ContactsTableSchema } from './table_schemas'

// "Risky, not yet validated" is a segment on the address check result.
describe('contacts table schema: the address check', () => {
  const fields = ContactsTableSchema.fields

  it('offers the four check fields with their types', () => {
    expect(fields.email_check_status?.type).toBe('string')
    expect(fields.email_check_reason?.type).toBe('string')
    expect(fields.email_check_source?.type).toBe('string')
    expect(fields.email_check_at?.type).toBe('time')
  })

  it('offers the four statuses as the values of email_check_status', () => {
    expect(fields.email_check_status?.options?.map((option) => option.value)).toEqual([
      'valid',
      'risky',
      'invalid',
      'unchecked'
    ])
  })
})
