import { Alert, Button } from 'antd'
import { useLingui } from '@lingui/react/macro'

/** The cause of a failed call, as a line a person can read; nothing when there is none. */
function errorText(error: unknown): string | undefined {
  if (!error) return undefined
  if (error instanceof Error) return error.message || undefined
  if (typeof error === 'string') return error || undefined
  return String(error)
}

interface ErrorAlertProps {
  /** What could not be done, e.g. "Could not load automations". */
  title: string
  /** The failure, shown under the title as the cause. */
  error?: unknown
  /** Runs the failed call again. Without it the alert has no Retry button. */
  onRetry?: () => void
  /** True while the retry is in flight. */
  retrying?: boolean
  className?: string
}

/**
 * The one way a failed load is shown: what failed, why, and a Retry. A failure must
 * never fall through to an empty table, which on a monitoring page reads as "nothing
 * to report".
 */
export function ErrorAlert({ title, error, onRetry, retrying, className }: ErrorAlertProps) {
  const { t } = useLingui()
  return (
    <Alert
      type="error"
      showIcon
      className={className}
      title={title}
      description={errorText(error)}
      action={
        onRetry ? (
          <Button size="small" loading={retrying} onClick={onRetry}>
            {t`Retry`}
          </Button>
        ) : undefined
      }
    />
  )
}
