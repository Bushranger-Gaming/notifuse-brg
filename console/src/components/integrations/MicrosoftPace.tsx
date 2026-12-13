import { InputNumber } from 'antd'
import { Trans, useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { useDurationText } from '../import_validation/job/labels'
import { MAX_PACE_MINUTES, MIN_PACE_MINUTES, paceTakesShown } from './providerChoices'

const LINE = '!m-0 text-xs leading-[18px] text-[#4b5563]'

export interface MicrosoftPaceProps {
  isOwner: boolean
  /** The pace between two checks in minutes (halves allowed); null for none. */
  minutes: number | null
  /** The pace that is saved; null for none. */
  stored: number | null
  onChange: (minutes: number | null) => void
  /** The field was left: a pace that was typed is rounded to the half minute, an emptied one goes back to the saved pace. */
  onBlur: () => void
  /** The checks a minute that apply while there is no pace of its own. */
  fallbackPerMinute: number
  /** The people waiting at Microsoft; null while the number loads or when it could not be read. */
  people: number | null
  /**
   * How many of the two mail server switches are on. This pace is the web page's: with one on it says so and leaves out
   * how long the waiting people take (the sum would be wrong); with two on nobody is asked that way and the caller shows none.
   */
  mailServers?: 0 | 1 | 2
}

/** A number as the field shows it: up to two decimals, no trailing zeros (90 seconds is 1.5, 100 seconds 1.67). */
const shown = (value: string | number | undefined): string =>
  value === undefined || value === '' ? '' : String(Math.round(Number(value) * 100) / 100)

/**
 * Under Check: how slowly Microsoft is asked, in plain words, and what an owner can change. "1 check every [3] minutes"
 * is a small number field for an owner and a sentence for everybody else; with no pace of its own the sentence says what
 * applies instead. With a pace of its own and people waiting, a line says how long they take at this pace. A pace faster
 * than the saved one says what happened the last time Microsoft was asked faster (12 Dec 2026).
 */
export function MicrosoftPace({
  isOwner,
  minutes,
  stored,
  onChange,
  onBlur,
  fallbackPerMinute,
  people,
  mailServers = 0
}: MicrosoftPaceProps) {
  const { t } = useLingui()
  const duration = useDurationText()
  const own = minutes !== null && minutes > 0
  const faster = own && stored !== null && minutes < stored
  const takes = mailServers === 0 && paceTakesShown(minutes, people)
  const taken = takes && people && minutes !== null ? duration(people * minutes * 60_000) : ''
  return (
    <>
      {isOwner ? (
        <div className={`${LINE} flex flex-wrap items-center gap-x-1.5 gap-y-1`} data-testid="microsoft-pace">
          <Trans>
            1 check every{' '}
            <InputNumber
              size="small"
              min={MIN_PACE_MINUTES}
              max={MAX_PACE_MINUTES}
              step={0.5}
              value={minutes}
              onChange={(value) => onChange(value)}
              onBlur={onBlur}
              formatter={(value, info) => (info.userTyping ? info.input : shown(value))}
              aria-label={t`Minutes between two checks at Microsoft`}
              style={{ width: 72 }}
            />{' '}
            minutes
          </Trans>
        </div>
      ) : own ? (
        <p className={LINE} data-testid="microsoft-pace">
          {t`${plural(minutes, { one: '1 check every minute', other: '1 check every # minutes' })}`}
        </p>
      ) : null}
      {own || stored !== null ? null : (
        <p className={LINE} data-testid="microsoft-no-pace">
          {t`${plural(fallbackPerMinute, {
            one: 'No own pace: up to # check a minute.',
            other: 'No own pace: up to # checks a minute.'
          })}`}
        </p>
      )}
      {mailServers === 1 ? (
        <p className={LINE} data-testid="microsoft-pace-web-page">
          {t`This pace is for the addresses that are still asked through the web page.`}
        </p>
      ) : null}
      {faster ? (
        <p className={`${LINE} !text-[#ad6800]`} role="status" data-testid="microsoft-pace-faster">
          {t`Microsoft stopped answering at a faster pace on 12 December.`}
        </p>
      ) : null}
      {takes && people ? (
        <p className={LINE} data-testid="microsoft-pace-takes">
          {t`${plural(people, {
            one: `# waiting person takes about ${taken} at this pace.`,
            other: `# waiting people take about ${taken} at this pace.`
          })}`}
        </p>
      ) : null}
    </>
  )
}
