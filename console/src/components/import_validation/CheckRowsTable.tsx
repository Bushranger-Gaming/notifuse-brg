import { Button, Empty, Skeleton } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { EmailValidationJob } from '../../services/api/emailValidation'
import type { EmailValidationRow } from '../../services/api/emailValidationJob'
import { useIsNarrow } from '../../hooks/useIsNarrow'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { NO_DATA } from '../../lib/format'
import { Notice } from './Notice'
import { ToneLabel } from './CheckParts'
import type { RowFilter } from './checkDisplay'
import { useCheckRows } from './checkHooks'
import { useRowReason } from './checkWords'
import { feedTone } from './job/jobPage'
import { useAskedAgain } from './job/reasons'
import { useResultLabel, useStageLabel } from './job/feedLook'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import { isSameDay } from './time'

const HEAD = 'h-9 px-2 text-left align-middle text-xs font-semibold leading-[18px] text-[#334155] border-0 border-b border-solid border-[#e5e7eb]'
const CELL = 'px-2 py-2.5 align-top text-xs leading-[18px] text-[#1e1e1e] border-0 border-b border-solid border-[#f0f0f0]'

interface RowsTableProps {
  workspaceId: string
  jobId: string
  filter: RowFilter
  /** False while the check runs and the person has not asked for the results so far. */
  enabled: boolean
  /** The check the rows belong to: a row says when it is asked again only while the check is running. */
  job: Pick<EmailValidationJob, 'state' | 'waiting_reason'>
}

/**
 * The addresses of a check and what became of each, a page at a time. This table and the report
 * are the only places a check's addresses appear. A wide screen gets a table, a narrow one cards.
 */
export function CheckRowsTable({ workspaceId, jobId, filter, enabled, job }: RowsTableProps) {
  const { t } = useLingui()
  const isNarrow = useIsNarrow()
  const timezone = useWorkspaceTimezone(workspaceId)
  const resultLabel = useResultLabel()
  const rowReason = useRowReason()
  const rowStage = useStageLabel()
  const askedAgain = useAskedAgain()
  // When a row was decided, on the workspace's clock: the time for today, the day too for an earlier day.
  const rowTime = (value: string | undefined): string => {
    if (!value) return NO_DATA
    return isSameDay(value, new Date(), timezone)
      ? formatInTimezone(value, timezone, 'HH:mm:ss')
      : formatInTimezone(value, timezone, 'D MMM, HH:mm')
  }
  const query = useCheckRows(workspaceId, jobId, filter, enabled)

  if (!enabled) return null

  if (query.isLoading) {
    return (
      <div data-testid="rows-loading" aria-busy="true">
        <Skeleton active paragraph={{ rows: 4 }} />
      </div>
    )
  }
  if (query.isError) {
    return (
      <Notice
        tone="error"
        title={t`The results could not be loaded`}
        actions={
          <Button size="small" onClick={() => void query.refetch()}>
            {t`Try again`}
          </Button>
        }
      >
        {query.error instanceof Error ? query.error.message : null}
      </Notice>
    )
  }

  const rows: EmailValidationRow[] = (query.data?.pages ?? []).flatMap((page) => page.rows)
  if (rows.length === 0) {
    return (
      <Empty
        image={Empty.PRESENTED_IMAGE_SIMPLE}
        description={t`No addresses in this group yet.`}
        data-testid="rows-empty"
      />
    )
  }

  const shown = rows.length
  return (
    <div className="flex flex-col gap-3" data-testid="check-rows">
      {isNarrow ? (
        <ul className="!m-0 flex list-none flex-col p-0" data-testid="rows-cards">
          {rows.map((row) => {
            const detail = [rowStage(row), row.checked_at ? rowTime(row.checked_at) : '', rowReason(row), askedAgain(row, job, timezone)].filter((part) => part !== '' && part !== NO_DATA)
            return (
              <li key={row.id} className="flex flex-col gap-0.5 border-0 border-b border-solid border-[#f0f0f0] py-3" data-testid="check-row-card">
                <div className="flex items-start justify-between gap-3">
                  <span className="min-w-0 break-all text-sm font-semibold leading-[22px] text-[#1e1e1e]">{row.email}</span>
                  <span className="shrink-0 text-xs leading-[22px] text-[#1e1e1e]">
                    <ToneLabel tone={feedTone(row)}>{resultLabel(row)}</ToneLabel>
                  </span>
                </div>
                <span className="text-xs leading-[18px] text-[#5f6775]">
                  {detail.join(' · ') || NO_DATA}
                </span>
              </li>
            )
          })}
        </ul>
      ) : (
        <div tabIndex={0} role="region" aria-label={t`Results`} className="w-full overflow-x-auto" data-testid="rows-table">
          <table className="w-full border-separate border-spacing-0 text-xs">
            <thead>
              <tr>
                <th className={`${HEAD} w-[104px]`}>{t`Time`}</th>
                <th className={`${HEAD} w-[30%]`}>{t`Address`}</th>
                <th className={`${HEAD} w-[116px]`}>{t`Stage`}</th>
                <th className={`${HEAD} w-[150px]`}>{t`Result`}</th>
                <th className={HEAD}>{t`Reason`}</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => {
                const again = askedAgain(row, job, timezone)
                return (
                  <tr key={row.id} data-testid="check-result-row">
                    <td className={`${CELL} whitespace-nowrap tabular-nums text-[#5f6775]`}>{rowTime(row.checked_at)}</td>
                    <td className={`${CELL} break-all font-semibold`}>{row.email}</td>
                    <td className={`${CELL} whitespace-nowrap text-[#4b5563]`}>{rowStage(row) || NO_DATA}</td>
                    <td className={CELL}>
                      <ToneLabel tone={feedTone(row)}>{resultLabel(row)}</ToneLabel>
                    </td>
                    <td className={`${CELL} text-[#4b5563]`}>
                      {rowReason(row) || NO_DATA}
                      {again ? (
                        <span className="block" data-testid="row-asked-again">
                          {again}
                        </span>
                      ) : null}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      <div className="flex flex-wrap items-center gap-3">
        <span className="text-xs leading-[18px] text-[#5f6775]" data-testid="rows-shown">
          {t`${plural(shown, { one: 'Showing # address', other: 'Showing # addresses' })}`}
        </span>
        {query.hasNextPage ? (
          <Button size="small" loading={query.isFetchingNextPage} onClick={() => void query.fetchNextPage()} data-testid="rows-more">
            {t`Show more`}
          </Button>
        ) : null}
      </div>
    </div>
  )
}
