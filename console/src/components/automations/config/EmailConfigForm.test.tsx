import { useState } from 'react'
import { describe, it, expect, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { EmailConfigForm } from './EmailConfigForm'
import type { EmailNodeConfig } from '../../../services/api/automation'
import type { Workspace } from '../../../services/api/types'

// The template selector pulls in template list queries; the sender does not depend on it.
vi.mock('../../templates/TemplateSelectorInput', () => ({
  default: () => <input />
}))

const integration = (
  id: string,
  name: string,
  senders: { id: string; name: string; email: string }[]
) => ({
  id,
  name,
  type: 'email',
  email_provider: {
    kind: 'ses',
    rate_limit_per_minute: 25,
    senders: senders.map((sender, i) => ({ ...sender, is_default: i === 0 }))
  }
})

const hello = { id: 'sender-hello', name: 'Hello', email: 'hello@example.com' }
const news = { id: 'sender-news', name: 'News', email: 'news@example.com' }
const ops = { id: 'sender-ops', name: 'Ops', email: 'ops@example.com' }

// The workspace default is the marketing provider. "Other" lists a sender the marketing provider
// does not have; "Mirror" repeats one it has, so the marketing provider must win that id.
const workspace = {
  id: 'ws1',
  settings: { marketing_email_provider_id: 'int-marketing' },
  integrations: [
    integration('int-marketing', 'Marketing', [hello, news]),
    integration('int-other', 'Other', [ops]),
    integration('int-mirror', 'Mirror', [news])
  ]
} as unknown as Workspace

const renderForm = (config: EmailNodeConfig, formWorkspace: Workspace = workspace) => {
  const onChange = vi.fn()
  render(
    <I18nProvider i18n={i18n}>
      <EmailConfigForm
        config={config}
        onChange={onChange}
        workspaceId="ws1"
        workspace={formWorkspace}
      />
    </I18nProvider>
  )
  return onChange
}

// The workspace above with its integrations, or its settings, replaced
const workspaceWith = (patch: Record<string, unknown>) =>
  ({ ...workspace, ...patch }) as unknown as Workspace

// The select of the form item labelled `label`.
const selectOf = (label: string) =>
  within(screen.getByText(label).closest('.ant-form-item') as HTMLElement).getByRole('combobox')

const optionContents = () =>
  Array.from(document.querySelectorAll<HTMLElement>('.ant-select-item-option-content'))

// Opens a select and returns its options in the order they are listed. Each test opens one
// select, so the options in the page are the ones of that select.
const openOptions = async (label: string) => {
  await userEvent.click(selectOf(label))
  await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
  return optionContents()
}

const choose = async (label: string, option: string) => {
  const options = await openOptions(label)
  await userEvent.click(options.find((o) => o.textContent === option) as HTMLElement)
}

const lastConfig = (onChange: { mock: { calls: unknown[][] } }) =>
  onChange.mock.calls[onChange.mock.calls.length - 1][0] as EmailNodeConfig

describe('EmailConfigForm sender', () => {
  it('lists the senders of every integration a marketing send can use, grouped by integration', async () => {
    renderForm({ template_id: 'tmpl1' })

    const options = await openOptions('Sender')

    expect(options.map((option) => option.textContent)).toEqual([
      'Template sender',
      'Hello <hello@example.com>',
      'News <news@example.com>',
      'Ops <ops@example.com>'
    ])
    // Each group names the integration its senders send through. Mirror is omitted:
    // its only sender id already belongs to the marketing integration, which wins.
    const groups = Array.from(document.querySelectorAll<HTMLElement>('.ant-select-item-group'))
    expect(groups.map((group) => group.textContent)).toEqual(['Marketing', 'Other'])
  })

  it('lists the senders of the integration chosen on the node instead', async () => {
    renderForm({ template_id: 'tmpl1', integration_id: 'int-other' })

    const options = await openOptions('Sender')

    expect(options.map((option) => option.textContent)).toEqual([
      'Template sender',
      'Ops <ops@example.com>'
    ])
  })

  it('shows "Template sender" while the node has no sender of its own', () => {
    renderForm({ template_id: 'tmpl1' })

    const select = selectOf('Sender').closest('.ant-select') as HTMLElement
    expect(within(select).getByText('Template sender')).toBeInTheDocument()
  })

  it('shows the sender stored on the node', () => {
    renderForm({ template_id: 'tmpl1', sender_id: 'sender-news' })

    const select = selectOf('Sender').closest('.ant-select') as HTMLElement
    expect(within(select).getByText('News <news@example.com>')).toBeInTheDocument()
  })

  it('saves the chosen sender in the node config', async () => {
    const onChange = renderForm({ template_id: 'tmpl1' })

    await choose('Sender', 'News <news@example.com>')

    expect(onChange).toHaveBeenCalledTimes(1)
    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1', sender_id: 'sender-news' })
  })

  it('removes the sender from the node config when "Template sender" is chosen', async () => {
    const onChange = renderForm({ template_id: 'tmpl1', sender_id: 'sender-news' })

    await choose('Sender', 'Template sender')

    expect(onChange).toHaveBeenCalledTimes(1)
    expect('sender_id' in lastConfig(onChange)).toBe(false)
    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1' })
  })

  it('clears a sender the new integration does not list when the integration changes', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      integration_id: 'int-marketing',
      sender_id: 'sender-news'
    })

    await choose('Email Integration', 'Other')

    expect(onChange).toHaveBeenCalledTimes(1)
    expect('sender_id' in lastConfig(onChange)).toBe(false)
    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1', integration_id: 'int-other' })
  })

  it('keeps the sender when the new integration lists it too', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      integration_id: 'int-marketing',
      sender_id: 'sender-news'
    })

    await choose('Email Integration', 'Mirror')

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      integration_id: 'int-mirror',
      sender_id: 'sender-news'
    })
  })

  it('keeps a sender another usable integration owns when going back to the default', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      integration_id: 'int-other',
      sender_id: 'sender-ops'
    })

    await choose('Email Integration', 'Use workspace default')

    expect('integration_id' in lastConfig(onChange)).toBe(false)
    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1', sender_id: 'sender-ops' })
  })

  it('clears a sender no integration of the workspace has when going back to the default', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      integration_id: 'int-other',
      sender_id: 'sender-gone'
    })

    await choose('Email Integration', 'Use workspace default')

    expect('integration_id' in lastConfig(onChange)).toBe(false)
    expect('sender_id' in lastConfig(onChange)).toBe(false)
    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1' })
  })

  it('keeps a sender the workspace default provider lists when going back to the default', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      integration_id: 'int-mirror',
      sender_id: 'sender-news'
    })

    await choose('Email Integration', 'Use workspace default')

    expect('integration_id' in lastConfig(onChange)).toBe(false)
    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1', sender_id: 'sender-news' })
  })
})

describe('EmailConfigForm integration field', () => {
  const integrationSelect = () => selectOf('Email Integration').closest('.ant-select') as HTMLElement

  it('says it overrides the workspace default provider, and the sender field says what it overrides', () => {
    renderForm({ template_id: 'tmpl1' })

    expect(
      screen.getByText('Override the workspace default email provider for this node')
    ).toBeInTheDocument()
    expect(
      screen.getByText('Override the sender of the template for this node')
    ).toBeInTheDocument()
  })

  it('shows "Use workspace default" while the node has no integration of its own', () => {
    renderForm({ template_id: 'tmpl1' })

    expect(within(integrationSelect()).getByText('Use workspace default')).toBeInTheDocument()
  })

  it('shows the name of the integration stored on the node', () => {
    renderForm({ template_id: 'tmpl1', integration_id: 'int-other' })

    expect(within(integrationSelect()).getByText('Other')).toBeInTheDocument()
    expect(within(integrationSelect()).queryByText('Use workspace default')).not.toBeInTheDocument()
  })

  it('has no integration or sender field when the workspace has no email integration', () => {
    renderForm({ template_id: 'tmpl1' }, workspaceWith({ integrations: undefined }))

    expect(screen.queryByText('Email Integration')).not.toBeInTheDocument()
    expect(screen.queryByText('Sender')).not.toBeInTheDocument()
  })
})

// The integration chosen on the node, or the marketing provider when it has none, may leave no
// senders to offer: the sender select then holds only "Template sender".
const bareProvider = {
  id: 'int-bare',
  name: 'Bare',
  type: 'email',
  email_provider: { kind: 'ses', rate_limit_per_minute: 25 }
}
const supabase = { id: 'int-supabase', name: 'Supabase', type: 'supabase' }
const withIntegration = (extra: object) =>
  workspaceWith({ integrations: [...(workspace.integrations ?? []), extra] })

describe('EmailConfigForm sender when the provider has none to offer', () => {
  it.each([
    ['the integration of the node is not in the workspace', { integration_id: 'int-gone' }, workspace],
    [
      'the integration of the node lists no senders',
      { integration_id: 'int-bare' },
      withIntegration(bareProvider)
    ],
    [
      'the integration of the node has no email provider',
      { integration_id: 'int-supabase' },
      withIntegration(supabase)
    ],
    ['the workspace sets no marketing provider', {}, workspaceWith({ settings: {} })]
  ])('offers only "Template sender" when %s', async (_, nodeConfig, formWorkspace) => {
    renderForm({ template_id: 'tmpl1', ...nodeConfig }, formWorkspace)

    const options = await openOptions('Sender')

    expect(options.map((option) => option.textContent)).toEqual(['Template sender'])
  })
})

// The workspace is read again while the form is on screen: the integrations it lists are those
// the workspace has now
describe('EmailConfigForm when the integrations of the workspace change', () => {
  const form = (formWorkspace: Workspace) => (
    <I18nProvider i18n={i18n}>
      <EmailConfigForm
        config={{ template_id: 'tmpl1' }}
        onChange={vi.fn()}
        workspaceId="ws1"
        workspace={formWorkspace}
      />
    </I18nProvider>
  )

  it('lists an integration the workspace gains', async () => {
    const { rerender } = render(form(workspace))

    rerender(form(withIntegration(integration('int-new', 'Newly added', [ops]))))

    const options = await openOptions('Email Integration')
    expect(options.map((option) => option.textContent)).toEqual([
      'Use workspace default',
      'Marketing',
      'Other',
      'Mirror',
      'Newly added'
    ])
  })

  it('shows the integration and sender fields once the workspace has an email integration', () => {
    const { rerender } = render(form(workspaceWith({ integrations: undefined })))
    expect(screen.queryByText('Email Integration')).not.toBeInTheDocument()

    rerender(form(workspace))

    expect(screen.getByText('Email Integration')).toBeInTheDocument()
    expect(screen.getByText('Sender')).toBeInTheDocument()
  })
})

// A node can spread its recipients across several senders in place of sending from one: the
// pool is saved in the node config next to sender_id, as the server reads it
describe('EmailConfigForm sender pool', () => {
  const HELLO = 'Hello <hello@example.com>'
  const NEWS = 'News <news@example.com>'
  const OPS = 'Ops <ops@example.com>'

  const pool = (mode: 'sequential' | 'random' | 'sticky', weights: [string, number][]) => ({
    mode,
    senders: weights.map(([sender_id, weight]) => ({ sender_id, weight }))
  })

  // The form is controlled by its caller, the node config panel: keep the config it reports so
  // that each step starts from what the previous one saved
  const StatefulForm = ({
    initial,
    onChange
  }: {
    initial: EmailNodeConfig
    onChange: (config: EmailNodeConfig) => void
  }) => {
    const [config, setConfig] = useState<EmailNodeConfig>(initial)
    return (
      <I18nProvider i18n={i18n}>
        <EmailConfigForm
          config={config}
          onChange={(next) => {
            setConfig(next)
            onChange(next)
          }}
          workspaceId="ws1"
          workspace={workspace}
        />
      </I18nProvider>
    )
  }

  const renderStateful = (initial: EmailNodeConfig) => {
    const onChange = vi.fn()
    render(<StatefulForm initial={initial} onChange={onChange} />)
    return onChange
  }

  const pickIn = async (name: string, option: string) => {
    await userEvent.click(screen.getByRole('combobox', { name }))
    await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
    await userEvent.click(optionContents().find((o) => o.textContent === option) as HTMLElement)
  }

  it('offers the choice between one sender and a pool on the Sender field', () => {
    renderForm({ template_id: 'tmpl1' })

    const field = screen.getByText('Sender').closest('.ant-form-item') as HTMLElement
    expect(within(field).getByRole('radio', { name: 'One sender' })).toBeChecked()
    expect(within(field).getByRole('radio', { name: 'Sender pool' })).not.toBeChecked()
  })

  it('saves a pool in the node config as the server reads it, and no sender_id next to it', async () => {
    const onChange = renderStateful({ template_id: 'tmpl1', sender_id: 'sender-news' })

    await userEvent.click(screen.getByRole('radio', { name: 'Sender pool' }))
    await pickIn('Add a sender to the pool', HELLO)
    await pickIn('Pool mode', 'Sticky per player - each player always gets the same sender; best for reputation')

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      sender_pool: pool('sticky', [
        ['sender-news', 50],
        ['sender-hello', 50]
      ])
    })
    expect('sender_id' in lastConfig(onChange)).toBe(false)
  })

  it('keeps the sender of the node while the user tries a pool, and drops the pool when they go back', async () => {
    const onChange = renderStateful({ template_id: 'tmpl1', sender_id: 'sender-news' })

    await userEvent.click(screen.getByRole('radio', { name: 'Sender pool' }))
    await userEvent.click(screen.getByRole('radio', { name: 'One sender' }))

    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1', sender_id: 'sender-news' })
    expect('sender_pool' in lastConfig(onChange)).toBe(false)
  })

  it('shows the pool stored on the node, in the mode and with the weights it was saved with', () => {
    renderForm({
      template_id: 'tmpl1',
      sender_pool: pool('random', [
        ['sender-hello', 40],
        ['sender-ops', 60]
      ])
    })

    expect(screen.getByRole('radio', { name: 'Sender pool' })).toBeChecked()
    const mode = screen.getByRole('combobox', { name: 'Pool mode' }).closest('.ant-select')
    expect(within(mode as HTMLElement).getByText('Random')).toBeInTheDocument()
    expect(screen.getByRole('spinbutton', { name: `Weight of ${HELLO}` })).toHaveValue('40%')
    expect(screen.getByRole('spinbutton', { name: `Weight of ${OPS}` })).toHaveValue('60%')
  })

  it('draws the pool from the senders of every integration a marketing send can use', async () => {
    renderForm({ template_id: 'tmpl1', sender_pool: pool('sequential', []) })

    await userEvent.click(screen.getByRole('combobox', { name: 'Add a sender to the pool' }))

    await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
    expect(optionContents().map((option) => option.textContent)).toEqual([HELLO, NEWS, OPS])
  })

  it('draws the pool from the integration chosen on the node when it names one', async () => {
    renderForm({
      template_id: 'tmpl1',
      integration_id: 'int-other',
      sender_pool: pool('sequential', [])
    })

    await userEvent.click(screen.getByRole('combobox', { name: 'Add a sender to the pool' }))

    await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
    expect(optionContents().map((option) => option.textContent)).toEqual([OPS])
  })

  it('takes the pool out of the node config when the user goes back to one sender with none chosen', async () => {
    const onChange = renderStateful({
      template_id: 'tmpl1',
      sender_pool: pool('random', [
        ['sender-hello', 50],
        ['sender-news', 50]
      ])
    })

    await userEvent.click(screen.getByRole('radio', { name: 'One sender' }))

    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1' })
  })

  it('drops the pool senders the new integration does not list, and splits the rest evenly', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      sender_pool: pool('sticky', [
        ['sender-hello', 20],
        ['sender-news', 30],
        ['sender-ops', 50]
      ])
    })

    // "Other" lists only Ops
    await choose('Email Integration', 'Other')

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      integration_id: 'int-other',
      sender_pool: pool('sticky', [['sender-ops', 100]])
    })
  })

  // The pool takes precedence over a sender stored behind it: changing the integration does not
  // bring that sender back, even where the integration lists it
  it('drops a sender stored behind a pool when the integration changes, though the integration lists it', async () => {
    const stored = pool('sequential', [
      ['sender-hello', 50],
      ['sender-news', 50]
    ])
    const onChange = renderForm({ template_id: 'tmpl1', sender_id: 'sender-news', sender_pool: stored })

    await choose('Email Integration', 'Marketing')

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      integration_id: 'int-marketing',
      sender_pool: stored
    })
    expect('sender_id' in lastConfig(onChange)).toBe(false)
  })

  it('does not give back a sender stored behind a pool when the user goes back to one sender', async () => {
    const onChange = renderStateful({
      template_id: 'tmpl1',
      sender_id: 'sender-ops',
      sender_pool: pool('random', [
        ['sender-hello', 50],
        ['sender-news', 50]
      ])
    })

    await userEvent.click(screen.getByRole('radio', { name: 'One sender' }))

    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1' })
  })

  it('keeps the pool as it is when the new integration lists all its senders', async () => {
    const stored = pool('sequential', [
      ['sender-hello', 20],
      ['sender-news', 80]
    ])
    const onChange = renderForm({ template_id: 'tmpl1', sender_pool: stored })

    await choose('Email Integration', 'Marketing')

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      integration_id: 'int-marketing',
      sender_pool: stored
    })
  })

  it('keeps the pool senders another usable integration owns when going back to the default', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      integration_id: 'int-other',
      sender_pool: pool('sequential', [
        ['sender-ops', 50],
        ['sender-gone', 50]
      ])
    })

    await choose('Email Integration', 'Use workspace default')

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      sender_pool: pool('sequential', [['sender-ops', 100]])
    })
  })

  // The back end routes the senders of a node that names the marketing integration itself across
  // integrations, as it does for a node that names none; only another integration pins the send
  describe('on a node that names the marketing integration', () => {
    it('offers the senders of every marketing-usable integration to the one sender picker, grouped', async () => {
      renderForm({ template_id: 'tmpl1', integration_id: 'int-marketing' })

      const options = await openOptions('Sender')

      expect(options.map((option) => option.textContent)).toEqual([
        'Template sender',
        HELLO,
        NEWS,
        OPS
      ])
      const groups = Array.from(document.querySelectorAll<HTMLElement>('.ant-select-item-group'))
      expect(groups.map((group) => group.textContent)).toEqual(['Marketing', 'Other'])
    })

    it('offers the senders of every marketing-usable integration to the pool picker', async () => {
      renderForm({
        template_id: 'tmpl1',
        integration_id: 'int-marketing',
        sender_pool: pool('sequential', [])
      })

      await userEvent.click(screen.getByRole('combobox', { name: 'Add a sender to the pool' }))

      await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
      expect(optionContents().map((option) => option.textContent)).toEqual([HELLO, NEWS, OPS])
    })

    it('keeps a sender another integration owns when the marketing integration is chosen', async () => {
      const onChange = renderForm({ template_id: 'tmpl1', sender_id: 'sender-ops' })

      await choose('Email Integration', 'Marketing')

      expect(lastConfig(onChange)).toEqual({
        template_id: 'tmpl1',
        integration_id: 'int-marketing',
        sender_id: 'sender-ops'
      })
    })

    it('keeps every pool sender any marketing-usable integration owns when the marketing integration is chosen', async () => {
      const stored = pool('random', [
        ['sender-hello', 50],
        ['sender-ops', 50]
      ])
      const onChange = renderForm({ template_id: 'tmpl1', sender_pool: stored })

      await choose('Email Integration', 'Marketing')

      expect(lastConfig(onChange)).toEqual({
        template_id: 'tmpl1',
        integration_id: 'int-marketing',
        sender_pool: stored
      })
    })
  })

  // What the control remembers of the one sender and of the pool is of senders the integration
  // listed: it does not outlive a change of the integration the node is pinned to
  it('does not give back a sender the new integration does not list when the user returns to one sender', async () => {
    const onChange = renderStateful({ template_id: 'tmpl1', sender_id: 'sender-news' })

    await userEvent.click(screen.getByRole('radio', { name: 'Sender pool' }))
    await choose('Email Integration', 'Other')
    await userEvent.click(screen.getByRole('radio', { name: 'One sender' }))

    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1', integration_id: 'int-other' })
    expect('sender_id' in lastConfig(onChange)).toBe(false)
  })

  it('does not give back a pool of senders the new integration does not list when the user returns to the pool', async () => {
    const onChange = renderStateful({
      template_id: 'tmpl1',
      sender_pool: pool('sticky', [
        ['sender-hello', 50],
        ['sender-news', 50]
      ])
    })

    await userEvent.click(screen.getByRole('radio', { name: 'One sender' }))
    await choose('Email Integration', 'Other')
    await userEvent.click(screen.getByRole('radio', { name: 'Sender pool' }))

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      integration_id: 'int-other',
      sender_pool: { mode: 'sequential', senders: [] }
    })
  })
})

describe('EmailConfigForm high priority', () => {
  const HELP =
    'Sends ahead of broadcasts and other automation emails in the queue. Use for welcome, verification and other time-sensitive emails.'
  // The form has a second switch (the recency one), so the priority switch is the one
  // of its own form item.
  const prioritySwitch = () =>
    within(screen.getByText('High priority').closest('.ant-form-item') as HTMLElement).getByRole('switch')

  it('offers a "High priority" switch with its help text, off for a step that has no priority', () => {
    renderForm({ template_id: 'tmpl1' })

    expect(screen.getByText('High priority')).toBeInTheDocument()
    expect(screen.getByText(HELP)).toBeInTheDocument()
    expect(prioritySwitch()).toHaveAttribute('aria-checked', 'false')
  })

  it('shows the switch on for a step stored as high', () => {
    renderForm({ template_id: 'tmpl1', priority: 'high' })
    expect(prioritySwitch()).toHaveAttribute('aria-checked', 'true')
  })

  it('shows the switch off for a step stored as normal', () => {
    renderForm({ template_id: 'tmpl1', priority: 'normal' })

    expect(prioritySwitch()).toHaveAttribute('aria-checked', 'false')
  })

  it('saves "high" in the node config when the switch is turned on, keeping the rest of the config', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      integration_id: 'int-other',
      sender_id: 'sender-ops',
      description: 'Welcome - day 1'
    })

    await userEvent.click(prioritySwitch())

    expect(onChange).toHaveBeenCalledTimes(1)
    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      integration_id: 'int-other',
      sender_id: 'sender-ops',
      description: 'Welcome - day 1',
      priority: 'high'
    })
  })

  it('takes the key out of the node config when the switch is turned off', async () => {
    const onChange = renderForm({ template_id: 'tmpl1', sender_id: 'sender-news', priority: 'high' })

    await userEvent.click(prioritySwitch())

    expect(onChange).toHaveBeenCalledTimes(1)
    expect('priority' in lastConfig(onChange)).toBe(false)
    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1', sender_id: 'sender-news' })
  })

  it('turns a stored "normal" into "high" when the switch is turned on', async () => {
    const onChange = renderForm({ template_id: 'tmpl1', priority: 'normal' })

    await userEvent.click(prioritySwitch())

    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1', priority: 'high' })
  })

  it('is there when the workspace has no email integration, where the integration and sender fields are not', () => {
    renderForm({ template_id: 'tmpl1' }, workspaceWith({ integrations: undefined }))

    expect(screen.queryByText('Email Integration')).not.toBeInTheDocument()
    expect(screen.getByText('High priority')).toBeInTheDocument()
    expect(prioritySwitch()).toBeInTheDocument()
  })

  it('keeps the priority when the integration or the sender changes', async () => {
    const onChange = renderForm({ template_id: 'tmpl1', priority: 'high' })

    await choose('Sender', 'News <news@example.com>')

    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1', sender_id: 'sender-news', priority: 'high' })
  })
})

// A step can send its recently active players first: the setting is saved in the node
// config as the server reads it, and off is no key at all, as for a step that never
// had the setting
describe('EmailConfigForm recency priority', () => {
  const RECENCY_HELP =
    "Players with the most recent activity on the chosen fields are sent first, within this step's place in the queue. Players with no activity date are sent last."
  const recencySwitch = () =>
    within(
      screen.getByText('Send recently active players first').closest('.ant-form-item') as HTMLElement
    ).getByRole('switch')
  const fieldsSelect = () =>
    within(screen.getByText('Activity fields').closest('.ant-form-item') as HTMLElement).getByRole('combobox')

  // The form is controlled by its caller, the node config panel: keep the config it reports
  // so that each click starts from what the previous one saved
  const renderStateful = (initial: EmailNodeConfig) => {
    const Harness = () => {
      const [config, setConfig] = useState<EmailNodeConfig>(initial)
      return (
        <I18nProvider i18n={i18n}>
          <EmailConfigForm
            config={config}
            onChange={setConfig}
            workspaceId="ws1"
            workspace={workspace}
          />
        </I18nProvider>
      )
    }
    render(<Harness />)
  }

  it('offers a switch with its help text, off for a step without the setting', () => {
    renderForm({ template_id: 'tmpl1' })

    expect(screen.getByText('Send recently active players first')).toBeInTheDocument()
    expect(screen.getByText(RECENCY_HELP)).toBeInTheDocument()
    expect(recencySwitch()).toHaveAttribute('aria-checked', 'false')
    expect(screen.queryByText('Activity fields')).not.toBeInTheDocument()
  })

  it('turning the switch on saves the setting with the default tiers and no field yet', async () => {
    const onChange = renderForm({ template_id: 'tmpl1' })

    await userEvent.click(recencySwitch())

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      recency_priority: { fields: [], tiers_days: [180, 730] }
    })
  })

  it('turning the switch off takes the setting out of the node config', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 730] }
    })

    await userEvent.click(recencySwitch())

    expect('recency_priority' in lastConfig(onChange)).toBe(false)
    expect(lastConfig(onChange)).toEqual({ template_id: 'tmpl1' })
  })

  it('shows the fields and tiers stored on the node', () => {
    renderForm({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3', 'custom_json_2.last_play_at'], tiers_days: [90, 180] }
    })

    expect(recencySwitch()).toHaveAttribute('aria-checked', 'true')
    const select = fieldsSelect().closest('.ant-select') as HTMLElement
    expect(within(select).getByText('custom_datetime_3')).toBeInTheDocument()
    expect(within(select).getByText('custom_json_2.last_play_at')).toBeInTheDocument()
    const tiers = screen.getByText('Activity tiers (days)').closest('.ant-form-item') as HTMLElement
    const inputs = within(tiers).getAllByRole('spinbutton')
    expect(inputs.map((input) => (input as HTMLInputElement).value)).toEqual(['90', '180'])
  })

  it('offers the custom datetime fields for picking', async () => {
    renderForm({ template_id: 'tmpl1', recency_priority: { fields: [], tiers_days: [180, 730] } })

    await userEvent.click(fieldsSelect())
    await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
    // The dropdown virtualizes its list, so narrow it with the select's own search:
    // every datetime slot answers, and nothing that is not one of them.
    await userEvent.type(fieldsSelect(), 'custom_datetime_1')
    await waitFor(() =>
      expect(optionContents().map((option) => option.textContent)).toEqual([
        'custom_datetime_1',
        'custom_datetime_10',
        'custom_datetime_11',
        'custom_datetime_12',
        'custom_datetime_13',
        'custom_datetime_14',
        'custom_datetime_15'
      ])
    )
  })

  it('saves a picked datetime field in the node config', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      recency_priority: { fields: [], tiers_days: [180, 730] }
    })

    await userEvent.click(fieldsSelect())
    await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
    await userEvent.click(optionContents().find((o) => o.textContent === 'custom_datetime_3') as HTMLElement)

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 730] }
    })
  })

  it('saves a typed custom_json_N.key field as it is spelled', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 730] }
    })

    await userEvent.click(fieldsSelect())
    await userEvent.type(fieldsSelect(), 'custom_json_2.last_play_at,')

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3', 'custom_json_2.last_play_at'], tiers_days: [180, 730] }
    })
  })

  it('saves an edited tier and a removed one', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 730] }
    })

    const tiers = screen.getByText('Activity tiers (days)').closest('.ant-form-item') as HTMLElement
    const inputs = within(tiers).getAllByRole('spinbutton')
    await userEvent.clear(inputs[0])
    await userEvent.type(inputs[0], '90')

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [90, 730] }
    })

    await userEvent.click(within(tiers).getAllByText('Remove')[0])

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [730] }
    })
  })

  it('adds a third tier and no fourth', async () => {
    // The form is controlled by its caller, the node config panel: keep the config it
    // reports so the re-render shows the tier it just added.
    let config: EmailNodeConfig = {
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 730] }
    }
    const onChange = vi.fn((next: EmailNodeConfig) => {
      config = next
    })
    const { rerender } = render(
      <I18nProvider i18n={i18n}>
        <EmailConfigForm
          config={config}
          onChange={onChange}
          workspaceId="ws1"
          workspace={workspace}
        />
      </I18nProvider>
    )
    const rerenderForm = () =>
      rerender(
        <I18nProvider i18n={i18n}>
          <EmailConfigForm
            config={config}
            onChange={onChange}
            workspaceId="ws1"
            workspace={workspace}
          />
        </I18nProvider>
      )

    await userEvent.click(screen.getByText('Add tier'))
    rerenderForm()
    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 730, 1095] }
    })
    expect(screen.queryByText('Add tier')).not.toBeInTheDocument()
  })

  it('is there when the workspace has no email integration, where the integration and sender fields are not', () => {
    renderForm({ template_id: 'tmpl1' }, workspaceWith({ integrations: undefined }))

    expect(screen.getByText('Send recently active players first')).toBeInTheDocument()
  })

  // The server refuses a setting with more than ten fields; the picker keeps the first
  // ten and says why, so the config stays one the flow can be activated with
  it('keeps the picker at ten fields and says why when an eleventh arrives', async () => {
    const fields = Array.from({ length: 10 }, (_, i) => `custom_datetime_${i + 1}`)
    const onChange = renderForm({
      template_id: 'tmpl1',
      recency_priority: { fields, tiers_days: [180, 730] }
    })

    await userEvent.click(fieldsSelect())
    await userEvent.type(fieldsSelect(), 'custom_json_2.last_play_at,')

    expect(lastConfig(onChange).recency_priority?.fields).toEqual(fields)
    expect(screen.getByText('At most 10 activity fields can be set.')).toBeInTheDocument()

    // Taking a field away clears the message again
    const remove = document.querySelector('.ant-select-selection-item-remove') as HTMLElement
    await userEvent.click(remove)
    expect(screen.queryByText('At most 10 activity fields can be set.')).not.toBeInTheDocument()
    expect(lastConfig(onChange).recency_priority?.fields).toHaveLength(9)
  })

  // "Add tier" is a year past the last tier, held to 3650 days and to a strict ascent: the
  // server refuses a wider tier and a tier that does not rise
  it('adds a year past the last tier, clamped to 3650 days', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 3600] }
    })

    await userEvent.click(screen.getByText('Add tier'))

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 3600, 3650] }
    })
  })

  it('still adds the one tier that rises when the last stands one day short of the widest', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 3649] }
    })

    await userEvent.click(screen.getByText('Add tier'))

    expect(lastConfig(onChange)).toEqual({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 3649, 3650] }
    })
  })

  it('disables Add tier when no larger valid tier exists', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 3650] }
    })

    const add = screen.getByText('Add tier').closest('button') as HTMLButtonElement
    expect(add).toBeDisabled()

    await userEvent.click(add)

    expect(onChange).not.toHaveBeenCalled()
  })

  it('keeps Add tier on while a larger valid tier exists', () => {
    renderForm({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 730] }
    })

    expect(screen.getByText('Add tier').closest('button')).toBeEnabled()
  })

  it('caps a tier at the widest tier the server accepts', () => {
    renderForm({
      template_id: 'tmpl1',
      recency_priority: { fields: ['custom_datetime_3'], tiers_days: [180, 730] }
    })

    const tiers = screen.getByText('Activity tiers (days)').closest('.ant-form-item') as HTMLElement
    for (const input of within(tiers).getAllByRole('spinbutton')) {
      expect(input).toHaveAttribute('aria-valuemax', '3650')
    }
  })

  // A config that carries `recency_priority: null` is one without the setting, as the server
  // reads it: the switch is off and offers nothing to edit, rather than showing on with no
  // controls under it
  it('shows a null setting as off, with none of its controls', async () => {
    const onChange = renderForm({
      template_id: 'tmpl1',
      recency_priority: null
    } as unknown as EmailNodeConfig)

    expect(recencySwitch()).toHaveAttribute('aria-checked', 'false')
    expect(screen.queryByText('Activity fields')).not.toBeInTheDocument()
    expect(screen.queryByText('Activity tiers (days)')).not.toBeInTheDocument()

    // One click turns it on, with the default tiers and no field yet
    await userEvent.click(recencySwitch())

    expect(lastConfig(onChange).recency_priority).toEqual({ fields: [], tiers_days: [180, 730] })
  })

  it('opens the controls of a null setting with a single click', async () => {
    renderStateful({ template_id: 'tmpl1', recency_priority: null } as unknown as EmailNodeConfig)

    await userEvent.click(recencySwitch())

    expect(recencySwitch()).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByText('Activity fields')).toBeInTheDocument()
    expect(screen.getByText('Activity tiers (days)')).toBeInTheDocument()
  })

  // The message belongs to the setting being edited: switching the setting off and on
  // again must not bring back the complaint about a field list that is no longer there
  it('drops the "at most 10" message when the setting is switched off and on again', async () => {
    const fields = Array.from({ length: 10 }, (_, i) => `custom_datetime_${i + 1}`)
    renderStateful({ template_id: 'tmpl1', recency_priority: { fields, tiers_days: [180, 730] } })

    await userEvent.click(fieldsSelect())
    await userEvent.type(fieldsSelect(), 'custom_json_2.last_play_at,')
    expect(screen.getByText('At most 10 activity fields can be set.')).toBeInTheDocument()

    await userEvent.click(recencySwitch())
    expect(recencySwitch()).toHaveAttribute('aria-checked', 'false')

    await userEvent.click(recencySwitch())
    expect(recencySwitch()).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByText('Activity fields')).toBeInTheDocument()
    expect(screen.queryByText('At most 10 activity fields can be set.')).not.toBeInTheDocument()
  })
})
