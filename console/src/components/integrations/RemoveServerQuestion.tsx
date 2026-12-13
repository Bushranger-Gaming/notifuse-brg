import { Button, Modal } from 'antd'
import { useLingui } from '@lingui/react/macro'

interface RemoveServerQuestionProps {
  /** The server's name, as the row shows it. */
  name: string
  /** Nothing is marked; the row stays as it is. */
  onCancel: () => void
  /** The row is marked "Removed with your next Save", with Undo until then. */
  onRemove: () => void
}

/**
 * The question Remove server asks before a row is marked. What it says counts from Save: until
 * then the row stays where it is, marked, and Undo takes the mark away.
 */
export function RemoveServerQuestion({ name, onCancel, onRemove }: RemoveServerQuestionProps) {
  const { t } = useLingui()
  return (
    <Modal
      open
      title={t`Remove ${name}?`}
      onCancel={onCancel}
      width={480}
      centered
      closable={false}
      destroyOnHidden
      footer={
        <div className="flex flex-col-reverse gap-2 min-[520px]:flex-row min-[520px]:justify-end [&_.ant-btn]:!ms-0">
          <Button onClick={onCancel}>{t`Cancel`}</Button>
          <Button danger onClick={onRemove}>
            {t`Remove server`}
          </Button>
        </div>
      }
    >
      <div className="flex flex-col gap-3 text-sm leading-[22px] text-[#4b5563]" data-testid="remove-server-question">
        <p className="!m-0">
          {t`The other servers do its checks from now on. Nobody is skipped, and nobody is added without a check.`}
        </p>
        <p className="!m-0">{t`Its results so far stay. Its access id and secret are deleted.`}</p>
      </div>
    </Modal>
  )
}
