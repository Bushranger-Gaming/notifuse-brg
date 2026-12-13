import { useState } from 'react'
import { Button, Card } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { useIsWorkspaceOwner } from '../import_validation/job/useIsWorkspaceOwner'
import { PauseAllDialog, ResumeAllDialog } from './PauseAllDialogs'
import { useMarketingPause } from './useMarketingPause'
import { usePausedSince } from './usePausedSince'

/** The switch itself, first on the Sending rules page. It acts at once: the page's Save has no part in it. */
export function PauseAllCard({ workspaceId }: { workspaceId: string }) {
  const { t } = useLingui()
  const { data: pause, isError, refetch } = useMarketingPause(workspaceId)
  const since = usePausedSince(workspaceId, pause)
  const { isOwner } = useIsWorkspaceOwner(workspaceId, true)
  // What was asked stays what is asked: a pause or a resume by somebody else, read while the question is
  // open, must not turn it into the opposite one under the person's finger
  const [asking, setAsking] = useState<'pause' | 'resume' | null>(null)

  let state: string
  if (isError && !pause) state = t`Whether marketing is paused could not be read.`
  else if (pause?.on) state = since ? `${t`Paused.`} ${since}${pause.reason ? `: ${pause.reason}` : ''}` : t`Paused.`
  else state = t`Stops every flow, the Welcome flow included, and every broadcast at once, until somebody resumes them. Sign-up codes still go out.`

  let action = null
  if (isError && !pause) {
    action = <Button onClick={() => void refetch()}>{t`Try again`}</Button>
  } else if (isOwner && pause) {
    action = pause.on ? (
      <Button type="primary" onClick={() => setAsking('resume')}>
        {t`Resume marketing`}
      </Button>
    ) : (
      <Button danger onClick={() => setAsking('pause')}>
        {t`Pause all marketing`}
      </Button>
    )
  }

  return (
    <Card title={t`Pause all marketing`} className="!mb-4" data-testid="card-pause-all">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span className="min-w-0 flex-1 basis-[240px] break-words">{state}</span>
        {action}
      </div>
      <ResumeAllDialog workspaceId={workspaceId} open={asking === 'resume'} onClose={() => setAsking(null)} />
      <PauseAllDialog workspaceId={workspaceId} open={asking === 'pause'} onClose={() => setAsking(null)} />
    </Card>
  )
}
