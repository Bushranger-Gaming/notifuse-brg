import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  getWebhookStatus,
  registerWebhook,
  type WebhookRegistrationStatus
} from '../services/api/webhook_registration'

/** What names one read: the integration as it was last saved, so a saved change reads anew. */
export interface WebhookSource {
  id: string
  updated_at: string
}

const integrationKey = (workspaceId: string, integrationId: string) =>
  ['webhook-status', workspaceId, integrationId] as const

const statusQuery = (workspaceId: string, { id, updated_at }: WebhookSource) => ({
  queryKey: [...integrationKey(workspaceId, id), updated_at] as const,
  queryFn: async () =>
    (await getWebhookStatus({ workspace_id: workspaceId, integration_id: id })).status,
  staleTime: 60000,
  refetchOnWindowFocus: false,
  // Each read asks the provider itself; a refusal would be the same three times over.
  retry: false
})

/** What the provider answers about one integration's webhooks. */
export const useWebhookStatus = (workspaceId: string, integration: WebhookSource) =>
  useQuery(statusQuery(workspaceId, integration))

/** The same for several, in their order: one read each, shared with useWebhookStatus. */
export const useWebhookStatuses = (workspaceId: string, integrations: readonly WebhookSource[]) =>
  useQueries({ queries: integrations.map((one) => statusQuery(workspaceId, one)) })

/**
 * Registers the default events and then reads the status again, everywhere it is shown. The
 * answer of the registration is not put in its place: it leaves out what only the read asks
 * the provider for, such as the route that forwards replies.
 */
export function useRegisterWebhook(workspaceId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: async (integrationId: string): Promise<WebhookRegistrationStatus> =>
      (
        await registerWebhook({
          workspace_id: workspaceId,
          integration_id: integrationId,
          base_url: window.API_ENDPOINT || 'http://localhost:3000'
        })
      ).status,
    onSuccess: (_status, integrationId) =>
      queryClient.invalidateQueries({ queryKey: integrationKey(workspaceId, integrationId) })
  })
}
