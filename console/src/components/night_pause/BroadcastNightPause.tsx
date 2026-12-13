import { Form } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { cityOf } from '../settings/warmupRules'
import { useNightPauses } from '../../hooks/useNightPauses'
import { isValidPause, pauseOf, samePause } from './nightPause'
import { NightPauseControl } from './NightPauseControl'
import { NightPauseEffect } from './NightPauseEffect'
import { usePauseWords } from './usePauseWords'
import type { NightPauseInForce, NightPauseSetting } from '../../services/api/nightPause'

interface BroadcastNightPauseProps {
  workspaceId: string
  /** The stored broadcast; a new one follows until it is told otherwise. */
  broadcast?: { night_pause?: NightPauseSetting; night_pause_in_force?: NightPauseInForce }
}

/** The night pause in the form of a broadcast, as its field `night_pause`. Nothing for a server without one. */
export function BroadcastNightPause({ workspaceId, broadcast }: BroadcastNightPauseProps) {
  const { t } = useLingui()
  const form = Form.useFormInstance()
  const words = usePauseWords()
  const { data } = useNightPauses(workspaceId)
  const saved: NightPauseSetting = broadcast?.night_pause ?? { mode: 'follow' }
  const value: NightPauseSetting = Form.useWatch('night_pause', form) ?? saved
  if (!data) return null
  const { rule } = data.workspace
  const { mode, from, to } = pauseOf(value, rule)

  return (
    <div className="mb-6" data-testid="broadcast-night-pause">
      <Form.Item
        name="night_pause"
        label={t`Night pause`}
        initialValue={saved}
        className="!mb-3"
        // The control says what is wrong beside the hours; this only holds the save back.
        rules={[
          {
            validator: (_, typed?: NightPauseSetting) =>
              !typed || isValidPause(typed) ? Promise.resolve() : Promise.reject(new Error(t`The pause must end at another time than it starts.`))
          }
        ]}
        help={false}
      >
        <NightPauseControl
          follow={{ label: t`Follow the sender`, detail: words(pauseOf({ mode: 'follow' }, rule)) }}
          hours={rule}
          city={cityOf(rule.time_zone)}
        />
      </Form.Item>
      <NightPauseEffect
        kind="broadcast"
        setting={value}
        rule={rule}
        edited={!samePause(value, saved)}
        inForce={broadcast?.night_pause_in_force}
        items={data.items}
      />
      {mode === 'hours' && (
        <p className="!mb-0 !mt-2 text-xs text-[#5f6775]">{t`Emails that are not out by ${from} wait and go on at ${to}.`}</p>
      )}
    </div>
  )
}
