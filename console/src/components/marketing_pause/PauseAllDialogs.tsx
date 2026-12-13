import { useState } from 'react'
import { Alert, App, Button, Input, Modal } from 'antd'
import { useQuery } from '@tanstack/react-query'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { MARKETING_PAUSE_REASON_MAX, marketingPauseApi } from '../../services/api/marketingPause'
import { useSetMarketingPause } from './useMarketingPause'

interface DialogProps {
  workspaceId: string
  open: boolean
  onClose: () => void
}

const messageOf = (error: unknown) => (error instanceof Error ? error.message : '')

/** Asks before all marketing stops: what stops, what goes on, and why, if the person wants to say. */
export function PauseAllDialog({ workspaceId, open, onClose }: DialogProps) {
  const { t } = useLingui()
  const { message } = App.useApp()
  const [reason, setReason] = useState('')
  const set = useSetMarketingPause(workspaceId)
  const problem = messageOf(set.error)

  const close = () => {
    setReason('')
    set.reset()
    onClose()
  }
  const pause = () =>
    set.mutate(
      { on: true, reason: reason.trim() },
      {
        onSuccess: () => {
          message.success(t`All marketing is paused`)
          close()
        }
      }
    )

  return (
    <Modal
      title={t`Pause all marketing?`}
      open={open}
      onCancel={close}
      footer={[
        <Button key="cancel" onClick={close}>
          {t`Cancel`}
        </Button>,
        <Button key="pause" type="primary" danger loading={set.isPending} onClick={pause}>
          {t`Pause all marketing`}
        </Button>
      ]}
    >
      <div className="flex flex-col gap-3">
        <p className="m-0">
          {t`No email of any flow or broadcast leaves until somebody resumes it, the Welcome flow included. Emails that are due wait, and nobody drops out of a flow.`}
        </p>
        <p className="m-0">{t`Sign-up codes and other transactional emails still go out. An email being handed over at this moment can still leave.`}</p>
        <div>
          <label htmlFor="pause-all-reason" className="mb-1 block">
            {t`Why? (optional, everybody sees it)`}
          </label>
          <Input
            id="pause-all-reason"
            value={reason}
            maxLength={MARKETING_PAUSE_REASON_MAX}
            placeholder={t`E.g. wrong price in the Friday email`}
            onChange={(event) => setReason(event.target.value)}
            onPressEnter={() => {
              if (!set.isPending) pause()
            }}
          />
        </div>
        {set.isError ? <Alert type="error" showIcon title={t`It could not be paused: ${problem}`} /> : null}
      </div>
    </Modal>
  )
}

/** Asks before marketing goes on: how many emails wait, and that they leave at the usual pace. */
export function ResumeAllDialog({ workspaceId, open, onClose }: DialogProps) {
  const { t } = useLingui()
  const { message } = App.useApp()
  const set = useSetMarketingPause(workspaceId)
  const problem = messageOf(set.error)
  const { data } = useQuery({
    queryKey: ['marketing-pause-waiting', workspaceId],
    queryFn: () => marketingPauseApi.get(workspaceId, true),
    enabled: open,
    gcTime: 0,
    retry: false
  })
  const waiting = data?.waiting

  const close = () => {
    set.reset()
    onClose()
  }

  return (
    <Modal
      title={t`Resume marketing?`}
      open={open}
      onCancel={close}
      okText={t`Resume marketing`}
      cancelText={t`Cancel`}
      confirmLoading={set.isPending}
      onOk={() =>
        set.mutate(
          { on: false },
          {
            onSuccess: () => {
              message.success(t`Marketing goes on`)
              close()
            }
          }
        )
      }
    >
      <div className="flex flex-col gap-3">
        {waiting !== undefined ? (
          <p className="m-0 font-medium" data-testid="pause-all-waiting">
            {waiting === 0 ? t`No email waits.` : t`${plural(waiting, { one: '# email waits.', other: '# emails wait.' })}`}
          </p>
        ) : null}
        <p className="m-0">
          {t`Flows and broadcasts go on where they stopped. What waits leaves within the usual limits of each sender and outside the night pause, not all at once.`}
        </p>
        {set.isError ? <Alert type="error" showIcon title={t`It could not be resumed: ${problem}`} /> : null}
      </div>
    </Modal>
  )
}
