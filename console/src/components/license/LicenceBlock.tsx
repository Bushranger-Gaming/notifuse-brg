import type { ReactNode } from 'react'
import { Alert, Button } from 'antd'
import { useNavigate } from '@tanstack/react-router'
import { useLingui } from '@lingui/react/macro'

interface LicenceBlockProps {
  title: string
  /** A second sentence, when the first does not say enough. Most blocks need only the title. */
  description?: ReactNode
  /** The workspace the block is shown in, which is where its one button routes. */
  workspaceId?: string
  className?: string
}

/**
 * The one shape every licence message in the console takes: a plain info banner with a sentence
 * (a second one when needed) and a single button to Settings › Licence.
 *
 * Neutral on purpose. It used to wear a magenta gradient border and a magenta eyebrow, a colour
 * nothing else in the console uses, so a note about the licence outshouted the page it sat on.
 * This is information, not an alarm and not an offer; the standard info alert carries it.
 *
 * One button, for everyone. That page already offers root the key box and the price list, and
 * already tells a member who to ask — so the block repeats neither, and never shows "Buy" to
 * someone who cannot install what they would buy.
 *
 * Presentational only: what to say, and whether to say it, is the caller's — LicenceGateNotice
 * for a locked control, SsoLicenceNotice for the one capability that has no control to lock.
 */
export function LicenceBlock({
  title,
  description,
  workspaceId,
  className = 'mb-4'
}: LicenceBlockProps) {
  const { t } = useLingui()
  const navigate = useNavigate()

  const openLicenseSettings = () => {
    if (!workspaceId) return
    navigate({
      to: '/console/workspace/$workspaceId/settings/$section',
      params: { workspaceId, section: 'licence' }
    })
  }

  return (
    // The spacing class goes on a plain wrapper: on the alert itself, antd's own margin wins and
    // the banner sat flush against whatever came next.
    <div className={className}>
      <Alert
        role="note"
        type="info"
        showIcon
        title={title}
        description={description}
        action={
          workspaceId ? (
            <Button size="small" onClick={openLicenseSettings}>
              {t`Licence settings`}
            </Button>
          ) : undefined
        }
      />
    </div>
  )
}
