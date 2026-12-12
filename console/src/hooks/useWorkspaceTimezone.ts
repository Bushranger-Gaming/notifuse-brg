import { useCallback, useSyncExternalStore } from 'react'
import { useAuth } from '../contexts/AuthContext'
import {
  getSessionTimezone,
  resolveWorkspaceTimezone,
  setSessionTimezone,
  subscribeSessionTimezones
} from '../lib/workspaceTimezone'

/**
 * The zone a page shows for a workspace: the workspace's timezone setting, else the
 * browser's zone when the workspace has none, else UTC. Every date a page displays or
 * defaults, and the default of every timezone picker, comes from here (never from the
 * browser directly).
 */
export function useWorkspaceTimezone(workspaceId: string | undefined): string {
  const { workspaces } = useAuth()
  const workspace = workspaces.find((candidate) => candidate.id === workspaceId)
  return resolveWorkspaceTimezone(workspace?.settings?.timezone)
}

export interface SessionTimezone {
  /** What the page shows now: the zone picked this visit, else the workspace's. */
  timezone: string
  /** The workspace's own zone, which `timezone` returns to on a reload. */
  workspaceTimezone: string
  /** Switches the zone for this visit. Kept in memory only, never persisted. */
  setTimezone: (timezone: string) => void
}

/**
 * For a page with a timezone picker: starts on the workspace's zone, and a pick holds until
 * the page is reloaded (it is kept in memory, so it also survives moving between pages).
 */
export function useSessionTimezone(workspaceId: string | undefined): SessionTimezone {
  const workspaceTimezone = useWorkspaceTimezone(workspaceId)
  const picked = useSyncExternalStore(
    subscribeSessionTimezones,
    () => getSessionTimezone(workspaceId),
    () => undefined
  )
  const setTimezone = useCallback(
    (timezone: string) => {
      if (workspaceId) setSessionTimezone(workspaceId, timezone)
    },
    [workspaceId]
  )
  return { timezone: picked ?? workspaceTimezone, workspaceTimezone, setTimezone }
}
