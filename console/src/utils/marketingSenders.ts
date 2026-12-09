import type { EmailProviderKind, Integration, Sender, Workspace } from '../services/api/types'

// Provider types that only support transactional emails, not marketing emails,
// mirroring the backend's transactional-only rule (IsTransactionalOnly). The one list
// the console reads: the sender pickers and the integration settings both use it.
export const TRANSACTIONAL_ONLY_EMAIL_PROVIDERS: readonly EmailProviderKind[] = ['mailjet']

// The email integrations a marketing send can draw a sender from: every email
// integration whose provider kind may serve marketing, the marketing one first —
// it wins a sender id two integrations share, as the send resolves it.
export const marketingSenderIntegrations = (workspace: Workspace | undefined): Integration[] => {
  const integrations = workspace?.integrations ?? []
  const usable = integrations.filter(
    (integration) =>
      integration.type === 'email' &&
      integration.email_provider?.kind &&
      !TRANSACTIONAL_ONLY_EMAIL_PROVIDERS.includes(integration.email_provider.kind)
  )
  const marketingId = workspace?.settings.marketing_email_provider_id
  return usable.sort((a, b) => (a.id === marketingId ? -1 : b.id === marketingId ? 1 : 0))
}

// The integration an automation node pins its send to, or undefined when the send goes
// through the marketing integration and routes to the integration that owns the sender.
// A node that names the marketing integration itself is not pinned: the back end routes
// its senders across integrations exactly as it does for a node that names none, so the
// senders offered and the senders kept are those of every marketing-usable integration.
export const pinnedIntegrationId = (
  workspace: Workspace | undefined,
  integrationId: string | undefined
): string | undefined =>
  integrationId && integrationId !== workspace?.settings.marketing_email_provider_id
    ? integrationId
    : undefined

// The integration that owns a sender id, and the sender itself: a send with this
// sender goes out through that integration. Undefined when no marketing-usable
// integration of the workspace has the sender.
export const findMarketingSender = (
  workspace: Workspace | undefined,
  senderId: string | undefined
): { integration: Integration; sender: Sender } | undefined => {
  if (!senderId) return undefined
  for (const integration of marketingSenderIntegrations(workspace)) {
    const sender = (integration.email_provider?.senders ?? []).find((s) => s.id === senderId)
    if (sender) return { integration, sender }
  }
  return undefined
}

export interface SenderOption {
  value: string
  label: string
}

export interface SenderOptionGroup {
  label: string
  options: SenderOption[]
}

// What a sender Select takes: sender options, or option groups once the senders come
// from several integrations. One element type for both, so a Select infers a single
// option type whichever the picker holds.
export type SenderSelectOption = SenderOption | SenderOptionGroup

// Sender options of every marketing-usable integration, grouped by integration
// name, so a picker shows which integration each sender sends through. A single
// integration's senders are offered as a flat list, as they always were. A
// workspace whose marketing provider is not set, or resolves to no email
// provider, has nothing to send through, so it offers no senders.
export const marketingSenderOptionGroups = (
  workspace: Workspace | undefined,
  format: (sender: Sender) => string
): SenderSelectOption[] => {
  const marketingId = workspace?.settings.marketing_email_provider_id
  const marketing = workspace?.integrations?.find((integration) => integration.id === marketingId)
  if (marketing?.type !== 'email' || !marketing.email_provider?.kind) return []
  const seenSenderIds = new Set<string>()
  const groups = marketingSenderIntegrations(workspace)
    .map((integration) => ({
      label: integration.name,
      options: (integration.email_provider?.senders ?? []).flatMap((sender) => {
        // The marketing integration is ordered first, so it wins the abnormal case
        // where another integration repeats one of its sender ids. Apart from
        // matching backend routing, this keeps Select values and React keys unique.
        if (seenSenderIds.has(sender.id)) return []
        seenSenderIds.add(sender.id)
        return [{ value: sender.id, label: format(sender) }]
      })
    }))
    .filter((group) => group.options.length > 0)

  if (groups.length <= 1) {
    return groups[0]?.options ?? []
  }
  return groups
}
