import { Tooltip } from 'antd'
import { plural } from '@lingui/core/macro'
import { useLingui } from '@lingui/react/macro'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import { OkDot } from './SenderDomainStateControls'
import { dayOf, timeIfToday } from './senderDomainRows'
import { healthRow, sendsVerdict, type SendsRead, type WebhookRead } from './sendingHealth'
import { MUTED, NotRead, TwoLines } from './settingsTable'

/** A dot that warns rather than reassures. */
export function WarnDot({ children }: { children: React.ReactNode }) {
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
      <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-[#fa8c16]" />
      {children}
    </span>
  )
}

function ErrorDot({ children }: { children: React.ReactNode }) {
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap text-[#cf1322]">
      <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-[#ff4d4f]" />
      {children}
    </span>
  )
}

/** "14:36" for today, "11 Dec 14:36" for any other day, on the workspace's clock. */
const moment = (at: string, timezone: string): string =>
  timeIfToday(at, timezone) ?? `${dayOf(at, timezone)} ${formatInTimezone(at, timezone, 'HH:mm')}`

/** Whether an integration works, in two short lines: see healthRow for what comes first. */
export function HealthCell({
  kind,
  webhook,
  sends,
  timezone
}: {
  kind: string
  webhook: WebhookRead | undefined
  sends: SendsRead
  timezone: string
}) {
  const { t } = useLingui()
  const row = healthRow(kind, webhook, sends)
  switch (row.kind) {
    case 'loading':
      return <NotRead loading />
    case 'failed':
      return <NotRead loading={false} />
    case 'errors': {
      const at = row.at ? moment(row.at, timezone) : undefined
      const errors = plural(row.count, { one: '# error in 1 h', other: '# errors in 1 h' })
      return (
        <Tooltip title={row.error}>
          <div tabIndex={row.error ? 0 : undefined} data-testid="health-errors">
            <TwoLines first={<ErrorDot>{t`Sends are failing`}</ErrorDot>} second={at ? t`${at} · ${errors}` : errors} />
          </div>
        </Tooltip>
      )
    }
    case 'last_failed': {
      const at = moment(row.at, timezone)
      return (
        <Tooltip title={row.error}>
          <div tabIndex={row.error ? 0 : undefined} data-testid="health-last-failed">
            <TwoLines first={<WarnDot>{t`Last send failed`}</WarnDot>} second={at} />
          </div>
        </Tooltip>
      )
    }
    case 'webhooks': {
      if (row.webhook === 'failed') {
        const at = row.sends?.kind === 'ok' ? moment(row.sends.at, timezone) : undefined
        const since = row.sends?.kind === 'none' ? moment(row.sends.since, timezone) : undefined
        return (
          <TwoLines
            first={<WarnDot>{t`Webhooks could not be read`}</WarnDot>}
            second={at ? t`last send ${at}` : since ? t`no sends since ${since}` : undefined}
          />
        )
      }
      return row.webhook === 'unregistered' ? (
        <TwoLines
          first={<WarnDot>{t`Webhooks not registered`}</WarnDot>}
          second={t`Bounces and complaints are not reported`}
        />
      ) : (
        <TwoLines
          first={<WarnDot>{t`Webhooks incomplete`}</WarnDot>}
          second={t`Not every bounce and complaint is reported`}
        />
      )
    }
    case 'ok': {
      const at = moment(row.at, timezone)
      return <TwoLines first={<OkDot>{t`OK`}</OkDot>} second={t`last send ${at}`} />
    }
    case 'none': {
      const since = moment(row.since, timezone)
      const bad = row.badAddresses ?? 0
      return (
        <TwoLines
          first={<span className={MUTED}>{t`No sends since ${since}`}</span>}
          second={bad > 0 ? plural(bad, { one: '# bad address in 1 h', other: '# bad addresses in 1 h' }) : undefined}
        />
      )
    }
    case 'reports':
      return <OkDot>{t`Reports bounces`}</OkDot>
    case 'smtp':
      return <span className={`whitespace-nowrap ${MUTED}`}>{t`Not reported by SMTP`}</span>
  }
}

/** The same in the drawer, in full: the last send, the errors with the provider's words, what waits. */
export function SendingFacts({
  kind,
  sends,
  timezone
}: {
  kind: string
  sends: SendsRead
  timezone: string
}) {
  const { t } = useLingui()
  if (sends.state === 'unsupported') return null
  if (sends.state !== 'read') return <NotRead loading={sends.state === 'loading'} />
  const { entry, since } = sends
  const verdict = sendsVerdict(since, entry)
  const started = moment(since, timezone)
  const facts: [string, React.ReactNode][] = [
    [t`Last send`, entry.last_sent_at ? moment(entry.last_sent_at, timezone) : t`None since ${started}`],
    [
      t`Errors in the last hour`,
      entry.errors_last_hour === null ? t`None since ${started}` : entry.errors_last_hour.toLocaleString()
    ],
    [t`Emails waiting`, entry.waiting.toLocaleString()]
  ]
  // Said only when there are some: a bad address is the list's matter, not the provider's.
  if (entry.recipient_errors_last_hour) {
    facts.push([t`Bad addresses in the last hour`, entry.recipient_errors_last_hour.toLocaleString()])
  }
  if (entry.last_error_at || entry.last_error) {
    facts.push([
      t`Last error`,
      <span key="error" className={verdict.kind === 'errors' ? 'text-[#cf1322]' : undefined}>
        {[entry.last_error_at && moment(entry.last_error_at, timezone), entry.last_error]
          .filter(Boolean)
          .join(': ')}
      </span>
    ])
  }
  // Said here, where there is room: the cell keeps its second line for the last send.
  if (kind === 'smtp') facts.push([t`Bounces`, t`Not reported by SMTP`])
  return (
    <>
      <dl className="m-0 space-y-2 text-xs">
      {facts.map(([label, value]) => (
        <div key={label} className="grid grid-cols-[140px_1fr] gap-2">
          <dt className={MUTED}>{label}</dt>
          <dd className="m-0 min-w-0 break-words">{value}</dd>
        </div>
      ))}
    </dl>
      <p className={`!mb-0 !mt-3 text-xs ${MUTED}`}>
        {t`Counted since the server last started, ${started}.`}
      </p>
    </>
  )
}
