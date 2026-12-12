import { describe, it, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { SettingsLink } from './SettingsLink'

vi.mock('@tanstack/react-router', () => ({
  Link: ({
    children,
    to,
    params,
    target,
    rel,
    className,
    ...rest
  }: {
    children: React.ReactNode
    to: string
    params: Record<string, string>
    target?: string
    rel?: string
    className?: string
  } & Record<string, unknown>) => (
    <a
      href="/link"
      data-to={to}
      data-params={JSON.stringify(params)}
      target={target}
      rel={rel}
      className={className}
      data-testid={rest['data-testid'] as string}
      aria-label={rest['aria-label'] as string}
    >
      {children}
    </a>
  )
}))

describe('SettingsLink', () => {
  it('opens the integrations settings of the workspace in a new tab, with the small purple look', () => {
    render(<SettingsLink workspaceId="ws1">Email validation settings</SettingsLink>)

    const link = screen.getByRole('link', { name: 'Email validation settings' })
    expect(link).toHaveAttribute('data-to', '/console/workspace/$workspaceId/settings/$section')
    expect(JSON.parse(link.getAttribute('data-params') ?? '{}')).toEqual({ workspaceId: 'ws1', section: 'integrations' })
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    expect(link).toHaveClass('text-xs', '!text-[#7763f1]')
    expect(link.querySelector('svg')).not.toBeNull()
  })

  it('takes another look, a test id, a label and its own sign for the validator chip', () => {
    render(
      <SettingsLink workspaceId="ws1" testId="chip" ariaLabel="Validator on" className="chip-look" icon={<i data-testid="sign" />}>
        Validator on
      </SettingsLink>
    )

    const link = screen.getByTestId('chip')
    expect(link).toHaveAttribute('aria-label', 'Validator on')
    expect(link).toHaveClass('chip-look')
    expect(link).not.toHaveClass('text-xs')
    expect(screen.getByTestId('sign')).toBeInTheDocument()
  })
})
