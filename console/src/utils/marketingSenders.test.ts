import { describe, it, expect } from 'vitest'
import {
  TRANSACTIONAL_ONLY_EMAIL_PROVIDERS,
  marketingSenderIntegrations,
  findMarketingSender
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
