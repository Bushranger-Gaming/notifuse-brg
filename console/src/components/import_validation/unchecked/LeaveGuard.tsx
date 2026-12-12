import { useEffect } from 'react'
import { Modal } from 'antd'
import { useBlocker } from '@tanstack/react-router'
import { useLingui } from '@lingui/react/macro'
import { formatCount } from '../../../lib/format'

interface LeaveGuardProps {
  /** The import still has people to add, paused or not. */
  active: boolean
  /** The row a later start of the same file goes on from; 1 while nothing has been answered. */
  nextRow: number
  /** Pasted addresses are not resumed. */
  isPaste: boolean
}

/**
 * Asks before the page is left while an import runs in it: the browser's own question for closing or
 * reloading the tab, ours for a link of the console and the Back button.
 */
export function LeaveGuard({ active, nextRow, isPaste }: LeaveGuardProps) {
  const { t } = useLingui()
  // Signed out (the session ended): nothing can be added any more, and the way to the sign-in page is not held up.
  const guards = () => active && localStorage.getItem('auth_token') !== null
  const blocker = useBlocker({ shouldBlockFn: guards, enableBeforeUnload: guards, withResolver: true })

  // The import ended while the question was open: there is nothing left to ask.
  useEffect(() => {
    if (!active && blocker.status === 'blocked') blocker.proceed()
  }, [active, blocker])

  const row = formatCount(nextRow)
  return (
    <Modal
      open={active && blocker.status === 'blocked'}
      title={t`Leave and stop this import?`}
      okText={t`Leave and stop it`}
      cancelText={t`Stay on this page`}
      okButtonProps={{ danger: true }}
      onOk={() => blocker.proceed?.()}
      onCancel={() => blocker.reset?.()}
    >
      <p className="!m-0">
        {t`The import runs in this page and stops when you leave it. Everyone already added stays.`}{' '}
        {isPaste
          ? null
          : nextRow === 1
            ? t`The same file can be started again.`
            : t`Choose the same file again, with the same list and columns, to go on from row ${row}.`}
      </p>
    </Modal>
  )
}
