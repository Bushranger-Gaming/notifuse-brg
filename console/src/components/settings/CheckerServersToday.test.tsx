import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { CheckerServersToday, columnsOf, startsByColumn } from './CheckerServersToday'
import {
  getEmailValidationStatus,
  type EmailValidationServerStatus,
  type EmailValidationStatusBlock
} from '../../services/api/emailValidation'

vi.mock('../../services/api/emailValidation', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../services/api/emailValidation')>()),
  getEmailValidationStatus: vi.fn()
}))

const call = vi.mocked(getEmailValidationStatus)

const server = (patch: Partial<EmailValidationServerStatus>): EmailValidationServerStatus => ({
  id: 1,
  on: true,
  can_ask: true,
  checks_today: 0,
  checks_per_minute: 4,
  noes_today: 0,
  waiting_for_second_check: 0,
  ...patch
})
const day = (starts: number, waits_for?: number[]) => ({ starts, answers: starts, ...(waits_for ? { waits_for } : {}) })

const THREE = [
  server({
    id: 1, name: 'Alpha', checks_today: 1234, last_success_at: '2026-12-14T04:21:00Z',
    providers: { gmail: day(1000, [2]), apple: day(100), microsoft: day(30), microsoft_mail: day(70), yahoo: day(0), other: day(34) }
  }),
  server({ id: 2, checks_today: 10, listed_at: '2026-12-14T04:20:00Z', providers: { gmail: day(10) } }),
  server({ id: 3, name: 'Gamma', on: false, can_ask: false, why_not: 'switched off', checks_per_minute: 2 })
]
const status = (servers?: EmailValidationServerStatus[]) => ({ configured: true, on: true, servers }) as EmailValidationStatusBlock

const narrow = (yes: boolean) =>
  vi.mocked(window.matchMedia).mockImplementation(
    (query: string) =>
      ({ matches: yes && query.includes('max-width'), media: query, onchange: null, addListener: vi.fn(), removeListener: vi.fn(), addEventListener: vi.fn(), removeEventListener: vi.fn(), dispatchEvent: vi.fn() }) as unknown as MediaQueryList
  )

const cells = (row: HTMLElement) => Array.from(row.querySelectorAll('th,td')).map((cell) => cell.textContent)

beforeEach(() => {
  vi.clearAllMocks()
  narrow(false)
  call.mockResolvedValue(status(THREE))
})

describe('the columns', () => {
  it('counts Microsoft asked in two ways as one provider', () => {
    expect(startsByColumn(THREE[0]).microsoft).toBe(100)
  })

  it('gives a provider this console does not know a column by itself, "other" last, and Yahoo only when something was asked there', () => {
    expect(columnsOf(THREE)).toEqual(['gmail', 'apple', 'microsoft', 'other'])
    expect(columnsOf([...THREE, server({ id: 4, providers: { proton_mail: day(1), yahoo: day(2) } })])).toEqual([
      'gmail', 'apple', 'microsoft', 'proton_mail', 'yahoo', 'other'
    ])
  })
})

describe('today per server', () => {
  it('has one line per server with its numbers and what it does, and their sum', async () => {
    render(<CheckerServersToday workspaceId="ws1" timezone="Australia/Brisbane" />)

    expect(cells(await screen.findByTestId('server-today-1'))).toEqual([
      'Alpha', '1,000', '100', '100', '34', '1,234', 'Working. Last answer Mon 14 Dec, 14:21. Waits for the other servers at: Gmail.'
    ])
    expect(cells(screen.getByTestId('server-today-2'))).toEqual([
      'Server 2', '10', '0', '0', '0', '10', 'Its address is on a block list since Mon 14 Dec, 14:20.'
    ])
    expect(cells(screen.getByTestId('server-today-3')).at(-1)).toBe('Off. It gets no new people.')
    // The one that is off adds no checks a minute.
    expect(cells(screen.getByTestId('server-today-all'))).toEqual(['All servers', '1,010', '100', '100', '34', '1,244', '8 checks a minute'])
    // The day starts at midnight UTC, on the workspace's clock.
    expect(screen.getByText('Since 10:00 (Australia/Brisbane)')).toBeInTheDocument()
  })

  it('calls a server without a name as the settings do', async () => {
    render(<CheckerServersToday workspaceId="ws1" timezone="UTC" names={{ 1: 'not used', 2: 'checker-b.example.test' }} />)
    expect(cells(await screen.findByTestId('server-today-2'))[0]).toBe('checker-b.example.test')
    expect(cells(screen.getByTestId('server-today-1'))[0]).toBe('Alpha')
  })

  it('has no sum with one server', async () => {
    call.mockResolvedValue(status([THREE[0]]))
    render(<CheckerServersToday workspaceId="ws1" timezone="UTC" />)
    await screen.findByTestId('server-today-1')
    expect(screen.queryByTestId('server-today-all')).not.toBeInTheDocument()
  })

  it('says the same on a phone, one block per server', async () => {
    narrow(true)
    render(<CheckerServersToday workspaceId="ws1" timezone="Australia/Brisbane" />)
    const first = await screen.findByTestId('server-today-1')
    expect(within(first).getByText('Gmail 1,000 · Apple 100 · Microsoft 100 · Other providers 34')).toBeInTheDocument()
    expect(screen.getByTestId('server-today-all')).toHaveTextContent('1,244')
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
  })

  it('shows nothing for a server that does not name its checkers', async () => {
    call.mockResolvedValue(status(undefined))
    const { container } = render(<CheckerServersToday workspaceId="ws1" timezone="UTC" />)
    await waitFor(() => expect(container).toBeEmptyDOMElement())
  })

  it('keeps the numbers when they cannot be read again, and says so', async () => {
    render(<CheckerServersToday workspaceId="ws1" timezone="UTC" />)
    await screen.findByTestId('server-today-1')
    call.mockRejectedValue(new Error('offline'))
    await userEvent.setup().click(screen.getByRole('button', { name: 'Refresh' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not read')
    expect(screen.getByTestId('server-today-1')).toBeInTheDocument()
  })

  it('reads again after a save of the integration', async () => {
    const { rerender } = render(<CheckerServersToday workspaceId="ws1" timezone="UTC" savedAt="1" />)
    await screen.findByTestId('server-today-3')
    call.mockResolvedValue(status(THREE.slice(0, 2)))
    rerender(<CheckerServersToday workspaceId="ws1" timezone="UTC" savedAt="2" />)
    await waitFor(() => expect(screen.queryByTestId('server-today-3')).not.toBeInTheDocument())
    expect(call).toHaveBeenCalledTimes(2)
  })

  it.each([
    [{ can_ask: false, why_not: 'stopped by a fault: a successful Test connection clears it' }, 'Stopped by a fault. A successful Test starts it again.'],
    [{ can_ask: false, why_not: 'port 25 stalls: rests until 04:30', resting_until: '2026-12-14T04:30:00Z' }, 'It got no answer in time from the mail servers and rests until Mon 14 Dec, 04:30. Then it tries again by itself.'],
    [{ can_ask: false, why_not: 'only failures for over an hour' }, 'No good answer for more than an hour.'],
    [{ on: true, can_ask: false, why_not: 'the validator is switched off' }, 'The whole checker is switched off.'],
    [{ on: false, can_ask: false, why_not: 'taken out of the settings; the people who waited on it were given back' }, 'Taken out. Its numbers of today stay here.'],
    [{ can_ask: false, why_not: 'a reason of tomorrow' }, "It can't check now: a reason of tomorrow."],
    [{}, 'On. No answer yet.']
  ])('says why a server does not check: %o', async (patch, words) => {
    call.mockResolvedValue(status([server(patch)]))
    render(<CheckerServersToday workspaceId="ws1" timezone="UTC" />)
    expect(await screen.findByTestId('server-today-1')).toHaveTextContent(words)
  })
})
