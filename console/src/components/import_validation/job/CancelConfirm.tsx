import { useEffect, useId, useRef } from 'react'
import { Button } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { TriangleAlert } from 'lucide-react'
import { formatCount } from '../../../lib/format'

interface CancelConfirmProps {
  /** The people already added to the list: they stay. */
  added: number
  /** The addresses not checked yet: they are never checked. */
  undecided: number
  /** People approved but not added yet: the server adds them even when the import is cancelled. */
  approved: number
  /** People without a check who were ready to join: a cancelled import doesn't add them. */
  ready: number
  /** The lists the people were added to, as a sentence; empty when the page does not know them. */
  lists: string
  /** The import is paused: leaving it alone means leaving it paused. */
  paused: boolean
  busy: boolean
  onKeep: () => void
  onConfirm: () => void
}

/**
 * The question before an import is cancelled, with what stays and what does not. Focus goes to the
 * safe answer when it opens and Escape closes it; the page puts focus back where it came from.
 */
export function CancelConfirm({ added, undecided, approved, ready, lists, paused, busy, onKeep, onConfirm }: CancelConfirmProps) {
  const { t } = useLingui()
  const titleId = useId()
  const textId = useId()
  const keep = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    keep.current?.focus()
  }, [])

  const addedText = formatCount(added)
  const undecidedText = formatCount(undecided)
  const approvedText = formatCount(approved)
  const readyText = formatCount(ready)
  const stays =
    lists !== ''
      ? t`Everyone already added to ${lists} (${addedText}) stays there.`
      : t`Everyone already added (${addedText}) stays in the list.`

  return (
    <div
      role="alertdialog"
      aria-labelledby={titleId}
      aria-describedby={textId}
      onKeyDown={(event) => {
        if (event.key === 'Escape') {
          event.stopPropagation()
          onKeep()
        }
      }}
      className="w-full rounded-md border border-solid border-[#f0f0f0] bg-white p-4 shadow-[0_6px_16px_rgba(0,0,0,0.12)] md:absolute md:right-0 md:top-[calc(100%+8px)] md:z-10 md:w-[380px]"
      data-testid="cancel-confirm"
    >
      <div className="flex items-start gap-2">
        <TriangleAlert aria-hidden size={16} strokeWidth={2} className="mt-[3px] shrink-0 text-[#faad14]" />
        <div className="flex min-w-0 flex-col gap-2">
          <p id={titleId} className="!m-0 text-sm font-medium leading-[22px] text-[#1e1e1e]">
            {t`Cancel this import?`}
          </p>
          <p id={textId} className="!m-0 text-sm leading-[22px] text-[#4b5563]">
            {stays} {approved > 0 ? t`People approved but not added yet (${approvedText}) are added too.` : ''}{' '}
            {t`Addresses not checked yet (${undecidedText}) are never checked.`}{' '}
            {ready > 0 ? t`People without a check who were ready to join (${readyText}) are not added.` : ''} {t`The report stays available.`}
          </p>
        </div>
      </div>
      <div className="mt-3 flex flex-wrap justify-end gap-2">
        <Button size="small" ref={keep} onClick={onKeep} data-testid="keep-running">
          {paused ? t`Keep it paused` : t`Keep running`}
        </Button>
        <Button size="small" type="primary" danger loading={busy} onClick={onConfirm} data-testid="confirm-cancel">
          {t`Cancel import`}
        </Button>
      </div>
    </div>
  )
}
