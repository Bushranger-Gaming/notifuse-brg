import { Link } from '@tanstack/react-router'
import { useLingui } from '@lingui/react/macro'
import { ExternalLink } from 'lucide-react'
import { useLastTestTime, useValidatorStatus } from './hooks'
import { validatorState, type ValidatorState } from './jobDisplay'

const DOT: Record<ValidatorState | 'error', string> = {
  loading: 'bg-[#d9d9d9]',
  ok: 'bg-[#52c41a]',
  off: 'bg-[#bfbfbf]',
  not_configured: 'bg-[#bfbfbf]',
  unreachable: 'bg-[#ff4d4f]',
  test_failed: 'bg-[#ff4d4f]',
  error: 'bg-[#bfbfbf]'
}

/** The status dot of the validator: green when it can take an import, red when it is down, grey when off. */
export function StatusDot({ state }: { state: ValidatorState | 'error' }) {
  return <span aria-hidden className={`inline-block size-2 shrink-0 rounded-full ${DOT[state]}`} />
}

/**
 * The validator status chip of the Import and validation area: whether the checker is on and how
 * its last test went. It leads to the Email validation settings, in a new tab so a half-filled
 * page is not lost.
 */
export function ValidatorStatusChip({ workspaceId }: { workspaceId: string }) {
  const { t } = useLingui()
  const { data: status, isError, isLoading } = useValidatorStatus(workspaceId)
  const state = validatorState(status)
  const lastTest = useLastTestTime(workspaceId, status) ?? ''

  let label: string
  let dot: ValidatorState | 'error' = state
  if (isError) {
    label = t`Validator status unavailable`
    dot = 'error'
  } else if (isLoading || state === 'loading') {
    label = t`Checking the validator`
  } else if (state === 'ok') {
    label = status?.last_test
      ? status.last_test.ok
        ? t`Validator on · last test OK ${lastTest}`
        : t`Validator on · last test failed ${lastTest}`
      : t`Validator on`
  } else if (state === 'test_failed') {
    label = t`Validator on · last test failed ${lastTest}`
  } else if (state === 'unreachable') {
    label = t`Validator not answering`
  } else if (state === 'off') {
    label = t`Validator off`
  } else {
    label = t`Validator not set up`
  }

  return (
    <Link
      to="/console/workspace/$workspaceId/settings/$section"
      params={{ workspaceId, section: 'integrations' }}
      target="_blank"
      rel="noopener noreferrer"
      data-testid="validator-chip"
      aria-label={t`${label}. Open the Email validation settings in a new tab`}
      className="inline-flex items-center gap-1.5 rounded-md border border-solid border-[#e5e7eb] bg-white px-2.5 py-1 text-xs leading-[18px] !font-normal !text-[#1e1e1e] no-underline hover:!text-[#1e1e1e]"
    >
      <StatusDot state={dot} />
      <span>{label}</span>
      <ExternalLink aria-hidden size={12} strokeWidth={2} className="shrink-0 text-[#7763f1]" />
    </Link>
  )
}
