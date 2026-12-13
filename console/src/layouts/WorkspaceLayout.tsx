import { Layout, Menu, Select, Space, Button, Dropdown, Drawer, message, Avatar } from 'antd'
import type { MenuProps } from 'antd'
import { Outlet, Link, useParams, useMatches, useNavigate } from '@tanstack/react-router'
import { FontAwesomeIcon } from '@fortawesome/react-fontawesome'
import { useLingui } from '@lingui/react/macro'
import md5 from 'blueimp-md5'
import { faPaperPlane, faQuestionCircle } from '@fortawesome/free-regular-svg-icons'
import {
  faPlus,
  faPowerOff,
  faTerminal,
  faBarsStaggered,
  faAngleLeft,
  faAngleRight
} from '@fortawesome/free-solid-svg-icons'
import { useAuth } from '../contexts/AuthContext'
import { LanguageSwitcher } from '../components/LanguageSwitcher'
import { Workspace, UserPermissions } from '../services/api/types'
import { useState, useEffect } from 'react'
import { FileManagerProvider } from '../components/file_manager/context'
import { FileManagerSettings } from '../components/file_manager/interfaces'
import { workspaceService } from '../services/api/workspace'
import { createEmptyPermissions, createFullPermissions } from '../services/api/permissions'
import { isRootUser } from '../services/api/auth'
import { useIsNarrow } from '../hooks/useIsNarrow'
import { getConsoleSections } from '../lib/consoleSections'
import { outerAppContentClass } from '../lib/outerAppScope'
import { MarketingPauseBar } from '../components/marketing_pause/MarketingPauseBar'
import { minusBannerOffset, withBannerOffset } from '../components/license/bannerOffset'
import {
  AppstoreOutlined,
  FolderOpenOutlined,
  LineChartOutlined,
  SettingOutlined,
  MenuOutlined,
  DownOutlined
} from '@ant-design/icons'

const { Content, Sider, Header } = Layout

/** Web analytics sub-entries, mirroring the routes under /web-analytics. */
const WEB_ANALYTICS_SECTIONS = ['dashboard', 'live', 'explore', 'goals', 'filters', 'annotations']

/** Collapsible sidebar groups, and the path fragments living inside each. */
const MENU_GROUPS: Record<string, string[]> = {
  'web-analytics': ['/web-analytics'],
  content: ['/templates', '/blog', '/file-manager']
}

type MenuItem = NonNullable<MenuProps['items']>[number]

// Helper function to generate Gravatar URL from email
const getGravatarUrl = (email: string | undefined, size: number = 32): string => {
  if (!email) return ''
  const hash = md5(email.trim().toLowerCase())
  return `https://www.gravatar.com/avatar/${hash}?s=${size}&d=identicon`
}

export function WorkspaceLayout() {
  const { t } = useLingui()
  const { workspaceId } = useParams({ from: '/console/workspace/$workspaceId' })
  const { signout, workspaces, user, refreshWorkspaces } = useAuth()
  const navigate = useNavigate()
  const [collapsed, setCollapsed] = useState(false)
  // Under 768px the side navigation is a drawer behind a menu button, and the manual
  // collapse to an 80px rail does not apply: there is no rail to collapse.
  const isNarrow = useIsNarrow()
  const [navOpen, setNavOpen] = useState(false)
  const railCollapsed = collapsed && !isNarrow
  const [userPermissions, setUserPermissions] = useState<UserPermissions | null>(null)
  const [loadingPermissions, setLoadingPermissions] = useState(true)

  // Use useMatches to determine the current route path
  const matches = useMatches()
  const currentPath = matches[matches.length - 1]?.pathname || ''
  const currentWorkspace = workspaces.find((w) => w.id === workspaceId)
  // Blog, Web Analytics and SMTP Bridge are listed only for a workspace that switched them on,
  // and Help only where the workspace says where it leads.
  const sections = getConsoleSections(currentWorkspace?.settings)
  const isSettingsPage = currentPath.includes('/settings') || currentPath.includes('/blog')

  // The web analytics settings live at /settings/web-analytics and belong to
  // the settings entry, so a settings path belongs to no group.
  const activeGroup = currentPath.includes('/settings')
    ? null
    : (Object.entries(MENU_GROUPS).find(([, fragments]) =>
        fragments.some((fragment) => currentPath.includes(fragment))
      )?.[0] ?? null)
  const inWebAnalytics = activeGroup === 'web-analytics'

  const [openKeys, setOpenKeys] = useState<string[]>(activeGroup ? [activeGroup] : [])

  // Entering a group reveals it and leaving reclaims the rows it costs, so the
  // sidebar only pays for the group you are actually in. One group at a time,
  // and depending on the two flags rather than the path leaves a manual toggle
  // alone for as long as you stay put. While collapsed the rail shows flyouts
  // and rc-menu drives openKeys itself; this restores them on expanding back.
  useEffect(() => {
    if (railCollapsed) return
    setOpenKeys(activeGroup ? [activeGroup] : [])
  }, [activeGroup, railCollapsed])

  // The drawer closes when the route changes and when the screen grows past the breakpoint,
  // so it can never be left open behind the desktop layout.
  useEffect(() => {
    setNavOpen(false)
  }, [currentPath, isNarrow])

  // Fetch user permissions for the current workspace
  useEffect(() => {
    const fetchUserPermissions = async () => {
      if (!user || !workspaceId) {
        setLoadingPermissions(false)
        return
      }

      // If user is root, they have full permissions
      if (isRootUser(user.email)) {
        setUserPermissions(createFullPermissions())
        setLoadingPermissions(false)
        return
      }

      try {
        const response = await workspaceService.getMembers(workspaceId)
        const currentUserMember = response.members.find((member) => member.user_id === user.id)

        if (currentUserMember) {
          // The stored map may be partial or null; a resource it does not mention is denied,
          // which is what the empty base spells out.
          setUserPermissions({ ...createEmptyPermissions(), ...currentUserMember.permissions })
        } else {
          // User is not a member of this workspace, set empty permissions
          setUserPermissions(createEmptyPermissions())
        }
      } catch (error) {
        console.error('Failed to fetch user permissions', error)
        // On error, assume no permissions
        setUserPermissions(createEmptyPermissions())
      } finally {
        setLoadingPermissions(false)
      }
    }

    fetchUserPermissions()
  }, [workspaceId, user])

  // Helper function to check if user has access to a resource
  const hasAccess = (resource: keyof UserPermissions): boolean => {
    if (!userPermissions) return false
    // User needs at least read or write permission to access the resource
    const permissions = userPermissions[resource]
    return permissions?.read || permissions?.write || false
  }

  // Group titles are plain text, so a click on one only toggles it. Opening a
  // group also lands on its first entry, which is what the click was reaching
  // for; closing it goes nowhere, so the caret keeps its meaning. The collapsed
  // rail opens these submenus on hover, where navigating would follow the mouse.
  const handleOpenChange: MenuProps['onOpenChange'] = (keys) => {
    const opened = keys.find((key) => !openKeys.includes(key))
    setOpenKeys(keys)
    if (railCollapsed || !opened) return
    if (opened === 'web-analytics') {
      navigate({
        to: '/console/workspace/$workspaceId/web-analytics/$tab',
        params: { workspaceId, tab: 'dashboard' }
      })
    } else if (opened === 'content') {
      // Mirrors the first child the group actually renders.
      if (hasAccess('templates')) {
        navigate({ to: '/console/workspace/$workspaceId/templates', params: { workspaceId } })
      } else if (sections.blog) {
        navigate({ to: '/console/workspace/$workspaceId/blog', params: { workspaceId } })
      } else {
        navigate({ to: '/console/workspace/$workspaceId/file-manager', params: { workspaceId } })
      }
    }
  }

  // Determine which key should be selected based on the current path
  let selectedKey = 'analytics' // Default to analytics/dashboard
  if (currentPath.includes('/settings')) {
    // Must be checked before '/web-analytics': the web analytics settings live
    // at /settings/web-analytics and belong to the settings entry.
    selectedKey = 'settings'
  } else if (inWebAnalytics) {
    // /web-analytics alone redirects to the dashboard, so an unrecognized
    // trailing segment lands on the same entry the user ends up looking at.
    const section = currentPath.split('/web-analytics/')[1]?.split('/')[0] ?? ''
    selectedKey = WEB_ANALYTICS_SECTIONS.includes(section)
      ? `web-analytics-${section}`
      : 'web-analytics-dashboard'
  } else if (currentPath.includes('/lists')) {
    selectedKey = 'lists'
  } else if (currentPath.includes('/templates')) {
    selectedKey = 'templates'
  } else if (currentPath.includes('/blog')) {
    selectedKey = 'blog'
  } else if (currentPath.includes('/contacts/import')) {
    // Before '/contacts', which it also contains.
    selectedKey = 'contacts-import'
  } else if (currentPath.includes('/contacts')) {
    selectedKey = 'contacts'
  } else if (currentPath.includes('/file-manager')) {
    selectedKey = 'file-manager'
  } else if (currentPath.includes('/transactional-notifications')) {
    selectedKey = 'transactional-notifications'
  } else if (currentPath.includes('/logs')) {
    selectedKey = 'logs'
  } else if (currentPath.includes('/deliverability')) {
    selectedKey = 'deliverability'
  } else if (currentPath.includes('/broadcasts')) {
    selectedKey = 'broadcasts'
  } else if (currentPath.includes('/automations')) {
    selectedKey = 'automations'
  }

  const handleWorkspaceChange = (workspaceId: string) => {
    if (workspaceId === 'new-workspace') {
      // Navigate to workspace creation page or open a modal
      navigate({ to: '/console/workspace/create' })
      return
    }

    navigate({
      to: '/console/workspace/$workspaceId',
      params: { workspaceId }
    })
  }

  // Function to handle workspace settings update
  const handleUpdateWorkspaceSettings = async (settings: FileManagerSettings): Promise<void> => {
    const workspace = workspaces.find((w) => w.id === workspaceId)
    if (!workspace) {
      message.error(t`Workspace not found`)
      return
    }

    try {
      // Update workspace using workspace service
      await workspaceService.update({
        id: workspace.id,
        name: workspace.name,
        settings: {
          ...workspace.settings,
          file_manager: settings
        }
      })

      // Refresh workspaces from context
      await refreshWorkspaces()

      message.success(t`Workspace settings updated successfully`)
    } catch (error: unknown) {
      console.error('Error updating workspace settings:', error)
      const errorMessage = error instanceof Error ? error.message : t`Unknown error`
      message.error(t`Failed to update workspace settings: ${errorMessage}`)
    }
  }

  // Templates, Blog and File Manager are the material you author and reuse.
  // Built here rather than inline so the group can be dropped entirely when a
  // member can reach none of it, instead of showing an empty expandable row.
  // Children carry no icons, matching the Web Analytics submenu.
  const contentChildren: MenuItem[] = []
  const filesAreSetUp = Boolean(currentWorkspace?.settings?.file_manager?.bucket)
  if (hasAccess('templates')) {
    contentChildren.push({
      key: 'templates',
      label: (
        <Link to="/console/workspace/$workspaceId/templates" params={{ workspaceId }}>
          {t`Templates`}
        </Link>
      )
    })
  }
  if (hasAccess('workspace')) {
    if (sections.blog) {
      contentChildren.push({
        key: 'blog',
        label: (
          <Link to="/console/workspace/$workspaceId/blog" params={{ workspaceId }}>
            {t`Blog`}
          </Link>
        )
      })
    }
    // Until a storage is set up the page has nothing to show. The picture picker of the email editor sets one up, and the
    // page's address still opens it.
    if (filesAreSetUp) contentChildren.push({
      key: 'file-manager',
      label: (
        <Link to="/console/workspace/$workspaceId/file-manager" params={{ workspaceId }}>
          {t`File Manager`}
        </Link>
      )
    })
  }

  const menuItems = [
    hasAccess('message_history') && {
      key: 'analytics',
      // icon: <FontAwesomeIcon icon={faChartLine} size="sm" style={{ opacity: 0.7 }} />,
      icon: <AppstoreOutlined />,
      label: (
        <Link to="/console/workspace/$workspaceId" params={{ workspaceId }}>
          {t`Dashboard`}
        </Link>
      )
    },
    hasAccess('web_analytics') &&
      sections.webAnalytics && {
      key: 'web-analytics',
      icon: <LineChartOutlined />,
      // A submenu rather than a link: the caret on the right toggles the
      // section, and handleOpenChange lands on the dashboard when it opens.
      label: t`Web Analytics`,
      children: [
        {
          key: 'web-analytics-dashboard',
          label: (
            <Link
              to="/console/workspace/$workspaceId/web-analytics/$tab"
              params={{ workspaceId, tab: 'dashboard' }}
            >
              {t`Dashboard`}
            </Link>
          )
        },
        {
          key: 'web-analytics-live',
          label: (
            <Link to="/console/workspace/$workspaceId/web-analytics/live" params={{ workspaceId }}>
              {t`Live`}
            </Link>
          )
        },
        {
          key: 'web-analytics-explore',
          label: (
            <Link
              to="/console/workspace/$workspaceId/web-analytics/$tab"
              params={{ workspaceId, tab: 'explore' }}
            >
              {t`Explore`}
            </Link>
          )
        },
        {
          key: 'web-analytics-goals',
          label: (
            <Link
              to="/console/workspace/$workspaceId/web-analytics/$tab"
              params={{ workspaceId, tab: 'goals' }}
            >
              {t`Goals`}
            </Link>
          )
        },
        {
          key: 'web-analytics-filters',
          label: (
            <Link
              to="/console/workspace/$workspaceId/web-analytics/$tab"
              params={{ workspaceId, tab: 'filters' }}
            >
              {t`Filters`}
            </Link>
          )
        },
        {
          key: 'web-analytics-annotations',
          label: (
            <Link
              to="/console/workspace/$workspaceId/web-analytics/$tab"
              params={{ workspaceId, tab: 'annotations' }}
            >
              {t`Annotations`}
            </Link>
          )
        }
      ]
    },
    hasAccess('contacts') && {
      key: 'contacts',
      // icon: <ContactsOutlined />,
      icon: (
        <svg
          xmlns="http://www.w3.org/2000/svg"
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="lucide lucide-square-user-round-icon lucide-square-user-round opacity-70"
        >
          <path d="M18 21a6 6 0 0 0-12 0" />
          <circle cx="12" cy="11" r="4" />
          <rect width="18" height="18" x="3" y="3" rx="2" />
        </svg>
      ),
      label: (
        <Link to="/console/workspace/$workspaceId/contacts" params={{ workspaceId }}>
          {t`Contacts`}
        </Link>
      )
    },
    hasAccess('contacts') && {
      key: 'contacts-import',
      icon: (
        <svg
          xmlns="http://www.w3.org/2000/svg"
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="lucide lucide-user-round-check-icon lucide-user-round-check opacity-70"
        >
          <path d="M2 21a8 8 0 0 1 13.292-6" />
          <circle cx="10" cy="8" r="5" />
          <path d="m16 19 2 2 4-4" />
        </svg>
      ),
      label: (
        <Link to="/console/workspace/$workspaceId/contacts/import" params={{ workspaceId }}>
          {t`Import and validation`}
        </Link>
      )
    },
    hasAccess('lists') && {
      key: 'lists',
      // icon: <FontAwesomeIcon icon={faFolderOpen} size="sm" style={{ opacity: 0.7 }} />,
      icon: <FolderOpenOutlined />,
      label: (
        <Link to="/console/workspace/$workspaceId/lists" params={{ workspaceId }}>
          {t`Lists`}
        </Link>
      )
    },
    hasAccess('broadcasts') && {
      key: 'broadcasts',
      icon: <FontAwesomeIcon icon={faPaperPlane} size="sm" style={{ opacity: 0.7 }} />,
      label: (
        <Link to="/console/workspace/$workspaceId/broadcasts" params={{ workspaceId }}>
          {t`Broadcasts`}
        </Link>
      )
    },
    hasAccess('automations') && {
      key: 'automations',
      icon: (
        <svg
          xmlns="http://www.w3.org/2000/svg"
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="lucide lucide-workflow-icon lucide-workflow opacity-70"
        >
          <rect width="8" height="8" x="3" y="3" rx="2" />
          <path d="M7 11v4a2 2 0 0 0 2 2h4" />
          <rect width="8" height="8" x="13" y="13" rx="2" />
        </svg>
      ),
      label: (
        <Link to="/console/workspace/$workspaceId/automations" params={{ workspaceId }}>
          {t`Automations`}
        </Link>
      )
    },
    hasAccess('transactional') && {
      key: 'transactional-notifications',
      icon: <FontAwesomeIcon icon={faTerminal} size="sm" style={{ opacity: 0.7 }} />,
      label: (
        <Link
          to="/console/workspace/$workspaceId/transactional-notifications"
          params={{ workspaceId }}
        >
          {t`Transactional`}
        </Link>
      )
    },
    contentChildren.length > 0 && {
      key: 'content',
      icon: (
        <svg
          xmlns="http://www.w3.org/2000/svg"
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="lucide lucide-files-icon lucide-files opacity-70"
        >
          <path d="M20 7h-3a2 2 0 0 1-2-2V2" />
          <path d="M9 18a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h7l4 4v10a2 2 0 0 1-2 2Z" />
          <path d="M3 7.6v12.8A1.6 1.6 0 0 0 4.6 22h9.8" />
        </svg>
      ),
      label: t`Content`,
      children: contentChildren
    },
    hasAccess('message_history') && {
      key: 'logs',
      icon: <FontAwesomeIcon icon={faBarsStaggered} size="sm" style={{ opacity: 0.7 }} />,
      label: (
        <Link to="/console/workspace/$workspaceId/logs" params={{ workspaceId }}>
          {t`Logs`}
        </Link>
      )
    },
    hasAccess('message_history') && {
      key: 'deliverability',
      icon: (
        <svg
          xmlns="http://www.w3.org/2000/svg"
          width="16"
          height="16"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          className="opacity-70"
        >
          <path d="M10.243 15.988 5 21l-.707-.707" />
          <path d="M13.414 6.586a2 2 0 0 0-2.828 0L5 12l7 7 5.414-5.586a2 2 0 0 0 0-2.828z" />
          <path d="m14 10 4.293-4.293a1 1 0 0 1 1.414 0l.586.586a1 1 0 0 1 0 1.414L16 11" />
        </svg>
      ),
      label: (
        <Link to="/console/workspace/$workspaceId/deliverability" params={{ workspaceId }}>
          {t`Deliverability`}
        </Link>
      )
    },
    hasAccess('workspace') && {
      key: 'settings',
      icon: <SettingOutlined />,
      label: (
        <Link to="/console/workspace/$workspaceId/settings" params={{ workspaceId }}>
          {t`Settings`}
        </Link>
      )
    }
  ].filter((item) => Boolean(item)) as Array<{ key: string; icon: React.ReactNode; label: React.ReactNode }>

  // The logo row of the side navigation, in the rail and in the drawer.
  const navLogo = (isCollapsedRail: boolean) => (
    <div
      style={{
        flex: '0 0 auto',
        padding: '16px 0 16px 27px',
        textAlign: 'center',
        borderBottom: '1px solid #f0f0f0'
      }}
    >
      <img
        src={isCollapsedRail ? '/console/icon.png' : '/console/logo.png'}
        alt=""
        style={{
          height: '31px',
          width: 'auto',
          transition: 'height 0.2s'
        }}
      />
    </div>
  )

  const navMenu = (
    <Menu
      mode="inline"
      selectedKeys={[selectedKey]}
      openKeys={openKeys}
      onOpenChange={handleOpenChange}
      // A link in the drawer closes it; a group title only opens or closes the group.
      onClick={isNarrow ? () => setNavOpen(false) : undefined}
      style={{
        borderRight: 0,
        backgroundColor: '#F9F9F9',
        fontSize: '13px',
        // Item labels are <Link> anchors, which index.css pins to 500.
        // Submenu titles are plain text and inherit this instead, so it
        // has to match or the group rows read heavier than the rest.
        fontWeight: 500
      }}
      items={loadingPermissions ? [] : menuItems}
      theme="light"
    />
  )

  const versionLabel = (
    <div
      style={{
        textAlign: 'center',
        fontSize: '9px',
        color: '#000',
        opacity: 0.7,
        marginBottom: '8px'
      }}
    >
      v{window.VERSION || '1.0'}
    </div>
  )

  return (
    <Layout style={{ minHeight: '100vh', backgroundColor: '#F9F9F9' }}>
      <Layout>
        {!isNarrow && (
          <Sider
            width={250}
            theme="light"
            style={{
              position: 'fixed',
              // Both follow the licence banner, which is fixed at the top of the viewport and
              // mounted above this layout. The variable is 0px when there is no banner.
              height: minusBannerOffset('100vh'),
              left: 0,
              top: withBannerOffset('0px'),
              // The nav inside owns the scrolling; the panel must not also
              // scroll, or the logo and the collapse button travel with it.
              overflow: 'hidden',
              zIndex: 10,
              backgroundColor: '#F9F9F9'
            }}
            collapsible
            collapsed={collapsed}
            trigger={null}
            className="workspace-sider border-r border-gray-200"
          >
            {navLogo(collapsed)}
            <div className="workspace-sider-nav">{navMenu}</div>
            <div
              style={{
                flex: '0 0 auto',
                padding: '16px',
                borderTop: '1px solid #f0f0f0',
                backgroundColor: '#F9F9F9'
              }}
            >
              {versionLabel}
              <Button
                type="text"
                block
                icon={<FontAwesomeIcon icon={collapsed ? faAngleRight : faAngleLeft} />}
                onClick={() => setCollapsed(!collapsed)}
              >
                {!collapsed && t`Collapse`}
              </Button>
            </div>
          </Sider>
        )}
        {isNarrow && (
          <Drawer
            placement="left"
            size={280}
            open={navOpen}
            onClose={() => setNavOpen(false)}
            closable={false}
            title={null}
            className="workspace-nav-drawer"
            styles={{ body: { padding: 0, display: 'flex', flexDirection: 'column', backgroundColor: '#F9F9F9' } }}
            data-testid="nav-drawer"
          >
            {navLogo(false)}
            <div className="workspace-sider-nav">{navMenu}</div>
            <div style={{ flex: '0 0 auto', padding: '16px', borderTop: '1px solid #f0f0f0' }}>
              {versionLabel}
            </div>
          </Drawer>
        )}
        <Header
          style={{
            position: 'fixed',
            top: withBannerOffset('0px'),
            right: 0,
            width: isNarrow ? '100%' : `calc(100% - ${collapsed ? '80px' : '250px'})`,
            height: '64px',
            backgroundColor: '#F9F9F9',
            borderBottom: '1px solid #f0f0f0',
            padding: isNarrow ? '0 12px' : '0 24px',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: isNarrow ? 8 : 0,
            zIndex: 9,
            transition: 'width 0.2s'
          }}
        >
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: 8,
              minWidth: 0,
              flex: isNarrow ? '1 1 0%' : undefined
            }}
          >
            {isNarrow && (
              <Button
                type="text"
                data-testid="nav-menu-button"
                aria-label={t`Open menu`}
                icon={<MenuOutlined />}
                onClick={() => setNavOpen(true)}
              />
            )}
            <Select
              value={workspaceId}
              variant="filled"
              onChange={handleWorkspaceChange}
              style={{ width: isNarrow ? undefined : '200px', flex: isNarrow ? '1 1 0%' : undefined, minWidth: 0 }}
              placeholder={t`Select workspace`}
              options={[
                ...workspaces.map((workspace: Workspace) => ({
                  label: (
                    <Space size="small">
                      {workspace.settings.logo_url && (
                        <img
                          src={workspace.settings.logo_url}
                          alt=""
                          style={{
                            height: '14px',
                            width: '14px',
                            objectFit: 'contain',
                            verticalAlign: 'middle',
                            display: 'inline-block'
                          }}
                        />
                      )}
                      {workspace.name}
                    </Space>
                  ),
                  value: workspace.id
                })),
                ...(isRootUser(user?.email)
                  ? [
                      {
                        // Never greyed by the licence. The workspace ceiling is a quota, not a
                        // capability: how many a deployment already holds decides whether the
                        // next one is refused, and the server answers that with a 402 naming
                        // the number. Guessing it here would grey the control out on a
                        // deployment that has room.
                        label: (
                          <Space className="text-indigo-500">
                            <FontAwesomeIcon icon={faPlus} /> {t`New workspace`}
                          </Space>
                        ),
                        value: 'new-workspace'
                      }
                    ]
                  : [])
              ]}
            />
          </div>
          <Space size={isNarrow ? 'small' : 'middle'} style={{ flex: '0 0 auto' }}>
            {/* The console ships no help of its own, and its old links led to the vendor's
                public docs and issue tracker, where nothing from this deployment may go. Help
                leads to the page the workspace names (Settings, General, Console), and
                without one there is no Help menu. */}
            {sections.helpUrl && (
              <Dropdown
                trigger={['click']}
                menu={{
                  items: [
                    {
                      key: 'help',
                      label: (
                        <a href={sections.helpUrl} target="_blank" rel="noopener noreferrer">
                          <FontAwesomeIcon icon={faQuestionCircle} className="mr-2" />
                          {t`Help and support`}
                        </a>
                      )
                    }
                  ]
                }}
                placement="bottomRight"
              >
                <Button
                  color="default"
                  variant="filled"
                  data-testid="header-help"
                  aria-label={t`Help`}
                  icon={<FontAwesomeIcon icon={faQuestionCircle} />}
                >
                  {!isNarrow && t`Help`}
                </Button>
              </Dropdown>
            )}
            <LanguageSwitcher />
            <Dropdown
              menu={{
                items: [
                  {
                    key: 'logout',
                    label: (
                      <Space>
                        <FontAwesomeIcon icon={faPowerOff} size="sm" style={{ opacity: 0.7 }} />
                        {t`Logout`}
                      </Space>
                    ),
                    onClick: () => signout()
                  }
                ]
              }}
              trigger={['click']}
              placement="bottomRight"
            >
              <Button type="text" data-testid="header-user-menu" aria-label={user?.email}>
                <Space size="small">
                  <Avatar src={getGravatarUrl(user?.email)} size={24} />
                  {!isNarrow && user?.email}
                  <DownOutlined style={{ fontSize: '10px' }} />
                </Space>
              </Button>
            </Dropdown>
          </Space>
        </Header>
        {/* The page under the fixed header: the red line while all marketing is paused, then the page.
            One column of its own, as the layout around it is a row (it holds the side navigation). */}
        <div
          style={{
            display: 'flex',
            flexDirection: 'column',
            flex: '1 1 0%',
            minWidth: 0,
            marginLeft: isNarrow ? 0 : collapsed ? '80px' : '250px',
            marginTop: withBannerOffset('64px'),
            transition: 'margin-left 0.2s'
          }}
        >
          <div style={{ position: 'sticky', top: withBannerOffset('64px'), zIndex: 8 }}>
            <MarketingPauseBar key={workspaceId} workspaceId={workspaceId} />
          </div>
          <Layout
            style={{
              padding: isSettingsPage ? '0' : isNarrow ? '12px' : '24px',
              backgroundColor: '#F9F9F9',
              // A flex item will not shrink below its widest child unless told it may, which is
              // how one wide table used to push the whole page sideways.
              minWidth: 0
            }}
          >
            {/* The outer-app marker (lib/outerAppScope): the shared rules for wide content hang off
                it, and the automations routes do not carry it. */}
            <Content
              className={outerAppContentClass(currentPath)}
              style={{ backgroundColor: '#F9F9F9', minWidth: 0 }}
            >
              <FileManagerProvider
                key={`fm-${workspaceId}-${!userPermissions?.templates?.write}`}
                settings={workspaces.find((w) => w.id === workspaceId)?.settings.file_manager}
                onUpdateSettings={handleUpdateWorkspaceSettings}
                readOnly={!userPermissions?.templates?.write}
              >
                <Outlet />
              </FileManagerProvider>
            </Content>
          </Layout>
        </div>
      </Layout>
    </Layout>
  )
}
