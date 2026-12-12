import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, cleanup } from '@testing-library/react'
import { ConfigProvider } from 'antd'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { browserIsIn } from '../../__tests__/browserTimezone'
import type { Workspace } from '../../services/api/types'

// The New Contacts card filters created_at on the dashboard's range. The server compares
// inDateRange filter values verbatim, so the range must arrive as full instants in the
// dashboard's zone: the "browser" here is in Malta while the dashboard reads Brisbane, and
// on the old bare-date filter the boundary would have been cut at the server's midnight.
browserIsIn('Europe/Malta')

const state = vi.hoisted(() => ({
  queries: [] as Array<Record<string, unknown>>
}))

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => vi.fn()
}))

// The dashboard body fetches two counts here; the four tables below run their own queries
// that have nothing to do with this boundary.
vi.mock('../../services/api/analytics', () => ({
  analyticsService: {
    query: vi.fn(async (query: Record<string, unknown>) => {
      state.queries.push(query)
      return { data: [{ count: 7 }] }
    })
  }
}))

vi.mock('./EmailMetricsChart', () => ({ EmailMetricsChart: () => <div /> }))
vi.mock('./LiveFlowsTable', () => ({ LiveFlowsTable: () => <div /> }))
vi.mock('./NewContactsTable', () => ({ NewContactsTable: () => <div /> }))
vi.mock('./FailedMessagesTable', () => ({ FailedMessagesTable: () => <div /> }))

// 20:00 UTC on 11 December 2026: the 11th in Malta, the 12th in Brisbane
const TIME_RANGE: [string, string] = ['2026-11-29', '2026-12-12']

const workspace = {
  id: 'ws-1',
  name: 'Test',
  settings: { timezone: 'Australia/Brisbane' }
} as unknown as Workspace

async function renderDashboard(timezone?: string) {
  const { AnalyticsDashboard } = await import('./AnalyticsDashboard')
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={queryClient}>
      <ConfigProvider>
        <AnalyticsDashboard workspace={workspace} timeRange={TIME_RANGE} timezone={timezone} />
      </ConfigProvider>
    </QueryClientProvider>
  )
}

describe('AnalyticsDashboard new-contacts range', () => {
  beforeEach(() => {
    vi.resetModules()
    state.queries = []
  })

  afterEach(() => cleanup())

  it('sends the range as instants on the dashboard zone clock, not bare dates', async () => {
    await renderDashboard('Australia/Brisbane')

    const rangeQuery = state.queries.find(
      (query) =>
        query.schema === 'contacts' &&
        Array.isArray(query.filters) &&
        query.filters.some(
          (filter) => (filter as { operator?: string }).operator === 'inDateRange'
        )
    )
    expect(rangeQuery).toBeDefined()
    const filter = (rangeQuery!.filters as Array<{ member: string; values: string[] }>).find(
      (candidate) => candidate.member === 'created_at'
    )!
    // 29 Nov 00:00 and 12 Dec 23:59:59.999 on Brisbane's clock (UTC+10) — and a bare
    // '2026-11-29'/'2026-12-12' pair, which the old code sent, fails this
    expect(filter.values).toEqual([
      '2026-11-28T14:00:00.000Z',
      '2026-12-12T13:59:59.999Z'
    ])
  })

  it('keeps the bucketed chart on bare days, which the server widens in the query zone', async () => {
    await renderDashboard('Australia/Brisbane')
    // Only the two count cards carry filters at all; the assertion above pins the range
    // filter, this one pins that the bare days went nowhere near it (they would be read
    // in the database session zone, which is not the dashboard's).
    for (const query of state.queries) {
      for (const filter of (query.filters as Array<{ values: unknown[] }> | undefined) ?? []) {
        for (const value of filter.values) {
          expect(String(value)).toMatch(/T\d{2}:\d{2}:\d{2}/)
        }
      }
    }
  })
})
