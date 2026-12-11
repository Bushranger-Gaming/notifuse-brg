import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App, ConfigProvider } from 'antd'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { ContactDetailsDrawer } from './ContactDetailsDrawer'
import { contactsApi } from '../../services/api/contacts'
import type { Workspace } from '../../services/api/types'

vi.mock('../../services/api/contacts', () => ({
  contactsApi: { list: vi.fn(), upsert: vi.fn() }
}))
vi.mock('../../services/api/messages_history', () => ({
  listMessages: vi.fn().mockResolvedValue({ messages: [] })
}))
vi.mock('../../services/api/contact_timeline', () => ({
  contactTimelineApi: { list: vi.fn().mockResolvedValue({ entries: [] }) }
}))
vi.mock('../../services/api/contact_list', () => ({ contactListApi: { updateStatus: vi.fn() } }))
vi.mock('../../services/api/list', () => ({ listsApi: { list: vi.fn().mockResolvedValue({ lists: [] }) } }))
vi.mock('../messages/MessageHistoryTable', () => ({ MessageHistoryTable: () => null }))
vi.mock('../timeline', () => ({ ContactTimeline: () => null }))

i18n.loadAndActivate({ locale: 'en', messages: {} })

const workspace = {
  id: 'ws1',
  name: 'Workspace',
  settings: { timezone: 'UTC', custom_field_labels: { custom_string_1: 'Player ID', custom_string_2: 'Loyalty tier' } }
} as unknown as Workspace

// Two fields hold something (first name, Player ID); everything else is empty, as for most real
// contacts. Created At and Updated At are read-only and always have a value.
const contact = {
  email: 'dot@example.invalid',
  first_name: 'Dot',
  custom_string_1: 'P1000',
  contact_lists: [],
  contact_segments: [],
  created_at: '2026-12-10T04:40:00Z',
  updated_at: '2026-12-10T04:40:00Z'
}

const renderDrawer = async () => {
  vi.mocked(contactsApi.list).mockResolvedValue({ contacts: [contact] } as never)
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <I18nProvider i18n={i18n}>
        <ConfigProvider>
          <App>
            <ContactDetailsDrawer
              workspace={workspace}
              contactEmail="dot@example.invalid"
              visible
              onClose={vi.fn()}
              buttonProps={{ buttonContent: 'Open contact' }}
            />
          </App>
        </ConfigProvider>
      </I18nProvider>
    </QueryClientProvider>
  )
  // The drawer opens from its own button, as it does from the row of the contacts table.
  await userEvent.click(screen.getByRole('button', { name: 'Open contact' }))
}

describe('ContactDetailsDrawer fields', () => {
  beforeEach(() => vi.clearAllMocks())

  it('shows the fields that hold something and leaves the empty ones out of sight', async () => {
    await renderDrawer()

    expect(await screen.findByText('P1000')).toBeInTheDocument()
    // The name is in the header and in the First Name field.
    expect(screen.getAllByText('Dot').length).toBeGreaterThan(1)
    // Labelled by the workspace or not, an empty field is not on the page.
    expect(screen.queryByText('Loyalty tier')).not.toBeInTheDocument()
    expect(screen.queryByText('Phone')).not.toBeInTheDocument()
    expect(screen.queryByText('Not set')).not.toBeInTheDocument()
    expect(screen.getByText('Created At')).toBeInTheDocument()
    expect(screen.getByText('Updated At')).toBeInTheDocument()
  })

  it('brings the empty fields back behind "Show empty fields", and puts them away again', async () => {
    await renderDrawer()
    await screen.findByText('P1000')

    await userEvent.click(screen.getByRole('button', { name: 'Show empty fields' }))

    expect(await screen.findByText('Loyalty tier')).toBeInTheDocument()
    expect(screen.getByText('Phone')).toBeInTheDocument()
    expect(screen.getAllByText('Not set').length).toBeGreaterThan(0)

    await userEvent.click(screen.getByRole('button', { name: 'Hide empty fields' }))

    await waitFor(() => expect(screen.queryByText('Phone')).not.toBeInTheDocument())
    expect(screen.queryByText('Loyalty tier')).not.toBeInTheDocument()
  })

  it('draws the label quiet and regular and the value in the primary colour', async () => {
    await renderDrawer()
    const value = await screen.findByText('P1000')
    const label = screen.getByText('Player ID')

    // The label used to be bold and near-black and the value a pale italic, so the label out-weighed
    // the data it named.
    expect(label).toHaveClass('text-gray-500')
    expect(label).not.toHaveClass('font-semibold')
    expect(value.closest('.text-primary')).not.toBeNull()
  })

  it('draws an empty value plainly, not in italics', async () => {
    await renderDrawer()
    await screen.findByText('P1000')
    await userEvent.click(screen.getByRole('button', { name: 'Show empty fields' }))

    const notSet = (await screen.findAllByText('Not set'))[0]
    expect(notSet).not.toHaveClass('italic')
    expect(notSet).toHaveClass('text-gray-400')
  })
})
