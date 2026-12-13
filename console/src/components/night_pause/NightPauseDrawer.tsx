import { useState } from 'react'
import { Alert, App, Button, Drawer } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { cityOf } from '../settings/warmupRules'
import { useNightPauses, useSetNightPause } from '../../hooks/useNightPauses'
import { cleanSetting, isValidPause, pauseOf, samePause } from './nightPause'
import { NightPauseControl } from './NightPauseControl'
import { NightPauseEffect } from './NightPauseEffect'
import { usePauseWords } from './usePauseWords'
import type { NightPauseInForce, NightPauseSetting } from '../../services/api/nightPause'

interface NightPauseDrawerProps {
  workspaceId: string
  /** The flow whose pause is shown. Its setting is here only where the server has one. */
  automation: {
    id: string
    name: string
    night_pause?: NightPauseSetting
    night_pause_in_force?: NightPauseInForce
  }
  canWrite: boolean
  onClose: () => void
}

/** The night pause of one flow, opened from the list: it can be changed while the flow runs. */
export function NightPauseDrawer({ workspaceId, automation, canWrite, onClose }: NightPauseDrawerProps) {
  const { t } = useLingui()
  const { message } = App.useApp()
  const words = usePauseWords()
  const { data, isError, refetch } = useNightPauses(workspaceId)
  const write = useSetNightPause(workspaceId)
  const saved: NightPauseSetting = automation.night_pause ?? { mode: 'follow' }
  const [setting, setSetting] = useState(saved)
  const rule = data?.workspace.rule
  const edited = !samePause(setting, saved)
  const name = automation.name

  const save = async () => {
    if (!isValidPause(setting)) return
    if (!edited) {
      onClose()
      return
    }
    try {
      await write.mutateAsync({ kind: 'automation', id: automation.id, ...cleanSetting(setting) })
      message.success(t`Night pause saved`)
      onClose()
    } catch (error) {
      message.error(error instanceof Error ? error.message : t`Failed to save the night pause`)
    }
  }

  return (
    <Drawer
      title={<span className="break-words">{t`Night pause of ${name}`}</span>}
      open
      onClose={onClose}
      size={480}
      styles={{ wrapper: { maxWidth: '100%' } }}
      loading={!rule && !isError}
      footer={
        <div className="flex justify-end gap-2">
          <Button onClick={onClose}>{canWrite ? t`Cancel` : t`Close`}</Button>
          {canWrite && (
            <Button type="primary" onClick={save} loading={write.isPending} disabled={!rule}>
              {t`Save`}
            </Button>
          )}
        </div>
      }
    >
      {!rule && isError && (
        <Alert
          type="error"
          showIcon
          title={t`The night pause could not be loaded.`}
          action={
            <Button size="small" onClick={() => refetch()}>
              {t`Try again`}
            </Button>
          }
        />
      )}
      {rule && (
        <div className="flex flex-col gap-4" data-testid="night-pause-drawer">
          <p className="!m-0 text-xs leading-[18px] text-[#5f6775]">
            {t`Marketing emails wait during the night and go out when the pause ends. Transactional emails are never paused.`}
          </p>
          <NightPauseControl
            value={setting}
            onChange={setSetting}
            follow={{ label: t`Follow the sender`, detail: words(pauseOf({ mode: 'follow' }, rule)) }}
            hours={rule}
            city={cityOf(rule.time_zone)}
            disabled={!canWrite || write.isPending}
          />
          <NightPauseEffect
            kind="automation"
            setting={setting}
            rule={rule}
            edited={edited}
            inForce={automation.night_pause_in_force}
            items={data.items}
          />
        </div>
      )}
    </Drawer>
  )
}
