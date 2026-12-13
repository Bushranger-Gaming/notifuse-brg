import { useId, useState } from 'react'
import { Input, InputNumber, Switch } from 'antd'
import { DownOutlined } from '@ant-design/icons'
import { Trans, useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { Notice } from '../import_validation/Notice'
import { formatDayAndClock } from '../import_validation/time'
import type { EmailValidationLaneStop } from '../../services/api/emailValidationJob'
import type { EmailValidationSpecialAnswer } from '../../services/api/emailValidation'
import type { MicrosoftMailServerSettings } from '../../services/api/workspace'
import {
  advancedNonStandard,
  mailServerError,
  readMailServer,
  STANDARD_SPECIAL_TEXT,
  type MailServerForm
} from './mailServer'

const LINE = '!m-0 text-xs leading-[18px] text-[#4b5563]'
const ERROR = '!m-0 text-xs leading-[18px] text-[#cf1322]'
const LABEL = 'text-sm leading-[22px] text-[#1e1e1e]'

export interface MicrosoftMailServerProps {
  isOwner: boolean
  value: MailServerForm
  onChange: (patch: Partial<MailServerForm>) => void
  /** The number field was left: an emptied one goes back to the stored number, or 2. */
  onSettleChecks: () => void
  /** The checks a minute that apply with nothing typed: the stored number, or 2. */
  fallbackChecks: number
  /** What the server holds of this part: a stored switch decides what the notices under the switches say, and what a save leaves out. */
  stored?: MicrosoftMailServerSettings
  /** The stop of the checks at Microsoft's mail server, from the validator's status; absent while it never stopped. */
  mailLane?: EmailValidationLaneStop
  /** Whether Microsoft's special reply is still trusted, from the validator's status. */
  specialAnswer?: EmailValidationSpecialAnswer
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
        {t`To trust it again, switch outlook.com, Live and MSN off and save, then switch them on and save.`}
      </p>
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
 * for outlook.com, Live and MSN, and (under Advanced, with at least one switch on) how often and which special reply it
 * reads as a yes. Everything counts from Save; the form holds it. A number that is not a whole number from 1 to 4, or a
 * text outside 10 to 200 characters (empty allowed), is said under its field and stops Save: nothing is corrected
 * silently. Under the switches, two warnings of the server's own, read from its status: the special reply not trusted
 * any more, and the checks at the mail server stopped. Both follow the switches as they are stored, not as they sit in
 * the form: they say what the server does now, and nothing here changes it.
 */
export function MicrosoftMailServer({
  isOwner,
  value,
  onChange,
  onSettleChecks,
  fallbackChecks,
  stored,
  mailLane,
  specialAnswer,
  timezone
}: MicrosoftMailServerProps) {
  const { t } = useLingui()
  const [open, setOpen] = useState(false)
  const headingId = useId()
  const panelId = useId()
  const checksId = useId()
  const checksHelpId = useId()
  const checksErrorId = useId()
  const textId = useId()
  const textHelpId = useId()
  const textErrorId = useId()
  const anyOn = value.hotmail || value.others
  const error = mailServerError(value, stored)
  const checksInvalid = error === 'checks'
  const textInvalid = error === 'text'

  // What the notices under the switches follow: the switches as the server holds them.
  const storedOn = readMailServer(stored)

  // What the closed Advanced line names of what is not the standard: a number other than 2 a minute, a text of one's own.
  const nonStandard = advancedNonStandard(value, fallbackChecks)
  const summary = [
    ...(nonStandard.checks !== null
      ? [t`${plural(nonStandard.checks, { one: '# check a minute', other: '# checks a minute' })}`]
      : []),
    ...(nonStandard.ownText ? [t`own text for the special reply`] : [])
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
        help={t`On: these people are checked in about a second each. Off: they are checked through Microsoft's web page, slowly, as today.`}
        onChange={(hotmail) => onChange({ hotmail })}
      />
      <SwitchRow
        testId="mail-server-others"
        checked={value.others}
        disabled={!isOwner}
        label={t`Check outlook.com, Live and MSN addresses at their mail server`}
        help={t`On: they are checked in about a second each, and Microsoft's special reply counts as "this mailbox exists". Off: they are checked through Microsoft's web page, as today.`}
        onChange={(others) => onChange({ others })}
      />

      {storedOn.others && specialAnswer?.state === 'distrusted' ? (
        <SpecialAnswerNotice
          since={specialAnswer.since ? formatDayAndClock(specialAnswer.since, timezone) : ''}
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
                        id={checksId}
                        size="small"
                        step={1}
                        value={value.checksPerMinute}
                        aria-label={t`Checks a minute by the mail server`}
                        disabled={!isOwner}
                        aria-describedby={checksInvalid ? `${checksHelpId} ${checksErrorId}` : checksHelpId}
                        aria-invalid={checksInvalid || undefined}
                        onChange={(checksPerMinute) => onChange({ checksPerMinute })}
                        onBlur={onSettleChecks}
                        style={{ width: 72 }}
                      />{' '}
                      checks a minute by the mail server
                    </Trans>
                  </div>
                  {checksInvalid ? (
                    <p id={checksErrorId} className={ERROR} role="alert" data-testid="mail-server-checks-error">
                      {t`Enter a whole number from 1 to 4`}
                    </p>
                  ) : null}
                  <p id={checksHelpId} className={LINE}>
                    {t`All mail servers together get at most 4 checks a minute, Gmail included.`}
                  </p>
                </div>

                {value.others ? (
                  <div className="flex flex-col gap-1">
                    <label htmlFor={textId} className={LABEL}>
                      {t`Microsoft's special reply contains`}
                    </label>
                    <Input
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
              </>
            ) : null}
          </div>
        </div>
      ) : null}
    </div>
  )
}
