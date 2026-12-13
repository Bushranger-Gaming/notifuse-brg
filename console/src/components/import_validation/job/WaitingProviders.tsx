import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import type { EmailValidationValidatorSummary } from '../../../services/api/emailValidationJob'
import { useIsNarrow } from '../../../hooks/useIsNarrow'
import { NO_DATA, formatCount } from '../../../lib/format'
import { formatClock, formatDayAndClock, isSameDay } from '../time'
import { useProviderName } from './labels'
import { nobodyAsked } from './jobPage'
import { waitingRows, type WaitingRow } from './waitingRows'

type Waiting = Pick<EmailValidationJob, 'state' | 'waiting_reason' | 'eta'>

const CARD = 'flex flex-col gap-3 rounded-md border border-solid border-[#e5e7eb] bg-white p-4'
const HEAD = 'h-9 border-0 border-b border-solid border-[#e5e7eb] px-2 text-xs font-semibold leading-[18px] text-[#334155]'
/** The name a row goes by in keys and test ids: the group, and for Microsoft's two ways also the way. */
const rowId = (row: WaitingRow) => (row.lane ? `${row.group}-${row.lane}` : row.group)

const CELL = 'h-11 border-0 border-b border-solid border-[#f0f0f0] px-2 text-sm leading-[22px]'

/** The words of a provider's pace and end, and of the sentence above the table. */
function useWaitingWords(timezone: string, asksNothing: boolean) {
  const { t } = useLingui()
  const providerName = useProviderName()
  // Microsoft's two ways are named as the settings page names them.
  const nameOf = (row: WaitingRow): string => {
    if (row.lane === 'ms_mail') return t`Microsoft, at its mail server`
    if (row.lane === 'web') return t`Microsoft, through its web page`
    // A way the console has no name for is not named, whatever the server calls it.
    if (row.lane === 'other') return t`Microsoft, checked another way`
    return providerName(row.group)
  }
  const moment = (value: string) => {
    const clock = formatClock(value, timezone)
    return isSameDay(value, new Date(), timezone) ? t`today ${clock}` : formatDayAndClock(value, timezone)
  }

  const pace = (row: WaitingRow): string => {
    if (row.held === 'paused') return t`Paused`
    if (row.held === 'stopped') return t`Stopped`
    // The server's paces are what the validator would do; while it can ask nothing, a pace would be a promise.
    if (asksNothing) return NO_DATA
    const seconds = row.secondsBetween ?? 0
    if (seconds > 0) {
      const minutes = seconds / 60
      return Number.isInteger(minutes)
        ? t`${plural(minutes, { one: '1 every minute', other: '1 every # minutes' })}`
        : t`1 every ${seconds} seconds`
    }
    if (row.perMinute === 0) return t`Not asked`
    const each = row.perMinute
    return each === undefined ? NO_DATA : t`${each} a minute`
  }

  const end = (row: WaitingRow): string => {
    if (row.held === 'stopped' && row.resumesAt) {
      const at = moment(row.resumesAt)
      return t`Goes on about ${at}`
    }
    if (row.held) return t`Waits for an owner`
    if (!row.at) return NO_DATA
    const at = moment(row.at)
    return t`About ${at}`
  }

  // The lines above the summary already say that a provider is paused or stopped, so the sentence speaks of the
  // provider that ends last among those being checked, and of none when every waiting provider is held.
  const sentence = (rows: WaitingRow[]): string | null => {
    const first = rows.find((row) => !row.held)
    if (!first) return null
    const name = nameOf(first)
    // The count is written with its thousands separator, which a plural's # does not do.
    const left = formatCount(first.people)
    if (!first.at) {
      return t`${plural(first.people, { one: `Waiting for ${name}: ${left} person.`, other: `Waiting for ${name}: ${left} people.` })}`
    }
    const at = moment(first.at)
    return t`${plural(first.people, {
      one: `Waiting for ${name}: ${left} person, until about ${at}.`,
      other: `Waiting for ${name}: ${left} people, until about ${at}.`
    })}`
  }

  // One way of Microsoft stopped while the other goes on: Microsoft's row is not "Stopped", so a line says who waits.
  const stoppedWay = (row: WaitingRow | undefined): string | null => {
    const stopped = row?.stoppedWay
    if (!stopped) return null
    const left = formatCount(stopped.people)
    const said =
      stopped.way === 'ms_mail'
        ? t`${plural(stopped.people, {
            one: `${left} of the Microsoft people waits for the checks at the mail server, which stopped.`,
            other: `${left} of the Microsoft people wait for the checks at the mail server, which stopped.`
          })}`
        : t`${plural(stopped.people, {
            one: `${left} of the Microsoft people waits for the checks through the web page, which stopped.`,
            other: `${left} of the Microsoft people wait for the checks through the web page, which stopped.`
          })}`
    if (!stopped.resumesAt) return said
    const at = moment(stopped.resumesAt)
    return `${said} ${t`They go on about ${at}.`}`
  }

  return { nameOf, pace, end, sentence, stoppedWay }
}

interface WaitingProvidersProps {
  job: Waiting
  validator: Pick<EmailValidationValidatorSummary, 'configured' | 'on' | 'microsoft_lane' | 'microsoft_mail_lane'> | undefined
  timezone: string
}

/**
 * Who of a running job still has to be checked, by mail provider: how many, how fast and when it ends. Only what the
 * server sends today is here, so there is no count of people already checked. No card when nobody waits, the job is
 * paused or over (the server sends no estimate then), or the server did not say.
 */
export function WaitingProviders({ job, validator, timezone }: WaitingProvidersProps) {
  const { t } = useLingui()
  const narrow = useIsNarrow()
  const words = useWaitingWords(timezone, nobodyAsked(job, validator))
  if (job.state !== 'running') return null
  const rows = waitingRows(job, { web: validator?.microsoft_lane, ms_mail: validator?.microsoft_mail_lane })
  const noCheck = Math.max(0, job.eta?.no_check ?? 0)
  // Nothing else on the page says who these people are: the summary counts them as waiting for a check they never get.
  const people = formatCount(noCheck)
  const noCheckLine = noCheck > 0 ? (
    <p className="!m-0 text-xs leading-[18px] text-[#5f6775]" data-testid="providers-no-check">
      {t`${plural(noCheck, {
        one: `${people} more person needs no mailbox check: the checks of their provider are off.`,
        other: `${people} more people need no mailbox check: the checks of their provider are off.`
      })}`}
    </p>
  ) : null
  if (rows.length === 0) return noCheckLine
  const sentence = words.sentence(rows)
  const stoppedWay = words.stoppedWay(rows.find((row) => row.stoppedWay))
  const stoppedWayLine = stoppedWay ? (
    <p className="!m-0 text-xs leading-[18px] text-[#5f6775]" data-testid="providers-way-stopped">
      {stoppedWay}
    </p>
  ) : null

  return (
    <section aria-labelledby="providers-title" className={CARD} data-testid="job-providers">
      <div className="flex flex-col gap-0.5">
        <h2 id="providers-title" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">{t`By mail provider`}</h2>
        {sentence && (
          <p className="!m-0 text-sm font-medium leading-[22px] text-[#1e1e1e]" data-testid="providers-sentence">
            {sentence}
          </p>
        )}
      </div>
      {narrow ? (
        <ul className="!m-0 flex list-none flex-col p-0" data-testid="providers-list">
          {rows.map((row) => {
            const left = formatCount(row.people)
            return (
              <li key={rowId(row)} className="flex flex-col gap-1 border-0 border-t border-solid border-[#f0f0f0] py-3" data-testid={`provider-${rowId(row)}`}>
                <div className="flex items-center justify-between gap-3">
                  <span className="text-sm font-medium leading-[22px] text-[#1e1e1e]">{words.nameOf(row)}</span>
                  <span className="text-xs leading-[18px] text-[#4b5563]">{t`${left} still to check`}</span>
                </div>
                <span className={`text-xs leading-[18px] ${row.held ? 'text-[#cf1322]' : 'text-[#5f6775]'}`}>
                  {[words.pace(row), words.end(row)].filter((part, index) => index === 0 || part !== NO_DATA).join(' · ')}
                </span>
              </li>
            )
          })}
        </ul>
      ) : (
        <table className="w-full border-separate border-spacing-0 tabular-nums" data-testid="providers-table">
          <thead>
            <tr>
              <th scope="col" className={`${HEAD} text-left`}>{t`Provider`}</th>
              <th scope="col" className={`${HEAD} whitespace-nowrap text-right`}>{t`Still to check`}</th>
              <th scope="col" className={`${HEAD} text-left`}>{t`Pace`}</th>
              <th scope="col" className={`${HEAD} text-left`}>{t`Ends`}</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={rowId(row)} data-testid={`provider-${rowId(row)}`}>
                <th scope="row" className={`${CELL} whitespace-nowrap text-left font-medium text-[#1e1e1e]`}>{words.nameOf(row)}</th>
                <td className={`${CELL} text-right font-medium text-[#1e1e1e]`}>{formatCount(row.people)}</td>
                <td className={`${CELL} !text-xs ${row.held ? 'text-[#cf1322]' : 'text-[#4b5563]'}`}>{words.pace(row)}</td>
                <td className={`${CELL} !text-xs font-medium text-[#1e1e1e]`}>{words.end(row)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {stoppedWayLine}
      {noCheckLine}
    </section>
  )
}
