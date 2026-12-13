import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { WorkspaceLayout } from '../layouts/WorkspaceLayout'
import { useAuth } from '../contexts/AuthContext'
import { useNavigate } from '@tanstack/react-router'
import { isRootUser } from '../services/api/auth'
import { workspaceService } from '../services/api/workspace'

vi.mock('../components/marketing_pause/MarketingPauseBar', () => ({
  MarketingPauseBar: ({ workspaceId }: { workspaceId: string }) => <div data-testid="pause-bar">{workspaceId}</div>
}))
vi.mock('../contexts/AuthContext', () => ({
  useAuth: vi.fn()
}))

// Read at render time, so a test can put the layout on any route before rendering.
let currentPathname = '/console/workspace/ws1'

vi.mock('@tanstack/react-router', () => ({
  Outlet: () => <div data-testid="outlet" />,
  Link: ({ children }: { children: ReactNode }) => <a>{children}</a>,
  useParams: () => ({ workspaceId: 'ws1' }),
  useMatches: () => [{ pathname: currentPathname }],
  useNavigate: vi.fn()
}))

vi.mock('../services/api/auth', () => ({
  isRootUser: vi.fn()
}))

vi.mock('../services/api/workspace', () => ({
  workspaceService: {
    getMembers: vi.fn(),
    update: vi.fn()
  }
}))

// Providers pulling in react-query and the file manager are noise here.
vi.mock('../components/file_manager/context', () => ({
  FileManagerProvider: ({ children }: { children: ReactNode }) => <>{children}</>
}))
vi.mock('../components/LanguageSwitcher', () => ({
  LanguageSwitcher: () => null
}))

const mockNavigate = vi.fn()

const grantAll = (value: boolean) => ({
  contacts: { read: value, write: value },
  lists: { read: value, write: value },
  templates: { read: value, write: value },
  broadcasts: { read: value, write: value },
  transactional: { read: value, write: value },
  workspace: { read: value, write: value },
  message_history: { read: value, write: value },
  blog: { read: value, write: value },
  automations: { read: value, write: value },
  llm: { read: value, write: value },
  web_analytics: { read: value, write: value }
})

// Blog, Web Analytics and SMTP Bridge are hidden until a workspace switches them on; the suites
// that exercise those entries run against a workspace that has.
const ALL_SECTIONS_ON = { show_blog: true, show_web_analytics: true, show_smtp_bridge: true }

const signInWith = (settings: Record<string, unknown>) => {
  vi.clearAllMocks()
  currentPathname = '/console/workspace/ws1'
  vi.mocked(useNavigate).mockReturnValue(mockNavigate as never)
  vi.mocked(isRootUser).mockReturnValue(true)
  vi.mocked(useAuth).mockReturnValue({
    signout: vi.fn(),
    refreshWorkspaces: vi.fn(),
    workspaces: [{ id: 'ws1', name: 'Workspace One', settings }],
    user: { id: 'u1', email: 'root@example.com' }
  } as never)
}

const signInAsRoot = () => signInWith({ console: ALL_SECTIONS_ON })

// The shell's narrow layout is chosen by matchMedia, which jsdom answers "no" to by default.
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

describe('WorkspaceLayout sidebar groups', () => {
  beforeEach(signInAsRoot)

  const openGroup = async (label: string) => {
    render(<WorkspaceLayout />)
    const title = await screen.findByText(label)
    await userEvent.click(title)
    return title
  }

  it('opens the web analytics dashboard when the collapsed group is clicked', async () => {
    await openGroup('Web Analytics')

    expect(mockNavigate).toHaveBeenCalledWith({
      to: '/console/workspace/$workspaceId/web-analytics/$tab',
      params: { workspaceId: 'ws1', tab: 'dashboard' }
    })
  })

  it('does not navigate when the open web analytics group is clicked shut', async () => {
    const title = await openGroup('Web Analytics')
    mockNavigate.mockClear()

    await userEvent.click(title)

    expect(mockNavigate).not.toHaveBeenCalled()
  })

  it('opens templates when the collapsed content group is clicked', async () => {
    await openGroup('Content')

    expect(mockNavigate).toHaveBeenCalledWith({
      to: '/console/workspace/$workspaceId/templates',
      params: { workspaceId: 'ws1' }
    })
  })

  it('falls back to the blog when the member cannot read templates and the blog is switched on', async () => {
    vi.mocked(isRootUser).mockReturnValue(false)
    vi.mocked(workspaceService.getMembers).mockResolvedValue({
      members: [
        {
          user_id: 'u1',
          permissions: { ...grantAll(true), templates: { read: false, write: false } }
        }
      ]
    } as never)

    await openGroup('Content')

    expect(mockNavigate).toHaveBeenCalledWith({
      to: '/console/workspace/$workspaceId/blog',
      params: { workspaceId: 'ws1' }
    })
  })
})

describe('WorkspaceLayout web analytics entries', () => {
  beforeEach(signInAsRoot)

  const selectedLabel = () => document.querySelector('.ant-menu-item-selected')?.textContent ?? null

  it('lists Annotations under the Web Analytics group', async () => {
    render(<WorkspaceLayout />)
    await userEvent.click(await screen.findByText('Web Analytics'))

    expect(screen.getByText('Annotations')).toBeInTheDocument()
  })

  it('highlights the annotations entry on the annotations route', async () => {
    // WEB_ANALYTICS_SECTIONS is the one registration TypeScript cannot catch:
    // a section missing from it falls through to the dashboard entry, so the
    // sidebar says you are somewhere you are not.
    currentPathname = '/console/workspace/ws1/web-analytics/annotations'

    render(<WorkspaceLayout />)
    await screen.findByText('Annotations')

    expect(selectedLabel()).toBe('Annotations')
  })

  it('still highlights the filters entry on the filters route', async () => {
    currentPathname = '/console/workspace/ws1/web-analytics/filters'

    render(<WorkspaceLayout />)
    await screen.findByText('Filters')

    expect(selectedLabel()).toBe('Filters')
  })
})

describe('WorkspaceLayout Import and validation entry', () => {
  beforeEach(signInAsRoot)

  const selectedLabel = () => document.querySelector('.ant-menu-item-selected')?.textContent ?? null

  it('lists Import and validation right under Contacts', async () => {
    render(<WorkspaceLayout />)
    await screen.findByText('Contacts')

    const entries = Array.from(document.querySelectorAll('.ant-menu-item')).map((node) => node.textContent)
    expect(entries.indexOf('Import and validation')).toBe(entries.indexOf('Contacts') + 1)
  })

  it.each([
    '/console/workspace/ws1/contacts/import',
    '/console/workspace/ws1/contacts/import/check',
    '/console/workspace/ws1/contacts/import/status',
    '/console/workspace/ws1/contacts/import/new'
  ])('highlights it on %s, and not Contacts', async (pathname) => {
    currentPathname = pathname
    render(<WorkspaceLayout />)
    await screen.findByText('Import and validation')

    expect(selectedLabel()).toBe('Import and validation')
  })

  it('leaves Contacts highlighted on the contacts page', async () => {
    currentPathname = '/console/workspace/ws1/contacts'
    render(<WorkspaceLayout />)
    await screen.findByText('Import and validation')

    expect(selectedLabel()).toBe('Contacts')
  })

  it('is not listed for a member who cannot reach contacts', async () => {
    signInWith({})
    vi.mocked(isRootUser).mockReturnValue(false)
    vi.mocked(workspaceService.getMembers).mockResolvedValue({
      members: [{ user_id: 'u1', permissions: { ...grantAll(true), contacts: { read: false, write: false } } }]
    } as never)
    render(<WorkspaceLayout />)

    await screen.findByText('Lists')
    expect(screen.queryByText('Import and validation')).not.toBeInTheDocument()
  })
})

describe('WorkspaceLayout optional sections', () => {
  const labels = (selector: string) =>
    Array.from(document.querySelectorAll(selector)).map((node) => node.textContent)

  it('hides Web Analytics and Blog from the sidebar of a workspace that never switched them on', async () => {
    signInWith({})
    render(<WorkspaceLayout />)
    await screen.findByText('Contacts')

    expect(screen.queryByText('Web Analytics')).not.toBeInTheDocument()
    await userEvent.click(screen.getByText('Content'))
    expect(screen.queryByText('File Manager')).not.toBeInTheDocument()
    expect(screen.getByText('Templates')).toBeInTheDocument()
    expect(screen.queryByText('Blog')).not.toBeInTheDocument()
  })

  it('lists File Manager once a storage is set up', async () => {
    signInWith({ file_manager: { endpoint: 'https://s3.example.com', access_key: 'k', bucket: 'images' } })
    render(<WorkspaceLayout />)
    await userEvent.click(await screen.findByText('Content'))
    expect(screen.getByText('File Manager')).toBeInTheDocument()
  })

  it('lists Blog when the workspace switched it on, and Web Analytics when it did', async () => {
    signInWith({ console: { show_blog: true, show_web_analytics: false, show_smtp_bridge: false } })
    render(<WorkspaceLayout />)
    await userEvent.click(await screen.findByText('Content'))

    expect(screen.getByText('Blog')).toBeInTheDocument()
    expect(screen.queryByText('Web Analytics')).not.toBeInTheDocument()
  })

  it('lists Web Analytics when the workspace switched it on', async () => {
    signInWith({ console: { show_blog: false, show_web_analytics: true, show_smtp_bridge: false } })
    render(<WorkspaceLayout />)

    expect(await screen.findByText('Web Analytics')).toBeInTheDocument()
  })

  it('leaves the rest of the sidebar alone', async () => {
    signInWith({})
    render(<WorkspaceLayout />)
    await screen.findByText('Contacts')

    expect(labels('.ant-menu-item, .ant-menu-submenu-title')).toEqual(
      expect.arrayContaining([
        'Dashboard',
        'Contacts',
        'Lists',
        'Broadcasts',
        'Automations',
        'Transactional',
        'Content',
        'Logs',
        'Deliverability',
        'Settings'
      ])
    )
  })

  it('falls back to File Manager when the member cannot read templates and the blog is hidden', async () => {
    signInWith({ file_manager: { endpoint: 'https://s3.example.com', access_key: 'k', bucket: 'images' } })
    vi.mocked(isRootUser).mockReturnValue(false)
    vi.mocked(workspaceService.getMembers).mockResolvedValue({
      members: [
        {
          user_id: 'u1',
          permissions: { ...grantAll(true), templates: { read: false, write: false } }
        }
      ]
    } as never)
    render(<WorkspaceLayout />)

    await userEvent.click(await screen.findByText('Content'))

    expect(mockNavigate).toHaveBeenCalledWith({
      to: '/console/workspace/$workspaceId/file-manager',
      params: { workspaceId: 'ws1' }
    })
  })
})

// The Help menu used to open the vendor's public docs and its public GitHub issue tracker, which
// is where a BRG staff member's bug report, with whatever they pasted into it, would have landed.
describe('WorkspaceLayout help menu', () => {
  const VENDOR = /github\.com\/notifuse|docs\.notifuse\.com/i

  const allHrefs = () =>
    Array.from(document.querySelectorAll('a[href]')).map((anchor) => anchor.getAttribute('href') ?? '')

  it('has no Help menu when the workspace names no help link', async () => {
    signInWith({ console: ALL_SECTIONS_ON })
    render(<WorkspaceLayout />)
    await screen.findByText('Contacts')

    expect(screen.queryByTestId('header-help')).not.toBeInTheDocument()
    expect(screen.queryByText('Documentation')).not.toBeInTheDocument()
    expect(screen.queryByText(/report an issue/i)).not.toBeInTheDocument()
    expect(allHrefs().filter((href) => VENDOR.test(href))).toEqual([])
  })

  it("opens the workspace's own help link, and nothing from the vendor", async () => {
    signInWith({ console: { ...ALL_SECTIONS_ON, help_url: 'https://wiki.example.invalid/crm-help' } })
    render(<WorkspaceLayout />)

    await userEvent.click(await screen.findByTestId('header-help'))
    const link = await screen.findByRole('link', { name: /help and support/i })

    expect(link).toHaveAttribute('href', 'https://wiki.example.invalid/crm-help')
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveAttribute('rel', expect.stringContaining('noopener'))
    expect(screen.queryByText('Documentation')).not.toBeInTheDocument()
    expect(screen.queryByText(/report an issue/i)).not.toBeInTheDocument()
    expect(allHrefs().filter((href) => VENDOR.test(href))).toEqual([])
  })
})

describe('WorkspaceLayout under 768px', () => {
  beforeEach(() => {
    signInAsRoot()
    setViewportNarrow(true)
  })
  afterEach(() => setViewportNarrow(false))

  it('replaces the sidebar with a menu button', async () => {
    render(<WorkspaceLayout />)

    expect(await screen.findByTestId('nav-menu-button')).toBeInTheDocument()
    expect(document.querySelector('.workspace-sider')).toBeNull()
    // The nav lives in the drawer, which is not open yet.
    expect(screen.queryByText('Contacts')).not.toBeInTheDocument()
  })

  it('opens the nav in a drawer from the menu button and closes it when a link is chosen', async () => {
    render(<WorkspaceLayout />)

    await userEvent.click(await screen.findByTestId('nav-menu-button'))
    const drawer = await waitFor(() => {
      const open = document.querySelector('.ant-drawer-open') as HTMLElement | null
      expect(open).not.toBeNull()
      return open as HTMLElement
    })
    expect(within(drawer).getByText('Contacts')).toBeInTheDocument()
    expect(within(drawer).getByText('Dashboard')).toBeInTheDocument()
    expect(within(drawer).getByText('Settings')).toBeInTheDocument()

    await userEvent.click(within(drawer).getByText('Contacts'))

    await waitFor(() => expect(document.querySelector('.ant-drawer-open')).toBeNull())
  })

  it('keeps the workspace switcher and the user menu in the header, on screen', async () => {
    render(<WorkspaceLayout />)

    const header = (await screen.findByTestId('nav-menu-button')).closest('.ant-layout-header') as HTMLElement
    // Logout is one click from the avatar; the email is dropped to make room for it.
    const userMenu = within(header).getByTestId('header-user-menu')
    expect(userMenu).toBeInTheDocument()
    expect(within(userMenu).queryByText('root@example.com')).not.toBeInTheDocument()
    expect(userMenu).toHaveAttribute('aria-label', 'root@example.com')
    expect(header.querySelector('.ant-select')).not.toBeNull()
  })

  it('keeps Help reachable as an icon when the workspace has a help link', async () => {
    signInWith({ console: { ...ALL_SECTIONS_ON, help_url: 'https://wiki.example.invalid/crm-help' } })
    setViewportNarrow(true)
    render(<WorkspaceLayout />)

    const help = await screen.findByTestId('header-help')
    expect(help).toHaveAttribute('aria-label', 'Help')
    expect(within(help).queryByText('Help')).not.toBeInTheDocument()
  })

  it('does not carry the desktop margin or width', async () => {
    render(<WorkspaceLayout />)

    const header = (await screen.findByTestId('nav-menu-button')).closest('.ant-layout-header') as HTMLElement
    expect(header.style.width).toBe('100%')
    const content = screen.getByTestId('outlet').closest('.ant-layout')?.parentElement as HTMLElement
    expect(content.style.marginLeft).toBe('0px')
  })
})

describe('WorkspaceLayout at desktop width', () => {
  beforeEach(() => {
    signInAsRoot()
    setViewportNarrow(false)
  })

  it('keeps the 250px sidebar and no menu button', async () => {
    render(<WorkspaceLayout />)
    await screen.findByText('Contacts')

    expect(document.querySelector('.workspace-sider')).not.toBeNull()
    expect(screen.queryByTestId('nav-menu-button')).not.toBeInTheDocument()
    const content = screen.getByTestId('outlet').closest('.ant-layout')?.parentElement as HTMLElement
    expect(content.style.marginLeft).toBe('250px')
  })
})

// The shared rule that lets a wide table scroll inside its card hangs off a class on the content
// area (lib/outerAppScope). The automations list and the flow builder must never match it, so the
// class is on every outer page and off every automations route.
describe('WorkspaceLayout outer-app content marker', () => {
  beforeEach(() => {
    signInAsRoot()
    setViewportNarrow(false)
  })

  const contentArea = () => screen.getByTestId('outlet').closest('.ant-layout-content') as HTMLElement

  it.each([
    '/console/workspace/ws1',
    '/console/workspace/ws1/contacts',
    '/console/workspace/ws1/lists',
    '/console/workspace/ws1/broadcasts',
    '/console/workspace/ws1/logs',
    '/console/workspace/ws1/deliverability',
    '/console/workspace/ws1/settings/team',
    '/console/workspace/ws1/settings/sending-rules'
  ])('carries the marker on %s', async (pathname) => {
    currentPathname = pathname
    render(<WorkspaceLayout />)
    await screen.findByText('Contacts')

    expect(contentArea()).toHaveClass('workspace-outer-content')
  })

  it.each([
    '/console/workspace/ws1/automations',
    '/console/workspace/ws1/automations/auto-123',
    '/console/workspace/ws1/automations/auto-123/edit'
  ])('does not carry the marker on %s', async (pathname) => {
    currentPathname = pathname
    render(<WorkspaceLayout />)
    await screen.findByText('Contacts')

    expect(contentArea()).not.toHaveClass('workspace-outer-content')
    expect(contentArea().className).not.toMatch(/outer/)
  })

  it('does not carry the marker on the automations routes at a narrow width either', async () => {
    setViewportNarrow(true)
    currentPathname = '/console/workspace/ws1/automations'
    render(<WorkspaceLayout />)
    await screen.findByTestId('nav-menu-button')

    expect(contentArea()).not.toHaveClass('workspace-outer-content')
  })
})

describe('WorkspaceLayout and the pause of all marketing', () => {
  it('carries the red line on a page of any kind', async () => {
    signInWith({})
    render(<WorkspaceLayout />)
    expect(await screen.findByTestId('pause-bar')).toHaveTextContent('ws1')
  })
})
