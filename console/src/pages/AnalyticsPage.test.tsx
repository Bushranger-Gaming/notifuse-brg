import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { ConfigProvider } from 'antd'
import { browserIsIn } from '../__tests__/browserTimezone'

// The page is the dashboard: it must open on the workspace's timezone, whatever zone the
// browser is in. The "browser" here is in Malta; the workspace is in Brisbane.
browserIsIn('Europe/Malta')

const state = vi.hoisted(() => ({
  workspaces: [] as Array<{ id: string; settings: { timezone?: string } }>
}))

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ workspaceId: 'ws1' }),
  useNavigate: () => vi.fn()
}))
vi.mock('../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: state.workspaces })
}))
vi.mock('../lib/timezones', () => ({
  TIMEZONE_OPTIONS: [
    { value: 'Australia/Brisbane', label: 'Australia/Brisbane' },
    { value: 'Europe/Malta', label: 'Europe/Malta' },
    { value: 'Europe/Paris', label: 'Europe/Paris' }
  ]
}))
// The dashboard body fetches half the API; what matters here is the zone and period the page
// hands it.
vi.mock('../components/analytics/AnalyticsDashboard', () => ({
  AnalyticsDashboard: (props: { timezone?: string; timeRange: [string, string] }) => (
    <div
      data-testid="dashboard"
      data-timezone={props.timezone}
      data-range={props.timeRange.join('..')}
    />
  )
}))

// 20:00 UTC on 11 December 2026 is 21:00 on the 11th in Malta and 06:00 on the 12th in Brisbane
const NOW = new Date('2026-12-11T20:00:00Z')

const dashboard = () => screen.getByTestId('dashboard')

async function renderPage() {
  const { AnalyticsPage } = await import('./AnalyticsPage')
  return render(
    <ConfigProvider>
      <AnalyticsPage />
    </ConfigProvider>
  )
}

async function pickTimezone(name: string) {
  fireEvent.mouseDown(screen.getByRole('combobox'))
  fireEvent.click(await screen.findByText(name, { selector: '.ant-select-item-option-content' }))
}

describe('AnalyticsPage timezone', () => {
  beforeEach(() => {
    vi.resetModules()
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(NOW)
    state.workspaces = [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' } }]
    vi.mocked(window.localStorage.setItem).mockClear()
  })

  afterEach(() => {
    cleanup()
    vi.useRealTimers()
  })

  it("opens on the workspace's timezone, not the browser's", async () => {
    await renderPage()

    expect(dashboard()).toHaveAttribute('data-timezone', 'Australia/Brisbane')
    expect(document.querySelector('.ant-select-content')).toHaveTextContent('Australia/Brisbane')
    expect(screen.queryByText('Europe/Malta')).not.toBeInTheDocument()
  })

  it("counts the period's days on the workspace's clock", async () => {
    await renderPage()

    // Today is the last day, so the 14 days are exactly the 29th to the 12th on Brisbane's
    // clock — the 11th for a browser in Malta, which is not where the dashboard reads.
    expect(dashboard()).toHaveAttribute('data-range', '2026-11-29..2026-12-12')
  })

  it("falls back to the browser's timezone for a workspace with none", async () => {
    state.workspaces = [{ id: 'ws1', settings: {} }]

    await renderPage()

    expect(dashboard()).toHaveAttribute('data-timezone', 'Europe/Malta')
    expect(document.querySelector('.ant-select-content')).toHaveTextContent('Europe/Malta')
    expect(dashboard()).toHaveAttribute('data-range', '2026-11-28..2026-12-11')
  })

  it('lets the user switch zone for the session, without persisting it', async () => {
    await renderPage()

    await pickTimezone('Europe/Paris')

    expect(dashboard()).toHaveAttribute('data-timezone', 'Europe/Paris')
    expect(document.querySelector('.ant-select-content')).toHaveTextContent('Europe/Paris')
    // The pick is memory only: nothing is stored where a reload could read it
    expect(window.localStorage.setItem).not.toHaveBeenCalled()
    expect(window.sessionStorage.length).toBe(0)
    expect(window.location.search).toBe('')
    expect(window.location.hash).toBe('')
  })

  it('holds the pick while the visit lasts, and a reload returns to the workspace zone', async () => {
    const first = await renderPage()
    await pickTimezone('Europe/Paris')
    expect(dashboard()).toHaveAttribute('data-timezone', 'Europe/Paris')
    first.unmount()

    // Going to another page and coming back in the same visit keeps the pick
    await renderPage()
    expect(dashboard()).toHaveAttribute('data-timezone', 'Europe/Paris')
    cleanup()

    // A reload starts the app again: fresh modules, nothing carried over
    vi.resetModules()
    await renderPage()
    expect(dashboard()).toHaveAttribute('data-timezone', 'Australia/Brisbane')
  })
})
