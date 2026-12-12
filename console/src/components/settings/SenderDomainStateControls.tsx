import { useState } from 'react'
import { Button, Input, Modal, Tag, Tooltip } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { useUpdateSenderDomain } from '../../hooks/useSenderDomains'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { formatDateInTimezone } from '../../lib/workspaceTimezone'
import type { SenderDomainView } from '../../services/api/senderDomains'

/** Shown where a date has not been written. */
const EM_DASH = '—'

const dateOf = (raw: string | undefined, timezone: string): string =>
  raw ? formatDateInTimezone(raw, timezone) : EM_DASH

/** The state a person's hold writes, and the one only a person may release from the console. */
const HELD_MANUAL = 'held_manual'
/** The warm-up gate's hold and a blocklist listing's hold: the controllers' words, changed by API keys only. */
const HELD_GATE = 'held_gate'
const HELD_BLOCKLIST = 'held_blocklist'

/**
 * The state a sender domain's mail is held by, or its being free to send: one tag with the
 * state's word, whose tooltip says everything about it — the reason its holder gave, when
 * the state began, and who wrote it. Shown wherever a sender's state matters: the Sender
 * domains page's rows and the integration card's senders.
 */
export function SenderDomainStateTag({
  view,
  workspaceId
}: {
  view: SenderDomainView
  workspaceId: string
}) {
  const { t } = useLingui()
  // Dates read on the workspace's clock, never the browser's
  const timezone = useWorkspaceTimezone(workspaceId)
  const held = view.state.startsWith('held_')
  const reason = view.state_reason ?? t`No reason given`
  return (
    <Tooltip
      title={
        <span data-testid="sender-domain-state-detail">
          {held
            ? t`${reason} — since ${dateOf(view.state_since, timezone)} by ${view.state_by || EM_DASH}`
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
 * The Hold/Release button of one sender domain, each asking for the reason it is audited
 * with. A hold writes `held_manual` with the reason (the server refuses to hold without
 * one); a release writes `active` with the reason of the release, which the server keeps in
 * the audit log. Release is offered for a person's own hold only: the warm-up gate's and a
 * blocklist listing's holds are changed by their controllers, through API keys, so for them
 * the page says who releases instead of offering a button the server would refuse.
 */
export function SenderHoldButton({ view, workspaceId, canManage }: SenderHoldButtonProps) {
  const { t } = useLingui()
  const update = useUpdateSenderDomain(workspaceId)
  const [open, setOpen] = useState(false)
  const [reason, setReason] = useState('')

  if (!canManage) {
    return null
  }

  if (view.state === HELD_GATE) {
    return (
      <span className="text-xs text-gray-500" data-testid="released-by-controller">
        {t`Released by the warm-up gate`}
      </span>
    )
  }
  if (view.state === HELD_BLOCKLIST) {
    return (
      <span className="text-xs text-gray-500" data-testid="released-by-controller">
        {t`Released when the domain is delisted`}
      </span>
    )
  }

  const releasing = view.state === HELD_MANUAL

  const submit = async () => {
    try {
      await update.mutateAsync(
        releasing
          ? { domain: view.domain, state: 'active', state_reason: reason.trim() }
          : { domain: view.domain, state: HELD_MANUAL, state_reason: reason.trim() }
      )
      setOpen(false)
      setReason('')
    } catch {
      // The server's answer is shown by the antd message interceptor.
    }
  }

  return (
    <>
      <Button
        size="small"
        danger={!releasing}
        data-testid={releasing ? 'release-sender' : 'hold-sender'}
        onClick={() => setOpen(true)}
      >
        {releasing ? t`Release` : t`Hold this domain`}
      </Button>
      <Modal
        title={releasing ? t`Release the domain ${view.domain}` : t`Hold the domain ${view.domain}`}
        open={open}
        onOk={() => void submit()}
        onCancel={() => setOpen(false)}
        okText={releasing ? t`Release` : t`Hold`}
        cancelText={t`Cancel`}
        okButtonProps={{ disabled: reason.trim() === '' || update.isPending }}
      >
        <p className="!mt-0">
          {t`A held domain's senders send nothing: the pool picks another sender, and a journey whose senders are all held waits until one is released. Queued mail waits in the queue, and is sent the moment the domain is released. Transactional mail is not held.`}
        </p>
        <Input
          data-testid="hold-reason"
          placeholder={releasing ? t`Why release this domain?` : t`Why hold this domain?`}
          value={reason}
          onChange={(event) => setReason(event.target.value)}
        />
      </Modal>
    </>
  )
}
