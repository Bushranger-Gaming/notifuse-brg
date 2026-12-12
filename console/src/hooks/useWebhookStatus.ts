import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  getWebhookStatus,
  registerWebhook,
  type WebhookRegistrationStatus
} from '../services/api/webhook_registration'

const statusQuery = (workspaceId: string, integrationId: string) => ({
  queryKey: ['webhook-status', workspaceId, integrationId] as const,
  queryFn: async () =>
    (await getWebhookStatus({ workspace_id: workspaceId, integration_id: integrationId })).status,
  staleTime: 60000,
  refetchOnWindowFocus: false,
  // Each read asks the provider itself; a refusal would be the same three times over.
  retry: false
})

/** What the provider answers about one integration's webhooks. */
export const useWebhookStatus = (workspaceId: string, integrationId: string) =>
  useQuery(statusQuery(workspaceId, integrationId))

/** The same for several, in the order of the ids: one read each, shared with useWebhookStatus. */
export const useWebhookStatuses = (workspaceId: string, integrationIds: readonly string[]) =>
  useQueries({ queries: integrationIds.map((id) => statusQuery(workspaceId, id)) })

/** Registers the default events, and puts the answer wherever the status is shown. */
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
    onSuccess: (status, integrationId) =>
      queryClient.setQueryData(statusQuery(workspaceId, integrationId).queryKey, status)
  })
}
