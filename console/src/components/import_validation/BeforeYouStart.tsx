import type { ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { Button } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { ExternalLink } from 'lucide-react'
import type {
  EmailValidationStageResult,
  EmailValidationStatusBlock,
  ExistingContactsMode
} from '../../services/api/emailValidation'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { Notice } from './Notice'
import { StatusDot } from './ValidatorStatusChip'
import { classifyValidatorProblem, type ValidatorState } from './jobDisplay'
import type { ImportMode } from './ModeCards'
import { formatClock, formatStarted, isSameDay } from './time'

interface BeforeYouStartProps {
  workspaceId: string
  mode: ImportMode
  status: EmailValidationStatusBlock | undefined
  statusFailed: boolean
  validator: ValidatorState
  /** The stage answer for the file, once the dry run has come back. */
  split: EmailValidationStageResult | undefined
  /** What the import does with people already in the CRM, to word their count. */
  existing: ExistingContactsMode
  /** Import all anyway is chosen: `split` is the server's answer for that choice, with the flag. */
  allAnyway?: boolean
  /** The people the import would stage (`new_rows` of the answer for the choice made). */
  toStage: number | null
  /** The addresses of earlier imports the server checks first. */
  rowsAhead: number
  testing: boolean
  onTestConnection: () => void
  starting: boolean
  startLabel: string
  startDisabled: boolean
  /** Why Start is disabled when nothing else on the page says so. */
  startHint: ReactNode
  startError: string | null
  onStart: () => void
}

function SettingsLink({ workspaceId, children }: { workspaceId: string; children: ReactNode }) {
  return (
    <Link
      to="/console/workspace/$workspaceId/settings/$section"
      params={{ workspaceId, section: 'integrations' }}
      target="_blank"
      rel="noopener noreferrer"
      className="inline-flex items-center gap-1 text-xs leading-[18px] !font-normal !text-[#7763f1]"
    >
      {children}
      <ExternalLink aria-hidden size={12} strokeWidth={2} />
    </Link>
  )
}

/**
 * The panel beside the form: the validator's state, what the import will do, and Start. For a
 * cold import that cannot start (the validator is off, not answering, or not set up) it says why
 * and leaves Start disabled; a warm import is never blocked.
 */
export function BeforeYouStart({
  workspaceId,
  mode,
  status,
  statusFailed,
  validator,
  split,
  existing,
  allAnyway = false,
  toStage,
  rowsAhead,
  testing,
  onTestConnection,
  starting,
  startLabel,
  startDisabled,
  startHint,
  startError,
  onStart
}: BeforeYouStartProps) {
  const { t } = useLingui()
  const timezone = useWorkspaceTimezone(workspaceId)
  const cold = mode === 'cold'

  const lastTest = status?.last_test
  let when = ''
  if (lastTest?.at) {
    const clock = formatClock(lastTest.at, timezone)
    when = isSameDay(lastTest.at, new Date(), timezone)
      ? t`today ${clock}`
      : formatStarted(lastTest.at, timezone)
  }

  const plainProblem = (raw: string | undefined): string => {
    switch (classifyValidatorProblem(raw)) {
      case 'unreachable':
        return t`The validator's address can't be reached`
      case 'refused':
        return t`The validator refused the access token`
      default:
        return t`The validator did not answer`
    }
  }

  let title: string
  let detail: string | null = null
  // The server's own words about a failure: kept behind a Details control, never on the page.
  let rawProblem: string | null = null
  if (statusFailed) {
    title = t`The validator's status could not be read`
  } else if (validator === 'loading') {
    title = t`Checking the validator`
  } else if (validator === 'ok') {
    title = t`Reacher is on and reachable`
    if (lastTest) {
      detail = lastTest.ok ? t`Last test OK · ${when}` : t`Last test failed · ${when}`
    }
  } else if (validator === 'off') {
    title = t`Reacher is switched off`
    detail = t`Switched off in Email validation settings.`
  } else if (validator === 'not_configured') {
    title = t`Reacher is not set up`
    detail = t`No email validation is set up in Email validation settings.`
  } else {
    title = t`Reacher is not answering`
    if (lastTest && !lastTest.ok) {
      const reason = plainProblem(lastTest.error)
      detail = t`Last test: ${reason} · ${when}`
      rawProblem = lastTest.error || null
    } else if (status?.reachable_error) {
      detail = plainProblem(status.reachable_error)
      rawProblem = status.reachable_error
    }
  }

  const blocked = cold && validator !== 'ok' && validator !== 'loading' && !statusFailed
  let blockedTitle = ''
  // What to do depends on why it is blocked: switch it on, set it up, or look at its address.
  let blockedAdvice = ''
  let unlocks = ''
  if (blocked) {
    if (validator === 'off') {
      blockedTitle = t`Cold (verified) cannot start: the validator is switched off`
      blockedAdvice = t`Switch it on in Email validation settings, or choose Warm / known to add the addresses without checks.`
      unlocks = t`Start unlocks as soon as the validator is on and a test succeeds.`
    } else if (validator === 'not_configured') {
      blockedTitle = t`Cold (verified) cannot start: no email validation is set up`
      blockedAdvice = t`Set it up in Email validation settings, or choose Warm / known to add the addresses without checks.`
      unlocks = t`Start unlocks as soon as the validator is set up and a test succeeds.`
    } else {
      blockedTitle = t`Cold (verified) cannot start: Reacher did not answer the last test`
      blockedAdvice = t`Check its address in Email validation settings, or choose Warm / known to add the addresses without checks.`
      unlocks = t`Start unlocks as soon as a test connection succeeds.`
    }
  }
  const canTest = blocked && (validator === 'unreachable' || validator === 'test_failed')

  return (
    <aside
      aria-label={t`Before you start`}
      className="flex w-full shrink-0 flex-col gap-4 rounded-md border border-solid border-[#e5e7eb] bg-white p-4 xl:w-[360px]"
      data-testid="before-you-start"
    >
      <h2 className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">{t`Before you start`}</h2>

      {cold ? (
        <>
          <div className="flex flex-col gap-1.5" data-testid="validator-block">
            <span className="text-xs font-semibold leading-[18px] text-[#5f6775]">{t`Validator`}</span>
            <div className="flex items-center gap-2">
              <StatusDot state={statusFailed ? 'error' : validator} />
              <span className="text-sm font-medium leading-[22px] text-[#1e1e1e]">{title}</span>
            </div>
            {detail ? (
              <span className="text-xs leading-[18px] text-[#5f6775]">{detail}</span>
            ) : null}
            {rawProblem ? (
              <details className="text-xs leading-[18px] text-[#5f6775]" data-testid="validator-details">
                <summary className="cursor-pointer text-[#7763f1]">{t`Details`}</summary>
                <code className="mt-1 block break-words rounded bg-[#f3f4f6] px-2 py-1 text-[11px] leading-4 text-[#4b5563]">
                  {rawProblem}
                </code>
              </details>
            ) : null}
            <SettingsLink workspaceId={workspaceId}>{t`Email validation settings`}</SettingsLink>
          </div>

          {split && toStage !== null ? (
            <>
              <div className="h-px w-full bg-[#f0f0f0]" />
              <div className="flex flex-col gap-1.5" data-testid="this-import">
                <span className="text-xs font-semibold leading-[18px] text-[#5f6775]">{t`This import`}</span>
                <span className="text-sm leading-[22px] text-[#1e1e1e]" data-testid="people-count">
                  {allAnyway
                    ? t`${plural(toStage, {
                        one: '# person will be imported, those already in an import included.',
                        other: '# people will be imported, those already in an import included.'
                      })}`
                    : t`${plural(toStage, {
                        one: '# person is new.',
                        other: '# people are new.'
                      })}`}
                </span>
                {toStage > 0 ? (
                  <>
                    <span className="text-xs leading-[18px] text-[#4b5563]" data-testid="split-provider-note">
                      {t`People at a provider whose checks are off are added without a check. Yahoo and Microsoft start with their checks off.`}
                    </span>
                    <span className="text-xs leading-[18px] text-[#4b5563]" data-testid="split-delivered-note">
                      {t`People we already delivered to need no check.`}
                    </span>
                  </>
                ) : null}
                {rowsAhead > 0 ? (
                  <span className="text-xs leading-[18px] text-[#4b5563]">
                    {t`${plural(rowsAhead, {
                      one: '# address of an earlier import is checked first.',
                      other: '# addresses of earlier imports are checked first.'
                    })}`}
                  </span>
                ) : null}
                {(split.already_in_crm ?? 0) > 0 ? (
                  <span className="text-xs leading-[18px] text-[#4b5563]" data-testid="split-in-crm">
                    {existing === 'skip'
                      ? t`${plural(split.already_in_crm ?? 0, {
                          one: '# person is already in the CRM and is skipped.',
                          other: '# people are already in the CRM and are skipped.'
                        })}`
                      : t`${plural(split.already_in_crm ?? 0, {
                          one: '# person is already in the CRM and is updated.',
                          other: '# people are already in the CRM and are updated.'
                        })}`}
                  </span>
                ) : null}
                {(split.suppressed ?? 0) > 0 ? (
                  <span className="text-xs leading-[18px] text-[#4b5563]" data-testid="split-suppressed">
                    {t`${plural(split.suppressed ?? 0, {
                      one: '# person is suppressed and is refused before any check.',
                      other: '# people are suppressed and are refused before any check.'
                    })}`}
                  </span>
                ) : null}
                {split.unusable > 0 ? (
                  <span className="text-xs leading-[18px] text-[#5f6775]">
                    {t`${plural(split.unusable, {
                      one: '# row has no usable address and is rejected.',
                      other: '# rows have no usable address and are rejected.'
                    })}`}
                  </span>
                ) : null}
              </div>
            </>
          ) : null}
        </>
      ) : (
        <p className="!m-0 text-xs leading-[18px] text-[#4b5563]" data-testid="warm-note">
          {t`Warm / known adds the rows as they are read, in this browser, with no checks. Keep this tab open until it finishes.`}
        </p>
      )}

      <div className="h-px w-full bg-[#f0f0f0]" />

      {blocked ? (
        <>
          <Notice tone="error" title={blockedTitle} data-testid="notice-start-blocked">
            {blockedAdvice}
          </Notice>
          {canTest ? (
            <Button block loading={testing} onClick={onTestConnection} data-testid="test-connection">
              {t`Test connection`}
            </Button>
          ) : null}
        </>
      ) : null}

      {startError ? (
        <Notice tone="error" title={t`The import could not be started`}>
          {startError}
        </Notice>
      ) : null}

      <Button
        type="primary"
        block
        loading={starting}
        disabled={startDisabled}
        onClick={onStart}
        className="disabled:!bg-[#7763f1] disabled:!text-white disabled:opacity-50"
        data-testid="start-import"
      >
        {startLabel}
      </Button>
      <p className="!m-0 text-xs leading-[18px] text-[#5f6775]" data-testid="start-hint">
        {blocked
          ? unlocks
          : startDisabled
            ? startHint
            : cold
              ? t`You can close this page. The import keeps running and shows under Imports.`
              : t`This import runs in this browser tab. Keep it open until it finishes.`}
      </p>
    </aside>
  )
}
