import { useState } from 'react'
import { Button } from 'antd'
import { PauseCircleFilled } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'
import { useIsWorkspaceOwner } from '../import_validation/job/useIsWorkspaceOwner'
import { ResumeAllDialog } from './PauseAllDialogs'
import { useMarketingPause } from './useMarketingPause'
import { usePausedSince } from './usePausedSince'

/** The red line on every page while all marketing is paused. Nothing otherwise. */
export function MarketingPauseBar({ workspaceId }: { workspaceId: string }) {
  const { t } = useLingui()
  const { data: pause } = useMarketingPause(workspaceId)
  const on = pause?.on === true
  // Asked only while there is something for an owner to do
  const { isOwner } = useIsWorkspaceOwner(workspaceId, on)
  const since = usePausedSince(workspaceId, pause)
  const [resuming, setResuming] = useState(false)

  if (!on) return null
  return (
    <div
      role="status"
      data-testid="marketing-pause-bar"
      className="flex flex-wrap items-center gap-x-4 gap-y-1 bg-[#cf1322] px-4 py-2 text-sm leading-[22px] text-white md:px-6"
    >
      <span className="flex min-w-0 flex-1 basis-[220px] items-start gap-2">
        <PauseCircleFilled className="mt-1 shrink-0" aria-hidden />
        <span className="min-w-0 break-words">
          <strong className="font-semibold">{t`All marketing is paused.`}</strong> {since}
          {pause.reason ? `: ${pause.reason}` : null}
        </span>
      </span>
      {isOwner ? (
        <Button size="small" onClick={() => setResuming(true)}>
          {t`Resume`}
        </Button>
      ) : null}
      <ResumeAllDialog workspaceId={workspaceId} open={resuming} onClose={() => setResuming(false)} />
    </div>
  )
}
