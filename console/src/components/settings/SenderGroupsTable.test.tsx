import { describe, it, expect } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import type { Sender } from '../../services/api/types'
import { SenderGroupsTable } from './SenderGroupsTable'

i18n.loadAndActivate({ locale: 'en', messages: {} })

const sender = (id: string, email: string, notes: Partial<Sender> = {}): Sender => ({
  id,
  email,
  name: email.split('@')[0],
  is_default: false,
  ...notes
})

// The table asks for the domain records through the query client even when the caller
// names no workspace (it asks nothing then), so the harness holds one for every render.
const renderTable = (senders: Sender[]) => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } }
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <SenderGroupsTable senders={senders} />
      </I18nProvider>
    </QueryClientProvider>
  )
}

// The body rows: each one a group of senders.
const bodyRows = () =>
  screen.getAllByRole('row').filter((row) => row.classList.contains('ant-table-row'))

describe('SenderGroupsTable', () => {
  it('headed Sender, Leaves through and Used for', () => {
    renderTable([sender('1', 'a@x.com')])

    const headers = screen.getAllByRole('columnheader').map((header) => header.textContent)
    expect(headers).toEqual(['Sender', 'Leaves through', 'Used for'])
  })

  it('lists senders with the same texts in one row, and a different route in another', () => {
    renderTable([
      sender('1', 'promo@kangapokies1.com', {
        route: 'UniOne EU1',
        purpose: "Kanga's official domain"
      }),
      sender('2', 'hi@mail.royalreels.com', {
        route: 'Postal, mail-dispatch.org',
        purpose: 'Old-brand domains for archive players'
      }),
      sender('3', 'hi@mail.thepokies.com', {
        route: 'Postal, mail-dispatch.org',
        purpose: 'Old-brand domains for archive players'
      }),
      sender('4', 'hi@mail.reelspokies.com', {
        route: 'Postal, mail-dispatch.org',
        purpose: 'Old-brand domains for archive players'
      })
    ])

    const rows = bodyRows()
    expect(rows).toHaveLength(2)

    expect(within(rows[0]).getByText('promo <promo@kangapokies1.com>')).toBeInTheDocument()
    expect(within(rows[0]).getByText('UniOne EU1')).toBeInTheDocument()
    expect(within(rows[0]).getByText("Kanga's official domain")).toBeInTheDocument()

    const archive = within(rows[1])
    expect(archive.getByText('hi <hi@mail.royalreels.com>')).toBeInTheDocument()
    expect(archive.getByText('hi <hi@mail.thepokies.com>')).toBeInTheDocument()
    expect(archive.getByText('hi <hi@mail.reelspokies.com>')).toBeInTheDocument()
    expect(archive.getByText('Postal, mail-dispatch.org')).toBeInTheDocument()
    expect(archive.getByText('Old-brand domains for archive players')).toBeInTheDocument()
  })

  it('puts the senders with no texts last, with an em dash in both text columns', () => {
    renderTable([
      sender('1', 'plain@x.com'),
      sender('2', 'promo@x.com', { route: 'UniOne EU1', purpose: 'Official' }),
      sender('3', 'plain2@x.com')
    ])

    const rows = bodyRows()
    expect(rows).toHaveLength(2)
    expect(within(rows[0]).getByText('UniOne EU1')).toBeInTheDocument()

    const last = within(rows[1])
    expect(last.getByText('plain <plain@x.com>')).toBeInTheDocument()
    expect(last.getByText('plain2 <plain2@x.com>')).toBeInTheDocument()
    expect(last.getAllByText('\u2014')).toHaveLength(2)
  })

  it('shows one row of em dashes for senders that were never described', () => {
    renderTable([sender('1', 'a@x.com'), sender('2', 'b@x.com')])

    const rows = bodyRows()
    expect(rows).toHaveLength(1)
    expect(within(rows[0]).getAllByText('\u2014')).toHaveLength(2)
  })

  it('shows an em dash only in the column a group has no text for', () => {
    renderTable([sender('1', 'a@x.com', { route: 'Postal' })])

    const row = within(bodyRows()[0])
    expect(row.getByText('Postal')).toBeInTheDocument()
    expect(row.getAllByText('\u2014')).toHaveLength(1)
  })

  it('marks the default sender', () => {
    renderTable([
      sender('1', 'a@x.com', { is_default: true, route: 'Postal' }),
      sender('2', 'b@x.com', { route: 'Postal' })
    ])

    const row = within(bodyRows()[0])
    expect(row.getAllByText('Default')).toHaveLength(1)
    expect(row.getByText('a <a@x.com>').closest('.ant-tag')).toHaveTextContent('Default')
    expect(row.getByText('b <b@x.com>').closest('.ant-tag')).not.toHaveTextContent('Default')
  })

  it('lays 17 senders out as wrapping chips in the rows of their groups', () => {
    const many = Array.from({ length: 17 }, (_, i) =>
      sender(`s${i}`, `n${i}@mail.example.com`, { route: 'Postal', purpose: 'Old brands' })
    )

    renderTable(many)

    const rows = bodyRows()
    expect(rows).toHaveLength(1)
    const chips = within(rows[0]).getByTestId('sender-group-addresses')
    expect(chips).toHaveClass('flex-wrap')
    expect(chips.querySelectorAll('.ant-tag')).toHaveLength(17)
  })
})
