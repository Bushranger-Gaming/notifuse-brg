import { useLingui } from '@lingui/react/macro'

/**
 * The server's own words about a failure, behind a Details control and never on the page itself.
 * Nothing is drawn when the server said nothing.
 */
export function ProblemDetails({ raw, testId }: { raw: string | null | undefined; testId?: string }) {
  const { t } = useLingui()
  const words = (raw ?? '').trim()
  if (words === '') return null
  return (
    <details className="text-xs leading-[18px] text-[#5f6775]" data-testid={testId ?? 'problem-details'}>
      <summary className="cursor-pointer text-[#7763f1]">{t`Details`}</summary>
      <code className="mt-1 block break-words rounded bg-[#f3f4f6] px-2 py-1 text-[11px] leading-4 text-[#4b5563]">
        {words}
      </code>
    </details>
  )
}
