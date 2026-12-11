import { describe, it, expect } from 'vitest'
import { visibleMessageColumns } from './visibleMessageColumns'
import type { MessageHistory } from '../../services/api/messages_history'

const failed = (id: string, extra: Partial<MessageHistory> = {}): MessageHistory =>
  ({
    id,
    contact_email: `${id}@example.invalid`,
    template_id: 'welcome',
    template_version: 1,
    channel: 'email',
    message_data: { data: {} },
    sent_at: '2026-12-10T04:40:00Z',
    failed_at: '2026-12-10T04:40:00Z',
    created_at: '2026-12-10T04:40:00Z',
    updated_at: '2026-12-10T04:40:00Z',
    ...extra
  }) as MessageHistory

// A failed send rarely carries an external id, a broadcast, a list or metadata; the card has no room
// for a column of dashes. The table reads `false` as "hidden".
describe('visibleMessageColumns', () => {
  it('hides every column that is empty for all of the messages', () => {
    const columns = visibleMessageColumns([failed('a'), failed('b')])

    expect(columns).toMatchObject({
      external_id: false,
      metadata: false,
      broadcast_id: false,
      list_id: false,
      sender: false,
      integration: false
    })
  })

  it('shows a column as soon as one message has something in it', () => {
    const columns = visibleMessageColumns([
      failed('a'),
      failed('b', {
        external_id: 'ext-1',
        broadcast_id: 'bc-1',
        channel_options: { from_address: 'sender@example.invalid' } as MessageHistory['channel_options']
      })
    ])

    expect(columns.external_id).toBe(true)
    expect(columns.broadcast_id).toBe(true)
    expect(columns.sender).toBe(true)
    // Still empty everywhere.
    expect(columns.list_id).toBe(false)
    expect(columns.metadata).toBe(false)
  })

  it('counts metadata only when it has a key, and never throws on an erased message', () => {
    const erased = failed('a', { message_data: {} as MessageHistory['message_data'] })
    expect(() => visibleMessageColumns([erased])).not.toThrow()
    expect(visibleMessageColumns([erased]).metadata).toBe(false)

    const withEmptyMetadata = failed('b', { message_data: { data: {}, metadata: {} } as MessageHistory['message_data'] })
    expect(visibleMessageColumns([withEmptyMetadata]).metadata).toBe(false)

    const withMetadata = failed('c', { message_data: { data: {}, metadata: { order: '1' } } as MessageHistory['message_data'] })
    expect(visibleMessageColumns([withMetadata]).metadata).toBe(true)
  })

  it('never offers the integration column: the dashboard does not load the integrations that name it', () => {
    expect(visibleMessageColumns([failed('a', { channel_options: { from_address: 'x@example.invalid' } as MessageHistory['channel_options'] })]).integration).toBe(false)
  })

  it('has nothing to say about an empty list', () => {
    expect(visibleMessageColumns([])).toMatchObject({ external_id: false, sender: false })
  })
})
