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
let viewportWidth = 1920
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

const lists = [
  { id: 'list-1', name: 'Kanga newsletter' },
  { id: 'list-2', name: 'VIP offers' }
]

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
        onStats={noop}
        {...props}
      />
    </I18nProvider>
  )

describe('AutomationsTable', () => {
  beforeEach(() => {
    getNodeStats.mockClear()
    setViewportWidth(1920)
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

  it('shows the sender pool of an email step in the sender column, in place of its sender', () => {
    renderTable({
      automations: [
        makeAutomation({
          nodes: [
            {
              id: 'node-2',
              automation_id: 'auto-1',
              type: 'email',
              config: {
                template_id: 'tpl-1',
                sender_id: 'sender-1',
                sender_pool: {
                  mode: 'sticky',
                  senders: [
                    { sender_id: 'sender-1', weight: 60 },
                    { sender_id: 'sender-2', weight: 40 }
                  ]
                }
              },
              position: { x: 0, y: 100 },
              created_at: '2026-01-01T00:00:00Z'
            }
          ]
        })
      ]
    })

    expect(screen.getByText('Pool: 2 senders (sticky)')).toBeInTheDocument()
    expect(screen.queryByText('Kanga News <news@kanga.example>')).not.toBeInTheDocument()
  })

  // One row used to carry a blue trigger tag, a cyan filter tag, a neutral category and
  // geekblue tags: four near-identical blues, one of them meaning "Code" on the Templates
  // page. The trigger is the one coloured chip; the rest are plain.
  it('colours only the trigger, and shows the category and tags as plain tags', () => {
    renderTable({
      automations: [
        makeAutomation({
          trigger: { event_kind: 'list.subscribed', list_id: 'list-2' } as Automation['trigger']
        })
      ]
    })

    expect(screen.getByText('list.subscribed').closest('.ant-tag')).toHaveClass('ant-tag-blue')
    expect(screen.getByText('VIP offers').closest('.ant-tag')).not.toHaveClass('ant-tag-cyan')
    expect(screen.getByTestId('classification-category')).toHaveTextContent('Cross-sell')
    const tags = screen.getAllByTestId('classification-tag')
    expect(tags.map((tag) => tag.textContent)).toEqual(['bitstarz', 'on-hold'])
    for (const tag of tags) expect(tag).not.toHaveClass('ant-tag-geekblue')
  })

  // Counts are grouped and set in digits of equal width, so a column of them lines up and
  // 12345 reads as 12,345 here as on every other table
  it('groups the thousands of a count and sets it in tabular digits', () => {
    renderTable({
      automations: [
        makeAutomation({
          stats: { enrolled: 12345, completed: 9000, exited: 1, failed: 2 } as Automation['stats']
        })
      ]
    })

    const enrolled = screen.getByText((12345).toLocaleString())
    expect(enrolled).toHaveClass('tabular-nums')
    expect(screen.queryByText('12345')).not.toBeInTheDocument()
  })

  // The icon-only buttons had a hover tooltip and no name: a screen reader heard "button"
  it('names the icon-only Edit, Pause and Delete buttons', () => {
    renderTable({
      automations: [
        makeAutomation({ id: 'auto-draft', status: 'draft' }),
        makeAutomation({ id: 'auto-live', name: 'Live flow', status: 'live' })
      ]
    })

    expect(screen.getByRole('button', { name: 'Edit automation' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Delete automation' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Pause automation' })).toBeInTheDocument()
  })

  it('makes the Failed journeys hint reachable from the keyboard', () => {
    renderTable()

    for (const label of screen.getAllByText('Failed journeys')) {
      expect(label).toHaveAttribute('tabindex', '0')
    }
  })

  it('opens a flow’s stats from a row action, whatever its status and without write permission', async () => {
    const onStats = vi.fn()
    renderTable({
      onStats,
      automations: [makeAutomation({ status: 'live' })],
      permissions: { automations: { read: true, write: false } } as never
    })

    const button = screen.getByTestId('automation-stats-button')
    expect(button).toBeEnabled()
    await userEvent.click(button)

    expect(onStats).toHaveBeenCalledTimes(1)
    expect(onStats).toHaveBeenCalledWith(expect.objectContaining({ id: 'auto-1' }))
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
    expect(at('Failed journeys')).toBeGreaterThan(-1)
    expect(at('Failed journeys')).toBeLessThan(at('Exited'))
  })

  it('labels the journey-failure column "Failed journeys" and explains it in a tooltip', async () => {
    // The stats drawer's "Failed" counts failed message sends — a different number
    // that must not be mistaken for this one.
    renderTable()

    // antd renders the scrolling table's header cells twice; either is the label.
    expect(screen.getAllByText('Failed journeys').length).toBeGreaterThan(0)
    await userEvent.hover(screen.getAllByText('Failed journeys')[0])
    expect(
      await screen.findByText('Contacts whose journey through this flow failed')
    ).toBeInTheDocument()
  })

  it('keeps name, status and actions on a phone width and drops the secondary columns', () => {
    setViewportWidth(390)
    renderTable()

    const headers = screen.getAllByRole('columnheader').map((header) => header.textContent)
    for (const kept of ['Name', 'Status', 'Actions']) expect(headers).toContain(kept)
    for (const dropped of ['Trigger', 'List', 'Sender', 'Enrolled', 'Active', 'Completed', 'Failed journeys', 'Exited', 'Updated'])
      expect(headers).not.toContain(dropped)
  })

  describe('trigger list vs the List column', () => {
    const listTrigger = (listId: string) =>
      ({ event_kind: 'list.subscribed', list_id: listId }) as unknown as Automation['trigger']

    it("shows the automation's own list once, in the List column", () => {
      renderTable({ automations: [makeAutomation({ trigger: listTrigger('list-1') })] })
      expect(screen.getAllByText('Kanga newsletter')).toHaveLength(1)
    })

    it('shows a trigger list that is not the automation list in the trigger cell', () => {
      renderTable({ automations: [makeAutomation({ trigger: listTrigger('list-2') })] })
      expect(screen.getByText('VIP offers')).toBeInTheDocument()
      expect(screen.getByText('Kanga newsletter')).toBeInTheDocument()
    })

    it('shows the trigger list when the automation has no list of its own', () => {
      renderTable({ automations: [makeAutomation({ list_id: '', trigger: listTrigger('list-1') })] })
      expect(screen.getAllByText('Kanga newsletter').length).toBeGreaterThan(0)
    })

    it('never loses the list at a width where the trigger column shows', () => {
      for (const width of [768, 992, 1440]) {
        setViewportWidth(width)
        const { unmount } = renderTable({ automations: [makeAutomation({ trigger: listTrigger('list-1') })] })
        const headers = screen.getAllByRole('columnheader').map((header) => header.textContent)
        expect(headers.includes('Trigger')).toBe(headers.includes('List'))
        expect(screen.getAllByText('Kanga newsletter')).toHaveLength(1)
        unmount()
      }
    })
  })

  it('shows the stats in steps as the screen widens', () => {
    const visible = (width: number) => {
      setViewportWidth(width)
      const { unmount } = renderTable()
      const headers = screen.getAllByRole('columnheader').map((header) => header.textContent)
      unmount()
      return headers
    }
    expect(visible(576)).toContain('Enrolled')
    expect(visible(576)).not.toContain('Trigger')
    expect(visible(992)).toContain('Active')
    expect(visible(1440)).not.toContain('Completed')
    expect(visible(1600)).toContain('Completed')
    expect(visible(1600)).toContain('Updated')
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
