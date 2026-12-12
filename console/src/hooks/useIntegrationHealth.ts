import { useQuery } from '@tanstack/react-query'
import { ApiError } from '../services/api/errors'
import { workspaceService } from '../services/api/workspace'
import type { SendsRead } from '../components/settings/sendingHealth'

const isRefusal = (error: unknown): boolean =>
  error instanceof ApiError && [401, 403, 404].includes(error.status)

/**
 * What every email integration sent and failed to send, as one read for all of them. It is
 * read again each minute while the page is in sight: the server counts in memory, so the read
 * asks no provider and no large table. Answers a function: the sends of one integration.
 */
export function useIntegrationHealth(workspaceId: string): (integrationId: string) => SendsRead {
  const { data, isError, error } = useQuery({
    queryKey: ['integration-health', workspaceId] as const,
    queryFn: () => workspaceService.integrationHealth(workspaceId),
    staleTime: 30000,
    // A server without the route, or one that refuses this person, answers the same every
    // minute. Any other failure, such as a restart, passes: the next minute reads again.
    refetchInterval: (query) => (isRefusal(query.state.error) ? false : 60000),
    refetchOnWindowFocus: false,
    retry: false
  })
  return (integrationId) => {
    // A failed read first: the last good answer is no longer known to be true.
    if (isError) {
      return { state: error instanceof ApiError && error.status === 404 ? 'unsupported' : 'failed' }
    }
    if (!data) return { state: 'loading' }
    const entry = data.integrations[integrationId]
    // An integration added after the read: the next one names it.
    return entry ? { state: 'read', since: data.since, entry } : { state: 'loading' }
  }
}
