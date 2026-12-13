import { useState, type ReactNode } from 'react'
import { Link, useParams } from '@tanstack/react-router'
import { Button, Skeleton } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { ArrowLeft } from 'lucide-react'
import { ApiError } from '../../../services/api/errors'
import type { EmailValidationJobAction } from '../../../services/api/emailValidationJob'
import { useWorkspaceTimezone } from '../../../hooks/useWorkspaceTimezone'
import { formatInTimezone } from '../../../lib/workspaceTimezone'
import { Notice } from '../Notice'
import { useImportLists } from '../hooks'
import { isActive } from '../jobDisplay'
import { Downloads } from './Downloads'
import { JobHeader } from './JobHeader'
import { JobNotices } from './JobNotices'
import { JobSettings } from './JobSettings'
import { JobSummary } from './JobSummary'
import { LiveFeed } from './LiveFeed'
import { NobodyAdded } from './NobodyAdded'
import { RejectsByReason } from './RejectsByReason'
import { WaitingProviders } from './WaitingProviders'
import { useJobAction, useJobFeed, useJobStatus } from './jobHooks'
import { jobFigures, microsoftHeld, onlyMicrosoftLeft } from './jobPage'
import { joinNames } from './labels'

type ProblemKind = 'notFound' | 'forbidden' | 'failed'

function problemKind(error: unknown): ProblemKind {
  if (error instanceof ApiError) {
    if (error.status === 404) return 'notFound'
    if (error.status === 403) return 'forbidden'
  }
  return 'failed'
}

function BackToImports({ workspaceId }: { workspaceId: string }) {
  const { t } = useLingui()
  return (
    <Link
      to="/console/workspace/$workspaceId/contacts/import"
      params={{ workspaceId }}
      className="inline-flex items-center gap-1.5 self-start text-sm leading-[22px] !font-normal !text-[#7763f1]"
      data-testid="back-to-imports"
    >
      <ArrowLeft aria-hidden size={14} strokeWidth={2} />
      {t`Imports`}
    </Link>
  )
}

/** The page when the job itself could not be read: it does not exist, it may not be seen, or the read failed. */
function JobProblem({
  workspaceId,
  kind,
  detail,
  onRetry
}: {
  workspaceId: string
  kind: ProblemKind
  detail: string
  onRetry: () => void
}) {
  const { t } = useLingui()
  return (
    <div className="flex max-w-[720px] flex-col gap-4" data-testid={`job-problem-${kind}`}>
      <BackToImports workspaceId={workspaceId} />
      {kind === 'notFound' ? (
        <Notice tone="warn" title={t`This import does not exist`}>
          {t`It may have been removed, or the link is wrong. Go back to Imports to find the one you want.`}
        </Notice>
      ) : kind === 'forbidden' ? (
        <Notice tone="error" title={t`You cannot see this import`}>
          {detail}
          {detail ? ' ' : ''}
          {t`Ask a workspace owner for read access to contacts.`}
        </Notice>
      ) : (
        <Notice
          tone="error"
          title={t`The import could not be loaded`}
          actions={
            <Button size="small" onClick={onRetry}>
              {t`Try again`}
            </Button>
          }
        >
          {detail}
        </Notice>
      )}
    </div>
  )
}

/** Open list: the contacts page, filtered to the list the import added people to. */
function OpenLists({ workspaceId, ids, names }: { workspaceId: string; ids: string[]; names: string[] }) {
  const { t } = useLingui()
  return (
    <>
      {ids.map((id, index) => {
        const name = names[index] ?? id
        return (
          <Link
            key={id}
            to="/console/workspace/$workspaceId/contacts"
            params={{ workspaceId }}
            search={{ list_id: id }}
            // The area's link rules are not layered, so a link wears its colours with !important.
            className="inline-flex h-8 items-center rounded-md !bg-[#7763f1] px-4 text-sm leading-[22px] !font-normal !text-white no-underline hover:!bg-[#6a56e0] hover:!text-white"
            data-testid="open-list"
          >
            {ids.length > 1 ? t`Open ${name}` : t`Open list`}
          </Link>
        )
      })}
    </>
  )
}

/**
 * One import: what it is, how far it is, what became of its addresses and what can be done about
 * it. While it runs it shows a live feed and is read again every few seconds; once it ended it
 * shows the summary and the report. Addresses appear only in the live feed and the report.
 */
export function JobPage() {
  const { workspaceId, jobId } = useParams({
    from: '/console/workspace/$workspaceId/contacts/import/jobs/$jobId'
  })
  // The page of one import starts afresh for each id: browser Back or Forward from one import to another
  // keeps this component, and with it an open "Cancel this import?" question, a pending action and an
  // action error, which would then belong to the wrong import.
  return <JobPageOf key={jobId} workspaceId={workspaceId} jobId={jobId} />
}

function JobPageOf({ workspaceId, jobId }: { workspaceId: string; jobId: string }) {
  const { t, i18n } = useLingui()
  const timezone = useWorkspaceTimezone(workspaceId)
  const query = useJobStatus(workspaceId, jobId)
  const job = query.data?.job
  const feed = useJobFeed(workspaceId, jobId, job)
  const { data: lists, isError: listsFailed } = useImportLists(workspaceId)
  const mutation = useJobAction(workspaceId, jobId)
  const [acting, setActing] = useState<EmailValidationJobAction | null>(null)
  const [actionError, setActionError] = useState<string | null>(null)

  const act = async (action: EmailValidationJobAction): Promise<boolean> => {
    setActionError(null)
    setActing(action)
    try {
      await mutation.mutateAsync(action)
      return true
    } catch (failure) {
      setActionError(
        failure instanceof ApiError && failure.status === 409
          ? t`The import is not in a state where that applies any more. The page now shows where it stands.`
          : failure instanceof Error
            ? failure.message
            : t`The server did not accept it.`
      )
      return false
    } finally {
      setActing(null)
    }
  }

  if (query.isLoading) {
    return (
      <div className="flex flex-col gap-6" data-testid="job-loading" aria-busy="true">
        <BackToImports workspaceId={workspaceId} />
        <Skeleton active paragraph={{ rows: 6 }} />
      </div>
    )
  }

  if (!query.data || !job) {
    return (
      <JobProblem
        workspaceId={workspaceId}
        kind={problemKind(query.error)}
        detail={query.error instanceof Error ? query.error.message : ''}
        onRetry={() => void query.refetch()}
      />
    )
  }

  const figures = jobFigures(job)
  const active = isActive(job)
  const names = new Map((lists ?? []).map((list) => [list.id, list.name]))
  const listNames = lists || listsFailed ? job.list_ids.map((id) => names.get(id) ?? id) : []
  const listsText = joinNames(listNames, i18n.locale)
  const openable = !active && job.kind === 'upload' && figures.added > 0 && job.list_ids.length > 0 && listNames.length > 0

  const lastRead = query.dataUpdatedAt ? formatInTimezone(query.dataUpdatedAt, timezone, 'HH:mm:ss') : ''
  const readFailed: ReactNode = query.isError ? (
    <Notice
      tone="error"
      title={t`The latest numbers could not be read`}
      data-testid="notice-read-failed"
      actions={
        <Button size="small" loading={query.isFetching} onClick={() => void query.refetch()}>
          {t`Try again`}
        </Button>
      }
    >
      {lastRead ? t`Showing the numbers from ${lastRead}.` : ''}{' '}
      {job.state === 'running' ? t`It tries again every few seconds.` : ''}
      {query.error instanceof Error && query.error.message ? ` ${query.error.message}` : ''}
    </Notice>
  ) : null

  const feedFailed = feed.isError && feed.error instanceof Error ? feed.error.message : feed.isError ? t`The server did not answer.` : null

  return (
    <div className="flex flex-col gap-6" data-testid="job-page" data-state={job.state}>
      <JobHeader
        workspaceId={workspaceId}
        job={job}
        figures={figures}
        timezone={timezone}
        listsText={listsText}
        acting={acting}
        actionError={actionError}
        onAction={act}
        extra={
          openable ? <OpenLists workspaceId={workspaceId} ids={job.list_ids} names={listNames} /> : null
        }
      />

      {job.kind === 'upload' && job.state === 'finished' && figures.added === 0 && figures.total > 0 ? (
        <NobodyAdded job={job} figures={figures} />
      ) : null}

      {job.kind === 'check' ? (
        <Notice
          tone="info"
          title={t`This is a check, not an import`}
          data-testid="notice-is-a-check"
          actions={
            <Link
              to="/console/workspace/$workspaceId/contacts/import/check"
              params={{ workspaceId }}
              search={{ job: job.id }}
              className="text-sm leading-[22px] !font-normal !text-[#7763f1]"
              data-testid="open-that-check"
            >
              {t`Open that check`}
            </Link>
          }
        >
          {t`Checks have their own page, with their results and report. This page is for imports.`}
        </Notice>
      ) : null}

      {readFailed}
      {active ? (
        <JobNotices workspaceId={workspaceId} job={job} validator={query.data.validator} timezone={timezone} slowLines={false} />
      ) : null}

      <JobSummary
        job={job}
        figures={figures}
        timezone={timezone}
        listsText={listsText}
        otherProvidersOnly={microsoftHeld(job, query.data.validator) && !onlyMicrosoftLeft(job)}
      />

      <WaitingProviders job={job} validator={query.data.validator} timezone={timezone} />

      {active ? (
        <div className="flex flex-col gap-8 lg:flex-row lg:items-start">
          <div className="min-w-0 flex-1">
            <LiveFeed
              rows={feed.data}
              loading={feed.isLoading}
              failed={feedFailed}
              onRetry={() => void feed.refetch()}
              timezone={timezone}
            />
          </div>
          <div className="flex w-full shrink-0 flex-col gap-8 lg:w-[360px]">
            <RejectsByReason job={job} figures={figures} active />
            <JobSettings job={job} validator={query.data.validator} timezone={timezone} listsText={listsText} />
          </div>
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-8 lg:grid-cols-[minmax(0,1fr)_420px] lg:items-start">
          <Downloads workspaceId={workspaceId} job={job} total={figures.total} rejected={figures.rejected} />
          <RejectsByReason job={job} figures={figures} active={false} />
        </div>
      )}
    </div>
  )
}
