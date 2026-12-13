import { useId, useState } from 'react'
import { Input, InputNumber, Switch } from 'antd'
import { DownOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'
import {
  MAX_MAIL_SERVER_CHECKS_PER_MINUTE,
  MAX_SPECIAL_TEXT_LENGTH,
  MIN_MAIL_SERVER_CHECKS_PER_MINUTE,
  STANDARD_SPECIAL_TEXT,
  type MailServerForm
} from './mailServer'

const LINE = '!m-0 text-xs leading-[18px] text-[#4b5563]'
const LABEL = 'text-sm leading-[22px] text-[#1e1e1e]'

export interface MicrosoftMailServerProps {
  isOwner: boolean
  value: MailServerForm
  onChange: (patch: Partial<MailServerForm>) => void
  /** The number field was left: an emptied one goes back to the stored number, or 2. */
  onSettleChecks: () => void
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

/**
 * Under Microsoft's pace, while its choice is Check: whether Microsoft is asked by its mail server, for hotmail.com and
 * for outlook.com, Live and MSN, and (under Advanced, with at least one switch on) how often and which special reply it
 * reads as a yes. Everything counts from Save; the form holds it.
 */
export function MicrosoftMailServer({ isOwner, value, onChange, onSettleChecks }: MicrosoftMailServerProps) {
  const { t } = useLingui()
  const [open, setOpen] = useState(false)
  const headingId = useId()
  const panelId = useId()
  const checksId = useId()
  const checksHelpId = useId()
  const textId = useId()
  const textHelpId = useId()
  const anyOn = value.hotmail || value.others

  return (
    <div className="flex flex-col gap-2.5" role="group" aria-labelledby={headingId} data-testid="microsoft-mail-server">
      <h4 id={headingId} className="!m-0 text-sm font-medium leading-[22px] text-[#1e1e1e]">
        {t`How Microsoft is asked`}
      </h4>

      <SwitchRow
        testId="mail-server-hotmail"
        checked={value.hotmail}
        disabled={!isOwner}
        label={t`Ask hotmail.com by its mail server`}
        help={t`Much faster than Microsoft's web page.`}
        onChange={(hotmail) => onChange({ hotmail })}
      />
      <SwitchRow
        testId="mail-server-others"
        checked={value.others}
        disabled={!isOwner}
        label={t`Ask outlook.com, Live and MSN by their mail server`}
        help={t`Microsoft gives a special reply when one of these mailboxes exists. This reads that reply as a yes.`}
        onChange={(others) => onChange({ others })}
      />

      {anyOn ? (
        <div className="flex flex-col gap-2.5">
          <button
            type="button"
            className="m-0 inline-flex cursor-pointer items-center gap-1 self-start border-0 bg-transparent p-0 text-xs font-medium leading-[18px] text-[#4b5563] underline disabled:cursor-not-allowed"
            aria-expanded={open}
            aria-controls={panelId}
            disabled={!isOwner}
            onClick={() => setOpen((current) => !current)}
          >
            {t`Advanced`}
            <DownOutlined aria-hidden className={`text-[10px] transition-transform ${open ? 'rotate-180' : ''}`} />
          </button>

          <div id={panelId} hidden={!open} className="flex flex-col gap-2.5">
            {open ? (
              <>
                <div className="flex flex-col gap-1">
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                    <label htmlFor={checksId} className={LABEL}>
                      {t`Checks a minute by the mail server`}
                    </label>
                    <InputNumber
                      id={checksId}
                      size="small"
                      min={MIN_MAIL_SERVER_CHECKS_PER_MINUTE}
                      max={MAX_MAIL_SERVER_CHECKS_PER_MINUTE}
                      step={1}
                      precision={0}
                      value={value.checksPerMinute}
                      disabled={!isOwner}
                      aria-describedby={checksHelpId}
                      onChange={(checksPerMinute) => onChange({ checksPerMinute })}
                      onBlur={onSettleChecks}
                      style={{ width: 72 }}
                    />
                  </div>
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
                      maxLength={MAX_SPECIAL_TEXT_LENGTH}
                      value={value.text}
                      disabled={!isOwner}
                      placeholder={STANDARD_SPECIAL_TEXT}
                      aria-describedby={textHelpId}
                      onChange={(event) => onChange({ text: event.target.value })}
                      onBlur={() => onChange({ text: value.text.trim() })}
                    />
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
