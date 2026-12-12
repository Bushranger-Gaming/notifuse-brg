import { Spin } from 'antd'
import { useLingui } from '@lingui/react/macro'

/** A value the reader is not meant to act on: second lines, empty states, help text. */
export const MUTED = 'text-gray-500'

/** The line that opens a column group, as the design draws it. */
export const GROUP_EDGE = '!border-l !border-l-gray-100'

/**
 * The group row sits close on the titles it groups, without separators, as the design draws
 * it. The pinned cells need their colour here too: antd's transparent header, and
 * its transparent row under the pointer, both outrank PINNED.
 */
export const TABLE_LOOK =
  '[&_.ant-table-thead_th]:before:!hidden [&_.ant-table-thead_th[colspan]]:!pb-0 [&_.ant-table-cell-fix]:!bg-[#f9f9f9]'
/** Table cells are transparent: without it the scrolled columns show through the pinned ones. */
export const PINNED = 'contacts-fixed-col'

/** A value over a quieter line that explains it; on a card, beside it. */
export function TwoLines({
  first,
  second,
  inline = false
}: {
  first: React.ReactNode
  second?: React.ReactNode
  inline?: boolean
}) {
  if (inline) {
    return (
      <div className="flex flex-wrap items-center gap-2">
        {first}
        {second && <span className={MUTED}>{second}</span>}
      </div>
    )
  }
  return (
    <div className="whitespace-nowrap leading-[18px]">
      <div>{first}</div>
      {second && <div className={`mt-0.5 ${MUTED}`}>{second}</div>}
    </div>
  )
}

/**
 * Stands where a fact read from the server goes while there is none: a spinner while it is
 * on its way, and the words when the read failed. Never a fact nobody read.
 */
export function NotRead({ loading }: { loading: boolean }) {
  const { t } = useLingui()
  return loading ? (
    <Spin size="small" />
  ) : (
    <span className={`whitespace-nowrap ${MUTED}`}>{t`Could not read`}</span>
  )
}

/**
 * The order the sending screens name when they say what a send is judged by, from the
 * suppression list to the provider's own speed limit. One string, so the Sender domains page
 * and the Integrations page can never tell two different orders.
 */
export function SendingChecksOrder() {
  const { t } = useLingui()
  return (
    <>
      {t`Before each send the checks run in this order: suppression, list status, sender state, sender pool, daily cap, provider speed limit.`}
    </>
  )
}
