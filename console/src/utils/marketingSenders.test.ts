import { describe, it, expect } from 'vitest'
import {
  TRANSACTIONAL_ONLY_EMAIL_PROVIDERS,
  marketingSenderIntegrations,
  findMarketingSender,
  pinnedIntegrationId
} from './marketingSenders'
import type { EmailProviderKind, Workspace } from '../services/api/types'

const integration = (id: string, kind: EmailProviderKind, senderId: string) => ({
  id,
  name: id,
  type: 'email',
  email_provider: { kind, senders: [{ id: senderId, name: id, email: `${id}@example.com` }] }
})

describe('TRANSACTIONAL_ONLY_EMAIL_PROVIDERS', () => {
  it('names mailjet, the provider whose API rewrites unsubscribe links', () => {
    expect(TRANSACTIONAL_ONLY_EMAIL_PROVIDERS).toContain('mailjet')
  })

  it('is what keeps an integration out of the marketing sender lookup', () => {
    // Every kind on the list is left out; a kind off the list is kept
    const blocked = TRANSACTIONAL_ONLY_EMAIL_PROVIDERS.map((kind, i) =>
      integration(`blocked-${i}`, kind, `sender-blocked-${i}`)
    )
    const workspace = {
      id: 'ws-1',
      settings: { marketing_email_provider_id: 'int-marketing' },
      integrations: [integration('int-marketing', 'smtp', 'sender-marketing'), ...blocked]
    } as unknown as Workspace

    expect(marketingSenderIntegrations(workspace).map((i) => i.id)).toEqual(['int-marketing'])
    blocked.forEach((_, i) => {
      expect(findMarketingSender(workspace, `sender-blocked-${i}`)).toBeUndefined()
    })
    expect(findMarketingSender(workspace, 'sender-marketing')?.integration.id).toBe('int-marketing')
  })
})

describe('pinnedIntegrationId', () => {
  const workspace = {
    id: 'ws-1',
    settings: { marketing_email_provider_id: 'int-marketing' },
    integrations: [integration('int-marketing', 'smtp', 's1'), integration('int-other', 'smtp', 's2')]
  } as unknown as Workspace

  it('is the integration a node names when it is not the marketing one', () => {
    expect(pinnedIntegrationId(workspace, 'int-other')).toBe('int-other')
  })

  it('is nothing for a node that names no integration', () => {
    expect(pinnedIntegrationId(workspace, undefined)).toBeUndefined()
    expect(pinnedIntegrationId(workspace, '')).toBeUndefined()
  })

  it('is nothing for a node that names the marketing integration: the send routes as the default does', () => {
    expect(pinnedIntegrationId(workspace, 'int-marketing')).toBeUndefined()
  })

  it('is the integration a node names when the workspace has no marketing provider', () => {
    const none = { ...workspace, settings: {} } as unknown as Workspace
    expect(pinnedIntegrationId(none, 'int-other')).toBe('int-other')
    expect(pinnedIntegrationId(undefined, 'int-other')).toBe('int-other')
  })
})
