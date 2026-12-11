import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { WorkspaceSettingsPage } from './WorkspaceSettingsPage'
import { useAuth } from '../contexts/AuthContext'
import { workspaceService } from '../services/api/workspace'

const mockNavigate = vi.fn()
let currentSection = 'team'

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ workspaceId: 'ws1', section: currentSection }),
  useNavigate: () => mockNavigate,
  useBlocker: () => ({ status: 'idle', proceed: undefined, reset: undefined }),
  Link: ({ children }: { children?: React.ReactNode }) => <a>{children}</a>
}))
vi.mock('../contexts/AuthContext', () => ({ useAuth: vi.fn() }))
vi.mock('../services/api/auth', () => ({ isRootUser: () => true }))
vi.mock('../services/api/workspace', () => ({
  workspaceService: { getMembers: vi.fn() }
}))

// The sections are other components' business; the page is only the frame around them.
vi.mock('../components/settings/WorkspaceMembers', () => ({ WorkspaceMembers: () => <div data-testid="section-team" /> }))
vi.mock('../components/settings/GeneralSettings', () => ({ GeneralSettings: () => <div data-testid="section-general" /> }))
vi.mock('../components/settings/SMTPBridgeSettings', () => ({ SMTPBridgeSettings: () => <div data-testid="section-smtp-bridge" /> }))
vi.mock('../components/settings/Integrations', () => ({ Integrations: () => <div data-testid="section-integrations" /> }))
vi.mock('../components/settings/SendingRulesSettings', () => ({ SendingRulesSettings: () => <div data-testid="section-sending-rules" /> }))
vi.mock('../components/settings/SenderDomainsSettings', () => ({ SenderDomainsSettings: () => <div data-testid="section-sender-domains" /> }))
vi.mock('../components/settings/CustomFieldsConfiguration', () => ({ CustomFieldsConfiguration: () => <div data-testid="section-custom-fields" /> }))
vi.mock('../components/settings/BlogSettings', () => ({ BlogSettings: () => <div data-testid="section-blog" /> }))
vi.mock('../components/settings/WebAnalyticsSettings', () => ({ WebAnalyticsSettings: () => <div data-testid="section-web-analytics" /> }))
vi.mock('../components/settings/WebhooksSettings', () => ({ WebhooksSettings: () => <div data-testid="section-webhooks" /> }))
vi.mock('../components/settings/audit_logs/AuditLogsSettings', () => ({ AuditLogsSettings: () => <div data-testid="section-audit-logs" /> }))
vi.mock('../components/settings/LicenseSettings', () => ({ LicenseSettings: () => <div data-testid="section-licence" /> }))
vi.mock('../components/settings/DeleteWorkspace', () => ({ DeleteWorkspaceSection: () => <div data-testid="section-danger-zone" /> }))

const signIn = (settings: Record<string, unknown>) => {
  vi.mocked(useAuth).mockReturnValue({
    refreshWorkspaces: vi.fn(),
    workspaces: [{ id: 'ws1', name: 'Workspace One', settings: { timezone: 'UTC', ...settings } }],
    user: { id: 'u1', email: 'root@example.com' }
  } as never)
}

const setViewportNarrow = (narrow: boolean) => {
  vi.mocked(window.matchMedia).mockImplementation(
    (query: string) =>
      ({
        matches: narrow && query.includes('max-width'),
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn()
      }) as unknown as MediaQueryList
  )
}

const menuLabels = () =>
  Array.from(document.querySelectorAll('.ant-menu-item')).map((node) => node.textContent)

describe('WorkspaceSettingsPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    currentSection = 'team'
    vi.mocked(workspaceService.getMembers).mockResolvedValue({
      members: [{ user_id: 'u1', role: 'owner', permissions: {} }]
    } as never)
    signIn({})
    setViewportNarrow(false)
  })
  afterEach(() => setViewportNarrow(false))

  describe('at desktop width', () => {
    it('lists Sender domains in the menu and opens its page', async () => {
      currentSection = 'sender-domains'
      render(<WorkspaceSettingsPage />)

      expect(await screen.findByTestId('section-sender-domains')).toBeInTheDocument()
      expect(menuLabels()).toContain('Sender domains')
    })

    it('shows the Settings menu beside the section, with no menu button', async () => {
      render(<WorkspaceSettingsPage />)

      expect(await screen.findByTestId('section-team')).toBeInTheDocument()
      expect(screen.queryByTestId('settings-nav-button')).not.toBeInTheDocument()
      expect(menuLabels()).toContain('Integrations')
    })
  })

  describe('under 768px', () => {
    beforeEach(() => setViewportNarrow(true))

    it('keeps the Settings menu out of the page and puts it behind a button above the section', async () => {
      render(<WorkspaceSettingsPage />)

      expect(await screen.findByTestId('settings-nav-button')).toBeInTheDocument()
      expect(await screen.findByTestId('section-team')).toBeInTheDocument()
      expect(menuLabels()).toEqual([])
    })

    it('opens the Settings menu in a drawer, and choosing a section navigates and closes it', async () => {
      render(<WorkspaceSettingsPage />)

      await userEvent.click(await screen.findByTestId('settings-nav-button'))
      const drawer = await waitFor(() => {
        const open = document.querySelector('.ant-drawer-open') as HTMLElement | null
        expect(open).not.toBeNull()
        return open as HTMLElement
      })
      await userEvent.click(within(drawer).getByText('Integrations'))

      expect(mockNavigate).toHaveBeenCalledWith({
        to: '/console/workspace/$workspaceId/settings/$section',
        params: { workspaceId: 'ws1', section: 'integrations' }
      })
      await waitFor(() => expect(document.querySelector('.ant-drawer-open')).toBeNull())
    })
  })

  describe('optional sections', () => {
    it('lists neither Blog, Web Analytics nor SMTP Bridge for a workspace that never switched them on', async () => {
      render(<WorkspaceSettingsPage />)
      await screen.findByTestId('section-team')

      expect(menuLabels()).not.toContain('Blog')
      expect(menuLabels()).not.toContain('Web Analytics')
      expect(menuLabels()).not.toContain('SMTP Bridge')
      expect(menuLabels()).toContain('General')
    })

    it('lists them for a workspace that did', async () => {
      signIn({ console: { show_blog: true, show_web_analytics: true, show_smtp_bridge: true } })
      render(<WorkspaceSettingsPage />)
      await screen.findByTestId('section-team')

      expect(menuLabels()).toEqual(expect.arrayContaining(['Blog', 'Web Analytics', 'SMTP Bridge']))
    })

    it('still opens a hidden section from a direct link: the code stays, only the menu entry goes', async () => {
      currentSection = 'blog'
      render(<WorkspaceSettingsPage />)

      expect(await screen.findByTestId('section-blog')).toBeInTheDocument()
      expect(menuLabels()).not.toContain('Blog')
    })
  })
})
