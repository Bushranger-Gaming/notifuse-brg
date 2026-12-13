import { useState } from 'react'
import { App, Button, Input, Modal, Tag, Tooltip } from 'antd'
import { InfoCircleOutlined } from '@ant-design/icons'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { ApiError } from '../../services/api/errors'
import type { Contact, EmailCheckStatus } from '../../services/api/contacts'
import { emailSuppressionsApi } from '../../services/api/contacts'
import { mayHaveSuppression, useEmailCheckSentence, useEmailCheckSourceLabel } from './emailCheckLabels'

const STATUS_COLORS: Record<EmailCheckStatus, string> = {
  valid: 'green',
  risky: 'orange',
  invalid: 'red',
  unchecked: 'default'
}

/** The status of an address check as a tag; a contact from before the check is unchecked. */
export function EmailCheckStatusTag({ status }: { status?: string }) {
  const { t } = useLingui()
  switch (status) {
    case 'valid':
      return <Tag color={STATUS_COLORS.valid}>{t`Valid`}</Tag>
    case 'risky':
      return <Tag color={STATUS_COLORS.risky}>{t`Risky`}</Tag>
    case 'invalid':
      return <Tag color={STATUS_COLORS.invalid}>{t`Invalid`}</Tag>
    default:
      return <Tag>{t`Unchecked`}</Tag>
  }
}

interface EmailCheckPanelProps {
  workspaceId: string
  contact?: Contact
  /** The zone the check time is shown in: the workspace's own timezone, else the browser's. */
  timezone?: string
  disabled?: boolean
  /** Called after a suppression was lifted, to read the contact and its timeline again. */
  onLifted?: () => void
}

/**
 * The address check row of the contact details: the status of the last check and what it found, in one
 * line with its date (the exact time and where it came from on the icon), and a button to lift the address's suppression after asking why.
 */
export function EmailCheckPanel({
  workspaceId,
  contact,
  timezone,
  disabled,
  onLifted
}: EmailCheckPanelProps) {
  const { t } = useLingui()
  const { message } = App.useApp()
  const sentence = useEmailCheckSentence()
  const sourceLabel = useEmailCheckSourceLabel()
  const [lifting, setLifting] = useState(false)
  const [saving, setSaving] = useState(false)
  const [reason, setReason] = useState('')
  // The source of a block an owner set by hand. The server refuses to lift such a block unless the
  // request names its source, and says it in the refusal; the dialog then shows it and sends it.
  const [handSource, setHandSource] = useState<string | null>(null)

  if (!contact) return null

  const checkedAt = contact.email_check_at ? formatInTimezone(contact.email_check_at, timezone, 'LLL') : ''
  const source = sourceLabel(contact.email_check_source)
  const canLift = mayHaveSuppression(contact)

  const close = () => {
    setLifting(false)
    setReason('')
    setHandSource(null)
  }

  const lift = async () => {
    const trimmed = reason.trim()
    if (!trimmed) return
    setSaving(true)
    try {
      const { lift: done } = await emailSuppressionsApi.lift({
        workspace_id: workspaceId,
        email: contact.email,
        reason: trimmed,
        ...(handSource !== null ? { source: handSource } : {})
      })
      const back = done?.restored_lists?.length ?? 0
      const left = done?.bounced_lists?.length ?? 0
      const words = [t`Suppression lifted.`]
      if (back > 0) words.push(t`${plural(back, { one: 'Back on # list.', other: 'Back on # lists.' })}`)
      if (left > 0) {
        words.push(
          t`${plural(left, {
            one: '# list still says bounced: nothing shows that it was open before, or the person opted out since.',
            other: '# lists still say bounced: nothing shows that they were open before, or the person opted out since.'
          })}`
        )
      }
      message.success(words.join(' '), left > 0 ? 8 : undefined)
      close()
      onLifted?.()
    } catch (error) {
      if (error instanceof ApiError && error.status === 404) {
        message.warning(t`This address has no suppression to lift`)
        close()
      } else if (error instanceof ApiError && error.status === 409) {
        // Nothing was changed. A block set by hand names its source: show it, and send it on the next try.
        const data = error.data as { source?: unknown; by_hand?: unknown } | undefined
        if (data?.by_hand === true && typeof data.source === 'string') {
          setHandSource(data.source)
        } else {
          setHandSource(null)
          message.warning(error.message)
        }
      } else {
        message.error((error as Error)?.message || t`Failed to lift the suppression`)
      }
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="py-2 px-4 text-xs border-b border-dashed border-gray-300" data-testid="email-check">
      <div className="grid grid-cols-2 gap-1 items-start">
        <span className="font-semibold text-slate-600">
          {t`Email check`}
          {checkedAt && (
            <Tooltip title={t`Checked ${checkedAt}, by: ${source}`} trigger={['hover', 'focus']}>
              <InfoCircleOutlined
                className="ml-1 text-gray-400"
                role="img"
                tabIndex={0}
                aria-label={t`Last check`}
                data-testid="email-check-at"
              />
            </Tooltip>
          )}
        </span>
        <span>
          {/* The rules of an import call a mailbox nobody asked "risky": beside "Not checked yet" that reads as a finding. */}
          <EmailCheckStatusTag status={contact.email_check_reason === 'mailbox_unknown' ? 'unchecked' : contact.email_check_status} />
        </span>
        <span className="col-span-2" data-testid="email-check-sentence">
          {sentence(contact, timezone)}
        </span>
      </div>
      {canLift && (
        <div className="mt-2 flex justify-end">
          <Button size="small" disabled={disabled} onClick={() => setLifting(true)}>
            {t`Lift suppression`}
          </Button>
        </div>
      )}
      <Modal
        title={t`Lift suppression`}
        open={lifting}
        onCancel={close}
        onOk={lift}
        okText={t`Lift suppression`}
        okButtonProps={{ disabled: reason.trim() === '', loading: saving }}
        cancelButtonProps={{ disabled: saving }}
        destroyOnHidden
      >
        <p>{t`The address will be mailed again, on the lists that were closed because it bounced. An unsubscribe or a complaint stays. Say why, so the next person can see it.`}</p>
        {handSource !== null && (
          <>
            <p className="font-semibold" data-testid="email-check-hand-source">
              {t`Blocked by hand: ${handSource}`}
            </p>
            <p>{t`Someone blocked this address on purpose. Lift it only if that block was a mistake.`}</p>
          </>
        )}
        <Input.TextArea
          aria-label={t`Reason`}
          value={reason}
          maxLength={500}
          rows={3}
          onChange={(event) => setReason(event.target.value)}
        />
      </Modal>
    </div>
  )
}
