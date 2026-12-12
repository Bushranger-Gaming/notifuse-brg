import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { Button } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { ArrowLeft } from 'lucide-react'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import type { EmailValidationJobAction } from '../../../services/api/emailValidationJob'
import { Notice } from '../Notice'
import { jobDurationMs, jobStatus, startedByName, type JobStatusKind } from '../jobDisplay'
import { formatDayAndClock } from '../time'
import { CancelConfirm } from './CancelConfirm'
import { jobControls, type JobFigures } from './jobPage'
import { useDurationText, useStatusLabel } from './labels'

const CHIP: Record<JobStatusKind, string> = {
  running: 'border-[#91caff] bg-[#e6f4ff] text-[#0958d9]',
  waiting: 'border-[#91caff] bg-[#e6f4ff] text-[#0958d9]',
  paused: 'border-[#ffd591] bg-[#fff7e6] text-[#ad4e00]',
  finished: 'border-[#b7eb8f] bg-[#f6ffed] text-[#237804]',
  cancelled: 'border-[#d9d9d9] bg-[#fafafa] text-[#595959]'
}

interface JobHeaderProps {
  workspaceId: string
  job: EmailValidationJob
  figures: JobFigures
  timezone: string
  /** The names of the lists the job adds to, as a sentence; empty while the page does not know them. */
  listsText: string
  /** The clock the elapsed time of a finished job counts to; a test passes its own. */
  now?: number
  acting: EmailValidationJobAction | null
  actionError: string | null
  onAction: (action: EmailValidationJobAction) => Promise<boolean>
  /** A link that belongs beside the buttons, such as Open list, for a job that ended. */
  extra?: ReactNode
}

/**
 * The top of the job page: the way back, the file name and its state, one sentence of what the
 * import is, and the buttons the state allows. Cancel asks first and says what stays.
 */
export function JobHeader({
  workspaceId,
  job,
  figures,
  timezone,
  listsText,
  now,
  acting,
  actionError,
  onAction,
  extra
}: JobHeaderProps) {
  const { t } = useLingui()
  const statusLabel = useStatusLabel()
  const durationText = useDurationText()
  const status = jobStatus(job)
  const controls = jobControls(job)
  const check = job.kind === 'check'
  const [confirming, setConfirming] = useState(false)
  const cancelButton = useRef<HTMLButtonElement>(null)
  const title = useRef<HTMLHeadingElement>(null)

  useEffect(() => {
    if (confirming && !controls.cancel) setConfirming(false)
  }, [confirming, controls.cancel])

  const started = formatDayAndClock(job.created_at, timezone)
  const by = startedByName(job.created_by)
  const parts: string[] = [check ? t`Check a list` : t`Cold (verified)`]
  if (!check && listsText !== '') parts.push(t`into ${listsText}`)
  parts.push(by !== '' ? t`started ${started} by ${by}` : t`started ${started}`)
  if (job.finished_at && !controls.cancel) {
    const ended = formatDayAndClock(job.finished_at, timezone)
    const ms = jobDurationMs(job, now ?? Date.now())
    const took = ms === null ? '' : durationText(ms)
    if (status.kind === 'cancelled') {
      parts.push(took !== '' ? t`cancelled ${ended} (${took})` : t`cancelled ${ended}`)
    } else {
      parts.push(took !== '' ? t`finished ${ended} (${took})` : t`finished ${ended}`)
    }
  }

  // Focus goes back to the button the question was asked from; when the cancel went through and
  // the button is gone with the job's state, to the title of the page.
  const keepRunning = () => {
    setConfirming(false)
    cancelButton.current?.focus()
  }
  const confirmCancel = async () => {
    const done = await onAction('cancel')
    if (!done) return
    setConfirming(false)
    title.current?.focus()
  }

  return (
    <div className="relative flex flex-col gap-2" data-testid="job-header">
      <Link
        to="/console/workspace/$workspaceId/contacts/import"
        params={{ workspaceId }}
        className="inline-flex items-center gap-1.5 self-start text-sm leading-[22px] !font-normal !text-[#7763f1]"
        data-testid="back-to-imports"
      >
        <ArrowLeft aria-hidden size={14} strokeWidth={2} />
        {t`Imports`}
      </Link>
      <div className="flex min-w-0 flex-col gap-1.5 md:max-w-[calc(100%-300px)]">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <h1
            ref={title}
            tabIndex={-1}
            className="!m-0 min-w-0 break-words !text-2xl !leading-8 font-medium text-[#1e1e1e] outline-none"
            data-testid="job-title"
          >
            {job.name}
          </h1>
          <span
            className={`inline-flex h-[22px] shrink-0 items-center rounded-[4px] border border-solid px-2 text-xs leading-[18px] ${CHIP[status.kind]}`}
            data-testid="job-state"
          >
            {statusLabel(job)}
          </span>
        </div>
        <p className="!m-0 text-sm leading-[22px] text-[#5f6775]" data-testid="job-subtitle">
          {parts.join(' · ')}
        </p>
      </div>

      {/* Under the subtitle on a narrow screen; in the top corner, level with the way back, on a wide one. */}
      <div className="relative flex shrink-0 flex-col items-start gap-3 md:absolute md:right-0 md:top-0 md:items-end">
        <div className="flex flex-wrap items-center gap-2">
          {extra}
          {controls.pause ? (
            <Button
              loading={acting === 'pause'}
              disabled={acting !== null}
              onClick={() => void onAction('pause')}
              data-testid="pause-import"
            >
              {t`Pause`}
            </Button>
          ) : null}
          {controls.resume ? (
            <Button
              type="primary"
              loading={acting === 'resume'}
              disabled={acting !== null}
              onClick={() => void onAction('resume')}
              data-testid="resume-import"
            >
              {t`Resume`}
            </Button>
          ) : null}
          {controls.cancel ? (
            <Button
              ref={cancelButton}
              aria-expanded={confirming}
              aria-haspopup="dialog"
              disabled={acting !== null && acting !== 'cancel'}
              onClick={() => setConfirming((open) => !open)}
              data-testid="cancel-import"
            >
              {t`Cancel import`}
            </Button>
          ) : null}
        </div>
        {confirming && controls.cancel ? (
          <CancelConfirm
            added={figures.added}
            undecided={figures.undecided}
            approved={figures.approved}
            ready={figures.ready}
            lists={listsText}
            paused={job.state === 'paused'}
            busy={acting === 'cancel'}
            onKeep={keepRunning}
            onConfirm={() => void confirmCancel()}
          />
        ) : null}
      </div>
      {actionError ? (
        <Notice tone="error" title={t`The import could not be changed`} data-testid="action-error">
          {actionError}
        </Notice>
      ) : null}
    </div>
  )
}
