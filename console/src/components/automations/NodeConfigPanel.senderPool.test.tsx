import { describe, it, expect, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import type { Node } from '@xyflow/react'
import { NodeConfigPanel } from './NodeConfigPanel'
import type { AutomationNodeData } from './utils/flowConverter'
import type { Workspace } from '../../services/api/types'

// The real email form is under test, without the template list it queries
vi.mock('../templates/TemplateSelectorInput', () => ({
  default: () => <input />
}))

const integration = (id: string, name: string, senders: { id: string; name: string; email: string }[]) => ({
  id,
  name,
  type: 'email',
  email_provider: {
    kind: 'ses',
    rate_limit_per_minute: 25,
    senders: senders.map((sender, index) => ({ ...sender, is_default: index === 0 }))
  }
})

const workspace = {
  id: 'ws-1',
  settings: { marketing_email_provider_id: 'int-marketing' },
  integrations: [
    integration('int-marketing', 'Marketing', [
      { id: 'sender-hello', name: 'Hello', email: 'hello@example.com' },
      { id: 'sender-news', name: 'News', email: 'news@example.com' }
    ]),
    integration('int-other', 'Other', [{ id: 'sender-ops', name: 'Ops', email: 'ops@example.com' }])
  ]
} as unknown as Workspace

vi.mock('./context', () => ({
  useAutomation: () => ({ workspace })
}))

const emailNode = (id: string, config: Record<string, unknown>): Node<AutomationNodeData> => ({
  id,
  type: 'email',
  position: { x: 0, y: 0 },
  data: { nodeType: 'email', config, label: 'Email' }
})

const panel = (node: Node<AutomationNodeData>, onNodeUpdate = vi.fn()) => (
  <I18nProvider i18n={i18n}>
    <NodeConfigPanel selectedNode={node} onNodeUpdate={onNodeUpdate} workspaceId="ws-1" />
  </I18nProvider>
)

const lastConfig = (onNodeUpdate: { mock: { calls: unknown[][] } }) => {
  const calls = onNodeUpdate.mock.calls
  return (calls[calls.length - 1][1] as AutomationNodeData).config
}

// The panel is one component for every node of the canvas: selecting another node shows that node's
// config in it. What the sender control remembers of one node's sender and pool must not reach the
// next node's.
describe('NodeConfigPanel sender of an email node', () => {
  const poolNode = emailNode('node-1', {
    template_id: 'tmpl-1',
    sender_pool: {
      mode: 'sticky',
      senders: [
        { sender_id: 'sender-hello', weight: 50 },
        { sender_id: 'sender-news', weight: 50 }
      ]
    }
  })
  const senderNode = emailNode('node-2', { template_id: 'tmpl-2', sender_id: 'sender-ops' })

  it('starts the pool of a node with its own sender, not with the pool of the node selected before', async () => {
    const onNodeUpdate = vi.fn()
    const { rerender } = render(panel(poolNode, onNodeUpdate))
    // The pool of the first node is on screen, and so in the control's memory
    expect(screen.getByRole('radio', { name: 'Sender pool' })).toBeChecked()

    rerender(panel(senderNode, onNodeUpdate))
    expect(screen.getByRole('radio', { name: 'One sender' })).toBeChecked()
    await userEvent.click(screen.getByRole('radio', { name: 'Sender pool' }))

    expect(lastConfig(onNodeUpdate)).toEqual({
      template_id: 'tmpl-2',
      sender_pool: {
        mode: 'sequential',
        senders: [{ sender_id: 'sender-ops', weight: 100 }]
      }
    })
  })

  it('does not give the node the sender of the node selected before when it goes back to one sender', async () => {
    const onNodeUpdate = vi.fn()
    const { rerender } = render(
      panel(emailNode('node-0', { template_id: 'tmpl-0', sender_id: 'sender-hello' }), onNodeUpdate)
    )
    await userEvent.click(screen.getByRole('radio', { name: 'Sender pool' }))

    rerender(panel(poolNode, onNodeUpdate))
    await userEvent.click(screen.getByRole('radio', { name: 'One sender' }))

    expect(lastConfig(onNodeUpdate)).toEqual({ template_id: 'tmpl-1' })
  })

  it('offers an email step the choice of providers for each sender of its pool', () => {
    render(panel(poolNode))
    expect(screen.getAllByRole('combobox', { name: /^Providers .* sends to$/ })).toHaveLength(2)
  })

  it('shows the control of the selected node', () => {
    const { rerender } = render(panel(poolNode))
    const field = () => screen.getByText('Sender').closest('.ant-form-item') as HTMLElement
    expect(within(field()).getByRole('radio', { name: 'Sender pool' })).toBeChecked()

    rerender(panel(senderNode))

    expect(within(field()).getByRole('radio', { name: 'One sender' })).toBeChecked()
  })
})
