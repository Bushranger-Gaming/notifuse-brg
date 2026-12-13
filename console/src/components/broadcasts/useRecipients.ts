import { useQuery } from '@tanstack/react-query'
import { broadcastApi } from '../../services/api/broadcast'

/** How many people the broadcast goes to now, asked again each time the question is opened. */
export function useRecipients(workspaceId: string, broadcastId: string | undefined, open: boolean) {
  return useQuery({
    queryKey: ['broadcast-recipients', workspaceId, broadcastId],
    queryFn: async () => (await broadcastApi.recipients(workspaceId, broadcastId ?? '')).recipients,
    enabled: open && Boolean(broadcastId),
    staleTime: 0,
    gcTime: 0,
    retry: false
  })
}
