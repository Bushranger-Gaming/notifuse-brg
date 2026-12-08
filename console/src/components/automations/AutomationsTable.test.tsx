import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'

// jsdom lacks these browser APIs that antd touches.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
vi.stubGlobal('ResizeObserver', ResizeObserverStub)
// Ant Design's responsive columns ask matchMedia for "(min-width: Npx)"-style queries; the stub answers
// them for a settable viewport width (desktop by default), so a test can also render a phone width.
let viewportWidth = 1440
const setViewportWidth = (width: number) => {
  viewportWidth = width
}
vi.stubGlobal('matchMedia', (query: string) => ({
  matches: (() => {
    const min = /min-width:\s*(\d+)px/.exec(query)
    const max = /max-width:\s*(\d+(?:\.\d+)?)px/.exec(query)
    return (!min || viewportWidth >= Number(min[1])) && (!max || viewportWidth <= Number(max[1]))
  })(),
  addListener() {},
  removeListener() {},
  addEventListener() {},
  removeEventListener() {}
}))

// The flow viewer has its own tests; here only the fact that expanding a row
// mounts it matters, so it is stubbed with a marker.
vi.mock('./AutomationFlowViewer', () => ({
  AutomationFlowViewer: () => <div data-testid="flow-viewer-stub" />
}))

const getNodeStats = vi.fn().mockResolvedValue({ node_stats: {} })
vi.mock('../../services/api/automation', () => ({
  automationApi: { getNodeStats: (...args: unknown[]) => getNodeStats(...args) }
}))

import { AutomationsTable } from './AutomationsTable'
import type {
  Automation,
  AutomationStatus
} from '../../services/api/automation'
import type { Template } from '../../services/api/types'

const makeAutomation = (overrides: Partial<Automation> = {}): Automation => ({
  id: 'auto-1',
  workspace_id: 'ws-1',
  name: 'Cross-sell BitStarz (draft)',
  status: 'draft' as AutomationStatus,
  list_id: 'list-1',
  category: 'Cross-sell',
  tags: ['bitstarz', 'on-hold'],
  root_node_id: 'node-1',
  nodes: [
    {
      id: 'node-1',
      automation_id: 'auto-1',
      type: 'trigger',
      config: {},
      position: { x: 0, y: 0 },
      created_at: '2026-01-01T00:00:00Z'
    },
    {
      id: 'node-2',
      automation_id: 'auto-1',
      type: 'email',
      config: { template_id: 'tpl-1', sender_id: 'sender-1' },
      position: { x: 0, y: 100 },
      created_at: '2026-01-01T00:00:00Z'
    }
  ],
  stats: { enrolled: 12, completed: 8, exited: 3, failed: 1 },
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-02T00:00:00Z',
  ...overrides
})

const templates: Template[] = [
  {
    id: 'tpl-1',
    name: 'Cross-sell email',
    version: 1,
    channel: 'email',
    category: 'marketing',
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z'
  }
]

const senders = [
  { id: 'sender-1', email: 'news@kanga.example', name: 'Kanga News', is_default: false }
]

const lists = [{ id: 'list-1', name: 'Kanga newsletter' }]

const noop = () => {}

const renderTable = (props: Partial<Parameters<typeof AutomationsTable>[0]> = {}) =>
  render(
    <I18nProvider i18n={i18n}>
      <AutomationsTable
        automations={[makeAutomation()]}
        lists={lists as never}
        segments={[]}
        templates={templates}
        senders={senders}
        permissions={{ automations: { read: true, write: true } } as never}
        workspaceId="ws-1"
        onActivate={noop}
        onPause={noop}
        onDelete={noop}
        onEdit={noop}
        {...props}
      />
    </I18nProvider>
  )

describe('AutomationsTable', () => {
  beforeEach(() => {
    getNodeStats.mockClear()
    setViewportWidth(1440)
  })

  it('renders the classification, stats and sender columns from the automation data', () => {
    renderTable()

    expect(screen.getByText('Cross-sell BitStarz (draft)')).toBeInTheDocument()
    expect(screen.getByText('Cross-sell')).toBeInTheDocument()
    expect(screen.getByText('bitstarz')).toBeInTheDocument()
    expect(screen.getByText('on-hold')).toBeInTheDocument()
    expect(screen.getByText('12')).toBeInTheDocument()
    expect(screen.getByText('Kanga News <news@kanga.example>')).toBeInTheDocument()
  })

  it('shows an Active column derived from the lifecycle counts, after Enrolled', () => {
    // active, completed, exited and failed are the complete set of journey statuses
    // (ContactAutomationStatus), and enrolled counts every journey ever started, so
    // the journeys still running are exactly the remainder.
    renderTable({
      automations: [makeAutomation({ stats: { enrolled: 12, completed: 5, exited: 2, failed: 1 } })]
    })

    expect(screen.getByText('4')).toBeInTheDocument()

    // The plan's column order: Active sits with the stats, and Exited stays after
    // Failed.
    const headers = screen.getAllByRole('columnheader').map((header) => header.textContent)
    const at = (title: string) => headers.indexOf(title)
    expect(at('Enrolled')).toBeGreaterThan(-1)
    expect(at('Active')).toBeGreaterThan(at('Enrolled'))
    expect(at('Active')).toBeLessThan(at('Completed'))
    expect(at('Failed')).toBeLessThan(at('Exited'))
  })

  it('keeps name, status, enrolled and actions on a phone width and drops the secondary columns', () => {
    setViewportWidth(390)
    renderTable()

    const headers = screen.getAllByRole('columnheader').map((header) => header.textContent)
    for (const kept of ['Name', 'Status', 'Enrolled', 'Actions']) expect(headers).toContain(kept)
    for (const dropped of ['Trigger', 'List', 'Sender', 'Completed', 'Failed', 'Exited', 'Updated'])
      expect(headers).not.toContain(dropped)
  })

  it('omits the sender column when no automation resolves a sender', () => {
    renderTable({
      automations: [makeAutomation({ nodes: [] })]
    })

    expect(screen.queryByText('Sender')).not.toBeInTheDocument()
  })

  it('disables the actions for a user without write permission', () => {
    renderTable({
      permissions: { automations: { read: true, write: false } } as never
    })

    const activate = screen.getByRole('button', { name: /activate/i })
    expect(activate).toBeDisabled()
    // Edit and delete render as icon-only buttons on a draft row.
    const buttons = screen.getAllByRole('button')
    const disabledIconButtons = buttons.filter((b) => b.hasAttribute('disabled'))
    expect(disabledIconButtons.length).toBeGreaterThanOrEqual(3)
  })

  it('expands a row into the flow viewer, fetching its node stats', async () => {
    renderTable()

    // antd renders one expand button per row.
    const expand = screen.getAllByRole('button', { name: /expand row/i })[0]
    await userEvent.click(expand)

    await waitFor(() => expect(getNodeStats).toHaveBeenCalledWith({
      workspace_id: 'ws-1',
      automation_id: 'auto-1'
    }))
    expect(await screen.findByTestId('flow-viewer-stub')).toBeInTheDocument()
  })

  it('shows its empty state when no automations match', () => {
    renderTable({ automations: [] })

    expect(screen.getByText('No automations found')).toBeInTheDocument()
  })
})
