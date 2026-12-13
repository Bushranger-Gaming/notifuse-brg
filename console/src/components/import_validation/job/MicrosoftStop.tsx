import { useEffect, useId, useRef, useState, type RefObject } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Button, message } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import {
  restartEmailValidationMicrosoftLane,
  type EmailValidationLaneStop
} from '../../../services/api/emailValidationJob'
import { ApiError } from '../../../services/api/errors'
import { Notice } from '../Notice'
import { formatDayAndClock } from '../time'
import { jobQueryKeys } from './jobHooks'
import { RESTART_REASON_MIN, reasonLength, restartedByName } from './jobPage'
import { useLaneResumes, useLaneWhy } from './microsoftLane'
import { useIsWorkspaceOwner } from './useIsWorkspaceOwner'

interface RestartPanelProps {
  workspaceId: string
  jobId: string
  /** Close the question without starting anything; the page puts focus back on the button. */
  onClose: () => void
  /** The server took the answer (or said the checks run already): the page was read again. */
  onSettled: () => void
}

/**
 * The question before the Microsoft checks are started again: what happens, and why the owner does it
 * (at least ten characters, kept with the stop). Focus goes into the reason field when it opens,
 * Escape closes it, and a second click while the request is out does nothing.
 */
function RestartPanel({ workspaceId, jobId, onClose, onSettled }: RestartPanelProps) {
  const { t } = useLingui()
  const queryClient = useQueryClient()
  const titleId = useId()
  const textId = useId()
  const fieldId = useId()
  const hintId = useId()
  const field = useRef<HTMLTextAreaElement>(null)
  // A ref as well as state: two clicks in one tick both see the state of the render they came from.
  const sending = useRef(false)
  const [reason, setReason] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    field.current?.focus()
  }, [])

  const length = reasonLength(reason)
  const enough = length >= RESTART_REASON_MIN
  const min = RESTART_REASON_MIN

  const send = async () => {
    if (sending.current || !enough) return
    sending.current = true
    setBusy(true)
    setError(null)
    try {
      // Only the way this notice is about: the rest of the mail server's checks, if they stopped too, goes on.
      await restartEmailValidationMicrosoftLane(workspaceId, 'web', reason.trim())
      message.success(t`The Microsoft checks are started again.`)
      await queryClient.invalidateQueries({
        queryKey: jobQueryKeys.job(workspaceId, jobId)
      })
      onSettled()
    } catch (failure) {
      const status = failure instanceof ApiError ? failure.status : 0
      if (status === 409) {
        // Somebody started them in the meantime: read the page again, it shows who and when.
        message.warning(
          t`The Microsoft checks are not stopped any more. The page now shows where they stand.`
        )
        await queryClient.invalidateQueries({
          queryKey: jobQueryKeys.job(workspaceId, jobId)
        })
        onSettled()
      } else if (status === 400) {
        setError(t`The reason needs at least ${min} characters.`)
      } else if (status === 403) {
        setError(t`Only a workspace owner can start the Microsoft checks again.`)
      } else {
        setError(
          failure instanceof Error && failure.message ? failure.message : t`The server did not accept it.`
        )
      }
    } finally {
      sending.current = false
      setBusy(false)
    }
  }

  return (
    <div
      role="dialog"
      aria-labelledby={titleId}
      aria-describedby={textId}
      onKeyDown={(event) => {
        if (event.key === 'Escape' && !sending.current) {
          event.stopPropagation()
          onClose()
        }
      }}
      className="w-full basis-full rounded-md border border-solid border-[#f0f0f0] bg-white p-3"
      data-testid="restart-panel"
    >
      <p id={titleId} className="!m-0 text-sm font-medium leading-[22px] text-[#1e1e1e]">
        {t`Start the Microsoft checks again?`}
      </p>
      <p id={textId} className="!m-0 mt-0.5 text-xs leading-[18px] text-[#4b5563]">
        {t`The checks go on from where they stopped. If Microsoft still does not answer, they stop again. Nobody is lost or rejected either way.`}
      </p>
      <label htmlFor={fieldId} className="mt-3 block text-xs font-medium leading-[18px] text-[#1e1e1e]">
        {t`Why are you starting them again?`}
      </label>
      <textarea
        id={fieldId}
        ref={field}
        rows={2}
        value={reason}
        disabled={busy}
        aria-describedby={hintId}
        onChange={(event) => setReason(event.target.value)}
        className="mt-1 box-border w-full resize-y rounded-md border border-solid border-[#d9d9d9] px-2 py-1 text-sm leading-[22px] text-[#1e1e1e] focus:border-[#7763f1] focus:outline-none"
        data-testid="restart-reason"
      />
      <p id={hintId} className="!m-0 mt-0.5 text-xs leading-[18px] text-[#5f6775]" data-testid="restart-hint">
        {t`At least ${min} characters. It is kept with the stop. ${length} so far.`}
      </p>
      {error ? (
        <p
          role="alert"
          className="!m-0 mt-2 text-xs leading-[18px] text-[#cf1322]"
          data-testid="restart-error"
        >
          {error}
        </p>
      ) : null}
      <div className="mt-3 flex flex-wrap justify-end gap-2">
        <Button size="small" disabled={busy} onClick={onClose} data-testid="restart-keep">
          {t`Keep them stopped`}
        </Button>
        <Button
          size="small"
          type="primary"
          loading={busy}
          disabled={!enough}
          onClick={() => void send()}
          data-testid="restart-confirm"
        >
          {t`Start them again`}
        </Button>
      </div>
    </div>
  )
}

interface MicrosoftStopNoticeProps {
  workspaceId: string
  jobId: string
  lane: EmailValidationLaneStop
  /** The people of this job who still wait for Microsoft. */
  waiting: number
  /** An import or a check: the words say which. */
  kind?: 'upload' | 'check'
  /** An owner also paused Microsoft in the settings: that outlasts the rest of the stopped checks. */
  pausedByHand?: boolean
  /** Everything left is Microsoft's: nothing else is checked while they are stopped. */
  onlyMicrosoft: boolean
  /**
   * The other providers are being checked: the job runs. False when it waits for another reason (the validator is
   * off or does not answer, the daily cap, a queue, a pause, a wait for retries): then nothing else goes on either, and
   * the notice does not say it does.
   */
  otherProvidersGo?: boolean
  /**
   * Another provider than Microsoft has people left to check. Only false when the server says so: where it does not
   * say (an older one), the other providers are taken to go on.
   */
  otherProvidersLeft?: boolean
  /**
   * Some Microsoft people of the job are asked another way: the words, and the button, are then about the checks
   * through the web page and not about Microsoft as a whole, also while the other way is stopped too.
   */
  webPage?: boolean
  /**
   * The people of Microsoft's mail server way go on, so the words name them. Not for a way the console has no name
   * for. Where it is left out, it is the same as `webPage`.
   */
  mailServerGoes?: boolean
  timezone: string
  /** The page was read again after the owner's answer: focus goes to the quiet line. */
  onSettled: () => void
}

/**
 * The Microsoft checks stopped themselves because too many got no answer. Says since when and how
 * many, how many of this import wait, what goes on and that nobody is lost. The workspace owner gets
 * the button to start them before their rest is over.
 */
export function MicrosoftStopNotice({
  workspaceId,
  jobId,
  lane,
  waiting,
  kind = 'upload',
  pausedByHand = false,
  onlyMicrosoft,
  otherProvidersGo = true,
  otherProvidersLeft = true,
  webPage = false,
  mailServerGoes = webPage,
  timezone,
  onSettled
}: MicrosoftStopNoticeProps) {
  const { t } = useLingui()
  const { known, isOwner } = useIsWorkspaceOwner(workspaceId, true)
  const [asking, setAsking] = useState(false)
  const trigger = useRef<HTMLButtonElement>(null)

  const why = useLaneWhy()(lane, timezone, webPage)
  const resumes = useLaneResumes()(lane, timezone, pausedByHand)

  const close = () => {
    setAsking(false)
    trigger.current?.focus()
  }

  // What goes on besides the stopped checks: only what has people is named.
  const goesOn =
    !otherProvidersGo
      ? ''
      : webPage && mailServerGoes
        ? otherProvidersLeft
          ? t`The other providers and the checks at Microsoft's mail server go on.`
          : t`The checks at Microsoft's mail server go on.`
        : otherProvidersLeft
          ? t`The other providers go on.`
          : ''

  const owner = known && isOwner
  return (
    // The question sits beside the notice, not inside it: the notice is a live region, and a form opened
    // inside one would be read out in full.
    <div className="flex flex-col gap-2">
      <Notice
        tone="warn"
        title={webPage ? t`The Microsoft checks through the web page stopped` : t`The Microsoft checks stopped`}
        data-testid="notice-microsoft-stopped"
        actions={
          owner ? (
            <Button
              ref={trigger}
              size="small"
              aria-expanded={asking}
              aria-haspopup="dialog"
              onClick={() => setAsking((open) => !open)}
              data-testid="restart-microsoft"
            >
              {t`Start the Microsoft checks again`}
            </Button>
          ) : null
        }
      >
        <p className="!m-0">
          {why}{' '}
          {waiting > 0
            ? kind === 'check'
              ? webPage
                ? t`${plural(waiting, {
                    one: '# person of this check is waiting for the Microsoft checks through the web page.',
                    other: '# people of this check are waiting for the Microsoft checks through the web page.'
                  })}`
                : t`${plural(waiting, {
                    one: '# person of this check is waiting for Microsoft.',
                    other: '# people of this check are waiting for Microsoft.'
                  })}`
              : webPage
                ? t`${plural(waiting, {
                    one: '# person of this import is waiting for the Microsoft checks through the web page.',
                    other: '# people of this import are waiting for the Microsoft checks through the web page.'
                  })}`
                : t`${plural(waiting, {
                    one: '# person of this import is waiting for Microsoft.',
                    other: '# people of this import are waiting for Microsoft.'
                  })}`
            : ''}{' '}
          {onlyMicrosoft
            ? kind === 'check'
              ? t`Everything left to check is Microsoft's, so the check waits.`
              : t`Everything left to check is Microsoft's, so the import waits.`
            : goesOn}
        </p>
        <p className="!m-0 mt-1">
          {t`Nobody is lost or rejected because of this.`} {resumes}
        </p>
      </Notice>
      {owner && asking ? (
        <RestartPanel
          workspaceId={workspaceId}
          jobId={jobId}
          onClose={close}
          onSettled={() => {
            setAsking(false)
            onSettled()
          }}
        />
      ) : null}
    </div>
  )
}

interface MicrosoftMailStopNoticeProps {
  lane: EmailValidationLaneStop
  /** The people of this job who wait for the mail server way; left out where there is no job (the status tab). */
  waiting?: number
  /** An import or a check: the words say which. */
  kind?: 'upload' | 'check'
  timezone: string
  testId: string
}

/**
 * The checks at Microsoft's mail server stopped themselves. Said where nothing else says why a job waits, and on the
 * validator's status tab. It has no button, because this way goes on by itself after its rest. Says
 * how many people of the job wait for it, when it goes on by itself (nothing where the server gives no time) and that
 * nobody is lost.
 */
export function MicrosoftMailStopNotice({ lane, waiting = 0, kind = 'upload', timezone, testId }: MicrosoftMailStopNoticeProps) {
  const { t } = useLingui()
  const time = lane.resumes_at ? formatDayAndClock(lane.resumes_at, timezone) : ''
  const people =
    waiting > 0
      ? kind === 'check'
        ? t`${plural(waiting, {
            one: '# person of this check is waiting for them.',
            other: '# people of this check are waiting for them.'
          })}`
        : t`${plural(waiting, {
            one: '# person of this import is waiting for them.',
            other: '# people of this import are waiting for them.'
          })}`
      : ''
  const goOn = time ? t`They go on by themselves on ${time} (${timezone}).` : ''
  return (
    <Notice tone="warn" title={t`The checks at Microsoft's mail server stopped`} data-testid={testId}>
      {people || goOn ? <p className="!m-0">{[people, goOn].filter(Boolean).join(' ')}</p> : null}
      <p className={people || goOn ? '!m-0 mt-1' : '!m-0'}>{t`Nobody is lost or rejected because of this.`}</p>
    </Notice>
  )
}

interface RestartedLineProps {
  lane: EmailValidationLaneStop
  timezone: string
  lineRef: RefObject<HTMLParagraphElement>
}

/** One quiet line after the Microsoft checks started again: by themselves, or by whom, when and why. */
export function MicrosoftRestartedLine({ lane, timezone, lineRef }: RestartedLineProps) {
  const { t } = useLingui()
  const by = restartedByName(lane.restarted_by)
  const when = lane.restarted_at ? formatDayAndClock(lane.restarted_at, timezone) : ''
  const reason = (lane.restart_reason ?? '').trim()
  const said = lane.restarted_by === 'automatic'
    ? t`The Microsoft checks went on by themselves on ${when} (${timezone}).`
    : by
    ? t`The Microsoft checks were started again by ${by} on ${when} (${timezone}).`
    : t`The Microsoft checks were started again on ${when} (${timezone}).`
  return (
    <p
      ref={lineRef}
      tabIndex={-1}
      className="!m-0 break-words text-xs leading-[18px] text-[#5f6775] outline-none"
      data-testid="microsoft-restarted"
    >
      {said} {reason ? t`Reason given: ${reason}` : ''}
    </p>
  )
}
