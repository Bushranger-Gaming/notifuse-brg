import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { nightPauseApi, type SetNightPauseRequest } from '../services/api/nightPause'
import { senderDomainsQueryKey } from './useSenderDomains'

export const nightPausesQueryKey = (workspaceId: string | undefined) =>
  ['night-pauses', workspaceId] as const

/**
 * The workspace's night pause and everything that sends with a pause of its own. Any member reads
 * it. A server without the night pause answers 404, and the pages then show nothing of it.
 */
export function useNightPauses(workspaceId: string | undefined, enabled = true) {
  return useQuery({
    queryKey: nightPausesQueryKey(workspaceId),
    queryFn: () => nightPauseApi.list(workspaceId ?? ''),
    enabled: Boolean(workspaceId) && enabled,
    staleTime: 60000,
    refetchOnWindowFocus: false,
    retry: false
  })
}

/** Writes the pause of one sender, flow or broadcast, and refreshes every page that shows it. */
export function useSetNightPause(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (data: Omit<SetNightPauseRequest, 'workspace_id'>) =>
      nightPauseApi.set({ ...data, workspace_id: workspaceId ?? '' }),
    onSuccess: () => {
      for (const queryKey of [
        nightPausesQueryKey(workspaceId),
        senderDomainsQueryKey(workspaceId),
        ['automations', workspaceId],
        ['broadcasts', workspaceId]
      ]) {
        void queryClient.invalidateQueries({ queryKey })
      }
    }
  })
}
