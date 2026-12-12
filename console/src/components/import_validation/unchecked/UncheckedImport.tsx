import { useEffect, useRef } from 'react'
import { Link } from '@tanstack/react-router'
import { Button } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { ArrowLeft } from 'lucide-react'
import { formatCount } from '../../../lib/format'
import { joinNames } from '../job/labels'
import { startedByName } from '../jobDisplay'
import { Notice } from '../Notice'
import { formatClock, formatDayAndClock, isSameDay } from '../time'
import { LeaveGuard } from './LeaveGuard'
import { NotAddedList } from './NotAddedList'
import { ResumeNotice } from './ResumeNotice'
import { RunProgress } from './RunProgress'
import { TwoSteps } from './TwoSteps'
import { isActive, type RunStatus, type UncheckedRun } from './useUncheckedImport'

const CHIP: Record<RunStatus, string> = {
  running: 'border-[#91caff] bg-[#e6f4ff] text-[#0958d9]',
  paused: 'border-[#ffd591] bg-[#fff7e6] text-[#ad4e00]',
  finished: 'border-[#b7eb8f] bg-[#f6ffed] text-[#237804]',
  cancelled: 'border-[#d9d9d9] bg-[#fafafa] text-[#595959]',
  failed: 'border-[#ffa39e] bg-[#fff1f0] text-[#cf1322]'
}

interface UncheckedImportProps {
  workspaceId: string
  timezone: string
  run: UncheckedRun
  /** The names of the lists the people go into. */
  listNames: string[]
  startedBy: string | undefined
  onPause: () => void
  onResume: () => void
  onCancel: () => void
  onClose: () => void
}

/**
 * An import without checks while it runs in this tab, and what it came to. Nothing of it is on a
 * server: a reload ends this page, and the same file chosen again goes on.
 */
export function UncheckedImport({ workspaceId, timezone, run, listNames, startedBy, onPause, onResume, onCancel, onClose }: UncheckedImportProps) {
  const { t, i18n } = useLingui()
  const { file, status } = run
  const active = isActive(status)
  const ended = !active && status !== 'finished'
  // The page under the person has changed: they are taken to its top, where it says what runs.
  const title = useRef<HTMLHeadingElement>(null)
  useEffect(() => title.current?.focus(), [])

  const label: Record<RunStatus, string> = {
    running: t`Running`,
    paused: t`Paused`,
    finished: t`Finished`,
    cancelled: t`Cancelled`,
    failed: t`Stopped`
  }
  const listsText = joinNames(listNames, i18n.locale)
  const startedIso = new Date(run.startedAt).toISOString()
  const started = formatDayAndClock(startedIso, timezone)
  const by = startedByName(startedBy)
  const parts = [t`Without checks`]
  if (listsText !== '') parts.push(t`into ${listsText}`)
  parts.push(by !== '' ? t`started ${started} by ${by}` : t`started ${started}`)
  if (run.endedAt !== null) {
    const endedIso = new Date(run.endedAt).toISOString()
    const at = isSameDay(startedIso, endedIso, timezone) ? formatClock(endedIso, timezone) : formatDayAndClock(endedIso, timezone)
    parts.push(t`finished ${at}`)
  }

  // Nothing is saved before the first answer: until then there is no row to go on from.
  const nothingYet = run.row === 0
  const nextRow = run.row + 1
  const row = formatCount(nextRow)

  return (
    <div className="flex flex-col gap-6" data-testid="unchecked-import">
      <LeaveGuard active={active} nextRow={nextRow} isPaste={file.isPaste} />
      <div className="flex flex-col gap-2">
        <Link
          to="/console/workspace/$workspaceId/contacts/import"
          params={{ workspaceId }}
          className="inline-flex items-center gap-1.5 self-start text-sm leading-[22px] !font-normal !text-[#7763f1]"
          data-testid="back-to-imports"
        >
          <ArrowLeft aria-hidden size={14} strokeWidth={2} />
          {t`Imports`}
        </Link>
        <div className="flex flex-col gap-3 md:flex-row md:items-center">
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-2">
            <h1
              ref={title}
              tabIndex={-1}
              className="!m-0 min-w-0 break-words !text-2xl !leading-8 font-medium text-[#1e1e1e] outline-none"
              data-testid="run-title"
            >
              {file.fileName}
            </h1>
            <span
              className={`inline-flex h-6 shrink-0 items-center rounded-[4px] border border-solid px-[7px] text-xs leading-[18px] ${CHIP[status]}`}
              data-testid="run-state"
            >
              {label[status]}
            </span>
          </div>
          {status === 'finished' ? null : (
            <div className="flex shrink-0 flex-wrap items-center gap-2">
              {status === 'running' ? (
                <Button onClick={onPause} data-testid="pause-import">
                  {t`Pause`}
                </Button>
              ) : (
                <Button type="primary" onClick={onResume} loading={run.stopping} disabled={run.stopping} data-testid="resume-import">
                  {t`Resume`}
                </Button>
              )}
              {active ? (
                <Button onClick={onCancel} data-testid="cancel-import">
                  {t`Cancel import`}
                </Button>
              ) : (
                <Button onClick={onClose} data-testid="back-to-file">
                  {t`Back to the file`}
                </Button>
              )}
            </div>
          )}
        </div>
        <p className="!m-0 text-sm leading-[22px] text-[#5f6775]" data-testid="run-subtitle">
          {parts.join(' · ')}
        </p>
      </div>

      {active ? (
        <Notice tone="info" icon={false} title={t`Keep this browser tab open`} data-testid="keep-open">
          {file.isPaste
            ? t`This import runs in the tab itself. If you close it, it stops, and everyone already added stays.`
            : nothingYet
              ? t`This import runs in the tab itself. If you close it, it stops; the same file can be started again.`
              : t`This import runs in the tab itself. If you close it, it stops; choose the same file again, with the same list and columns, to go on from row ${row}.`}
        </Notice>
      ) : null}
      {ended ? (
        <Notice
          tone={status === 'failed' ? 'error' : 'info'}
          icon={false}
          title={status === 'failed' ? t`The import stopped` : t`The import is cancelled`}
          data-testid="run-ended"
        >
          {status === 'failed' && run.error ? `${run.error} ` : null}
          {nothingYet ? t`Choose Resume to start the import again.` : t`Choose Resume to go on from row ${row}.`}{' '}
          {file.isPaste || nothingYet ? null : t`In the next 7 days the same file can go on from there too.`}
        </Notice>
      ) : null}

      <RunProgress run={run} />
      <TwoSteps run={run} />
      <ResumeNotice gap={run.gap} />
      <NotAddedList rows={run.notAdded} total={run.counts.rejected + run.counts.failed} ended={status === 'finished'} />
    </div>
  )
}
