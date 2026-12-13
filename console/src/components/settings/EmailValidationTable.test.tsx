import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { EmailValidationTable } from './EmailValidationTable'
import type { Integration, Workspace } from '../../services/api/types'
import { workspaceService } from '../../services/api/workspace'
import { testEmailValidationConnection } from '../../services/api/emailValidation'

i18n.loadAndActivate({ locale: 'en', messages: {} })

vi.mock('../../services/api/workspace', () => ({
  workspaceService: {
    get: vi.fn(),
    updateIntegration: vi.fn()
  }
}))
vi.mock('../../services/api/emailValidation', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../services/api/emailValidation')>()),
  testEmailValidationConnection: vi.fn()
}))

const validationIntegration = (patch: Partial<Integration> = {}): Integration =>
  ({
    id: 'int_ev_1',
    name: 'Probe',
    type: 'email_validation',
    email_validation_settings: {
      provider: 'reacher',
      endpoint_url: 'https://validator-api.example.com',
      access_client_id: 'cf-client-1',
      enabled: true,
      // The old pace limits nothing any more: no text may show it.
      pace_per_minute: 6,
      mail_lane_per_minute: 2,
      daily_cap: 0,
      unknown_retry_minutes: 60
    },
    created_at: '2026-08-01T10:00:00Z',
    updated_at: '2026-08-01T10:00:00Z',
    ...patch
  }) as unknown as Integration

const makeWorkspace = (integrations: Integration[]): Workspace =>
  ({
    id: 'ws1',
    name: 'Acme',
    settings: {},
    integrations
  }) as unknown as Workspace

interface RenderOptions {
  integrations?: Integration[]
  isOwner?: boolean
  narrow?: boolean
}

const setViewportNarrow = (narrow: boolean) => {
  vi.mocked(window.matchMedia).mockImplementation(
    (query: string) =>
      ({
        matches: narrow && query.includes('max-width'),
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn()
      }) as unknown as MediaQueryList
  )
}

const renderTable = ({
  integrations = [validationIntegration()],
  isOwner = true,
  narrow = false
}: RenderOptions = {}) => {
  setViewportNarrow(narrow)
  const onSave = vi.fn()
  const onAdd = vi.fn()
  const onEdit = vi.fn()
  const utils = render(
    <I18nProvider i18n={i18n}>
      <App>
        <EmailValidationTable
          workspace={makeWorkspace(integrations)}
          isOwner={isOwner}
          timezone="Australia/Brisbane"
          onSave={onSave}
          addButton={<button type="button">Add Integration</button>}
          onAdd={onAdd}
          onEdit={onEdit}
        />
      </App>
    </I18nProvider>
  )
  return { ...utils, onSave, onAdd, onEdit }
}

beforeEach(() => {
  vi.clearAllMocks()
  setViewportNarrow(false)
  vi.mocked(workspaceService.get).mockResolvedValue({
    workspace: makeWorkspace([validationIntegration()])
  } as unknown as Awaited<ReturnType<typeof workspaceService.get>>)
  vi.mocked(workspaceService.updateIntegration).mockResolvedValue({ status: 'success' })
})

describe('EmailValidationTable — the row', () => {
  /** The text of the cell under the column with this header, in the one row of the table. */
  const cellUnder = (header: string) => {
    const table = screen.getByRole('table')
    const heads = within(table).getAllByRole('columnheader')
    const index = heads.findIndex((head) => head.textContent === header)
    expect(index).toBeGreaterThanOrEqual(0)
    return within(table).getAllByRole('row')[1].querySelectorAll('td')[index].textContent
  }
  const cardFact = (card: HTMLElement, label: string) =>
    within(card).getByText(label).nextElementSibling?.textContent

  const withSettings = (patch: Record<string, unknown>) => {
    const settings = validationIntegration().email_validation_settings!
    return [validationIntegration({ email_validation_settings: { ...settings, ...patch } })]
  }

  it('shows the name over the endpoint host, with the checks a minute and the cap', async () => {
    renderTable()

    expect(await screen.findByText('Probe')).toBeInTheDocument()
    expect(screen.getByText('validator-api.example.com')).toBeInTheDocument()
    expect(cellUnder('Checks / min')).toBe('2')
    expect(screen.queryByText('Pace / min')).not.toBeInTheDocument()
    expect(screen.queryByText('6')).not.toBeInTheDocument()
    expect(screen.getByText('No daily cap')).toBeInTheDocument()
    expect(screen.getByText('Configured')).toBeInTheDocument()
    expect(screen.getByText('Not tested yet')).toBeInTheDocument()
  })

  it('reads a number that is missing, 0 or out of range as the default, 4, whatever the old pace is', async () => {
    for (const lane of [undefined, 0, 60]) {
      const { unmount } = renderTable({ integrations: withSettings({ mail_lane_per_minute: lane, pace_per_minute: 6 }) })
      await screen.findByText('Probe')
      expect(cellUnder('Checks / min')).toBe('4')
      unmount()
    }
  })

  it('shows the daily cap when there is one, and Not configured without a token', async () => {
    const settings = validationIntegration().email_validation_settings!
    renderTable({
      integrations: [
        validationIntegration({
          email_validation_settings: { ...settings, daily_cap: 5000, access_client_id: undefined }
        })
      ]
    })

    await screen.findByText('Probe')
    expect(screen.getByText('5,000')).toBeInTheDocument()
    expect(screen.getByText('Not configured')).toBeInTheDocument()
  })

  it('is a card on a phone, with the same words', async () => {
    renderTable({ narrow: true })

    const card = await screen.findByTestId('email-validation-card')
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(within(card).getByText('Probe')).toBeInTheDocument()
    expect(within(card).getByText('validator-api.example.com')).toBeInTheDocument()
    expect(within(card).getByText('No daily cap')).toBeInTheDocument()
  })

  it('says the checks a minute on the card, 4 for none or a wrong one, and never the old pace', async () => {
    const { unmount } = renderTable({ narrow: true })
    const card = await screen.findByTestId('email-validation-card')
    expect(cardFact(card, 'Checks / min')).toBe('2')
    expect(within(card).queryByText('Pace / min')).not.toBeInTheDocument()
    expect(within(card).queryByText('6')).not.toBeInTheDocument()
    unmount()

    for (const lane of [undefined, 60]) {
      const view = renderTable({ narrow: true, integrations: withSettings({ mail_lane_per_minute: lane, pace_per_minute: 6 }) })
      expect(cardFact(await screen.findByTestId('email-validation-card'), 'Checks / min')).toBe('4')
      view.unmount()
    }
  })
})

describe('EmailValidationTable — none yet', () => {
  it('says there is no validation integration yet, and offers Reacher', async () => {
    const user = userEvent.setup()
    const { onAdd } = renderTable({ integrations: [] })

    const empty = await screen.findByTestId('email-validation-empty')
    expect(within(empty).getByText('No validation integration yet')).toBeInTheDocument()
    expect(
      within(empty).getByText(/ask the mail server whether a mailbox exists/)
    ).toBeInTheDocument()
    await user.click(within(empty).getByRole('button', { name: 'Add Reacher' }))
    expect(onAdd).toHaveBeenCalledTimes(1)
  })
})

describe('EmailValidationTable — the switch', () => {
  const switchOf = () => screen.getByRole('switch', { name: 'Switch Probe' })

  it('asks before switching off, with what a probe off means', async () => {
    const user = userEvent.setup()
    renderTable()

    await user.click(switchOf())
    expect(await screen.findAllByText('Switch off Probe?')).not.toHaveLength(0)
    expect(screen.getByText(/Verified uploads wait and nothing is inserted unchecked/)).toBeInTheDocument()
    expect(workspaceService.updateIntegration).not.toHaveBeenCalled()
  })

  it('switches off through the form’s own update, sending no secret', async () => {
    const user = userEvent.setup()
    const { onSave } = renderTable()

    await user.click(switchOf())
    await user.click(await screen.findByRole('button', { name: 'Switch off' }))

    await waitFor(() => expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1))
    const request = vi.mocked(workspaceService.updateIntegration).mock.calls[0][0]
    expect(request).toMatchObject({
      workspace_id: 'ws1',
      integration_id: 'int_ev_1',
      name: 'Probe'
    })
    expect(request.email_validation_settings).toMatchObject({ enabled: false, pace_per_minute: 6 })
    // The stored secret never reaches the browser; the update never carries one.
    expect(request.email_validation_settings).not.toHaveProperty('access_client_secret')
    await waitFor(() => expect(workspaceService.get).toHaveBeenCalledWith('ws1'))
    await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
  })

  it('switches a probe back on the same way', async () => {
    const user = userEvent.setup()
    const settings = validationIntegration().email_validation_settings!
    renderTable({
      integrations: [validationIntegration({ email_validation_settings: { ...settings, enabled: false } })]
    })

    await user.click(switchOf())
    expect(await screen.findAllByText('Switch on Probe?')).not.toHaveLength(0)
    await user.click(await screen.findByRole('button', { name: 'Switch on' }))

    await waitFor(() =>
      expect(vi.mocked(workspaceService.updateIntegration).mock.calls[0][0].email_validation_settings)
        .toMatchObject({ enabled: true })
    )
  })

  it('leaves the switch as it was when the update fails', async () => {
    const user = userEvent.setup()
    vi.mocked(workspaceService.updateIntegration).mockRejectedValue(new Error('forbidden'))
    const { onSave } = renderTable()

    await user.click(switchOf())
    await user.click(await screen.findByRole('button', { name: 'Switch off' }))

    await waitFor(() => expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1))
    expect(await screen.findByText('forbidden')).toBeInTheDocument()
    expect(onSave).not.toHaveBeenCalled()
    expect(switchOf()).toBeChecked()
  })

  it('does nothing for a member', async () => {
    renderTable({ isOwner: false })

    expect(switchOf()).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Test connection for Probe' })).toBeDisabled()
  })
})

describe('EmailValidationTable — the last test', () => {
  const testButton = () => screen.getByRole('button', { name: 'Test connection for Probe' })

  it('asks the stored endpoint and token, and says OK with the duration', async () => {
    const user = userEvent.setup()
    vi.mocked(testEmailValidationConnection).mockResolvedValue({
      reachable: true,
      status: 'safe',
      duration_ms: 142,
      test_address: 'qa@notifuse.com'
    })
    renderTable()

    await user.click(testButton())
    expect(vi.mocked(testEmailValidationConnection)).toHaveBeenCalledWith({
      workspace_id: 'ws1',
      integration_id: 'int_ev_1'
    })
    expect(await screen.findByText('OK · 142 ms')).toBeInTheDocument()
    // Kept until the next test.
    expect(screen.queryByText('Not tested yet')).not.toBeInTheDocument()
  })

  it('says Access token rejected in red when the token was refused', async () => {
    const user = userEvent.setup()
    vi.mocked(testEmailValidationConnection).mockResolvedValue({
      reachable: false,
      error_code: 'access_rejected',
      error: 'Access token rejected',
      duration_ms: 51,
      test_address: 'qa@notifuse.com'
    })
    renderTable()

    await user.click(testButton())
    const verdict = await screen.findByText('Access token rejected · 51 ms')
    expect(verdict).toHaveClass('text-[#cf1322]')
  })

  it('says Unreachable in amber when the endpoint did not answer', async () => {
    const user = userEvent.setup()
    vi.mocked(testEmailValidationConnection).mockResolvedValue({
      reachable: false,
      error_code: 'unreachable',
      error: 'Unreachable',
      duration_ms: 10021,
      test_address: 'qa@notifuse.com'
    })
    renderTable()

    await user.click(testButton())
    const verdict = await screen.findByText('Unreachable · 10,021 ms')
    expect(verdict).toHaveClass('text-[#ad4e00]')
  })

  it('says Testing while the probe runs', async () => {
    let answer: (value: unknown) => void = () => {}
    vi.mocked(testEmailValidationConnection).mockReturnValue(
      new Promise((resolve) => {
        answer = resolve
      }) as never
    )
    const user = userEvent.setup()
    renderTable()

    await user.click(testButton())
    expect(await screen.findByText('Testing...')).toBeInTheDocument()
    answer({ reachable: true, status: 'safe', duration_ms: 90, test_address: 'qa@notifuse.com' })
    expect(await screen.findByText('OK · 90 ms')).toBeInTheDocument()
  })
})

describe('EmailValidationTable: when the last test ran, and who may add', () => {
  it("shows the time of the last test on the workspace's clock", async () => {
    vi.mocked(testEmailValidationConnection).mockResolvedValue({ reachable: true, duration_ms: 142 } as never)
    const user = userEvent.setup()
    renderTable()
    const before = new Date()
    await user.click(screen.getByRole('button', { name: /Test connection for/ }))
    const cell = (await screen.findByText('OK · 142 ms')).closest('td') as HTMLElement
    const hours = [before, new Date()].map((at) =>
      at.toLocaleTimeString('en-GB', { timeZone: 'Australia/Brisbane', hour: '2-digit', minute: '2-digit' })
    )
    expect(hours.some((hour) => cell.textContent?.includes(hour))).toBe(true)
  })

  it('offers a member no Add Reacher', () => {
    renderTable({ integrations: [], isOwner: false })
    expect(screen.getByText('No validation integration yet')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Add Reacher' })).not.toBeInTheDocument()
  })
})

describe('EmailValidationTable: the switch writes on what the server holds now', () => {
  const switchOff = async () => {
    const user = userEvent.setup()
    await user.click(screen.getByTestId('validation-switch'))
    await user.click(await screen.findByRole('button', { name: 'Switch off' }))
  }

  it('keeps a pace another owner changed since the page was read', async () => {
    const stored = validationIntegration()
    stored.email_validation_settings = { ...stored.email_validation_settings!, pace_per_minute: 9 }
    vi.mocked(workspaceService.get).mockResolvedValue({ workspace: makeWorkspace([stored]) } as never)
    renderTable()
    await switchOff()
    await waitFor(() => expect(workspaceService.updateIntegration).toHaveBeenCalledTimes(1))
    expect(
      vi.mocked(workspaceService.updateIntegration).mock.calls[0][0].email_validation_settings
    ).toMatchObject({ pace_per_minute: 9, enabled: false })
  })

  it('does not call the switch failed when only the refresh after it failed', async () => {
    vi.mocked(workspaceService.get)
      .mockResolvedValueOnce({ workspace: makeWorkspace([validationIntegration()]) } as never)
      .mockRejectedValueOnce(new Error('offline'))
    renderTable()
    await switchOff()
    expect(await screen.findByText(/The switch is saved, but the page could not be refreshed/)).toBeInTheDocument()
    expect(screen.queryByText('offline')).not.toBeInTheDocument()
  })
})
