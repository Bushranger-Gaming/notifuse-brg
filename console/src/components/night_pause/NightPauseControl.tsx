import { Radio, TimePicker } from 'antd'
import { useLingui } from '@lingui/react/macro'
import dayjs from '../../lib/dayjs'
import { DEFAULT_HOURS, isValidPause } from './nightPause'
import type { NightPauseMode, NightPauseSetting } from '../../services/api/nightPause'

interface NightPauseControlProps {
  /** Given by the form item around it, or by the page. */
  value?: NightPauseSetting
  onChange?: (value: NightPauseSetting) => void
  /** The first choice, for a level that can follow the one above: what it follows, and what that does. */
  follow?: { label: string; detail: string }
  /** The hours to start from where the setting has none. */
  hours?: { from?: string; to?: string }
  /** The city whose clock the hours are read on. */
  city: string
  disabled?: boolean
}

const onClock = (time: string) => dayjs(`2000-01-01T${time}`)

/** The choice of a night pause: follow the level above, its own hours, or never. */
export function NightPauseControl({ value, onChange, follow, hours, city, disabled = false }: NightPauseControlProps) {
  const { t } = useLingui()
  const mode = value?.mode ?? (follow ? 'follow' : 'hours')
  const from = value?.from || hours?.from || DEFAULT_HOURS.from
  const to = value?.to || hours?.to || DEFAULT_HOURS.to
  // The hours stay in the value under the other choices too, so that going back shows them again.
  const change = (next: Partial<NightPauseSetting>) => onChange?.({ ...value, mode, from, to, ...next })

  const time = (key: 'from' | 'to', label: string, shown: string) => (
    <TimePicker
      value={onClock(shown)}
      onChange={(picked) => picked && change({ [key]: picked.format('HH:mm') })}
      format="HH:mm"
      allowClear={false}
      needConfirm={false}
      suffixIcon={null}
      showNow={false}
      disabled={disabled || mode !== 'hours'}
      aria-label={label}
      style={{ width: 76 }}
    />
  )

  return (
    <div>
      <Radio.Group
        className="!flex flex-col items-start gap-2.5"
        value={mode}
        onChange={(event) => change({ mode: event.target.value as NightPauseMode })}
        disabled={disabled}
        aria-label={t`Night pause`}
      >
        {follow && (
          <div>
            <Radio value="follow">{follow.label}</Radio>
            <div className="pl-6 text-xs leading-[18px] text-[#5f6775]" data-testid="follow-detail">
              {follow.detail}
            </div>
          </div>
        )}
        {/* The group sets its text size to nothing: everything beside a radio names its own. */}
        <div className="flex flex-wrap items-center gap-2">
          <Radio value="hours" className="!mr-0">{t`Pause from`}</Radio>
          {time('from', t`Pause starts at`, from)}
          <span className="text-sm">{t`to`}</span>
          {time('to', t`Pause ends at`, to)}
          <span className="text-sm text-[#5f6775]">{t`${city} time`}</span>
        </div>
        <Radio value="never">{t`Never pause`}</Radio>
      </Radio.Group>
      {!isValidPause({ mode, from, to }) && (
        <div role="alert" className="mt-2 text-sm text-[#cf1322]">{t`The pause must end at another time than it starts.`}</div>
      )}
    </div>
  )
}
