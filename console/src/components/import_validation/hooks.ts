import { useEffect, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import {
  getEmailValidationStatus,
  listEmailValidationJobs,
  type EmailValidationJob,
  type EmailValidationStatusBlock
} from '../../services/api/emailValidation'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { listsApi } from '../../services/api/list'
import type { List } from '../../services/api/types'
import { formatClock, formatDayAndClock, isSameDay } from './time'

/** How often a running import is read again: one small request, while something runs. */
export const POLL_MS = 5000

/** How many imports the history reads: the server's own default. */
export const HISTORY_LIMIT = 50

export const importQueryKeys = {
  status: (workspaceId: string) => ['email-validation-status', workspaceId] as const,
  jobs: (workspaceId: string) => ['email-validation-jobs', workspaceId, 'upload'] as const,
  lists: (workspaceId: string) => ['import-lists', workspaceId] as const
}

/** True while the tab is on screen. Polling stops with it and starts again when it returns. */
export function usePageVisible(): boolean {
  const [visible, setVisible] = useState(() => typeof document === 'undefined' || !document.hidden)
  useEffect(() => {
    const onChange = () => setVisible(!document.hidden)
    document.addEventListener('visibilitychange', onChange)
    return () => document.removeEventListener('visibilitychange', onChange)
  }, [])
  return visible
}

/** True when at least one of the jobs is moving: the only time the history is read on a timer. */
export function anyRunning(jobs: ReadonlyArray<Pick<EmailValidationJob, 'state'>> | undefined): boolean {
  return (jobs ?? []).some((job) => job.state === 'running')
}

/**
 * The refresh interval for the history: every few seconds while an import runs and the tab is
 * visible, never otherwise.
 */
export function pollInterval(
  jobs: ReadonlyArray<Pick<EmailValidationJob, 'state'>> | undefined,
  visible: boolean
): number | false {
  return visible && anyRunning(jobs) ? POLL_MS : false
}

/**
 * The validator's status block. Read when the page opens and when it is asked for again, never on
 * a timer: the server caches its reachability answer for a few minutes anyway.
 */
export function useValidatorStatus(workspaceId: string) {
  return useQuery<EmailValidationStatusBlock>({
    queryKey: importQueryKeys.status(workspaceId),
    queryFn: () => getEmailValidationStatus(workspaceId),
    staleTime: 60_000,
    retry: false
  })
}

/** The history of uploads. One request for all the imports, never one per row. */
export function useImportJobs(workspaceId: string) {
  const visible = usePageVisible()
  return useQuery<EmailValidationJob[]>({
    queryKey: importQueryKeys.jobs(workspaceId),
    queryFn: () => listEmailValidationJobs(workspaceId, { kind: 'upload', limit: HISTORY_LIMIT }),
    refetchInterval: (query) => pollInterval(query.state.data, visible),
    refetchIntervalInBackground: false,
    // Back on screen after a stretch in the background: read it now, not at the next tick.
    refetchOnMount: 'always',
    retry: false
  })
}

/** The workspace's lists, by id, for the List column and the list choice. */
export function useImportLists(workspaceId: string) {
  return useQuery<List[]>({
    queryKey: importQueryKeys.lists(workspaceId),
    queryFn: async () => (await listsApi.list({ workspace_id: workspaceId })).lists ?? [],
    staleTime: 60_000
  })
}

/**
 * The time of the validator's last test, as it reads in a sentence: the clock time for today, the
 * day and the clock time for an earlier day, on the workspace's clock. Null when it never ran.
 */
export function useLastTestTime(
  workspaceId: string,
  status: EmailValidationStatusBlock | undefined
): string | null {
  const timezone = useWorkspaceTimezone(workspaceId)
  const at = status?.last_test?.at
  if (!at) return null
  return isSameDay(at, new Date(), timezone) ? formatClock(at, timezone) : formatDayAndClock(at, timezone)
}
