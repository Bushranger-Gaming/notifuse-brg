import type { ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { ExternalLink } from 'lucide-react'

interface SettingsLinkProps {
  workspaceId: string
  children: ReactNode
  /** The look of the link; by default a small purple text link. */
  className?: string
  testId?: string
  ariaLabel?: string
  /** The sign that it opens elsewhere; by default a small external-link icon after the words. */
  icon?: ReactNode
}

/**
 * The link to the integration's settings, where the connection test lives. It opens in a new tab so a half-filled
 * page is not lost. The one link of the whole area: the start page, the page of one import, Check a list, the
 * status tab and the validator chip all use it.
 */
export function SettingsLink({
  workspaceId,
  children,
  className = 'inline-flex items-center gap-1 text-xs leading-[18px] !font-normal !text-[#7763f1]',
  testId,
  ariaLabel,
  icon = <ExternalLink aria-hidden size={12} strokeWidth={2} />
}: SettingsLinkProps) {
  return (
    <Link
      to="/console/workspace/$workspaceId/settings/$section"
      params={{ workspaceId, section: 'integrations' }}
      target="_blank"
      rel="noopener noreferrer"
      data-testid={testId}
      aria-label={ariaLabel}
      className={className}
    >
      {children}
      {icon}
    </Link>
  )
}
