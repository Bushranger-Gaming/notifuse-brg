import { useState } from 'react'
import { Button, Input, Modal, Tag, Tooltip } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { useUpdateSenderDomain } from '../../hooks/useSenderDomains'
import type { SenderDomainView } from '../../services/api/senderDomains'

/** Shown where a date has not been written. */
const EM_DASH = '—'

const dateOf = (raw: string | undefined): string =>
  raw ? new Date(raw).toLocaleDateString() : EM_DASH

/**
 * The state a sender domain's mail is held by, or its being free to send: one tag with the
 * state's word, whose tooltip says everything about it — the reason its holder gave, when
 * the state began, and who wrote it. Shown wherever a sender's state matters: the Sender
 * domains page's rows and the integration card's senders.
 */
export function SenderDomainStateTag({ view }: { view: SenderDomainView }) {
  const { t } = useLingui()
  const held = view.state.startsWith('held_')
  const reason = view.state_reason ?? t`No reason given`
  return (
    <Tooltip
      title={
        <span data-testid="sender-domain-state-detail">
          {held
            ? t`${reason} — since ${dateOf(view.state_since)} by ${view.state_by || EM_DASH}`
            : t`Sends as it always did`}
        </span>
      }
    >
      {held ? (
        <Tag data-testid="sender-domain-state" color="red">{t`Held`}</Tag>
      ) : (
        <Tag data-testid="sender-domain-state" color="green">{t`Active`}</Tag>
      )}
    </Tooltip>
  )
}

interface SenderHoldButtonProps {
  /** The domain's own view, whose state the button holds or releases. */
  view: SenderDomainView
  /** The workspace the domain belongs to. */
  workspaceId: string
  /** Owners and members with broadcasts:write may hold; everyone else only reads. */
  canManage: boolean
}

/**
 * The Hold/Release button of one sender domain, with the reason a hold asks for. A hold
 * writes `held_manual` with the reason (the server refuses to hold without one), and a
 * release writes `active` and drops the reason: the state, its reason, since and by are
 * written in one audited request each, through the same route the caps and verdicts take.
 */
export function SenderHoldButton({ view, workspaceId, canManage }: SenderHoldButtonProps) {
  const { t } = useLingui()
  const update = useUpdateSenderDomain(workspaceId)
  const [open, setOpen] = useState(false)
  const [reason, setReason] = useState('')

  const held = view.state.startsWith('held_')

  const hold = async () => {
    try {
      await update.mutateAsync({ domain: view.domain, state: 'held_manual', state_reason: reason.trim() })
      setOpen(false)
      setReason('')
    } catch {
      // The server's answer is shown by the antd message interceptor.
    }
  }

  const release = async () => {
    try {
      await update.mutateAsync({ domain: view.domain, state: 'active' })
    } catch {
      // The server's answer is shown by the antd message interceptor.
    }
  }

  if (!canManage) {
    return null
  }

  return (
    <>
      <Button
        size="small"
        danger={!held}
        data-testid={held ? 'release-sender' : 'hold-sender'}
        onClick={() => {
          if (held) {
            void release()
          } else {
            setOpen(true)
          }
        }}
      >
        {held ? t`Release` : t`Hold this sender`}
      </Button>
      <Modal
        title={t`Hold the domain ${view.domain}`}
        open={open}
        onOk={() => void hold()}
        onCancel={() => setOpen(false)}
        okText={t`Hold`}
        cancelText={t`Cancel`}
        okButtonProps={{ disabled: reason.trim() === '' }}
      >
        <p className="!mt-0">
          {t`A held domain's senders send nothing: the pool picks another sender, and a journey whose senders are all held waits until one is released. Queued mail waits in the queue, and is sent the moment the domain is released.`}
        </p>
        <Input
          data-testid="hold-reason"
          placeholder={t`Why hold this domain?`}
          value={reason}
          onChange={(event) => setReason(event.target.value)}
        />
      </Modal>
    </>
  )
}