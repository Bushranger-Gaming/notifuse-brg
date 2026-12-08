import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from 'antd'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'

// jsdom lacks these browser APIs that antd touches.
class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
vi.stubGlobal('ResizeObserver', ResizeObserverStub)
vi.stubGlobal('matchMedia', () => ({
  matches: false,
  addListener() {},
  removeListener() {},
  addEventListener() {},
  removeEventListener() {}
}))
// The canvas editor has its own tests; the drawer under test only hosts it.
vi.mock('./AutomationFlowEditor', () => ({
  AutomationFlowEditor: () => <div data-testid="flow-editor-stub" />
}))

const automationUpdate = vi.fn()
vi.mock('../../services/api/automation', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../../services/api/automation')>()
  return {
    ...actual,
    automationApi: { ...actual.automationApi, update: (...args: unknown[]) => automationUpdate(...args) }
  }
})

import { UpsertAutomationDrawer } from './UpsertAutomationDrawer'
import type { Automation } from '../../services/api/automation'
import type { Workspace, Template } from '../../services/api/types'

const mockMessage = { success: vi.fn(), error: vi.fn(), warning: vi.fn() }

const workspace = { id: 'ws1', integrations: [] } as unknown as Workspace
const templates: Template[] = []

// An automation the editor can load and save back as it stands.
const baseAutomation: Automation = {
  id: 'auto-1',
  workspace_id: 'ws1',
  name: 'Cross-sell cold leads',
  status: 'draft',
  list_id: '',
  category: 'Cross-sell',
  tags: ['bitstarz'],
  trigger: { event_kind: 'custom_event', custom_event_name: 'signed_up', frequency: 'every_time' },
  root_node_id: 'trigger-1',
  nodes: [
    {
      id: 'trigger-1',
      automation_id: 'auto-1',
      type: 'trigger',
      config: {},
      position: { x: 0, y: 0 },
      created_at: '2026-01-01T00:00:00Z'
    }
  ],
  created_at: '2026-01-01T00:00:00Z',
  updated_at: '2026-01-01T00:00:00Z'
}

const renderDrawer = (automation: Automation = baseAutomation) => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } }
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <I18nProvider i18n={i18n}>
        <App>
          <UpsertAutomationDrawer
            workspace={workspace}
            automation={automation}
            lists={[]}
            templates={templates}
            categories={['Cross-sell', 'Welcome']}
            open
            onOpenChange={() => undefined}
          />
        </App>
      </I18nProvider>
    </QueryClientProvider>
  )
}

describe('UpsertAutomationDrawer category and tags', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    automationUpdate.mockReset()
    automationUpdate.mockResolvedValue({ automation: baseAutomation })
    vi.spyOn(App, 'useApp').mockReturnValue({
      message: mockMessage,
      notification: {},
      modal: { confirm: vi.fn(), error: vi.fn() }
    } as unknown as ReturnType<typeof App.useApp>)
  })

  it('loads the stored category and tags', () => {
    renderDrawer()

    const categoryInput = screen.getByDisplayValue('Cross-sell')
    expect(categoryInput).toBeInTheDocument()
    expect(screen.getByText('bitstarz')).toBeInTheDocument()
  })

  it('suggests the workspace categories', async () => {
    renderDrawer()

    // The AutoComplete's own combobox opens the suggestion list.
    const categoryInput = screen.getByDisplayValue('Cross-sell')
    await userEvent.click(categoryInput)
    const options = await screen.findAllByText('Welcome')
    expect(options.length).toBeGreaterThanOrEqual(1)
  })

  it('normalises tags as they are typed', async () => {
    renderDrawer()

    // The tags Select's search input is the drawer's only free text input besides
    // name and category.
    const tagsSelect = screen.getByText('bitstarz').closest('.ant-select')
    expect(tagsSelect).not.toBeNull()
    const input = within(tagsSelect as HTMLElement).getByRole('combobox')
    await userEvent.click(input)
    await userEvent.keyboard('  On-Hold {Enter}')

    // Trimmed and lowercased, with the duplicate casing collapsed.
    expect(screen.getByText('on-hold')).toBeInTheDocument()
    expect(screen.queryByText('On-Hold')).not.toBeInTheDocument()
  })

  it('saves the category and the normalised tags with the automation', async () => {
    renderDrawer()

    const categoryInput = screen.getByDisplayValue('Cross-sell')
    await userEvent.clear(categoryInput)
    await userEvent.type(categoryInput, 'Cold campaign')

    const tagsSelect = screen.getByText('bitstarz').closest('.ant-select')
    const input = within(tagsSelect as HTMLElement).getByRole('combobox')
    await userEvent.click(input)
    await userEvent.keyboard('  VIP {Enter}')

    await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => expect(automationUpdate).toHaveBeenCalled())
    const saved = automationUpdate.mock.calls[0][0] as {
      automation: Pick<Automation, 'category' | 'tags'>
    }
    expect(saved.automation.category).toBe('Cold campaign')
    expect(saved.automation.tags).toEqual(['bitstarz', 'vip'])
  })
})
