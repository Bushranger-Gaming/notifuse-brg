import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { App, ConfigProvider } from 'antd'
import TemplatePreviewDrawer from './TemplatePreviewDrawer'
import type { Template, Workspace } from '../../services/api/types'
import type { MessageHistory } from '../../services/api/messages_history'

vi.mock('../../services/api/template', () => ({
  templatesApi: {
    // The compile call is irrelevant here: the Template Data and Metadata tabs are built
    // from props, and the tab bar renders whether or not a preview compiled.
    compile: vi.fn().mockRejectedValue(new Error('no preview in tests'))
  }
}))

const template = {
  id: 'tpl-1',
  name: 'Order Confirmation',
  version: 1,
  category: 'transactional',
  email: {}
} as unknown as Template

const workspace = {
  id: 'ws-1',
  name: 'Test Workspace',
  settings: { timezone: 'UTC' },
  integrations: []
} as unknown as Workspace

const message = (metadata?: Record<string, unknown>): MessageHistory =>
  ({
    id: 'msg-1',
    contact_email: 'bob@example.com',
    template_id: 'tpl-1',
    template_version: 1,
    channel: 'email',
    message_data: { data: {}, ...(metadata === undefined ? {} : { metadata }) },
    sent_at: '2026-08-01T10:00:00Z',
    created_at: '2026-08-01T10:00:00Z',
    updated_at: '2026-08-01T10:00:00Z'
  }) as MessageHistory

const openDrawer = async (
  messageHistory?: MessageHistory,
  record: Template = template,
  previewWorkspace: Workspace = workspace
) => {
  render(
    <ConfigProvider>
      <App>
        <TemplatePreviewDrawer
          record={record}
          workspace={previewWorkspace}
          messageHistory={messageHistory}
        >
          <button>open</button>
        </TemplatePreviewDrawer>
      </App>
    </ConfigProvider>
  )

  fireEvent.click(screen.getByText('open'))
  await waitFor(() => expect(screen.getByText('Template Data')).toBeInTheDocument())
}

describe('TemplatePreviewDrawer metadata tab', () => {
  it('adds a Metadata tab when the message carries metadata', async () => {
    await openDrawer(message({ order_id: '9912' }))

    expect(screen.getByText('Metadata')).toBeInTheDocument()
  })

  it('omits the tab when metadata is an empty object', async () => {
    await openDrawer(message({}))

    expect(screen.queryByText('Metadata')).not.toBeInTheDocument()
  })

  it('omits the tab when the message has no metadata', async () => {
    // The broadcast and automation shape.
    await openDrawer(message())

    expect(screen.queryByText('Metadata')).not.toBeInTheDocument()
  })

  it('omits the tab when previewing a template with no message at all', async () => {
    // The drawer is also opened straight from the templates list, with no send behind it.
    await openDrawer()

    expect(screen.queryByText('Metadata')).not.toBeInTheDocument()
  })
})

describe('TemplatePreviewDrawer marketing sender', () => {
  it('shows a template sender owned by a second marketing-usable integration', async () => {
    const marketingTemplate = {
      ...template,
      category: 'marketing',
      email: { sender_id: 'sender-second' }
    } as unknown as Template
    const marketingWorkspace = {
      ...workspace,
      settings: { ...workspace.settings, marketing_email_provider_id: 'int-marketing' },
      integrations: [
        {
          id: 'int-marketing',
          name: 'Marketing',
          type: 'email',
          email_provider: {
            kind: 'smtp',
            rate_limit_per_minute: 60,
            senders: [
              {
                id: 'sender-default',
                name: 'Default',
                email: 'default@example.com',
                is_default: true
              }
            ]
          }
        },
        {
          id: 'int-second',
          name: 'Second',
          type: 'email',
          email_provider: {
            kind: 'smtp',
            rate_limit_per_minute: 15,
            senders: [
              {
                id: 'sender-second',
                name: 'Second',
                email: 'second@example.com',
                is_default: true
              }
            ]
          }
        }
      ]
    } as unknown as Workspace

    await openDrawer(undefined, marketingTemplate, marketingWorkspace)

    expect(screen.getByText('second@example.com', { exact: false })).toBeInTheDocument()
    expect(screen.queryByText('default@example.com', { exact: false })).not.toBeInTheDocument()
  })
})
