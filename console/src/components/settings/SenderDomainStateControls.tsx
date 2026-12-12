import { useState } from 'react'
import { Alert, Button, Input, Modal, Tag, Tooltip } from 'antd'
import { ExclamationCircleOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'
import { useUpdateSenderDomain } from '../../hooks/useSenderDomains'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import { senderDomainService, type SenderDomainView } from '../../services/api/senderDomains'
import { ReleaseNumbers } from './ReleaseNumbers'
import { dayOf, isSenderDomainHeld, timeIfToday } from './senderDomainRows'

/** The state a person's hold writes, and the one only a person may release from the console. */
const HELD_MANUAL = 'held_manual'
/** The warm-up gate's hold and a blocklist listing's hold: the controllers' words, changed by API keys only. */
const HELD_GATE = 'held_gate'
const HELD_BLOCKLIST = 'held_blocklist'

/** A green dot and a word: the quiet look of everything that is as it should be. */
export function OkDot({ children }: { children: React.ReactNode }) {
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap">
      <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-[#52c41a]" />
      {children}
    </span>
  )
}

/**
 * The state a sender domain's mail is held by, or its being free to send: a green dot when
 * it sends, a tag that names the holder when it does not. The tooltip says the rest: the
 * reason the holder gave, when the state began, and who wrote it. Shown wherever a sender's
 * state matters: the Sender domains page and the integration card's senders.
 */
export function SenderDomainStateTag({
  view,
  workspaceId,
  stateBy
}: {
  view: SenderDomainView
  /** Whose timezone the tooltip's date is shown in. */
  workspaceId: string
  /** The holder's name, when the caller knows it; the record itself stores only an id. */
  stateBy?: string
}) {
  const { t } = useLingui()
  const timezone = useWorkspaceTimezone(workspaceId)
  if (!isSenderDomainHeld(view)) {
    return (
      <span data-testid="sender-domain-state">
        <OkDot>{t`active`}</OkDot>
      </span>
    )
  }

  const reason = view.state_reason || t`No reason given`
  const since = view.state_since
    ? formatInTimezone(view.state_since, timezone, 'D MMM HH:mm')
    : undefined
  const tag =
    view.state === HELD_MANUAL
      ? { color: 'gold', label: t`held: manual` }
      : view.state === HELD_GATE
        ? { color: 'orange', label: t`held: bounce gate` }
        : view.state === HELD_BLOCKLIST
          ? { color: 'red', label: t`held: blocklist` }
          : { color: 'red', label: t`held` }
  return (
    <Tooltip
      title={
        <span data-testid="sender-domain-state-detail">
          <span className="block">{reason}</span>
          {since && <span className="block">{t`Since ${since}`}</span>}
          {stateBy && <span className="block">{t`By ${stateBy}`}</span>}
        </span>
      }
    >
      <Tag data-testid="sender-domain-state" className="!m-0" color={tag.color}>
        {tag.label}
      </Tag>
    </Tooltip>
  )
}

/**
 * The quieter line under a held state: since when the hold began, or who wrote it. The words
 * the Sender domains page shows under its state, shown there and under an integration's
 * sender state. A `prefix` (the Integrations page's "1 of 2 domains") names how many of the
 * integration's domains the line speaks for.
 */
export function SenderHoldSince({
  view,
  by,
  timezone,
  prefix
}: {
  view: SenderDomainView
  /** The holder's name, when the caller knows it; the record itself stores only an id. */
  by?: string
  timezone: string
  prefix?: string
}) {
  const { t } = useLingui()
  if (!isSenderDomainHeld(view) || !view.state_since) return null
  const day = dayOf(view.state_since, timezone)
  const time = timeIfToday(view.state_since, timezone)
  const since =
    view.state === 'held_manual' && by
      ? t`by ${by} · ${day}`
      : time
        ? t`since ${time} today`
        : t`since ${day}`
  return <>{prefix ? t`${prefix} · ${since}` : since}</>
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
  const timezone = useWorkspaceTimezone(workspaceId)
  const update = useUpdateSenderDomain(workspaceId)
  const [open, setOpen] = useState(false)
  // What the click asked for. Read from the click and not from the row, which another person may
  // change while the question is open: a release must never turn into a hold.
  const [releasing, setReleasing] = useState(false)
  const [reason, setReason] = useState('')
  const [refusal, setRefusal] = useState('')
  const [counted, setCounted] = useState(false)

  if (view.state === HELD_GATE) {
    // Only the server knows when a hold of the gate ends; one without an end stays until the
    // gate releases it, and the page promises no time for it.
    const local = view.state_resumes_at && formatInTimezone(view.state_resumes_at, timezone, 'HH:mm')
    const utc = view.state_resumes_at && formatInTimezone(view.state_resumes_at, 'UTC', 'HH:mm')
    return (
      <span className="text-xs text-gray-500" data-testid="released-by-controller">
        {local
          ? t`Starts again by itself at ${local} (${utc} UTC)`
          : t`Released by the bounce gate, not by hand`}
      </span>
    )
  }
  if (view.state === HELD_BLOCKLIST) {
    return (
      <span className="text-xs text-gray-500" data-testid="released-by-controller">
        {t`Lifts by itself when the domain is off the blocklist`}
      </span>
    )
  }
  if (!canManage) {
    return null
  }

  const held = view.state === HELD_MANUAL
  // A listed domain stays held, so there is nothing to count.
  const counts = releasing && view.blocklist_status !== 'listed'

  const close = () => {
    setOpen(false)
    setReason('')
    setRefusal('')
    setCounted(false)
  }

  const submit = async () => {
    setRefusal('')
    try {
      await update.mutateAsync(
        releasing
          ? { domain: view.domain, state: 'active', state_reason: reason.trim() }
          : { domain: view.domain, state: HELD_MANUAL, state_reason: reason.trim() }
      )
      close()
    } catch (error) {
      // Kept open with the reason typed: the domain is as it was, and the person sees why.
      setRefusal(error instanceof Error ? error.message : t`The change was not saved`)
    }
  }

  return (
    <>
      <Button
        size="small"
        data-testid={held ? 'release-sender' : 'hold-sender'}
        onClick={() => {
          setReleasing(held)
          setOpen(true)
        }}
      >
        {held ? t`Release` : t`Hold this domain`}
      </Button>
      <Modal
        title={
          <span className="flex items-center gap-2">
            <ExclamationCircleOutlined className="!text-[#fa8c16]" />
            {releasing ? t`Release this domain?` : t`Hold this domain?`}
          </span>
        }
        open={open}
        width={420}
        onOk={() => void submit()}
        onCancel={close}
        okText={releasing ? t`Release` : t`Hold domain`}
        cancelText={t`Cancel`}
        okButtonProps={{
          disabled: reason.trim() === '' || (counts && !counted),
          loading: update.isPending
        }}
      >
        <p className="!mt-0">
          {releasing
            ? view.blocklist_status === 'listed'
              ? t`${view.domain} is on a blocklist. After this release it stays held until it is off the list, unless it belongs to a big mail provider such as Gmail.`
              : t`${view.domain} starts sending again at once. Waiting emails go out, except those of players who excluded themselves or whose account is disabled: they are cancelled. Its daily cap and the other rules still apply.`
            : t`Broadcasts and automations stop sending from ${view.domain} until it is released. Emails already waiting go out after the release, except those of players who have excluded themselves by then or whose account is disabled. Transactional emails still go out.`}
        </p>
        {counts && open && (
          <ReleaseNumbers
            onSettled={() => setCounted(true)}
            ask={async () => {
              const { release } = await senderDomainService.update({
                workspace_id: workspaceId,
                domain: view.domain,
                state: 'active',
                preview: true
              })
              if (!release) throw new Error('the server counted nothing')
              return { goingOut: release.released_waiting, cancelled: release.cancelled }
            }}
          />
        )}
        {/* The server creates a record at its first write, and a record carries a cap. */}
        {!releasing && !view.has_record && (
          <p>
            {t`This domain has no daily cap yet. Holding it also gives it one: ${view.daily_cap} emails a day. You can change the cap here afterwards.`}
          </p>
        )}
        <label className="mb-1 block text-gray-500" htmlFor="sender-hold-reason">
          {releasing ? t`Reason (required)` : t`Reason (required, shown while it's held)`}
        </label>
        <Input
          id="sender-hold-reason"
          data-testid="hold-reason"
          maxLength={500}
          placeholder={releasing ? t`e.g. Logins work again` : t`e.g. Provider is refusing logins`}
          value={reason}
          onChange={(event) => setReason(event.target.value)}
        />
        {refusal && <Alert type="error" showIcon className="!mt-3" title={refusal} />}
      </Modal>
    </>
  )
}
