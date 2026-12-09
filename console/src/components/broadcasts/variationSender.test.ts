import { describe, it, expect } from 'vitest'
import { getVariationSender, resolveVariationTestSender } from './variationSender'
import type { BroadcastVariation } from '../../services/api/broadcast'
import type { Workspace } from '../../services/api/types'

const emailIntegration = (id: string, senders: { id: string; name: string; email: string }[]) => ({
  id,
  name: id,
  type: 'email',
  email_provider: { kind: 'smtp', senders }
})

// Both integrations hold a sender under the same id, so only which integration is searched
// first tells which of the two comes back: the marketing one wins. Both are marketing-usable
// by kind (smtp) — the second is the workspace's transactional provider, but a sender of its
// own routes a marketing send through it.
const settings = {
  marketing_email_provider_id: 'int-marketing',
  transactional_email_provider_id: 'int-transactional'
}
const integrations = [
  emailIntegration('int-marketing', [
    { id: 'sender-shared', name: 'Marketing', email: 'marketing@example.com' },
    { id: 'sender-support', name: 'Support', email: 'support@example.com' }
  ]),
  emailIntegration('int-transactional', [
    { id: 'sender-shared', name: 'Transactional', email: 'transactional@example.com' }
  ])
]

const workspaceWith = (patch: Record<string, unknown> = {}) =>
  ({ id: 'ws-1', settings, integrations, ...patch }) as unknown as Workspace

const variationOf = (template: object | undefined, senderId?: string) =>
  ({
    variation_name: 'A',
    template_id: 'tmpl-1',
    sender_id: senderId,
    template
  }) as unknown as BroadcastVariation

const templateOf = (category: string, senderId?: string) => ({
  id: 'tmpl-1',
  category,
  email: { sender_id: senderId }
})

describe('getVariationSender template sender', () => {
  it('is looked up on the marketing provider first for a marketing template', () => {
    const variation = variationOf(templateOf('marketing', 'sender-shared'))

    expect(getVariationSender(variation, workspaceWith())).toBe('Marketing <marketing@example.com>')
  })

  // A broadcast's send is routed to the integration that owns its sender, whatever the
  // category of the template: the marketing provider's sender wins the shared id
  it('is looked up on the marketing provider first for a transactional template too', () => {
    const variation = variationOf(templateOf('transactional', 'sender-shared'))

    expect(getVariationSender(variation, workspaceWith())).toBe('Marketing <marketing@example.com>')
  })

  it('is resolved on the integration that owns it when only that one has it', () => {
    const variation = variationOf(templateOf('transactional', 'sender-transactional-only'))
    const workspace = workspaceWith({
      integrations: [
        integrations[0],
        emailIntegration('int-transactional', [
          {
            id: 'sender-transactional-only',
            name: 'Transactional',
            email: 'transactional@example.com'
          }
        ])
      ]
    })

    expect(getVariationSender(variation, workspace)).toBe('Transactional <transactional@example.com>')
  })

  it('does not depend on the workspace setting a transactional provider', () => {
    const variation = variationOf(templateOf('transactional', 'sender-shared'))
    const workspace = workspaceWith({
      settings: { ...settings, transactional_email_provider_id: undefined }
    })

    expect(getVariationSender(variation, workspace)).toBe('Marketing <marketing@example.com>')
  })

  it('is undefined when the template has no email content', () => {
    const variation = variationOf({ id: 'tmpl-1', category: 'marketing' })

    expect(getVariationSender(variation, workspaceWith())).toBeUndefined()
  })

  it('is undefined when the template names no sender, whatever senders the provider has', () => {
    const variation = variationOf(templateOf('marketing'))

    expect(getVariationSender(variation, workspaceWith())).toBeUndefined()
  })

  it('is undefined when the variation has no template loaded', () => {
    expect(getVariationSender(variationOf(undefined), workspaceWith())).toBeUndefined()
  })
})

// A workspace missing a piece of what a sender is resolved through: the lookup stays on the
// integrations that remain, so an override another usable integration still holds resolves
// there, one nothing holds falls back to its id, the template sender to undefined when no
// remaining integration has it — and none of it throws. The display resolves across
// integrations even where the send itself would fail for want of a marketing provider.
const incompleteWorkspaces: [string, Workspace, string | undefined][] = [
  ['has no integrations', workspaceWith({ integrations: undefined }), 'sender-support'],
  [
    'sets no marketing provider',
    workspaceWith({ settings: { ...settings, marketing_email_provider_id: undefined } }),
    'Support <support@example.com>'
  ],
  [
    'sets a marketing provider it has no integration for',
    workspaceWith({ settings: { ...settings, marketing_email_provider_id: 'int-gone' } }),
    'Support <support@example.com>'
  ],
  [
    'has a marketing integration without an email provider',
    workspaceWith({
      integrations: [
        { id: 'int-marketing', name: 'Marketing', type: 'supabase' },
        ...integrations.slice(1)
      ]
    }),
    'sender-support'
  ]
]

describe('getVariationSender in a workspace that', () => {
  it.each(incompleteWorkspaces)('%s resolves the override where it is held', (_, workspace, want) => {
    const variation = variationOf(templateOf('marketing', 'sender-shared'), 'sender-support')

    expect(getVariationSender(variation, workspace)).toBe(want)
  })

  it.each(incompleteWorkspaces)('%s returns no template sender no integration has', (_, workspace) => {
    const variation = variationOf(templateOf('marketing', 'sender-nowhere'))

    expect(getVariationSender(variation, workspace)).toBeUndefined()
  })
})

// The server leaves out the email of a template that has none
describe('getVariationSender with a template that has no email content', () => {
  it('names no sender while the variation has no override', () => {
    const template = { id: 'tmpl-1', category: 'marketing' }

    expect(getVariationSender(variationOf(template), workspaceWith())).toBeUndefined()
  })

  it('names the override of the variation', () => {
    const template = { id: 'tmpl-1', category: 'marketing' }

    expect(getVariationSender(variationOf(template, 'sender-support'), workspaceWith())).toBe(
      'Support <support@example.com>'
    )
  })
})

describe('getVariationSender without a workspace', () => {
  it('returns the override by its id', () => {
    const variation = variationOf(templateOf('marketing', 'sender-shared'), 'sender-support')

    expect(getVariationSender(variation, undefined)).toBe('sender-support')
  })
})

// The sender a test email goes out from, on the marketing provider and nowhere else: both providers
// hold a sender under the id sender-shared, and the transactional one holds a default of its own
const senderOf = (id: string, isDefault = false) => ({
  id,
  name: id,
  email: `${id}@example.com`,
  is_default: isDefault
})
const testWorkspace = (senders: ReturnType<typeof senderOf>[]) =>
  workspaceWith({
    integrations: [
      {
        ...emailIntegration('int-marketing', []),
        email_provider: { kind: 'smtp', senders }
      },
      {
        ...emailIntegration('int-transactional', []),
        email_provider: {
          kind: 'smtp',
          senders: [senderOf('sender-shared'), senderOf('sender-transactional-default', true)]
        }
      }
    ]
  })
const marketingSenders = [
  senderOf('sender-default', true),
  senderOf('sender-shared'),
  senderOf('sender-support')
]

describe('resolveVariationTestSender', () => {
  it('is the override of the variation, found on the marketing provider', () => {
    const variation = variationOf(templateOf('marketing', 'sender-shared'), 'sender-support')

    expect(resolveVariationTestSender(variation, testWorkspace(marketingSenders))).toEqual({
      status: 'ready',
      integrationId: 'int-marketing',
      sender: senderOf('sender-support'),
      source: 'variation'
    })
  })

  it('is the sender of the template when the variation overrides nothing', () => {
    const variation = variationOf(templateOf('marketing', 'sender-shared'))

    expect(resolveVariationTestSender(variation, testWorkspace(marketingSenders))).toEqual({
      status: 'ready',
      integrationId: 'int-marketing',
      sender: senderOf('sender-shared'),
      source: 'template'
    })
  })

  it('is the default sender of the marketing provider when neither names a sender', () => {
    const variation = variationOf(templateOf('marketing'))

    expect(resolveVariationTestSender(variation, testWorkspace(marketingSenders))).toEqual({
      status: 'ready',
      integrationId: 'int-marketing',
      sender: senderOf('sender-default', true),
      source: 'default'
    })
  })

  it('is the default sender when the variation has no template loaded', () => {
    expect(
      resolveVariationTestSender(variationOf(undefined), testWorkspace(marketingSenders))
    ).toMatchObject({ status: 'ready', source: 'default', sender: { id: 'sender-default' } })
  })

  // The broadcast does the same: a sender of the template that no integration has is not an error
  it('is the default sender when the sender of the template is nowhere in the workspace', () => {
    const variation = variationOf(templateOf('marketing', 'sender-nowhere'))

    expect(resolveVariationTestSender(variation, testWorkspace(marketingSenders))).toMatchObject({
      status: 'ready',
      source: 'default',
      sender: { id: 'sender-default' }
    })
  })

  // The backend falls back to the sender flagged as default only, and fails when none is flagged,
  // so the first sender is never taken for one
  it('reports no default sender when neither names a sender and the marketing provider flags none', () => {
    const variation = variationOf(templateOf('marketing'))
    const senders = [senderOf('sender-first'), senderOf('sender-second')]

    expect(resolveVariationTestSender(variation, testWorkspace(senders))).toEqual({
      status: 'no-default'
    })
  })

  it('reports no default sender when the sender of the template is nowhere and the provider flags none', () => {
    const variation = variationOf(templateOf('marketing', 'sender-nowhere'))
    const senders = [senderOf('sender-first'), senderOf('sender-second')]

    expect(resolveVariationTestSender(variation, testWorkspace(senders))).toEqual({
      status: 'no-default'
    })
  })

  it('reports no default sender when the variation has no template loaded and the provider flags none', () => {
    const senders = [senderOf('sender-first'), senderOf('sender-second')]

    expect(resolveVariationTestSender(variationOf(undefined), testWorkspace(senders))).toEqual({
      status: 'no-default'
    })
  })

  // No default is needed while a sender is named: the override and the template sender are found
  // by their ids
  it('is the override of the variation when the marketing provider flags no default', () => {
    const variation = variationOf(templateOf('marketing', 'sender-second'), 'sender-first')
    const senders = [senderOf('sender-first'), senderOf('sender-second')]

    expect(resolveVariationTestSender(variation, testWorkspace(senders))).toEqual({
      status: 'ready',
      integrationId: 'int-marketing',
      sender: senderOf('sender-first'),
      source: 'variation'
    })
  })

  it('is the sender of the template when the marketing provider flags no default', () => {
    const variation = variationOf(templateOf('marketing', 'sender-second'))
    const senders = [senderOf('sender-first'), senderOf('sender-second')]

    expect(resolveVariationTestSender(variation, testWorkspace(senders))).toEqual({
      status: 'ready',
      integrationId: 'int-marketing',
      sender: senderOf('sender-second'),
      source: 'template'
    })
  })

  // The flag picks the default, not the position: here the flagged sender is not the first
  it('is the sender the marketing provider flags as default when it is not the first', () => {
    const variation = variationOf(templateOf('marketing'))
    const senders = [
      senderOf('sender-first'),
      senderOf('sender-flagged', true),
      senderOf('sender-last')
    ]

    expect(resolveVariationTestSender(variation, testWorkspace(senders))).toEqual({
      status: 'ready',
      integrationId: 'int-marketing',
      sender: senderOf('sender-flagged', true),
      source: 'default'
    })
  })

  // The server leaves out the email of a template that has none
  it('is the default sender when the template has no email content', () => {
    const variation = variationOf({ id: 'tmpl-1', category: 'marketing' })

    expect(resolveVariationTestSender(variation, testWorkspace(marketingSenders))).toEqual({
      status: 'ready',
      integrationId: 'int-marketing',
      sender: senderOf('sender-default', true),
      source: 'default'
    })
  })

  // An empty list of senders is sent as null by the server, or left out
  it.each([
    { description: 'null', senders: null },
    { description: 'left out', senders: undefined }
  ])('reports no sender when the senders of the marketing provider are $description', ({ senders }) => {
    const variation = variationOf(templateOf('marketing', 'sender-shared'))
    const workspace = workspaceWith({
      integrations: [
        { ...emailIntegration('int-marketing', []), email_provider: { kind: 'smtp', senders } }
      ]
    })

    expect(resolveVariationTestSender(variation, workspace)).toEqual({ status: 'no-sender' })
  })

  it('reports no sender when the marketing provider has none and no other integration has the sender', () => {
    const variation = variationOf(templateOf('marketing', 'sender-nowhere'))

    expect(resolveVariationTestSender(variation, testWorkspace([]))).toEqual({ status: 'no-sender' })
  })

  // Whatever the variation names, a test has nowhere to go without the marketing provider
  const noProviderWorkspaces: [string, Workspace | undefined][] = [
    ...incompleteWorkspaces.map(([description, workspace]): [string, Workspace | undefined] => [
      description,
      workspace
    ]),
    ['is not known', undefined]
  ]
  it.each(noProviderWorkspaces)('reports no provider for a workspace that %s', (_, workspace) => {
    const variation = variationOf(templateOf('marketing', 'sender-shared'), 'sender-support')

    expect(resolveVariationTestSender(variation, workspace)).toEqual({ status: 'no-provider' })
  })
})

// A sender that lives in another email integration of the workspace: the send is routed
// through that integration, and so is the test email. An integration whose kind cannot
// serve marketing (mailjet) is never routed to.
describe('resolveVariationTestSender with a sender in a second integration', () => {
  const secondIntegration = emailIntegration('int-second', [
    { id: 'sender-second', name: 'Second', email: 'second@example.com' }
  ])
  const mailjetIntegration = {
    id: 'int-mailjet',
    name: 'Mailjet',
    type: 'email',
    email_provider: {
      kind: 'mailjet',
      senders: [{ id: 'sender-mailjet', name: 'Mailjet', email: 'mailjet@example.com' }]
    }
  }
  const twoIntegrationWorkspace = workspaceWith({
    integrations: [
      {
        ...emailIntegration('int-marketing', [{ id: 'sender-default', name: 'Default', email: 'default@example.com' }]),
        email_provider: {
          kind: 'smtp',
          senders: [{ id: 'sender-default', name: 'Default', email: 'default@example.com', is_default: true }]
        }
      },
      secondIntegration,
      mailjetIntegration
    ]
  })

  it('sends the test through the integration that owns the override', () => {
    const variation = variationOf(templateOf('marketing', 'sender-default'), 'sender-second')

    expect(resolveVariationTestSender(variation, twoIntegrationWorkspace)).toEqual({
      status: 'ready',
      integrationId: 'int-second',
      sender: { id: 'sender-second', name: 'Second', email: 'second@example.com' },
      source: 'variation'
    })
  })

  it('sends the test through the integration that owns the template sender', () => {
    const variation = variationOf(templateOf('marketing', 'sender-second'))

    expect(resolveVariationTestSender(variation, twoIntegrationWorkspace)).toEqual({
      status: 'ready',
      integrationId: 'int-second',
      sender: { id: 'sender-second', name: 'Second', email: 'second@example.com' },
      source: 'template'
    })
  })

  it('reports an override only a transactional-only integration has as missing', () => {
    const variation = variationOf(templateOf('marketing', 'sender-default'), 'sender-mailjet')

    expect(resolveVariationTestSender(variation, twoIntegrationWorkspace)).toEqual({
      status: 'override-missing',
      senderId: 'sender-mailjet'
    })
  })

  it('falls back to the marketing default for a template sender only a transactional-only integration has', () => {
    const variation = variationOf(templateOf('marketing', 'sender-mailjet'))

    expect(resolveVariationTestSender(variation, twoIntegrationWorkspace)).toMatchObject({
      status: 'ready',
      integrationId: 'int-marketing',
      source: 'default',
      sender: { id: 'sender-default' }
    })
  })
})

// A variation with a sender pool tests from the pool, which takes precedence over its sender
describe('resolveVariationTestSender with a sender pool', () => {
  const poolOf = (...senderIds: string[]) => ({
    mode: 'sticky' as const,
    senders: senderIds.map((sender_id, index) => ({
      sender_id,
      weight: index === 0 ? 100 - 10 * (senderIds.length - 1) : 10
    }))
  })
  const withPool = (variation: BroadcastVariation, ...senderIds: string[]) =>
    ({ ...variation, sender_pool: poolOf(...senderIds) }) as BroadcastVariation

  it('is the first sender of the pool, in place of the override of the variation', () => {
    const variation = withPool(
      variationOf(templateOf('marketing', 'sender-shared'), 'sender-default'),
      'sender-support',
      'sender-shared'
    )

    expect(resolveVariationTestSender(variation, testWorkspace(marketingSenders))).toEqual({
      status: 'ready',
      integrationId: 'int-marketing',
      sender: senderOf('sender-support'),
      source: 'pool'
    })
  })

  it('skips a pool sender no integration has and takes the next one', () => {
    const variation = withPool(variationOf(undefined), 'sender-gone', 'sender-support')

    expect(resolveVariationTestSender(variation, testWorkspace(marketingSenders))).toEqual({
      status: 'ready',
      integrationId: 'int-marketing',
      sender: senderOf('sender-support'),
      source: 'pool'
    })
  })

  // The broadcast ignores the sender_id behind a pool: with every pool sender gone it sends from
  // the sender of the template, and does not pause
  it('falls back to the sender of the template, not the sender_id behind the pool, when none of the pool is left', () => {
    const variation = withPool(
      variationOf(templateOf('marketing', 'sender-shared'), 'sender-support'),
      'sender-gone',
      'sender-also-gone'
    )

    expect(resolveVariationTestSender(variation, testWorkspace(marketingSenders))).toMatchObject({
      status: 'ready',
      sender: senderOf('sender-shared'),
      source: 'template'
    })
  })

  it('does not report a sender_id behind the pool that no integration has any more as a missing override', () => {
    const variation = withPool(
      variationOf(templateOf('marketing', 'sender-shared'), 'sender-deleted'),
      'sender-gone'
    )

    expect(resolveVariationTestSender(variation, testWorkspace(marketingSenders))).toMatchObject({
      status: 'ready',
      sender: senderOf('sender-shared'),
      source: 'template'
    })
  })

  it('falls back to the default sender when the pool is gone and the template names no sender', () => {
    const variation = withPool(variationOf(undefined, 'sender-support'), 'sender-gone')

    expect(resolveVariationTestSender(variation, testWorkspace(marketingSenders))).toMatchObject({
      status: 'ready',
      sender: senderOf('sender-default', true),
      source: 'default'
    })
  })

  it('is the sender of a variation without a pool, as it always was', () => {
    const variation = variationOf(templateOf('marketing', 'sender-shared'), 'sender-support')

    expect(resolveVariationTestSender(variation, testWorkspace(marketingSenders))).toMatchObject({
      source: 'variation'
    })
  })
})
