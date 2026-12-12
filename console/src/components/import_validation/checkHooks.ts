import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { listEmailValidationJobs, type EmailValidationJob } from '../../services/api/emailValidation'
import {
  getEmailValidationJob,
  getEmailValidationTotals,
  listEmailValidationJobRows,
  type EmailValidationJobStatus,
  type EmailValidationRowsPage,
  type EmailValidationTotals
} from '../../services/api/emailValidationChecks'
import { FILTER_STATES, type RowFilter } from './checkDisplay'
import { HISTORY_LIMIT, POLL_MS, pollInterval, usePageVisible } from './hooks'

/** How many rows one page of the results holds. */
export const ROWS_PAGE = 100

/** The days the totals cover. */
export const TOTALS_DAYS = 30

export const checkQueryKeys = {
  jobs: (workspaceId: string) => ['email-validation-jobs', workspaceId, 'check'] as const,
  job: (workspaceId: string, jobId: string) => ['email-validation-job', workspaceId, jobId] as const,
  // The rows carry addresses: their key is the job and the filter, never an address.
  rows: (workspaceId: string, jobId: string) => ['email-validation-rows', workspaceId, jobId] as const,
  totals: (workspaceId: string) => ['email-validation-totals', workspaceId, TOTALS_DAYS] as const
}

/**
 * The earlier checks, newest first. One request for all of them; read again every few seconds only
 * while one of them runs and the tab is on screen.
 */
export function useCheckJobs(workspaceId: string) {
  const visible = usePageVisible()
  return useQuery<EmailValidationJob[]>({
    queryKey: checkQueryKeys.jobs(workspaceId),
    queryFn: () => listEmailValidationJobs(workspaceId, { kind: 'check', limit: HISTORY_LIMIT }),
    refetchInterval: (query) => pollInterval(query.state.data, visible),
    refetchIntervalInBackground: false,
    refetchOnMount: 'always',
    retry: false
  })
}

/**
 * One check: its counters, state and the server's estimate. The one small call that is repeated,
 * about every 5 s, only while the check runs and the tab is on screen.
 */
export function useCheckJob(workspaceId: string, jobId: string) {
  const visible = usePageVisible()
  return useQuery<EmailValidationJobStatus>({
    queryKey: checkQueryKeys.job(workspaceId, jobId),
    queryFn: () => getEmailValidationJob(workspaceId, jobId),
    refetchInterval: (query) => (visible && query.state.data?.job.state === 'running' ? POLL_MS : false),
    refetchIntervalInBackground: false,
    refetchOnMount: 'always',
    retry: false
  })
}

/**
 * The rows of a check, a page at a time, narrowed to a group. Read only when asked (`enabled`) and
 * never on a timer. The addresses are not kept once the table is left.
 */
export function useCheckRows(workspaceId: string, jobId: string, filter: RowFilter, enabled: boolean) {
  return useInfiniteQuery<EmailValidationRowsPage, Error>({
    queryKey: [...checkQueryKeys.rows(workspaceId, jobId), filter],
    enabled,
    initialPageParam: 0,
    queryFn: ({ pageParam }) =>
      listEmailValidationJobRows(workspaceId, jobId, {
        afterId: pageParam as number,
        limit: ROWS_PAGE,
        states: FILTER_STATES[filter]
      }),
    getNextPageParam: (last) => (last.rows.length >= ROWS_PAGE && last.next_after_id > 0 ? last.next_after_id : undefined),
    gcTime: 0,
    refetchOnWindowFocus: false,
    retry: false
  })
}

/** What was passed, rejected and not checked over the last days. Read when the tab opens, never on a timer. */
export function useValidationTotals(workspaceId: string) {
  return useQuery<EmailValidationTotals>({
    queryKey: checkQueryKeys.totals(workspaceId),
    queryFn: () => getEmailValidationTotals(workspaceId, TOTALS_DAYS),
    staleTime: 60_000,
    refetchOnMount: 'always',
    retry: false
  })
}
