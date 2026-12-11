import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { senderDomainService, UpdateSenderDomainRequest } from '../services/api/senderDomains'

export const senderDomainsQueryKey = (workspaceId: string | undefined) =>
  ['sender-domains', workspaceId] as const

/** Every sending domain of the workspace, with its record, its users and its last 24 hours. */
export function useSenderDomains(workspaceId: string | undefined) {
  return useQuery({
    queryKey: senderDomainsQueryKey(workspaceId),
    queryFn: () => senderDomainService.list(workspaceId ?? ''),
    enabled: Boolean(workspaceId),
    staleTime: 60000,
    refetchOnWindowFocus: false,
    // No retries: a member who may not read the workspace is answered 403 every time, and
    // retrying would send three more refusals per page load.
    retry: false
  })
}

/** Writes the fields a request names of one domain, and refreshes the page's list. */
export function useUpdateSenderDomain(workspaceId: string | undefined) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (data: Omit<UpdateSenderDomainRequest, 'workspace_id'>) =>
      senderDomainService.update({ ...data, workspace_id: workspaceId ?? '' }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: senderDomainsQueryKey(workspaceId) })
    }
  })
}
