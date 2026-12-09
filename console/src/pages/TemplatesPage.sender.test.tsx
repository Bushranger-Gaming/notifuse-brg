import '../__tests__/resizeObserverMock'
import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ConfigProvider } from 'antd'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { TemplateSender } from './TemplatesPage'
import type { Template, Workspace } from '../services/api/types'

const integration = (
  id: string,
  kind: string,
  senders: { id: string; name: string; email: string }[]
) => ({
  id,
  name: id,
  type: 'email',
  email_provider: { kind, senders }
})

// The marketing integration, a second SMTP integration with a sender of its own, a
// transactional integration and a mailjet one, which cannot serve marketing sends
const workspace = {
  id: 'ws-1',
  settings: {
    marketing_email_provider_id: 'int-marketing',
    transactional_email_provider_id: 'int-transactional'
  },
  integrations: [
    integration('int-marketing', 'smtp', [
      { id: 'sender-news', name: 'News', email: 'news@example.com' }
    ]),
    integration('int-offers', 'smtp', [
      { id: 'sender-offers', name: 'Offers', email: 'offers@example.com' }
    ]),
    integration('int-transactional', 'smtp', [
      { id: 'sender-receipts', name: 'Receipts', email: 'receipts@example.com' }
    ]),
    integration('int-mailjet', 'mailjet', [
      { id: 'sender-mailjet', name: 'Mailjet', email: 'mailjet@example.com' }
    ])
  ]
} as unknown as Workspace

const template = (category: string, senderId?: string): Template =>
  ({ id: 'tmpl-1', name: 'Template', category, channel: 'email', email: { sender_id: senderId } }) as Template

const renderSender = (t: Template) =>
  render(
    <ConfigProvider>
      <I18nProvider i18n={i18n}>
        <TemplateSender template={t} workspace={workspace} />
      </I18nProvider>
    </ConfigProvider>
  )

describe('template sender column', () => {
  it('shows a marketing template sender of the marketing integration as Name <email>', () => {
    const { container } = renderSender(template('marketing', 'sender-news'))

    expect(container).toHaveTextContent('News <news@example.com>')
  })

  it('shows a marketing template sender that another integration owns as Name <email>', () => {
    // the send is routed through that integration, so the column finds the sender there
    const { container } = renderSender(template('marketing', 'sender-offers'))

    expect(container).toHaveTextContent('Offers <offers@example.com>')
    expect(container).not.toHaveTextContent('undefined')
  })

  it('shows a transactional template sender of the transactional integration', () => {
    const { container } = renderSender(template('transactional', 'sender-receipts'))

    expect(container).toHaveTextContent('Receipts <receipts@example.com>')
  })

  it('does not look a transactional template sender up in a marketing integration', () => {
    renderSender(template('transactional', 'sender-offers'))

    expect(screen.getByText('default')).toBeInTheDocument()
    expect(screen.queryByText(/offers@example.com/)).not.toBeInTheDocument()
  })

  // The "default" tag used to stand in for an id nothing resolves, hiding a stale reference
  it('shows the id with an Unknown sender tag, never "undefined", for a sender no integration has', async () => {
    const { container } = renderSender(template('marketing', 'sender-gone'))

    expect(container).toHaveTextContent('sender-gone')
    expect(screen.getByText('Unknown sender')).toBeInTheDocument()
    expect(screen.getByText('Unknown sender').closest('.ant-tag')).toHaveClass('ant-tag-orange')
    expect(screen.queryByText('default')).not.toBeInTheDocument()
    expect(container).not.toHaveTextContent('undefined')

    // The tag explains itself, and can be reached from the keyboard
    expect(screen.getByText('Unknown sender').closest('.ant-tag')).toHaveAttribute('tabindex', '0')
    await userEvent.hover(screen.getByText('Unknown sender'))
    expect(
      await screen.findByText("This sender no longer exists; sends fall back to the integration's default sender")
    ).toBeInTheDocument()
  })

  it('does the same for a transactional template whose sender id nothing has', () => {
    renderSender(template('transactional', 'sender-gone'))

    expect(screen.getByText('Unknown sender')).toBeInTheDocument()
    expect(screen.getByText('sender-gone')).toBeInTheDocument()
  })

  it('shows the default tag for a sender only an integration that cannot send marketing has', () => {
    renderSender(template('marketing', 'sender-mailjet'))

    expect(screen.getByText('default')).toBeInTheDocument()
    expect(screen.queryByText(/mailjet@example.com/)).not.toBeInTheDocument()
  })

  it('shows the default tag for a template without a sender', () => {
    renderSender(template('marketing'))

    expect(screen.getByText('default')).toBeInTheDocument()
  })
})
