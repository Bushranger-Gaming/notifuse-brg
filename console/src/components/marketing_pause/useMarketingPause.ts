import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { marketingPauseApi, type MarketingPause } from '../../services/api/marketingPause'

const marketingPauseKey = (workspaceId: string) => ['marketing-pause', workspaceId] as const

/**
 * Whether all marketing of the workspace is paused. Every page asks, once a minute and when the tab
 * comes back, so a pause somebody else made shows on a page that was open already.
 */
export function useMarketingPause(workspaceId: string) {
  return useQuery({
    queryKey: marketingPauseKey(workspaceId),
    queryFn: () => marketingPauseApi.get(workspaceId),
    refetchInterval: 60_000,
    refetchOnWindowFocus: true,
    staleTime: 10_000,
    // A server from before the switch has no such route: it is not asked over and over within a minute
    retry: false
  })
}

/** Switches the pause on or off; every page of this tab knows at once. */
export function useSetMarketingPause(workspaceId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: ({ on, reason }: { on: boolean; reason?: string }) => marketingPauseApi.set(workspaceId, on, reason),
    onSuccess: async (pause: MarketingPause) => {
      // An answer asked for before the switch must not put the old state back
      await queryClient.cancelQueries({ queryKey: marketingPauseKey(workspaceId) })
      queryClient.setQueryData(marketingPauseKey(workspaceId), pause)
      // The pages of flows, broadcasts and senders say what holds them
      for (const key of ['broadcasts', 'automations', 'sender-domains']) {
        void queryClient.invalidateQueries({ queryKey: [key, workspaceId] })
      }
    }
  })
}
