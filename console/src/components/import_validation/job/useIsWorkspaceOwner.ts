import { useQuery } from '@tanstack/react-query'
import { useAuth } from '../../../contexts/AuthContext'
import { isRootUser } from '../../../services/api/auth'
import { workspaceService } from '../../../services/api/workspace'

export interface WorkspaceOwnerAnswer {
  /** True once it is known whether the signed-in user may act as a workspace owner. */
  known: boolean
  isOwner: boolean
}

/**
 * Whether the signed-in user is an owner of the workspace, the way the server decides it for the
 * actions only an owner may take: a member whose role is owner, or the platform admin, who is an
 * owner of every workspace. Reads the same members list (and the same cache entry) as the audit log
 * tab; it asks only when `enabled`, so a page that has nothing for an owner to do does not ask.
 * A list that cannot be read counts as "not an owner": the button hides, the sentence stays.
 */
export function useIsWorkspaceOwner(workspaceId: string, enabled: boolean): WorkspaceOwnerAnswer {
  const { user } = useAuth()
  const root = isRootUser(user?.email)
  const { data, isLoading } = useQuery({
    queryKey: ['workspace-members', workspaceId],
    queryFn: () => workspaceService.getMembers(workspaceId),
    enabled: enabled && Boolean(user) && !root,
    staleTime: 60_000
  })
  if (root) return { known: true, isOwner: true }
  if (!enabled) return { known: false, isOwner: false }
  if (!user) return { known: true, isOwner: false }
  if (isLoading) return { known: false, isOwner: false }
  const member = data?.members.find((candidate) => candidate.user_id === user.id)
  return { known: true, isOwner: member?.role === 'owner' }
}
