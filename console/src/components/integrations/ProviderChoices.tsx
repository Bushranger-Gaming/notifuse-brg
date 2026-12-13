import { Fragment, useId, type ReactNode } from 'react'
import { Button, Radio } from 'antd'
import { Trans, useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { Notice } from '../import_validation/Notice'
import { useProviderName } from '../import_validation/job/labels'
import { formatDayAndClock } from '../import_validation/time'
import { canCheck, paceTakesShown, PROVIDERS, type Choice, type Choices, type Provider } from './providerChoices'
import { MicrosoftPace, type MicrosoftPaceProps } from './MicrosoftPace'
import { MicrosoftMailServer, type MicrosoftMailServerProps } from './MicrosoftMailServer'
import { mailServersOn } from './mailServer'
import { waitingAt, type Waiting } from './useWaitingPeople'

const CHOICES: readonly Choice[] = ['check', 'pause', 'off']

const LINE = '!m-0 text-xs leading-[18px] text-[#4b5563]'

interface ProviderChoicesProps {
  isOwner: boolean
  /** What the integration holds now: Off is only newly chosen when it was something else. */
  stored: Choices
  choices: Choices
  waiting: Waiting
  timezone: string
  onChoose: (provider: Provider, choice: Choice) => void
  onRetry: () => void
  /** Microsoft's pace between two checks, shown while its choice is Check. */
  pace: Pick<MicrosoftPaceProps, 'minutes' | 'stored' | 'onChange' | 'onBlur' | 'fallbackPerMinute'>
  /** Whether Microsoft is asked by its mail server, shown right after the pace while its choice is Check. */
  mailServer: Omit<MicrosoftMailServerProps, 'isOwner' | 'timezone' | 'mailLane' | 'specialAnswer' | 'hotmailAnswer'>
}

interface ProviderRowProps extends Omit<ProviderChoicesProps, 'stored' | 'choices'> {
  provider: Provider
  choice: Choice
  /** Off was chosen now and was not what the integration held. */
  switchingOff: boolean
}

function ProviderRow({ provider, choice, switchingOff, isOwner, waiting, timezone, onChoose, onRetry, pace, mailServer }: ProviderRowProps) {
  const { t } = useLingui()
  const nameOf = useProviderName()
  const nameId = useId()
  const reasonId = useId()
  const name = nameOf(provider)
  const people = waitingAt(waiting, provider)
  const yahoo = provider === 'yahoo'
  const hint = yahoo
    ? t`Yahoo, Ymail, Rocketmail and other domains with Yahoo mail`
    : t`Outlook, Hotmail, Live, MSN and other domains with Microsoft mail`
  // Check and Off carry a context: elsewhere in the console they are other words (a branch of an automation, a switch).
  const label: Record<Choice, ReactNode> = {
    check: <Trans context="Providers card: what to do with a provider's addresses">Check</Trans>,
    pause: t`Pause`,
    off: <Trans context="Providers card: what to do with a provider's addresses">Off</Trans>
  }

  // The stop of the Microsoft checks is the server's own: shown while the choice is Check, never changed from here.
  // It says how many wait itself.
  const stopped = !yahoo && choice === 'check' && waiting.kind === 'ready' && waiting.lane?.stopped === true
  const lane = waiting.kind === 'ready' ? waiting.lane : undefined
  // How many of the two mail server switches are on: with one on the pace line of how long they take is left out, with two the pace itself.
  const mailServers = mailServersOn(mailServer.value)
  const since = lane?.since ? formatDayAndClock(lane.since, timezone) : ''

  // What the choice does, in the words of the design. The number is only said when it is known and above zero.
  const lines: string[] = []
  if (choice === 'check') {
    lines.push(t`Addresses are checked before anyone is added.`)
    // The number is said once: by the stop, or by the line of how long they take at Microsoft's own pace.
    const saidAlready = stopped || (provider === 'microsoft' && mailServers === 0 && paceTakesShown(pace.minutes, people))
    if (people && !saidAlready) {
      lines.push(
        t`${plural(people, {
          one: '# person is waiting for their check.',
          other: '# people are waiting for their check.'
        })}`
      )
    }
  } else if (choice === 'pause') {
    if (yahoo) {
      lines.push(t`Nobody is checked and nobody is added. They wait until you choose Off.`)
    } else {
      lines.push(t`Nobody is checked and nobody is added.`)
      if (people) {
        lines.push(
          t`${plural(people, {
            one: '# person is waiting. Choose Check and they are checked in the order of the file.',
            other: '# people are waiting. Choose Check and they are checked in the order of the file.'
          })}`
        )
      }
    }
  } else {
    lines.push(t`People are added without a check, and are not checked later.`)
  }
  const reason = t`Yahoo says yes to every address, so a check tells us nothing.`
  if (yahoo) lines.push(reason)

  // With nobody waiting there is nothing to warn about.
  const warn = switchingOff && people !== 0

  return (
    <div className="flex flex-col gap-2.5" data-testid={`provider-${provider}`}>
      <div className="flex flex-col gap-2.5 min-[520px]:flex-row min-[520px]:items-start min-[520px]:justify-between min-[520px]:gap-4">
        <div className="min-w-0">
          <div id={nameId} className="text-sm font-medium leading-[22px] text-[#1e1e1e]">
            {name}
          </div>
          <div className="text-xs leading-[18px] text-[#5f6775]">{hint}</div>
        </div>
        <Radio.Group
          role="radiogroup"
          aria-labelledby={nameId}
          // One name for each provider's radios: with a shared one the browser lets only one of the two be checked.
          name={nameId}
          value={choice}
          disabled={!isOwner}
          onChange={(event) => onChoose(provider, event.target.value as Choice)}
          className="!flex !w-full shrink-0 min-[520px]:!w-auto [&_.ant-radio-button-wrapper]:flex-1 [&_.ant-radio-button-wrapper]:text-center [&_.ant-radio-button-wrapper-checked.ant-radio-button-wrapper-disabled]:!text-[#1e1e1e]"
        >
          {CHOICES.map((value) => {
            const unavailable = value === 'check' && !canCheck(provider)
            return (
              <Radio.Button
                key={value}
                value={value}
                disabled={unavailable || undefined}
                aria-describedby={unavailable ? reasonId : undefined}
              >
                {label[value]}
              </Radio.Button>
            )
          })}
        </Radio.Group>
      </div>

      {lines.map((line, index) => (
        <Fragment key={line}>
          <p id={line === reason ? reasonId : undefined} className={LINE}>
            {line}
          </p>
          {/* Under the first line of Check: how slowly Microsoft is asked, and whether by its mail server. */}
          {index === 0 && choice === 'check' && provider === 'microsoft' ? (
            <>
              {/* With both switches on nobody is asked through the web page, so its pace is not shown. */}
              {mailServers < 2 ? <MicrosoftPace isOwner={isOwner} people={people} mailServers={mailServers} {...pace} /> : null}
              {/* The warnings of the mail server come from the same status as the waiting people. */}
              <MicrosoftMailServer
                isOwner={isOwner}
                timezone={timezone}
                mailLane={waiting.kind === 'ready' ? waiting.mailLane : undefined}
                specialAnswer={waiting.kind === 'ready' ? waiting.specialAnswer : undefined}
                hotmailAnswer={waiting.kind === 'ready' ? waiting.hotmailAnswer : undefined}
                {...mailServer}
              />
            </>
          ) : null}
        </Fragment>
      ))}

      {stopped ? (
        <Notice tone="warn" title={t`The Microsoft checks stopped`} data-testid="providers-stopped">
          <p className="!m-0">
            {since
              ? t`They stopped themselves on ${since} (${timezone}), because too many checks got no answer.`
              : t`They stopped themselves, because too many checks got no answer.`}
            {people
              ? ` ${t`${plural(people, { one: '# person is waiting.', other: '# people are waiting.' })}`}`
              : ''}
          </p>
          <p className="!m-0 mt-1">{t`A workspace owner can start them again on the page of the import.`}</p>
        </Notice>
      ) : null}

      {warn ? (
        <Notice
          tone="warn"
          title={
            people === null
              ? t`Switching ${name} off adds the waiting people without a check`
              : t`${plural(people, {
                  one: `Switching ${name} off adds # waiting person without a check`,
                  other: `Switching ${name} off adds # waiting people without a check`
                })}`
          }
          data-testid="providers-warning"
          actions={
            <>
              {waiting.kind === 'failed' ? (
                <Button size="small" onClick={onRetry}>
                  {t`Try again`}
                </Button>
              ) : null}
              <Button size="small" onClick={() => onChoose(provider, 'pause')}>
                {t`Pause instead`}
              </Button>
            </>
          }
        >
          {waiting.kind === 'loading' ? (
            <p className="!m-0">{t`Counting the waiting people…`}</p>
          ) : waiting.kind === 'failed' ? (
            <p className="!m-0">{t`We couldn't read how many people are waiting, so we can't show the number.`}</p>
          ) : (
            <p className="!m-0">
              {t`They are added about five minutes after you save, and are not checked later. People in a paused upload are added once you resume it.`}
            </p>
          )}
          <p className="!m-0 mt-1">
            {yahoo
              ? t`Choose Pause if they should wait instead. Then nobody is added.`
              : t`Choose Pause if you only want to stop asking ${name}. Then everybody waits.`}
          </p>
        </Notice>
      ) : null}
    </div>
  )
}

/**
 * Providers: what happens to Microsoft's and Yahoo's addresses in an upload. The choice counts from Save. Check, Pause
 * and Off; Yahoo has no Check. The other providers are always checked and are not shown.
 */
export function ProviderChoices({ stored, choices, ...rest }: ProviderChoicesProps) {
  const { t } = useLingui()
  const headingId = useId()
  return (
    <section
      aria-labelledby={headingId}
      className="mb-6 flex flex-col gap-4 rounded-lg border border-solid border-[#e5e7eb] bg-white p-4"
      data-testid="providers-card"
    >
      <div className="flex flex-col gap-0.5">
        <h3 id={headingId} className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
          {t`Providers`}
        </h3>
        <p className={LINE}>{t`What happens to Microsoft and Yahoo addresses in an upload. The other providers are always checked.`}</p>
        {rest.isOwner ? null : <p className={`${LINE} font-semibold`}>{t`Only workspace owners can change this.`}</p>}
      </div>
      <div className="flex flex-col gap-4">
        {PROVIDERS.map((provider) => (
          <div key={provider} className="border-0 border-solid border-[#f0f0f0] [&:not(:first-child)]:border-t [&:not(:first-child)]:pt-4">
            <ProviderRow
              {...rest}
              provider={provider}
              choice={choices[provider]}
              switchingOff={choices[provider] === 'off' && stored[provider] !== 'off' && rest.isOwner}
            />
          </div>
        ))}
      </div>
    </section>
  )
}
