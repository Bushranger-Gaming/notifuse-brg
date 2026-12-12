import { useState } from 'react'
import { Button, Segmented } from 'antd'
import { useLingui } from '@lingui/react/macro'
import type { EmailValidationRow } from '../../../services/api/emailValidationJob'
import { useIsNarrow } from '../../../hooks/useIsNarrow'
import { NO_DATA, formatCount } from '../../../lib/format'
import { formatInTimezone } from '../../../lib/workspaceTimezone'
import { Notice } from '../Notice'
import { feedTone, filterFeed, type FeedFilter, type FeedTone } from './jobPage'
import { useFeedReason } from './reasons'

/** How many entries show before "Show all": the design's screenful. */
export const FEED_PREVIEW = 10

const DOT: Record<FeedTone, string> = {
  safe: 'bg-[#52c41a]',
  risky: 'bg-[#52c41a]',
  delivered: 'bg-[#bfbfbf]',
  leftAlone: 'bg-[#b37feb]',
  rejected: 'bg-[#ff4d4f]',
  retry: 'bg-[#fa8c16]',
  notChecked: 'bg-[#69b1ff]',
  other: 'bg-[#bfbfbf]'
}

function useResultLabel() {
  const { t } = useLingui()
  return (row: EmailValidationRow): string => {
    switch (feedTone(row)) {
      case 'safe':
        return t`Passed · safe`
      case 'risky':
        return t`Passed · risky`
      case 'delivered':
        return t`Skipped`
      case 'leftAlone':
        return t`Left alone`
      case 'rejected':
        return t`Rejected`
      case 'retry':
        return t`Unknown, retrying`
      case 'notChecked':
        // A check adds nobody: its row says "not checked", an upload's says it was added.
        return row.outcome === 'not checked' ? t`Not checked` : t`Added, not checked`
      default:
        return row.outcome === 'cancelled' ? t`Cancelled` : t`Waiting`
    }
  }
}

function useStageLabel() {
  const { t } = useLingui()
  return (row: EmailValidationRow): string => {
    if (feedTone(row) === 'delivered') return t`Delivery history`
    if (row.stage === 'probe') return t`Mailbox probe`
    if (row.stage === 'rules') return t`Free rules`
    return NO_DATA
  }
}

interface LiveFeedProps {
  rows: readonly EmailValidationRow[] | undefined
  loading: boolean
  failed: string | null
  onRetry: () => void
  timezone: string
}

/**
 * The last 50 decisions of the running import, newest first: the one page where addresses are
 * shown while the import runs. Filtered in the page, since there are only fifty.
 */
export function LiveFeed({ rows, loading, failed, onRetry, timezone }: LiveFeedProps) {
  const { t } = useLingui()
  const narrow = useIsNarrow()
  const result = useResultLabel()
  const stage = useStageLabel()
  const reason = useFeedReason()
  const [filter, setFilter] = useState<FeedFilter>('all')
  const [all, setAll] = useState(false)

  const shown = filterFeed(rows ?? [], filter)
  const visible = all ? shown : shown.slice(0, FEED_PREVIEW)
  const hidden = shown.length - visible.length
  const count = formatCount(shown.length)
  const time = (row: EmailValidationRow) =>
    row.checked_at ? formatInTimezone(row.checked_at, timezone, 'HH:mm:ss') : NO_DATA

  return (
    <section aria-labelledby="live-feed-title" className="flex min-w-0 flex-col gap-3" data-testid="live-feed">
      <div className="flex flex-col gap-2 sm:flex-row sm:items-start sm:justify-between">
        <div className="flex flex-col gap-0.5">
          <h2 id="live-feed-title" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
            {t`Live feed`}
          </h2>
          <p className="!m-0 text-xs leading-[18px] text-[#5f6775]">
            {t`Addresses are shown only here and in the report. The last 50 validations, newest first.`}
          </p>
        </div>
        <Segmented<FeedFilter>
          size="small"
          aria-label={t`Filter the live feed`}
          value={filter}
          onChange={(value) => {
            setFilter(value)
            setAll(false)
          }}
          options={[
            { value: 'all', label: t`All` },
            { value: 'rejected', label: t`Rejected` },
            { value: 'retrying', label: t`Retrying` }
          ]}
          data-testid="feed-filter"
        />
      </div>

      {failed ? (
        <Notice
          tone="error"
          title={t`The live feed could not be read`}
          actions={
            <Button size="small" onClick={onRetry}>
              {t`Try again`}
            </Button>
          }
        >
          {failed}
        </Notice>
      ) : null}

      {loading && !rows ? (
        <p className="!m-0 text-sm leading-[22px] text-[#5f6775]">{t`Reading the live feed…`}</p>
      ) : visible.length === 0 ? (
        <p className="!m-0 text-sm leading-[22px] text-[#5f6775]" data-testid="feed-empty">
          {(rows ?? []).length === 0 ? t`Nothing has been checked yet.` : t`No validation here matches this filter.`}
        </p>
      ) : narrow ? (
        <ul className="!m-0 flex list-none flex-col p-0" data-testid="feed-list">
          {visible.map((row) => {
            const tone = feedTone(row)
            return (
              <li
                key={row.id}
                className="flex flex-col gap-0.5 border-0 border-b border-solid border-[#f0f0f0] py-3 first:pt-0"
              >
                <div className="flex items-start justify-between gap-3">
                  <span className="min-w-0 break-all text-sm font-semibold leading-[22px] text-[#1e1e1e]">
                    {row.email}
                  </span>
                  <span className="flex shrink-0 items-center gap-1.5 text-xs leading-[22px] text-[#1e1e1e]">
                    <span aria-hidden className={`inline-block size-1.5 rounded-full ${DOT[tone]}`} />
                    {result(row)}
                  </span>
                </div>
                <span className="text-xs leading-[18px] text-[#5f6775]">
                  {[stage(row), time(row), reason(row)].filter((part) => part !== '').join(' · ')}
                </span>
              </li>
            )
          })}
        </ul>
      ) : (
        <table className="w-full table-fixed border-separate border-spacing-0 text-xs" data-testid="feed-table">
          <thead>
            <tr>
              <th className="h-9 w-[84px] px-2 text-left text-xs font-semibold leading-[18px] text-[#334155] border-0 border-b border-solid border-[#e5e7eb]">
                {t`Time`}
              </th>
              <th className="h-9 w-[24%] px-2 text-left text-xs font-semibold leading-[18px] text-[#334155] border-0 border-b border-solid border-[#e5e7eb]">
                {t`Address`}
              </th>
              <th className="h-9 w-[112px] px-2 text-left text-xs font-semibold leading-[18px] text-[#334155] border-0 border-b border-solid border-[#e5e7eb]">
                {t`Stage`}
              </th>
              <th className="h-9 w-[156px] px-2 text-left text-xs font-semibold leading-[18px] text-[#334155] border-0 border-b border-solid border-[#e5e7eb]">
                {t`Result`}
              </th>
              <th className="h-9 px-2 text-left text-xs font-semibold leading-[18px] text-[#334155] border-0 border-b border-solid border-[#e5e7eb]">
                {t`Reason`}
              </th>
            </tr>
          </thead>
          <tbody>
            {visible.map((row) => {
              const tone = feedTone(row)
              const cell = 'h-12 px-2 align-middle text-xs leading-[18px] border-0 border-b border-solid border-[#f0f0f0]'
              return (
                <tr key={row.id}>
                  <td className={`${cell} tabular-nums text-[#5f6775]`}>{time(row)}</td>
                  <td className={`${cell} break-all font-semibold text-[#1e1e1e]`}>{row.email}</td>
                  <td className={`${cell} text-[#1e1e1e]`}>{stage(row)}</td>
                  <td className={`${cell} text-[#1e1e1e]`}>
                    <span className="flex items-center gap-1.5">
                      <span aria-hidden className={`inline-block size-1.5 shrink-0 rounded-full ${DOT[tone]}`} />
                      {result(row)}
                    </span>
                  </td>
                  <td className={`${cell} text-[#5f6775]`}>{reason(row)}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      )}

      {hidden > 0 || (all && shown.length > FEED_PREVIEW) ? (
        <div>
          <Button size="small" aria-expanded={all} onClick={() => setAll((open) => !open)} data-testid="feed-toggle">
            {all
              ? t`Show fewer`
              : t`Show all ${count} validations`}
          </Button>
        </div>
      ) : null}
    </section>
  )
}
