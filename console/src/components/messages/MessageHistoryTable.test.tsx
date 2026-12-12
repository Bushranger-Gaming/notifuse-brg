import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { App, ConfigProvider } from 'antd'
import { MessageHistoryTable } from './MessageHistoryTable'
import type { MessageHistory, MessageData } from '../../services/api/messages_history'
import type { Workspace, Integration } from '../../services/api/types'

// The preview button behind the actions column fetches a template per row. Nothing here
// asserts on it, and letting it run would put an unmocked request in every test.
vi.mock('../../services/api/template', () => ({
  templatesApi: { get: vi.fn().mockResolvedValue({ template: null }) }
}))

const workspace = {
  id: 'ws-1',
  name: 'Test Workspace',
  settings: { timezone: 'UTC' }
} as unknown as Workspace

// `message_data` is typed as required, but the wire shape is looser than the type: contact
// erasure resets the column to {}, so `data` is genuinely absent on redacted rows.
const message = (id: string, messageData: Partial<MessageData>): MessageHistory =>
  ({
    id,
    contact_email: 'bob@example.com',
    template_id: 'tpl-1',
    template_version: 1,
    channel: 'email',
    message_data: messageData,
    sent_at: '2026-08-01T10:00:00Z',
    created_at: '2026-08-01T10:00:00Z',
    updated_at: '2026-08-01T10:00:00Z'
  }) as MessageHistory

const renderTable = (
  messages: MessageHistory[],
  visibleColumns?: Record<string, boolean>,
  integrations?: Integration[]
) => {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={queryClient}>
      <ConfigProvider>
        <App>
          <MessageHistoryTable
            messages={messages}
            loading={false}
            isLoadingMore={false}
            onLoadMore={() => {}}
            workspace={workspace}
            integrations={integrations}
            visibleColumns={visibleColumns}
          />
        </App>
      </ConfigProvider>
    </QueryClientProvider>
  )
}

describe('MessageHistoryTable metadata column', () => {
  it('renders a tag per metadata pair', () => {
    renderTable([message('m1', { data: {}, metadata: { order_id: '9912', tier: 'gold' } })])

    expect(screen.getByText(/order_id/)).toBeInTheDocument()
    expect(screen.getByText(/9912/)).toBeInTheDocument()
    expect(screen.getByText(/tier/)).toBeInTheDocument()
    expect(screen.getByText(/gold/)).toBeInTheDocument()
  })

  it('collapses the pairs past the first two into a +N tag', () => {
    renderTable([
      message('m1', { data: {}, metadata: { a: '1', b: '2', c: '3', d: '4' } })
    ])

    expect(screen.getByText(/^\+2$/)).toBeInTheDocument()
    // The collapsed pairs are not rendered inline; they live in the tooltip.
    expect(screen.queryByText(/^c:/)).not.toBeInTheDocument()
  })

  it('lists every pair in the tooltip', async () => {
    renderTable([
      message('m1', { data: {}, metadata: { a: '1', b: '2', c: 'buried' } })
    ])

    fireEvent.mouseEnter(screen.getByText(/^a:/).closest('span[class*="cursor-help"]')!)

    await waitFor(() => expect(screen.getByText('buried')).toBeInTheDocument())
  })

  it('serializes metadata values that are not scalars', () => {
    renderTable([message('m1', { data: {}, metadata: { items: ['a', 'b'] } })])

    expect(screen.getByText(/\["a","b"\]/)).toBeInTheDocument()
  })

  it('truncates a long metadata value', () => {
    const long = 'x'.repeat(60)
    renderTable([message('m1', { data: {}, metadata: { note: long } })])

    expect(screen.queryByText(new RegExp(long))).not.toBeInTheDocument()
    expect(screen.getByText(/x{24}\.\.\./)).toBeInTheDocument()
  })

  it('renders a placeholder when the message carries no metadata', () => {
    // The broadcast and automation shape: those paths never set metadata.
    renderTable([message('m1', { data: { first_name: 'Bob' } })])

    expect(screen.getByText('Metadata')).toBeInTheDocument()
    expect(screen.queryByText(/^\+/)).not.toBeInTheDocument()
  })

  it('treats an empty metadata object as no metadata', () => {
    renderTable([message('m1', { data: {}, metadata: {} })])

    expect(screen.getByText('Metadata')).toBeInTheDocument()
    expect(screen.queryByText(/^\+/)).not.toBeInTheDocument()
  })

  it('renders a row whose message_data was blanked by contact erasure', () => {
    // DeleteForEmail resets message_data to '{}', so neither `data` nor `metadata` is there.
    expect(() => renderTable([message('m1', {})])).not.toThrow()
    expect(screen.getByText('Metadata')).toBeInTheDocument()
  })

  it('hides the column when visibleColumns.metadata is false', () => {
    renderTable([message('m1', { data: {}, metadata: { order_id: '9912' } })], {
      metadata: false
    })

    expect(screen.queryByText('Metadata')).not.toBeInTheDocument()
    expect(screen.queryByText(/order_id/)).not.toBeInTheDocument()
  })

  it('shows the column when no visibility map is supplied', () => {
    // ContactDetailsDrawer and FailedMessagesTable pass none. The Logs page does pass one,
    // but leaves `metadata` out of it, so the column reads as visible there too.
    renderTable([message('m1', { data: {}, metadata: { order_id: '9912' } })])

    expect(screen.getByText('Metadata')).toBeInTheDocument()
    expect(screen.getByText(/order_id/)).toBeInTheDocument()
  })
})

// The Reason column is the only place a send failure explains itself. It rendered blank
// for every message because it read `record.error`, a field the API has never returned
// — the wire name is `status_info`.
describe('MessageHistoryTable reason column', () => {
  const failed = (id: string, statusInfo?: string): MessageHistory =>
    ({
      ...message(id, { data: {} }),
      failed_at: '2026-08-01T10:00:05Z',
      status_info: statusInfo
    }) as MessageHistory

  it('says why in plain words, and the technical text only on hover', async () => {
    const raw = 'authentication failed with code: 535'
    renderTable([failed('m1', raw)])

    expect(screen.queryByText(raw)).not.toBeInTheDocument()
    fireEvent.mouseEnter(screen.getByText('The provider refused our login (535)'))
    await waitFor(() => expect(screen.getByText(raw)).toBeInTheDocument())
  })

  // A bounce: the provider took the email, and its own words say what the mail server answered.
  const bounced = (id: string, statusInfo: string): MessageHistory =>
    ({ ...message(id, { data: {} }), bounced_at: '2026-08-01T10:00:05Z', status_info: statusInfo }) as MessageHistory

  it("keeps a bounce's own words, cut after 50 characters, with the whole text on hover", async () => {
    const long = `550 5.1.1 ${'x'.repeat(60)} buried-tail`
    renderTable([bounced('m1', long)])

    const cell = screen.getByText(/^550 5\.1\.1 x+…$/)
    expect(cell.textContent!.length).toBeLessThan(long.length)
    fireEvent.mouseEnter(cell)
    await waitFor(() => expect(screen.getByText(long)).toBeInTheDocument())
  })

  it('says so when the send carried no explanation', () => {
    renderTable([failed('m1', undefined)])

    expect(screen.getByText('The provider gave no reason')).toBeInTheDocument()
  })
})

// "Sent" and "Failed" side by side read as an email that went to a person we block. Nothing was sent.
describe('MessageHistoryTable: what became of the send', () => {
  const failed = (statusInfo: string, more: Partial<MessageHistory> = {}): MessageHistory =>
    ({ ...message('m1', { data: {} }), failed_at: '2026-08-01T10:00:05Z', status_info: statusInfo, ...more }) as MessageHistory

  it('says only "Not sent" for an email we stopped, with the block list as the reason', () => {
    renderTable([failed('skipped: address suppressed (bounced)')])

    expect(screen.getByText('Not sent')).toBeInTheDocument()
    expect(screen.getByText('On the block list (bounced before)')).toBeInTheDocument()
    expect(screen.queryByText('Sent')).not.toBeInTheDocument()
    expect(screen.queryByText('Failed')).not.toBeInTheDocument()
    expect(screen.queryByText(/suppressed/)).not.toBeInTheDocument()
  })

  it('says only "Not delivered to the provider" when the provider did not take it', () => {
    renderTable([failed('authentication failed with code: 535')])

    expect(screen.getByText('Not delivered to the provider')).toBeInTheDocument()
    expect(screen.queryByText('Sent')).not.toBeInTheDocument()
    expect(screen.queryByText('Not sent')).not.toBeInTheDocument()
  })

  it('says "Sent" for an email the provider took, with what came after', () => {
    renderTable([{ ...message('m1', { data: {} }), delivered_at: '2026-08-01T10:00:05Z' } as MessageHistory])

    expect(screen.getByText('Sent')).toBeInTheDocument()
    expect(screen.getByText('Delivered')).toBeInTheDocument()
  })

  it('says "Sent" for an unconfirmed send that arrived after all', () => {
    renderTable([failed('the server never confirmed the message', { delivered_at: '2026-08-01T10:05:00Z' })])

    expect(screen.getByText('Sent')).toBeInTheDocument()
    expect(screen.queryByText('Not delivered to the provider')).not.toBeInTheDocument()
  })
})

// The Logs page's sender columns: what address the message went out as, and which
// integration owns that address today. Senders can move between integrations, so the
// Integration column resolves against the workspace's integrations, not the message.
describe('MessageHistoryTable sender and integration columns', () => {
  const withSender = (fromAddress?: string): MessageHistory =>
    ({
      ...message('m1', { data: {} }),
      channel_options: fromAddress ? { from_address: fromAddress } : undefined
    }) as MessageHistory

  const integration = (name: string, senderEmails: string[]): Integration =>
    ({
      id: `int-${name.toLowerCase().replace(/\s+/g, '-')}`,
      name,
      email_provider: { senders: senderEmails.map((email, i) => ({ id: `s${i}`, email })) }
    }) as unknown as Integration

  it('shows the from_address the message was sent with', () => {
    renderTable([withSender('promo@shop.example')])

    expect(screen.getByText('promo@shop.example')).toBeInTheDocument()
  })

  it('shows a placeholder when the message has no from_address', () => {
    renderTable([withSender(undefined)])

    expect(screen.getByText('Sender')).toBeInTheDocument()
    // External ID and Metadata render the same placeholder, so one dash per empty column.
    expect(screen.getAllByText('-').length).toBeGreaterThan(0)
  })

  it('names the integration whose senders contain the from_address, case-insensitively', () => {
    renderTable(
      [withSender('Promo@Shop.example')],
      undefined,
      [
        integration('Main SMTP', ['noreply@shop.example']),
        integration('Promo sender', ['promo@shop.example'])
      ]
    )

    expect(screen.getByText('Promo sender')).toBeInTheDocument()
  })

  it('shows a placeholder when no integration owns the from_address', () => {
    renderTable(
      [withSender('gone@shop.example')],
      undefined,
      [integration('Main SMTP', ['noreply@shop.example'])]
    )

    expect(screen.getByText('Integration')).toBeInTheDocument()
    expect(screen.getAllByText('-').length).toBeGreaterThan(0)
  })

  it('hides each column when visibleColumns turns it off', () => {
    renderTable(
      [withSender('promo@shop.example')],
      { sender: false, integration: false },
      [integration('Promo sender', ['promo@shop.example'])]
    )

    expect(screen.queryByText('Sender')).not.toBeInTheDocument()
    expect(screen.queryByText('promo@shop.example')).not.toBeInTheDocument()
    expect(screen.queryByText('Integration')).not.toBeInTheDocument()
    expect(screen.queryByText('Promo sender')).not.toBeInTheDocument()
  })
})

// A card too narrow to wrap every cell asks for one line per row (the dashboard's failed messages).
// A row was five lines tall because of one provider error, and the card spilled out of the page.
// The cell rules are in src/index.css and are measured in the browser; this pins what they hang off.
describe('MessageHistoryTable singleLine', () => {
  const renderSingleLine = (messages: MessageHistory[]) => {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    return render(
      <QueryClientProvider client={queryClient}>
        <ConfigProvider>
          <App>
            <MessageHistoryTable
              messages={messages}
              loading={false}
              isLoadingMore={false}
              onLoadMore={() => {}}
              workspace={workspace}
              singleLine
            />
          </App>
        </ConfigProvider>
      </QueryClientProvider>
    )
  }
  const bouncedWith = (statusInfo: string): MessageHistory =>
    ({
      ...message('m1', { data: {} }),
      bounced_at: '2026-08-01T10:00:05Z',
      status_info: statusInfo
    }) as MessageHistory

  it('carries the class that keeps its cells on one line, and only when asked', () => {
    renderSingleLine([message('m1', { data: {} })])
    expect(document.querySelector('.ant-table-wrapper')).toHaveClass('message-history-table')
  })

  it('leaves the cells to wrap, as they always did, when not asked', () => {
    renderTable([message('m1', { data: {} })])
    expect(document.querySelector('.ant-table-wrapper')).not.toHaveClass('message-history-table')
    expect(document.querySelector('.whitespace-nowrap')).toBeNull()
  })

  it('keeps a long error on one line in a fixed-width column, code first, whole text in the page', () => {
    const long = `550 5.1.1 ${'x'.repeat(120)}`
    renderSingleLine([bouncedWith(long)])

    const cell = screen.getByText(long)
    expect(cell).toHaveClass('truncate', 'block', 'max-w-[240px]')
    expect(cell.textContent!.startsWith('550 5.1.1')).toBe(true)
  })

  it('reveals the whole error on hover', async () => {
    const long = `452 4.3.1 ${'x'.repeat(60)} buried-tail`
    renderSingleLine([bouncedWith(long)])

    fireEvent.mouseEnter(screen.getByText(long))

    await waitFor(() => expect(screen.getAllByText(long).length).toBeGreaterThan(1))
  })

  it('does not let "Created At" wrap onto a second line', () => {
    renderSingleLine([message('m1', { data: {} })])

    const created = document.querySelector('.whitespace-nowrap') as HTMLElement
    expect(created).not.toBeNull()
    expect(created.closest('td.ant-table-cell')).not.toBeNull()
  })
})
