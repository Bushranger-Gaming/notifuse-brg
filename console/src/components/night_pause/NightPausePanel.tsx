import { useState } from 'react'
import { Button } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { cityOf } from '../settings/warmupRules'
import { useNightPauses } from '../../hooks/useNightPauses'
import { pauseOf, samePause } from './nightPause'
import { NightPauseControl } from './NightPauseControl'
import { NightPauseEffect } from './NightPauseEffect'
import { usePauseWords } from './usePauseWords'
import type { NightPauseInForce, NightPauseSetting } from '../../services/api/nightPause'

interface NightPausePanelProps {
  workspaceId: string
  saved: NightPauseSetting
  inForce?: NightPauseInForce
  value: NightPauseSetting
  onChange: (value: NightPauseSetting) => void
  canManage: boolean
}

/** The pause of one sender domain, a card of its drawer; it is saved with the rest of the drawer. */
export function NightPausePanel({ workspaceId, saved, inForce, value, onChange, canManage }: NightPausePanelProps) {
  const { t } = useLingui()
  const words = usePauseWords()
  const { data, isError, isFetching, refetch } = useNightPauses(workspaceId)
  // Asking again after a failure puts the query back to "pending", so the failure is kept here: the
  // words stay up and the button shows it is busy until there is an answer.
  const [failed, setFailed] = useState(false)
  if (isError && !failed) setFailed(true)
  // Without data a failed request must say so: nothing at all reads as "this sender has no night pause".
  if (!data && failed) {
    return (
      <section
        aria-label={t`Night pause`}
        className="mt-4 flex flex-col gap-3 rounded border border-gray-200 bg-white p-4 text-sm"
        data-testid="sender-night-pause-error"
      >
        <h3 className="!m-0 text-base font-medium">{t`Night pause`}</h3>
        <div>
          <p role="alert" className="!m-0 text-sm text-[#cf1322]">
            {t`The night pause could not be loaded.`}
          </p>
          <p className="!m-0 text-xs leading-[18px] text-[#5f6775]">
            {t`Nothing has changed. The pause that was set still applies.`}
          </p>
        </div>
        <div>
          <Button size="small" loading={isFetching} onClick={() => refetch()}>
            {t`Try again`}
          </Button>
        </div>
      </section>
    )
  }
  if (!data) return null
  const { rule } = data.workspace

  return (
    <section
      aria-label={t`Night pause`}
      className="mt-4 flex flex-col gap-3 rounded border border-gray-200 bg-white p-4 text-sm"
      data-testid="sender-night-pause"
    >
      <div>
        <h3 className="!m-0 text-base font-medium">{t`Night pause`}</h3>
        <p className="!m-0 text-xs leading-[18px] text-[#5f6775]">
          {t`Marketing emails wait during the night and go out when the pause ends. Transactional emails are never paused.`}
        </p>
      </div>
      <NightPauseControl
        value={value}
        onChange={onChange}
        follow={{ label: t`Follow Sending rules`, detail: words(pauseOf({ mode: 'follow' }, rule)) }}
        hours={rule}
        city={cityOf(rule.time_zone)}
        disabled={!canManage}
      />
      <NightPauseEffect
        kind="sender"
        setting={value}
        rule={rule}
        edited={!samePause(value, saved)}
        inForce={inForce}
        items={data.items}
      />
    </section>
  )
}
