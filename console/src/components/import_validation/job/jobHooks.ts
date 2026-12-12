import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  actOnEmailValidationJob,
  getEmailValidationFeed,
  getEmailValidationJob,
  type EmailValidationJobAction,
  type EmailValidationJobStatus,
  type EmailValidationRow
} from '../../../services/api/emailValidationJob'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import { POLL_MS, importQueryKeys, usePageVisible } from '../hooks'
import { isActive } from '../jobDisplay'
import { jobPollInterval } from './jobPage'

export const jobQueryKeys = {
  job: (workspaceId: string, jobId: string) => ['email-validation-job', workspaceId, jobId] as const,
  feed: (workspaceId: string, jobId: string) => ['email-validation-feed', workspaceId, jobId] as const
}

/**
 * One import, read from the one small status request. It is read again every few seconds while
 * the job runs and the tab is on screen, and not at all once the job is paused, finished or
 * cancelled, or while the tab is hidden. A failed read keeps the last numbers and tries again on
 * the next tick.
 */
export function useJobStatus(workspaceId: string, jobId: string) {
  const visible = usePageVisible()
  return useQuery<EmailValidationJobStatus>({
    queryKey: jobQueryKeys.job(workspaceId, jobId),
    queryFn: () => getEmailValidationJob(workspaceId, jobId),
    refetchInterval: (query) => jobPollInterval(query.state.data?.job, visible),
    refetchIntervalInBackground: false,
    refetchOnMount: 'always',
    // Back on the tab after a stretch away: read it again, but only a job that still moves.
    refetchOnWindowFocus: (query) => query.state.data?.job.state === 'running',
    retry: false
  })
}

/**
 * The last 50 decisions of a job, newest first, read while the job runs or is paused: on a timer
 * with the status while it runs, once while it is paused, and never for a job that ended (the
 * server keeps no feed for it).
 */
export function useJobFeed(
  workspaceId: string,
  jobId: string,
  job: Pick<EmailValidationJob, 'state'> | undefined
) {
  const visible = usePageVisible()
  return useQuery<EmailValidationRow[]>({
    queryKey: jobQueryKeys.feed(workspaceId, jobId),
    queryFn: () => getEmailValidationFeed(workspaceId, jobId),
    enabled: Boolean(job && isActive(job)),
    refetchInterval: visible && job?.state === 'running' ? POLL_MS : false,
    refetchIntervalInBackground: false,
    refetchOnMount: 'always',
    refetchOnWindowFocus: false,
    retry: false
  })
}

/**
 * Pause, resume or cancel. Whatever the server answers, the job is read again: a 409 means its
 * state is not the one the page showed.
 */
export function useJobAction(workspaceId: string, jobId: string) {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: (action: EmailValidationJobAction) => actOnEmailValidationJob(action, workspaceId, jobId),
    onSettled: async () => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: jobQueryKeys.job(workspaceId, jobId) }),
        queryClient.invalidateQueries({ queryKey: jobQueryKeys.feed(workspaceId, jobId) }),
        queryClient.invalidateQueries({ queryKey: importQueryKeys.jobs(workspaceId) })
      ])
    }
  })
}
