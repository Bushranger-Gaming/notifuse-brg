import type { BroadcastVariation } from '../../services/api/broadcast'
import type { Integration, Sender, Workspace } from '../../services/api/types'
import { findMarketingSender } from '../../utils/marketingSenders'

// The sender a variation sends from: the one it overrides its template's with, else the
// template's own, each resolved across every integration a marketing send can use — the
// send goes out through the integration that owns the sender. An override no integration
// has is shown by its id, because the send fails on it rather than falling back.
// Undefined when neither names a sender the workspace knows.
export const getVariationSender = (
  variation: BroadcastVariation,
  workspace: Workspace | undefined
): string | undefined => {
  const format = (sender: Sender) => `${sender.name} <${sender.email}>`

  if (variation.sender_id) {
    const override = findMarketingSender(workspace, variation.sender_id)
    return override ? format(override.sender) : variation.sender_id
  }

  const templateSender = findMarketingSender(workspace, variation.template?.email?.sender_id)
  return templateSender ? format(templateSender.sender) : undefined
}

// What a test email of a variation is sent with: `ready` names the integration that owns
// the sender the broadcast would send the variation from, and `source` says where that
// sender comes from.
export type VariationTestSender =
  | {
      status: 'ready'
      integrationId: string
      sender: Sender
      source: 'variation' | 'pool' | 'template' | 'default'
    }
  // The workspace has no marketing provider, which every broadcast goes through
  | { status: 'no-provider' }
  // The marketing provider has no sender at all
  | { status: 'no-sender' }
  // Neither the variation nor its template names a sender the provider has, and the provider flags
  // none as default, which is the only sender the send falls back to
  | { status: 'no-default' }
  // The sender the variation overrides its template's with is gone from every integration a
  // marketing send can use
  | { status: 'override-missing'; senderId: string }

// Resolves the sender of a test email the way the broadcast does: the override of the
// variation, else the sender of its template, else the marketing provider's default (the
// one flagged as default: a provider that flags none has no default, and the send fails
// rather than taking its first sender). The override and the template's sender are looked
// up across every integration a marketing send can use, and the test goes through the
// integration that owns the sender the broadcast would send from. The test endpoint falls
// back to the default sender for an id it does not know, so an override no integration has
// is reported here, where the broadcast would pause, rather than sent from another
// sender. A template sender no integration has falls back to the default, as it does for
// the broadcast.
export const resolveVariationTestSender = (
  variation: BroadcastVariation,
  workspace: Workspace | undefined
): VariationTestSender => {
  const marketingProviderId = workspace?.settings.marketing_email_provider_id
  const marketingIntegration: Integration | undefined = workspace?.integrations?.find(
    (i: Integration) => i.id === marketingProviderId
  )
  if (!marketingIntegration?.email_provider) return { status: 'no-provider' }

  // A sender pool takes precedence over the sender of the variation. A test email goes out
  // from one sender, so it goes from the first sender of the pool that is still there. A
  // pool with none left is not an error, and it does not hand the send back to the sender_id
  // behind it, which the broadcast ignores while there is a pool: it falls back to the sender
  // of the template, and so does this.
  for (const member of variation.sender_pool?.senders ?? []) {
    const found = findMarketingSender(workspace, member.sender_id)
    if (found) {
      return {
        status: 'ready',
        integrationId: found.integration.id,
        sender: found.sender,
        source: 'pool'
      }
    }
  }

  if (variation.sender_id && !variation.sender_pool) {
    const override = findMarketingSender(workspace, variation.sender_id)
    return override
      ? {
          status: 'ready',
          integrationId: override.integration.id,
          sender: override.sender,
          source: 'variation'
        }
      : { status: 'override-missing', senderId: variation.sender_id }
  }

  const templateSender = findMarketingSender(workspace, variation.template?.email?.sender_id)
  if (templateSender) {
    return {
      status: 'ready',
      integrationId: templateSender.integration.id,
      sender: templateSender.sender,
      source: 'template'
    }
  }

  const senders = marketingIntegration.email_provider.senders ?? []
  if (senders.length === 0) return { status: 'no-sender' }

  // Only a sender flagged as default is one the send falls back to
  const defaultSender = senders.find((s: Sender) => s.is_default)
  return defaultSender
    ? { status: 'ready', integrationId: marketingIntegration.id, sender: defaultSender, source: 'default' }
    : { status: 'no-default' }
}
