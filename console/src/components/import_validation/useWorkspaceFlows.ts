import { useQuery } from '@tanstack/react-query'
import { automationApi, type Automation } from '../../services/api/automation'

export const flowsQueryKey = (workspaceId: string) => ['import-flows', workspaceId] as const

/**
 * Every automation of the workspace, for the start page to say which flows an import starts. All of
 * them in one call (the server's limit 0 means no limit), each with its trigger and its status.
 */
export function useWorkspaceFlows(workspaceId: string) {
  return useQuery<Automation[]>({
    queryKey: flowsQueryKey(workspaceId),
    queryFn: async () => (await automationApi.list({ workspace_id: workspaceId })).automations ?? [],
    staleTime: 30_000,
    retry: false
  })
}
