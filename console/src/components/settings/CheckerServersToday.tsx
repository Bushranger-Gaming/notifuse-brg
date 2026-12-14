import { useCallback, useEffect, useRef, useState } from 'react'
import { Button, Spin } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import {
  getEmailValidationStatus,
  type EmailValidationServerStatus,
  type EmailValidationStatusBlock
} from '../../services/api/emailValidation'
import { useIsNarrow } from '../../hooks/useIsNarrow'
import { useProviderName } from '../import_validation/job/labels'
import { formatClock } from '../import_validation/time'
import { useServerState, type ServerTone } from '../integrations/useServerState'
import { MUTED } from './settingsTable'

/** The providers of the columns. Microsoft is asked in two ways: the page counts them as one provider. */
const columnOf = (provider: string): string => (provider === 'microsoft_mail' ? 'microsoft' : provider)

const columnRank = (provider: string): number => {
  const at = ['gmail', 'apple', 'microsoft'].indexOf(provider)
  return at >= 0 ? at : provider === 'other' ? 99 : 50
}

/** The checks a server started today, by column. */
export const startsByColumn = (server: EmailValidationServerStatus): Record<string, number> => {
  const sums: Record<string, number> = {}
  for (const [provider, day] of Object.entries(server.providers ?? {})) {
    const column = columnOf(provider)
    sums[column] = (sums[column] ?? 0) + day.starts
  }
  return sums
}

/**
 * The columns: every provider a server names, known ones first and "other" last, so a new one gets its column by itself.
 * Yahoo is not checked: it has one only on a day something was started there.
 */
export const columnsOf = (servers: readonly EmailValidationServerStatus[]): string[] => {
  const totals: Record<string, number> = { gmail: 0, apple: 0, microsoft: 0, other: 0 }
  for (const server of servers) {
    for (const [column, starts] of Object.entries(startsByColumn(server))) totals[column] = (totals[column] ?? 0) + starts
  }
  return Object.keys(totals)
    .filter((column) => column !== 'yahoo' || totals[column] > 0)
    .sort((a, b) => columnRank(a) - columnRank(b) || a.localeCompare(b))
}

const DOT: Record<ServerTone, string> = { ok: 'bg-[#52c41a]', warn: 'bg-[#faad14]', off: 'bg-[#bfbfbf]' }

/** The checker counts its day from midnight UTC; on the reader's clock that is another hour. */
const dayStart = (): string => `${new Date().toISOString().slice(0, 10)}T00:00:00Z`

/**
 * Today's checks of every checker server, per mail provider: one line per server, so the table grows downwards however many
 * there are, and their sum. Read when the page opens, after a save and on Refresh, never on a timer. An older server does not name its
 * servers: then there is nothing to show.
 */
export function CheckerServersToday({
  workspaceId,
  timezone,
  savedAt,
  names
}: {
  workspaceId: string
  timezone: string
  savedAt?: string
  /** What the settings call a server, by its id: its name, or the host of its address. */
  names?: Record<number, string>
}) {
  const { t } = useLingui()
  const isNarrow = useIsNarrow()
  const providerName = useProviderName()
  const stateOf = useServerState(timezone)
  const [status, setStatus] = useState<EmailValidationStatusBlock | null>(null)
  const [reading, setReading] = useState(true)
  const [failed, setFailed] = useState(false)
  const latest = useRef(0)

  const fetchStatus = useCallback(async () => {
    const mine = ++latest.current
    try {
      const answer = await getEmailValidationStatus(workspaceId)
      if (mine !== latest.current) return
      setStatus(answer)
      setFailed(false)
    } catch {
      // The numbers read before stay, with the word that they could not be read again.
      if (mine === latest.current) setFailed(true)
    } finally {
      if (mine === latest.current) setReading(false)
    }
  }, [workspaceId])

  useEffect(() => {
    void fetchStatus()
    // An answer that comes after the page is gone is nobody's.
    const reads = latest
    return () => {
      reads.current++
    }
    // Read again after a save of the integration: the list may be another one.
  }, [fetchStatus, savedAt])

  const servers = status?.servers ?? []
  if (status !== null && servers.length === 0 && !failed) return null

  const columns = columnsOf(servers)
  const nameOf = (server: EmailValidationServerStatus): string => server.name || names?.[server.id] || t`Server ${server.id}`
  const starts = servers.map(startsByColumn)
  const sumOf = (column: string): number => starts.reduce((sum, row) => sum + (row[column] ?? 0), 0)
  const total = servers.reduce((sum, server) => sum + server.checks_today, 0)
  const pace = servers.reduce((sum, server) => sum + (server.on ? server.checks_per_minute : 0), 0)
  const paceWords = t`${plural(pace, { one: '# check a minute', other: '# checks a minute' })}`
  const since = formatClock(dayStart(), timezone)
  const several = servers.length > 1

  const state = (server: EmailValidationServerStatus) => {
    const { tone, line } = stateOf(server)
    return (
      <span className="inline-flex items-baseline gap-2">
        <span aria-hidden className={`h-2 w-2 shrink-0 rounded-full ${DOT[tone]}`} />
        <span>{line}</span>
      </span>
    )
  }

  const CELL = 'px-3 py-2 text-left align-top'
  const NUMBER = 'px-3 py-2 text-right align-top tabular-nums'

  return (
    <section className="mt-8" aria-label={t`Checks today`} data-testid="checker-servers-today">
      <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
        <div>
          <h3 className="!m-0 text-sm font-medium">{t`Checks today`}</h3>
          <p className={`!m-0 text-xs ${MUTED}`}>{t`Since ${since} (${timezone})`}</p>
        </div>
        <Button
          size="small"
          loading={reading}
          onClick={() => {
            setReading(true)
            void fetchStatus()
          }}
        >
          {t`Refresh`}
        </Button>
      </div>

      {failed ? (
        <p className="!mb-2 text-xs text-[#cf1322]" role="alert">
          {t`Could not read`}
        </p>
      ) : null}

      {servers.length === 0 ? (
        reading ? <Spin size="small" /> : null
      ) : isNarrow ? (
        <div className="flex flex-col">
          {servers.map((server, index) => (
            <div key={server.id} className="border-0 border-b border-solid border-[#f0f0f0] py-3 text-xs" data-testid={`server-today-${server.id}`}>
              <div className="flex justify-between gap-2 text-sm font-medium">
                <span className="min-w-0 break-words">{nameOf(server)}</span>
                <span className="tabular-nums">{server.checks_today.toLocaleString()}</span>
              </div>
              <div className="mt-1">{columns.map((column) => `${providerName(column)} ${(starts[index][column] ?? 0).toLocaleString()}`).join(' · ')}</div>
              <div className={`mt-1 ${MUTED}`}>{state(server)}</div>
            </div>
          ))}
          {several ? (
            <div className="py-3 text-xs" data-testid="server-today-all">
              <div className="flex justify-between gap-2 text-sm font-medium">
                <span>{t`All servers`}</span>
                <span className="tabular-nums">{total.toLocaleString()}</span>
              </div>
              <div className="mt-1">{columns.map((column) => `${providerName(column)} ${sumOf(column).toLocaleString()}`).join(' · ')}</div>
              <div className={`mt-1 ${MUTED}`}>{paceWords}</div>
            </div>
          ) : null}
        </div>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-xs">
            <thead>
              <tr className="border-0 border-b border-solid border-[#f0f0f0]">
                <th scope="col" className={CELL}>{t`Server`}</th>
                {columns.map((column) => (
                  <th key={column} scope="col" className={NUMBER}>
                    {providerName(column)}
                  </th>
                ))}
                <th scope="col" className={NUMBER}>{t`Today`}</th>
                <th scope="col" className={CELL}>{t`State`}</th>
              </tr>
            </thead>
            <tbody>
              {servers.map((server, index) => (
                <tr key={server.id} className="border-0 border-b border-solid border-[#f0f0f0]" data-testid={`server-today-${server.id}`}>
                  <th scope="row" className={`${CELL} font-medium`}>{nameOf(server)}</th>
                  {columns.map((column) => (
                    <td key={column} className={NUMBER}>{(starts[index][column] ?? 0).toLocaleString()}</td>
                  ))}
                  <td className={NUMBER}>{server.checks_today.toLocaleString()}</td>
                  <td className={CELL}>{state(server)}</td>
                </tr>
              ))}
              {several ? (
                <tr className="font-medium" data-testid="server-today-all">
                  <th scope="row" className={`${CELL} font-medium`}>{t`All servers`}</th>
                  {columns.map((column) => (
                    <td key={column} className={NUMBER}>{sumOf(column).toLocaleString()}</td>
                  ))}
                  <td className={NUMBER}>{total.toLocaleString()}</td>
                  <td className={CELL}>{paceWords}</td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
      )}
    </section>
  )
}
