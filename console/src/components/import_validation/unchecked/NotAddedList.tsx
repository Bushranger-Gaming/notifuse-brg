import { Button } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { formatCount } from '../../../lib/format'
import { downloadFailedEmails, type FailedEmailRow } from '../../contacts/failedEmails'
import { useReasonLabel } from '../job/reasons'
import { FAILED_REASON } from './batchAnswer'

/** The rows shown on the page; all of them are in the download. */
const SHOWN = 3

interface NotAddedListProps {
  rows: FailedEmailRow[]
  /** All the rows not added, the ones of an earlier session included. */
  total: number
  /** The import has come to an end: no "so far". */
  ended: boolean
}

/** The rows that were not added: the line of the file, the address and why, and all of them as a file to correct. */
export function NotAddedList({ rows, total, ended }: NotAddedListProps) {
  const { t } = useLingui()
  const reasonLabel = useReasonLabel()
  if (rows.length === 0) return null
  const more = rows.length - SHOWN
  const moreText = formatCount(more)
  // A batch that failed as a whole says why in the words it came with; the rest have words of the console's own.
  const why = (row: FailedEmailRow) =>
    (row.reason_code === FAILED_REASON.batch ? '' : reasonLabel(row.reason_code)) || row.reason

  return (
    <section
      aria-labelledby="not-added-title"
      className="flex flex-col gap-2 rounded-md border border-solid border-[#e5e7eb] bg-white p-4"
      data-testid="not-added"
    >
      <div className="flex items-center gap-2">
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          <h2 id="not-added-title" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
            {ended
              ? t`Not added: ${plural(total, { one: '# row', other: '# rows' })}`
              : t`Not added so far: ${plural(total, { one: '# row', other: '# rows' })}`}
          </h2>
          <p className="!m-0 text-xs leading-[18px] text-[#4b5563]">{t`Correct them in your file and import them again.`}</p>
        </div>
        <Button size="small" className="shrink-0 !text-xs" onClick={() => downloadFailedEmails(rows)} data-testid="download-not-added">
          {t`Download (CSV)`}
        </Button>
      </div>
      <ul className="!m-0 flex list-none flex-col gap-2 p-0">
        {rows.slice(0, SHOWN).map((row, index) => {
          const line = formatCount(row.row)
          return (
            <li
              key={index}
              className="flex flex-col gap-0.5 border-0 border-t border-solid border-[#f0f0f0] py-2.5 text-xs leading-[18px] md:flex-row md:gap-0"
              data-testid="not-added-row"
            >
              <span className="text-[#5f6775] md:w-[90px] md:shrink-0">{t`Line ${line}`}</span>
              <span className="break-words font-semibold text-[#1e1e1e] md:w-[260px] md:shrink-0 md:pr-3">{row.email}</span>
              <span className="min-w-0 break-words text-[#4b5563] md:flex-1">{why(row)}</span>
            </li>
          )
        })}
      </ul>
      {more > 0 ? (
        <p className="!m-0 text-xs leading-[18px] text-[#5f6775]" data-testid="not-added-more">
          {ended ? t`and ${moreText} more in the download` : t`and ${moreText} more`}
        </p>
      ) : null}
    </section>
  )
}
