import { useId } from 'react'
import { Alert, Button } from 'antd'
import { Trans, useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { Notice } from '../import_validation/Notice'
import {
  checksInForce,
  firstChecksOf,
  listRows,
  maxChecksOf,
  type ServerRow,
  type ServerRowError,
  type ServerRowField
} from './servers'
import { ServerRow as ServerRowView } from './ServerRow'
import type { ServerState } from './useServerState'

const LINE = '!m-0 text-xs leading-[18px] text-[#4b5563]'

/** One line of the notice: a provider's number, on each server and in all. */
export interface NoticeLine {
  label: string
  each: number
  sum: number
}

/** What a row's server has of a secret: whether one is stored, and its last characters. */
export interface SecretOf {
  stored: boolean
  hint?: string
}

export interface ServersCardProps {
  isOwner: boolean
  rows: ServerRow[]
  /** The row whose edit form is open. */
  editingKey: string | null
  /** What stands above the list: a sentence the server refused a save with, or the one that stops
   * the last server on being switched off or removed. Any change in the card clears it. */
  listMessage: { kind: 'refusal' | 'blocked'; sentence: string } | null
  /** The notice of the numbers of the providers (see servers.ts): what they count for now. */
  notice: { kind: 'each'; lines: NoticeLine[] } | { kind: 'together' } | null
  /** What a stopped save put in focus, in its row (the row opens its edit on it). */
  stop: { n: number; key: string; field: ServerRowField } | null
  /** The sentence of a save the server refused over one row, and what stopped Save in one. */
  rowRefusal: { key: string; field: ServerRowField; sentence: string } | null
  rowError: { key: string; error: ServerRowError } | null
  testBase: { workspaceId: string; integrationId?: string }
  secretOf: (row: ServerRow) => SecretOf
  /** What a saved server does now, from the checker's status; undefined while nobody has said. */
  stateOf: (row: ServerRow) => ServerState | undefined
  onToggle: (key: string, on: boolean) => void
  onEdit: (key: string) => void
  onClose: (key: string) => void
  onPatch: (key: string, patch: Partial<Pick<ServerRow, 'name' | 'endpointUrl' | 'accessClientId' | 'accessSecret' | 'probeIp'>>) => void
  onChecks: (key: string, value: number | null) => void
  onSettleChecks: (key: string) => void
  onAdd: () => void
  onAskRemove: (key: string) => void
  onCancelNew: (key: string) => void
  onUndoRemove: (key: string) => void
}

/**
 * The checker servers of the email validation integration: one row per server, in the server's
 * order, Add server at the foot with how many are on and their checks a minute together, and the
 * notice that the numbers of the providers changed their meaning while the list stands other than
 * it was opened. A refusal that names no row and field stands above the list. Not an owner:
 * everything disabled, no Add, no Remove. An older server answers no `servers` and this card is
 * not shown at all (the form keeps today's fields).
 */
export function ServersCard({
  isOwner,
  rows,
  editingKey,
  listMessage,
  notice,
  stop,
  rowRefusal,
  rowError,
  testBase,
  secretOf,
  stateOf,
  onToggle,
  onEdit,
  onClose,
  onPatch,
  onChecks,
  onSettleChecks,
  onAdd,
  onAskRemove,
  onCancelNew,
  onUndoRemove
}: ServersCardProps) {
  const { t } = useLingui()
  const headingId = useId()
  const helpId = useId()
  const list = listRows(rows)
  const firstChecks = firstChecksOf(rows)
  const maxChecks = maxChecksOf(list.length)
  const on = list.filter((row) => row.on)
  const sum = on.reduce((total, row) => total + checksInForce(row, firstChecks), 0)

  return (
    <section
      aria-labelledby={headingId}
      aria-describedby={helpId}
      className="mb-6 flex flex-col gap-4 rounded-lg border border-solid border-[#e5e7eb] bg-white p-4"
      data-testid="servers-card"
    >
      <div className="flex flex-col gap-0.5">
        <h3 id={headingId} className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
          {t`Servers`}
        </h3>
        <p id={helpId} className={LINE}>
          {t`The people of every mail provider are split evenly over the servers that are on.`}
        </p>
        {isOwner ? null : <p className={`${LINE} font-semibold`}>{t`Only workspace owners can change this.`}</p>}
      </div>

      {listMessage ? (
        <Alert
          type={listMessage.kind === 'blocked' ? 'warning' : 'error'}
          showIcon
          title={listMessage.sentence}
          data-testid="servers-list-message"
        />
      ) : null}

      {rows.map((row) => (
        <ServerRowView
          key={row.key}
          row={row}
          isOwner={isOwner}
          editing={editingKey === row.key}
          canRemove={row.stored?.id !== 1}
          maxChecks={maxChecks}
          firstChecks={firstChecks}
          storedSecret={secretOf(row).stored}
          secretHint={secretOf(row).hint}
          state={stateOf(row)}
          error={rowError?.key === row.key ? rowError.error : null}
          refusal={rowRefusal?.key === row.key ? { field: rowRefusal.field, sentence: rowRefusal.sentence } : null}
          stop={stop?.key === row.key ? { n: stop.n, field: stop.field } : null}
          testBase={testBase}
          onToggle={(next) => onToggle(row.key, next)}
          onEdit={() => onEdit(row.key)}
          onClose={() => onClose(row.key)}
          onPatch={(patch) => onPatch(row.key, patch)}
          onChecks={(value) => onChecks(row.key, value)}
          onSettleChecks={() => onSettleChecks(row.key)}
          onAskRemove={() => onAskRemove(row.key)}
          onCancelNew={() => onCancelNew(row.key)}
          onUndoRemove={() => onUndoRemove(row.key)}
        />
      ))}

      {notice?.kind === 'each' ? (
        <Notice tone="warn" title={t`These numbers now count for each server`} data-testid="servers-notice">
          {notice.lines.map((line) => (
            <p className="!m-0" key={line.label} data-testid="servers-notice-line">
              {t`${line.label}: ${line.each} a minute on each, ${line.sum} in all.`}
            </p>
          ))}
          <p className="!m-0 mt-1">{t`Lower them under Providers if that is too much for one server.`}</p>
        </Notice>
      ) : null}
      {notice?.kind === 'together' ? (
        <Notice tone="warn" title={t`These numbers now count for all checks together.`} data-testid="servers-notice" />
      ) : null}

      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        {isOwner ? (
          <Button onClick={onAdd} data-testid="servers-add">
            {t`Add server`}
          </Button>
        ) : null}
        {/* What the foot says counts from Save: the rows marked removed are not in it. */}
        <p className={LINE} data-testid="servers-foot">
          <Trans>
            {plural(on.length, {
              one: `# of ${list.length} servers is on: ${sum} checks a minute together.`,
              other: `# of ${list.length} servers are on: ${sum} checks a minute together.`
            })}
          </Trans>
        </p>
      </div>
    </section>
  )
}
