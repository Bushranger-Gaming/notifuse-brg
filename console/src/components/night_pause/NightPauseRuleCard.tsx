import { Card, Form } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { cityOf, sendingDayOf, sendingDayStart } from '../settings/warmupRules'
import { useNightPauses } from '../../hooks/useNightPauses'
import { isValidPause, pauseOf, samePause } from './nightPause'
import { NightPauseControl } from './NightPauseControl'
import { NightPauseEffect, PauseFacts } from './NightPauseEffect'
import { usePauseWords } from './usePauseWords'
import type { NightPauseKind, NightPauseRule } from '../../services/api/nightPause'
import type { SendingRules } from '../../services/api/types'

interface NightPauseRuleCardProps {
  workspaceId: string
  /** The rules as they are saved. */
  rules: SendingRules
  saved: NightPauseRule
  locked: boolean
}

/** The workspace's own pause on the Sending rules page, and everything that does something else. */
export function NightPauseRuleCard({ workspaceId, rules, saved, locked }: NightPauseRuleCardProps) {
  const { t } = useLingui()
  const form = Form.useFormInstance()
  const words = usePauseWords()
  const { data } = useNightPauses(workspaceId)
  const typed: NightPauseRule = Form.useWatch('night_pause', form) ?? saved
  const day = sendingDayStart(saved.time_zone, sendingDayOf(rules))
  const kinds: Record<NightPauseKind, string> = { automation: t`Flow`, broadcast: t`Broadcast`, sender: t`Sender` }
  const items = data?.items ?? []
  const ordered = (['automation', 'broadcast', 'sender'] as const).flatMap((kind) =>
    items.filter((item) => item.type === kind)
  )

  return (
    <Card title={t`Night pause`} data-testid="card-night-pause">
      <div className="sr-help mb-4">
        {t`Marketing emails wait during the night and go out when the pause ends. Transactional emails are never paused.`}
      </div>
      <Form.Item
        name="night_pause"
        className="!mb-3"
        // The control says what is wrong beside the hours; this only holds the save back.
        rules={[
          {
            validator: (_, value?: NightPauseRule) =>
              !value || isValidPause(value) ? Promise.resolve() : Promise.reject(new Error(t`The pause must end at another time than it starts.`))
          }
        ]}
        help={false}
      >
        <NightPauseControl city={cityOf(saved.time_zone)} disabled={locked} />
      </Form.Item>
      <div className="flex flex-col gap-2">
        <NightPauseEffect
          kind="workspace"
          setting={typed}
          rule={{ ...saved, ...typed }}
          edited={!samePause(typed, saved)}
          inForce={data?.workspace.in_force}
        />
        <PauseFacts title={t`The sending day starts at ${day.time}, whatever the pause is`} testId="pause-sending-day">
          <p className="!m-0">
            {t`At ${day.time} ${day.city} time (${day.utc} UTC) every sender gets its new daily limit, and senders stopped by the 5% rule start again. Changing the pause doesn't move this.`}
          </p>
        </PauseFacts>
      </div>
      {ordered.length > 0 && (
        <div className="mt-4" data-testid="night-pause-own">
          <h3 className="!mb-2 !mt-0 text-sm font-medium">{t`These do something else`}</h3>
          <ul className="!m-0 list-none p-0">
            {ordered.map((item) => (
              <li
                key={`${item.type} ${item.id}`}
                className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 border-0 border-t border-solid border-[#e5e7eb] py-2"
              >
                <div className="min-w-0">
                  <div className="break-words text-sm">{item.name}</div>
                  <div className="text-xs text-[#5f6775]">{kinds[item.type]}</div>
                </div>
                <div className="text-sm">{words(pauseOf(item.night_pause, saved))}</div>
              </li>
            ))}
          </ul>
        </div>
      )}
    </Card>
  )
}
