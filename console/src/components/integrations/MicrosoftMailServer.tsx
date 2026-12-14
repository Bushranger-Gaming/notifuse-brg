import { useEffect, useId, useRef, useState } from 'react'
import { Input, InputNumber, Radio, Switch } from 'antd'
import { DownOutlined } from '@ant-design/icons'
import { Trans, useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { Notice } from '../import_validation/Notice'
import { formatDayAndClock } from '../import_validation/time'
import type { EmailValidationLaneStop } from '../../services/api/emailValidationJob'
import { useReasonLabel } from '../import_validation/job/reasons'
import type { EmailValidationHotmailAnswer, EmailValidationSpecialAnswer } from '../../services/api/emailValidation'
import type { EmailValidationMicrosoftMailServer } from '../../services/api/workspace'
import {
  advancedNonStandard,
  checksInRange,
  mailServerErrors,
  rangeOf,
  readMailServer,
  STANDARD_SPECIAL_TEXT,
  type MailServerFieldError,
  type MailServerForm,
  type NumberField,
  type RestField
} from './mailServer'

const LINE = '!m-0 text-xs leading-[18px] text-[#4b5563]'
const ERROR = '!m-0 text-xs leading-[18px] text-[#cf1322]'
const LABEL = 'text-sm leading-[22px] text-[#1e1e1e]'

export interface MicrosoftMailServerProps {
  isOwner: boolean
  value: MailServerForm
  onChange: (patch: Partial<MailServerForm>) => void
  /** A number field was left: an emptied one goes back to the stored number, or the default. */
  onSettle: (field: NumberField) => void
  /** The checks a minute that apply with nothing typed: the stored number, or 2. */
  fallbackChecks: number
  /** The checks a minute in all, as the field of the form holds it (4 while it is empty or wrong): the number the Advanced line says. */
  laneChecks: number
  /**
   * What the checks by the mail server count for where the checker servers are answered: for each
   * server while the list holds more than one, for all checks together with one. The line is left
   * out on the older form (the fields of today), which always counts for all checks together.
   */
  perServer?: boolean
  /** What the server holds of this part: a stored switch decides what the notices under the switches say, and what a save leaves out. */
  stored?: EmailValidationMicrosoftMailServer
  /** What a refused save of this part has to show: the field it was refused for, and a number that grows with every refusal. */
  refusal?: { n: number; field: MailServerFieldError } | null
  /** The stop of the checks at Microsoft's mail server, from the validator's status; absent while it never stopped. */
  mailLane?: EmailValidationLaneStop
  /** Whether Microsoft's special reply is still trusted, from the validator's status. */
  specialAnswer?: EmailValidationSpecialAnswer
  /** How a yes from hotmail.com is read, from the validator's status; absent while it is believed. */
  hotmailAnswer?: EmailValidationHotmailAnswer
  /** The workspace's clock, the one the times of the notices are said in. */
  timezone: string
}

interface SwitchRowProps {
  checked: boolean
  disabled: boolean
  label: string
  help: string
  onChange: (checked: boolean) => void
  testId: string
}

/** A switch with its label and its sentence beside it. The text wraps; the switch keeps its place. */
function SwitchRow({ checked, disabled, label, help, onChange, testId }: SwitchRowProps) {
  const id = useId()
  const helpId = useId()
  return (
    <div className="flex items-start gap-3" data-testid={testId}>
      <Switch id={id} className="shrink-0" checked={checked} disabled={disabled} aria-describedby={helpId} onChange={onChange} />
      <div className="min-w-0">
        <label htmlFor={id} className={LABEL}>
          {label}
        </label>
        <p id={helpId} className={LINE}>
          {help}
        </p>
      </div>
    </div>
  )
}

/** What a refused save puts in focus: any field of the part has these two. */
interface Focusable {
  focus: () => void
  nativeElement: HTMLElement | null
}

interface RestNumberProps {
  field: RestField
  label: string
  help?: string
  value: number | null
  /** The range its error names; undefined while the field is not wrong. */
  invalid: { min: number; max: number } | undefined
  disabled: boolean
  onChange: (value: number | null) => void
  onBlur: () => void
  inputRef: (node: Focusable | null) => void
}

/** One whole number of "When Microsoft stops answering": its label, the number, its error and its help, one under the other. */
function RestNumber({ field, label, help, value, invalid, disabled, onChange, onBlur, inputRef }: RestNumberProps) {
  const { t } = useLingui()
  const id = useId()
  const helpId = useId()
  const errorId = useId()
  const describedBy = [help ? helpId : '', invalid ? errorId : ''].filter(Boolean).join(' ')
  const { min, max } = invalid ?? { min: 0, max: 0 }
  return (
    <div className="flex flex-col gap-2" data-testid={`mail-server-${field}`}>
      <label htmlFor={id} className={LABEL}>
        {label}
      </label>
      <InputNumber
        ref={inputRef}
        id={id}
        size="small"
        step={1}
        value={value}
        disabled={disabled}
        aria-describedby={describedBy || undefined}
        aria-invalid={invalid !== undefined || undefined}
        onChange={onChange}
        onBlur={onBlur}
        style={{ width: 96 }}
      />
      {invalid || help ? (
        <div className="flex flex-col gap-1">
          {invalid ? (
            <p id={errorId} className={ERROR} role="alert" data-testid={`mail-server-${field}-error`}>
              {t`Enter a whole number from ${min} to ${max}`}
            </p>
          ) : null}
          {help ? (
            <p id={helpId} className={LINE}>
              {help}
            </p>
          ) : null}
        </div>
      ) : null}
    </div>
  )
}

interface SpecialAnswerNoticeProps {
  /** The "since" moment already on the workspace's clock; empty when the server sent none. */
  since: string
  timezone: string
}

/** The server's own warning that Microsoft's special reply got the same answer for an invented address. */
function SpecialAnswerNotice({ since, timezone }: SpecialAnswerNoticeProps) {
  const { t } = useLingui()
  return (
    <Notice tone="warn" title={t`Microsoft's special reply is not trusted any more`} data-testid="mail-server-distrusted">
      <p className="!m-0">
        {since
          ? t`Since ${since} (${timezone}) an invented address got the same reply, so it no longer counts as "this mailbox exists".`
          : t`An invented address got the same reply, so it no longer counts as "this mailbox exists".`}
      </p>
      <p className="!m-0 mt-1">
        {t`To trust it again, switch "Check all other Microsoft addresses at their mail server" off and save, then switch it on and save.`}
      </p>
    </Notice>
  )
}

/** The server's own warning that the special reply is read as no answer for now, because the test with an invented address was not good. */
function SpecialAnswerUnconfirmedNotice({ since, timezone }: SpecialAnswerNoticeProps) {
  const { t } = useLingui()
  return (
    <Notice tone="warn" title={t`Microsoft's special reply doesn't count for now`} data-testid="mail-server-special-unconfirmed">
      <p className="!m-0">
        {since
          ? t`Since ${since} (${timezone}) our test with an invented address gets no clear answer. Until it does, the special reply doesn't count as "this mailbox exists". The checks go on, and this ends by itself.`
          : t`Our test with an invented address gets no clear answer. Until it does, the special reply doesn't count as "this mailbox exists". The checks go on, and this ends by itself.`}
      </p>
    </Notice>
  )
}

/**
 * The server's own warning that a yes from hotmail.com, hotmail.fr and hotmail.nl passes as "accepts all". The server reads it so
 * when the test with an invented address at hotmail.com was taken three times in a row, or got no answer as often as stopped the
 * lane: so the text says "may accept", not that Microsoft does. The 50 is the server's EmailValidationAcceptsAllPerDay.
 */
function HotmailAnswerNotice({ since, timezone }: SpecialAnswerNoticeProps) {
  const { t } = useLingui()
  const reasonLabel = useReasonLabel()
  const label = reasonLabel('accepts_all')
  return (
    <Notice tone="warn" title={t`A yes from hotmail.com is not certain for now`} data-testid="mail-server-hotmail-unconfirmed">
      <p className="!m-0">
        {since
          ? t`Since ${since} (${timezone}) our test with an invented address at hotmail.com does not get a clear "no such mailbox", so Microsoft may accept every address there. People who get a yes at hotmail.com, hotmail.fr and hotmail.nl pass as "${label}". The checks go on, and this ends by itself.`
          : t`Our test with an invented address at hotmail.com does not get a clear "no such mailbox", so Microsoft may accept every address there. People who get a yes at hotmail.com, hotmail.fr and hotmail.nl pass as "${label}". The checks go on, and this ends by itself.`}
      </p>
      <p className="!m-0 mt-1">{t`At most 50 people a day pass this way. After that, these checks rest.`}</p>
    </Notice>
  )
}

interface MailLaneStoppedProps {
  since: string
  /** When the checks go on again by themselves, already on the workspace's clock; empty when they stay stopped. */
  time: string
  timezone: string
}

/** The server's own warning that the checks at Microsoft's mail server stopped themselves. */
function MailLaneStoppedNotice({ since, time, timezone }: MailLaneStoppedProps) {
  const { t } = useLingui()
  return (
    <Notice tone="warn" title={t`The checks at Microsoft's mail server stopped`} data-testid="mail-server-stopped">
      <p className="!m-0">
        {since
          ? t`They stopped themselves on ${since} (${timezone}), because Microsoft gave no usable answers.`
          : t`They stopped themselves, because Microsoft gave no usable answers.`}
      </p>
      {time ? <p className="!m-0 mt-1">{t`They go on by themselves on ${time} (${timezone}).`}</p> : null}
    </Notice>
  )
}

/**
 * Under Microsoft's pace, while its choice is Check: whether Microsoft is asked by its mail server, for hotmail.com and
 * for every other Microsoft address, and (under Advanced, with at least one switch on) how often and which special reply it
 * reads as a yes, and what happens when Microsoft stops answering (rests, second try, asking again, refusals, the test with an invented
 * address, the people refused twice). Everything counts from Save; the form holds it. A number outside its range, or a
 * text outside 10 to 200 characters (empty allowed), is said under its field and stops Save: nothing is corrected
 * silently. A stopped save opens Advanced on the field that was refused, even when it was closed. Under the switches,
 * four warnings of the server's own, read from its status: the special reply not trusted any more, the special reply that
 * does not count for now, a yes from hotmail.com that is not certain, and the checks at the mail server stopped. All
 * follow the switches as they are stored, not as they sit in the form: they say what the
 * server does now, and nothing here changes it.
 */
export function MicrosoftMailServer({
  isOwner,
  value,
  onChange,
  onSettle,
  fallbackChecks,
  laneChecks,
  perServer,
  stored,
  refusal,
  mailLane,
  specialAnswer,
  hotmailAnswer,
  timezone
}: MicrosoftMailServerProps) {
  const { t } = useLingui()
  const [open, setOpen] = useState(false)
  const [refusedField, setRefusedField] = useState<MailServerFieldError | null>(null)
  const headingId = useId()
  const panelId = useId()
  const checksId = useId()
  const checksHelpId = useId()
  const checksErrorId = useId()
  const textId = useId()
  const textHelpId = useId()
  const textErrorId = useId()
  const restHeadingId = useId()
  const unconfirmedId = useId()
  const unconfirmedHelpId = useId()
  // The fields a refused save can put in focus, by the name of their error.
  const fieldRefs = useRef<Partial<Record<MailServerFieldError, Focusable | null>>>({})
  const anyOn = value.hotmail || value.others
  const errors = mailServerErrors(value, stored)
  const checksInvalid = errors.includes('checks')
  const textInvalid = errors.includes('text')
  // The range under a number of the rest group that is wrong; undefined while it is not.
  const invalidRange = (field: RestField) => (errors.includes(field) ? rangeOf(field, value, stored) : undefined)
  const restRef = (field: RestField) => (node: Focusable | null) => {
    fieldRefs.current[field] = node
  }

  // The checks a minute the two switches share: the number as typed while it is a whole one from 1 to
  // 16, else the number that applies with nothing typed. The texts promise no more than this, and the
  // number in them follows the field while somebody types.
  // The mail server shares the checks a minute in all, so never more than those.
  const checksPerMinute = Math.min(
    value.checksPerMinute !== null && checksInRange(value.checksPerMinute) ? value.checksPerMinute : fallbackChecks,
    laneChecks
  )

  // Every refused save opens Advanced on the field it was refused for: a wrong number under a closed
  // Advanced stops the save with nothing in sight, so this puts the field in sight, again on every
  // later press with the same error. One from before this part was shown (Pause chosen, then Check again) is over.
  const seenRefusal = useRef(refusal?.n ?? 0)
  useEffect(() => {
    if (!refusal || refusal.n === seenRefusal.current) return
    seenRefusal.current = refusal.n
    setOpen(true)
    setRefusedField(refusal.field)
  }, [refusal])

  // The focus and the scroll land once the refused field is rendered, after Advanced opened on it.
  useEffect(() => {
    if (refusedField === null) return
    const field = fieldRefs.current[refusedField]
    if (!field) return
    field.focus()
    const element = field.nativeElement
    // jsdom has no scrollIntoView; what it lacks is skipped, not thrown.
    if (element && typeof element.scrollIntoView === 'function') element.scrollIntoView({ block: 'center' })
    setRefusedField(null)
  }, [refusedField, open])

  // What the notices under the switches follow: the switches as the server holds them.
  const storedOn = readMailServer(stored)

  // What the closed Advanced line names of what is not the standard: a number other than 2 a minute, a text of one's own, rest and test numbers of one's own.
  const nonStandard = advancedNonStandard(value, storedOn)
  const summary = [
    ...(nonStandard.checks !== null
      ? [t`${plural(nonStandard.checks, { one: '# check a minute', other: '# checks a minute' })}`]
      : []),
    ...(nonStandard.ownText ? [t`own text for the special reply`] : []),
    ...(nonStandard.ownRest ? [t`own rest and test settings`] : [])
  ].join(', ')

  return (
    <div className="flex flex-col gap-2.5" role="group" aria-labelledby={headingId} data-testid="microsoft-mail-server">
      <h4 id={headingId} className="!m-0 text-sm font-medium leading-[22px] text-[#1e1e1e]">
        {t`How Microsoft is asked`}
      </h4>

      <SwitchRow
        testId="mail-server-hotmail"
        checked={value.hotmail}
        disabled={!isOwner}
        label={t`Check hotmail.com addresses at their mail server`}
        help={t`On: up to ${plural(checksPerMinute, { one: '# person a minute is checked', other: '# people a minute are checked' })}, for both switches together. Off: they are checked through Microsoft's web page, more slowly.`}
        onChange={(hotmail) => onChange({ hotmail })}
      />
      <SwitchRow
        testId="mail-server-others"
        checked={value.others}
        disabled={!isOwner}
        label={t`Check all other Microsoft addresses at their mail server`}
        help={t`On: outlook.com, Live, MSN, hotmail.com.au and the rest are checked at the same pace, and Microsoft's special reply counts as "this mailbox exists". Off: they are checked through Microsoft's web page, more slowly.`}
        onChange={(others) => onChange({ others })}
      />

      {storedOn.others && specialAnswer?.state === 'distrusted' ? (
        <SpecialAnswerNotice
          since={specialAnswer.since ? formatDayAndClock(specialAnswer.since, timezone) : ''}
          timezone={timezone}
        />
      ) : null}

      {storedOn.others && specialAnswer?.state === 'unconfirmed' ? (
        <SpecialAnswerUnconfirmedNotice
          since={specialAnswer.since ? formatDayAndClock(specialAnswer.since, timezone) : ''}
          timezone={timezone}
        />
      ) : null}

      {storedOn.hotmail && hotmailAnswer?.state === 'unconfirmed' ? (
        <HotmailAnswerNotice
          since={hotmailAnswer.since ? formatDayAndClock(hotmailAnswer.since, timezone) : ''}
          timezone={timezone}
        />
      ) : null}

      {mailLane?.stopped === true && (storedOn.hotmail || storedOn.others) ? (
        <MailLaneStoppedNotice
          since={mailLane.since ? formatDayAndClock(mailLane.since, timezone) : ''}
          time={mailLane.resumes_at ? formatDayAndClock(mailLane.resumes_at, timezone) : ''}
          timezone={timezone}
        />
      ) : null}

      {anyOn ? (
        <div className="flex flex-col gap-2.5">
          <button
            type="button"
            className="m-0 inline-flex cursor-pointer items-center gap-1 self-start border-0 bg-transparent p-0 text-xs font-medium leading-[18px] text-[#4b5563] underline disabled:cursor-not-allowed"
            aria-expanded={open}
            aria-controls={panelId}
            disabled={!isOwner}
            onClick={() => setOpen((current) => !current)}
            data-testid="mail-server-advanced"
          >
            {t`Advanced`}
            {open || summary === '' ? '' : `: ${summary}`}
            <DownOutlined aria-hidden className={`text-[10px] transition-transform ${open ? 'rotate-180' : ''}`} />
          </button>

          <div id={panelId} hidden={!open} className="flex flex-col gap-2.5">
            {open ? (
              <>
                <div className="flex flex-col gap-1">
                  <div className={`${LINE} flex flex-wrap items-center gap-x-1.5 gap-y-1`}>
                    <Trans>
                      <InputNumber
                        ref={(node) => {
                          fieldRefs.current.checks = node
                        }}
                        id={checksId}
                        size="small"
                        step={1}
                        value={value.checksPerMinute}
                        aria-label={t`Checks a minute by the mail server`}
                        disabled={!isOwner}
                        aria-describedby={checksInvalid ? `${checksHelpId} ${checksErrorId}` : checksHelpId}
                        aria-invalid={checksInvalid || undefined}
                        onChange={(checksPerMinute) => onChange({ checksPerMinute })}
                        onBlur={() => onSettle('checksPerMinute')}
                        style={{ width: 72 }}
                      />{' '}
                      checks a minute by the mail server
                    </Trans>
                  </div>
                  {checksInvalid ? (
                    <p id={checksErrorId} className={ERROR} role="alert" data-testid="mail-server-checks-error">
                      {t`Enter a whole number from 1 to 16`}
                    </p>
                  ) : null}
                  <p id={checksHelpId} className={LINE}>
                    {t`All mail servers together get at most ${plural(laneChecks, { one: '# check a minute, Gmail included.', other: '# checks a minute, Gmail included.' })}`}
                  </p>
                  {perServer !== undefined ? (
                    <p className={LINE}>
                      {perServer ? t`For each checker server.` : t`For all checks together.`}
                    </p>
                  ) : null}
                </div>

                {value.others ? (
                  <div className="flex flex-col gap-1">
                    <label htmlFor={textId} className={LABEL}>
                      {t`Microsoft's special reply contains`}
                    </label>
                    <Input
                      ref={(node) => {
                        fieldRefs.current.text = node
                      }}
                      id={textId}
                      size="small"
                      value={value.text}
                      disabled={!isOwner}
                      aria-describedby={textInvalid ? `${textHelpId} ${textErrorId}` : textHelpId}
                      aria-invalid={textInvalid || undefined}
                      placeholder={STANDARD_SPECIAL_TEXT}
                      onChange={(event) => onChange({ text: event.target.value })}
                      onBlur={() => onChange({ text: value.text.trim() })}
                    />
                    {textInvalid ? (
                      <p id={textErrorId} className={ERROR} role="alert" data-testid="mail-server-text-error">
                        {t`Enter 10 to 200 characters, or leave it empty`}
                      </p>
                    ) : null}
                    <p id={textHelpId} className={LINE}>
                      {t`Change this only if Microsoft changes its wording. Empty means the standard text.`}
                    </p>
                  </div>
                ) : null}

                <div
                  className="flex flex-col gap-3 border-0 border-t border-solid border-[#f0f0f0] pt-3"
                  role="group"
                  aria-labelledby={restHeadingId}
                  data-testid="mail-server-rest"
                >
                  <h5 id={restHeadingId} className="!m-0 text-sm font-medium leading-[22px] text-[#1e1e1e]">
                    {t`When Microsoft stops answering`}
                  </h5>
                  <RestNumber
                    field="firstRest"
                    label={t`First rest, in hours`}
                    help={t`After the checks stopped themselves. Each next rest is twice as long.`}
                    value={value.firstRest}
                    invalid={invalidRange('firstRest')}
                    disabled={!isOwner}
                    onChange={(firstRest) => onChange({ firstRest })}
                    onBlur={() => onSettle('firstRest')}
                    inputRef={restRef('firstRest')}
                  />
                  <RestNumber
                    field="longestRest"
                    label={t`Longest rest, in hours`}
                    value={value.longestRest}
                    invalid={invalidRange('longestRest')}
                    disabled={!isOwner}
                    onChange={(longestRest) => onChange({ longestRest })}
                    onBlur={() => onSettle('longestRest')}
                    inputRef={restRef('longestRest')}
                  />
                  <RestNumber
                    field="secondTry"
                    label={t`Second try after, in hours`}
                    help={t`For a person whose first check got no answer.`}
                    value={value.secondTry}
                    invalid={invalidRange('secondTry')}
                    disabled={!isOwner}
                    onChange={(secondTry) => onChange({ secondTry })}
                    onBlur={() => onSettle('secondTry')}
                    inputRef={restRef('secondTry')}
                  />
                  <RestNumber
                    field="askAgain"
                    label={t`Ask a person again after a "no such mailbox", in hours`}
                    help={t`Nobody is left out after one such answer. They are asked once more after this time.`}
                    value={value.askAgain}
                    invalid={invalidRange('askAgain')}
                    disabled={!isOwner}
                    onChange={(askAgain) => onChange({ askAgain })}
                    onBlur={() => onSettle('askAgain')}
                    inputRef={restRef('askAgain')}
                  />
                  <RestNumber
                    field="refusals"
                    label={t`Rest after this many refusals in a row`}
                    help={t`They count for nobody: so many in a row usually means Microsoft refuses us, not that the people are gone.`}
                    value={value.refusals}
                    invalid={invalidRange('refusals')}
                    disabled={!isOwner}
                    onChange={(refusals) => onChange({ refusals })}
                    onBlur={() => onSettle('refusals')}
                    inputRef={restRef('refusals')}
                  />
                  <RestNumber
                    field="controlEvery"
                    label={t`Checks between two tests with an invented address`}
                    help={t`Shows that Microsoft still answers honestly.`}
                    value={value.controlEvery}
                    invalid={invalidRange('controlEvery')}
                    disabled={!isOwner}
                    onChange={(controlEvery) => onChange({ controlEvery })}
                    onBlur={() => onSettle('controlEvery')}
                    inputRef={restRef('controlEvery')}
                  />

                  <div className="flex flex-col gap-2" data-testid="mail-server-unconfirmed">
                    <div id={unconfirmedId} className={LABEL}>
                      {t`People refused twice while Microsoft's answers were in doubt`}
                    </div>
                    <Radio.Group
                      role="radiogroup"
                      aria-labelledby={unconfirmedId}
                      name={unconfirmedId}
                      value={value.unconfirmed}
                      disabled={!isOwner}
                      onChange={(event) => onChange({ unconfirmed: event.target.value })}
                      className="!flex !flex-col !gap-1"
                    >
                      <Radio value="leave_out">{t`Leave them out`}</Radio>
                      <Radio value="add_unchecked" aria-describedby={value.unconfirmed === 'add_unchecked' ? unconfirmedHelpId : undefined}>
                        {t`Add them without a check`}
                      </Radio>
                    </Radio.Group>
                    {value.unconfirmed === 'add_unchecked' ? (
                      <p id={unconfirmedHelpId} className={LINE}>
                        {t`Some of these addresses may bounce.`}
                      </p>
                    ) : null}
                  </div>
                </div>
              </>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  )
}
