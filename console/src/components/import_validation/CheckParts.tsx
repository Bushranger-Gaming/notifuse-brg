import type { ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { ExternalLink } from 'lucide-react'
import { barSegments, type BarSegment, type RowTone } from './checkDisplay'
import type { EmailValidationJobCounts } from '../../services/api/emailValidation'

/** The dot colours of a row's result. */
const TONE_DOT: Record<RowTone, string> = {
  passed: 'bg-[#52c41a]',
  delivered: 'bg-[#bfbfbf]',
  skipped: 'bg-[#bfbfbf]',
  rejected: 'bg-[#ff4d4f]',
  not_checked: 'bg-[#faad14]',
  retry: 'bg-[#fa8c16]',
  waiting: 'bg-[#1677ff]',
  cancelled: 'bg-[#bfbfbf]'
}

/** A result's coloured dot and its words. The colour is never the only sign: the words are always there. */
export function ToneLabel({ tone, children }: { tone: RowTone; children: ReactNode }) {
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
      <span aria-hidden className={`inline-block size-2 shrink-0 rounded-full ${TONE_DOT[tone]}`} />
      <span>{children}</span>
    </span>
  )
}

/** The link to the integration's settings, where the connection test lives. It opens in a new tab so a half-filled page is not lost. */
export function SettingsLink({ workspaceId, children }: { workspaceId: string; children: ReactNode }) {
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

const SEGMENT_COLOR: Record<BarSegment['key'], string> = {
  passed: 'bg-[#52c41a]',
  delivered: 'bg-[#bfbfbf]',
  not_checked: 'bg-[#faad14]',
  rejected: 'bg-[#ff4d4f]'
}

/**
 * The bar over a check's addresses: passed, already delivered, not checked and rejected side by
 * side, the rest empty. It is the progress bar of the page: its value is how many addresses are
 * decided, and the colours only split them.
 */
export function CountsBar({
  counts,
  percent,
  label
}: {
  counts: EmailValidationJobCounts
  percent: number
  label: string
}) {
  const segments = barSegments(counts)
  return (
    <div
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={percent}
      className="flex h-2 w-full overflow-hidden rounded-sm bg-[#f0f0f0]"
      data-testid="counts-bar"
    >
      {segments.map((segment) => (
        <div
          key={segment.key}
          className={`h-full ${SEGMENT_COLOR[segment.key]}`}
          style={{ width: `${segment.percent}%` }}
        />
      ))}
    </div>
  )
}

/** One figure of a summary: what it is, the number, and a line under it. */
export function Figure({
  label,
  value,
  sub,
  dot,
  testId
}: {
  label: string
  value: string
  sub?: string
  /** The dot colour class in front of the label. */
  dot?: string
  testId?: string
}) {
  return (
    <div className="flex min-w-0 flex-col gap-1" data-testid={testId}>
      <span className="flex items-center gap-1.5 text-xs leading-[18px] text-[#5f6775]">
        {dot ? <span aria-hidden className={`inline-block size-2 shrink-0 rounded-full ${dot}`} /> : null}
        {label}
      </span>
      <span className="text-[24px] font-medium leading-8 tabular-nums text-[#1e1e1e]">{value}</span>
      {sub ? <span className="text-xs leading-[18px] text-[#5f6775]">{sub}</span> : null}
    </div>
  )
}

/** The white box every section of the two tabs sits in. */
export function Card({
  title,
  description,
  children,
  testId,
  className = ''
}: {
  title?: ReactNode
  description?: ReactNode
  children: ReactNode
  testId?: string
  className?: string
}) {
  return (
    <section
      className={`flex min-w-0 flex-col gap-3 rounded-md border border-solid border-[#e5e7eb] bg-white p-4 ${className}`}
      data-testid={testId}
    >
      {title ? (
        <div className="flex flex-col gap-0.5">
          <h2 className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">{title}</h2>
          {description ? <p className="!m-0 text-xs leading-[18px] text-[#5f6775]">{description}</p> : null}
        </div>
      ) : null}
      {children}
    </section>
  )
}
