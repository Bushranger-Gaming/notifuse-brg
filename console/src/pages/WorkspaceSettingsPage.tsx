import { lazy, Suspense, useState, useEffect } from 'react'
import { useParams, useNavigate } from '@tanstack/react-router'
import { Button, Drawer, Layout, Skeleton } from 'antd'
import { MenuOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'
import { workspaceService } from '../services/api/workspace'
import { Workspace, WorkspaceMember } from '../services/api/types'
import { WorkspaceMembers } from '../components/settings/WorkspaceMembers'
import { GeneralSettings } from '../components/settings/GeneralSettings'
import { SMTPBridgeSettings } from '../components/settings/SMTPBridgeSettings'
import { SendingRulesSettings } from '../components/settings/SendingRulesSettings'
import { CustomFieldsConfiguration } from '../components/settings/CustomFieldsConfiguration'
import { BlogSettings } from '../components/settings/BlogSettings'
import { WebAnalyticsSettings } from '../components/settings/WebAnalyticsSettings'
import { WebhooksSettings } from '../components/settings/WebhooksSettings'
import { useAuth } from '../contexts/AuthContext'
import { isRootUser } from '../services/api/auth'
import { useIsNarrow } from '../hooks/useIsNarrow'
import { getConsoleSections } from '../lib/consoleSections'
import { AuditLogsSettings } from '../components/settings/audit_logs/AuditLogsSettings'
import { LicenseSettings } from '../components/settings/LicenseSettings'
import { DeleteWorkspaceSection } from '../components/settings/DeleteWorkspace'
import {
  SettingsSidebar,
  SETTINGS_SECTIONS,
  SettingsSection
} from '../components/settings/SettingsSidebar'

const { Sider, Content } = Layout

const SenderDomainsSettings = lazy(() =>
  import('../components/settings/SenderDomainsSettings').then((module) => ({
    default: module.SenderDomainsSettings
  }))
)

const Integrations = lazy(() =>
  import('../components/settings/Integrations').then((module) => ({
    default: module.Integrations
  }))
)

/** The sections that are a table use the whole width; forms keep a 700px column. */
const FULL_WIDTH_SECTIONS: readonly SettingsSection[] = ['sender-domains', 'integrations']

export function WorkspaceSettingsPage() {
  const { t } = useLingui()
  const { workspaceId, section } = useParams({
    from: '/console/workspace/$workspaceId/settings/$section'
  })
  const [workspace, setWorkspace] = useState<Workspace | null>(null)
  const [members, setMembers] = useState<WorkspaceMember[]>([])
  const [loadingMembers, setLoadingMembers] = useState(false)
  const [isOwner, setIsOwner] = useState(false)
  const [canManageCustomFields, setCanManageCustomFields] = useState(false)
  const [canManageBlog, setCanManageBlog] = useState(false)
  const [canManageWebAnalytics, setCanManageWebAnalytics] = useState(false)
  const [canManageSenderDomains, setCanManageSenderDomains] = useState(false)
  const { refreshWorkspaces, user, workspaces } = useAuth()
  const navigate = useNavigate()
  // Under 768px the Settings menu is a drawer behind a button above the content, so the
  // section gets the whole width instead of sharing it with a 250px menu.
  const isNarrow = useIsNarrow()
  const [navOpen, setNavOpen] = useState(false)
  const consoleSections = getConsoleSections(workspace?.settings)

  useEffect(() => {
    setNavOpen(false)
  }, [section, isNarrow])

  // Get active section from URL or default to 'team'
  const activeSection: SettingsSection = SETTINGS_SECTIONS.includes(section as SettingsSection)
    ? (section as SettingsSection)
    : 'team'

  useEffect(() => {
    // Redirect to team section if invalid section is provided
    if (!SETTINGS_SECTIONS.includes(section as SettingsSection)) {
      navigate({
        to: '/console/workspace/$workspaceId/settings/$section',
        params: { workspaceId, section: 'team' },
        replace: true
      })
    }
  }, [section, workspaceId, navigate])

  useEffect(() => {
    // Find the workspace from the auth context
    const currentWorkspace = workspaces.find((w) => w.id === workspaceId) || null
    setWorkspace(currentWorkspace)

    fetchMembers()
  // eslint-disable-next-line react-hooks/exhaustive-deps -- fetchMembers is stable
  }, [workspaceId, workspaces])

  const fetchMembers = async () => {
    setLoadingMembers(true)
    try {
      const response = await workspaceService.getMembers(workspaceId)
      setMembers(response.members)

      // Check if current user is an owner
      if (user) {
        const currentUserMember = response.members.find((member) => member.user_id === user.id)
        setIsOwner(currentUserMember?.role === 'owner')
        // Custom fields can be managed by owners or members with workspace:write permission
        // (mirrors the backend HasPermission(workspace, write) check).
        setCanManageCustomFields(
          currentUserMember?.role === 'owner' ||
            currentUserMember?.permissions?.workspace?.write === true
        )
        // Blog settings can be managed by owners or members with blog:write permission
        // (mirrors the backend HasPermission(blog, write) check).
        setCanManageBlog(
          currentUserMember?.role === 'owner' ||
            currentUserMember?.permissions?.blog?.write === true
        )
        // Web analytics settings can be managed by owners or members with
        // web_analytics:write permission (mirrors the backend
        // HasPermission(web_analytics, write) check).
        setCanManageWebAnalytics(
          currentUserMember?.role === 'owner' ||
            currentUserMember?.permissions?.web_analytics?.write === true
        )
        // Sender domain records can be managed by owners or members with broadcasts:write
        // (mirrors the backend HasPermission(broadcasts, write) check).
        setCanManageSenderDomains(currentUserMember?.permissions?.broadcasts?.write === true)
      }
    } catch (error) {
      console.error(t`Failed to fetch workspace members`, error)
    } finally {
      setLoadingMembers(false)
    }
  }

  const handleWorkspaceUpdate = async (updatedWorkspace: Workspace) => {
    setWorkspace(updatedWorkspace)
    // Refresh the workspaces in auth context to stay in sync
    await refreshWorkspaces()
  }

  const handleWorkspaceDelete = async () => {
    navigate({ to: '/console' })
    await refreshWorkspaces()
  }

  const handleSectionChange = (newSection: SettingsSection) => {
    navigate({
      to: '/console/workspace/$workspaceId/settings/$section',
      params: { workspaceId, section: newSection }
    })
  }

  const renderSection = () => {
    switch (activeSection) {
      case 'team':
        return (
          <WorkspaceMembers
            workspaceId={workspaceId}
            members={members}
            loading={loadingMembers}
            onMembersChange={fetchMembers}
            isOwner={isOwner}
          />
        )
      case 'integrations':
        // The members list names who switched an integration off, the same as it names who
        // held a domain on the Sender domains section.
        return (
          <Integrations
            workspace={workspace}
            loading={false}
            onSave={handleWorkspaceUpdate}
            isOwner={isOwner}
            members={members}
          />
        )
      case 'sending-rules':
        return (
          <SendingRulesSettings
            key={workspaceId}
            workspace={workspace}
            isOwner={isOwner}
            onWorkspaceUpdate={handleWorkspaceUpdate}
          />
        )
      case 'sender-domains':
        // Mirrors the backend's grant: write access to broadcasts, the one the slowdown API
        // and the warm-up controller's writes ask for too.
        return (
          <SenderDomainsSettings
            workspaceId={workspaceId}
            members={members}
            canManage={isOwner || canManageSenderDomains}
          />
        )
      case 'webhooks':
        return workspace ? <WebhooksSettings workspaceId={workspace.id} /> : null
      case 'custom-fields':
        return (
          <CustomFieldsConfiguration
            workspace={workspace}
            onWorkspaceUpdate={handleWorkspaceUpdate}
            canManage={canManageCustomFields}
          />
        )
      case 'smtp-bridge':
        return <SMTPBridgeSettings />
      case 'general':
        return (
          <GeneralSettings
            workspace={workspace}
            onWorkspaceUpdate={handleWorkspaceUpdate}
            isOwner={isOwner}
          />
        )
      case 'blog':
        return (
          <BlogSettings
            workspace={workspace}
            onWorkspaceUpdate={handleWorkspaceUpdate}
            canManage={canManageBlog}
          />
        )
      case 'web-analytics':
        return (
          <WebAnalyticsSettings
            workspace={workspace}
            onWorkspaceUpdate={handleWorkspaceUpdate}
            canManage={canManageWebAnalytics}
          />
        )
      case 'audit-logs':
        return workspace && isOwner ? (
          <AuditLogsSettings workspace={workspace} isOwner={isOwner} onWorkspaceUpdate={handleWorkspaceUpdate} />
        ) : null
      case 'licence':
        // LicenseSettings renders its own non-root notice rather than nothing: a member who
        // followed the banner here needs to be told who can act, not shown a blank panel.
        return <LicenseSettings />
      case 'danger-zone':
        return workspace && isOwner ? (
          <DeleteWorkspaceSection workspace={workspace} onDeleteSuccess={handleWorkspaceDelete} />
        ) : null
      default:
        return null
    }
  }

  const sidebar = (
    <SettingsSidebar
      activeSection={activeSection}
      onSectionChange={(next) => {
        // Choosing a section closes the drawer, including the one already open.
        setNavOpen(false)
        handleSectionChange(next)
      }}
      isOwner={isOwner}
      isRoot={isRootUser(user?.email)}
      consoleSections={consoleSections}
    />
  )

  return (
    <Layout style={{ minHeight: 'calc(100vh - 48px)' }}>
      {!isNarrow && (
        <Sider
          width={250}
          style={{
            borderRight: '1px solid #f0f0f0',
            overflow: 'auto'
          }}
        >
          {sidebar}
        </Sider>
      )}
      <Layout style={{ minWidth: 0 }}>
        <Content style={{ minWidth: 0 }}>
          {isNarrow && (
            <div className="flex items-center gap-2 border-b border-gray-200 px-3 py-2">
              <Button
                type="text"
                data-testid="settings-nav-button"
                aria-label={t`Open settings menu`}
                icon={<MenuOutlined />}
                onClick={() => setNavOpen(true)}
              />
              <span className="text-base font-medium">{t`Settings`}</span>
            </div>
          )}
          <div
            style={{
              maxWidth: FULL_WIDTH_SECTIONS.includes(activeSection) ? undefined : '700px',
              padding: isNarrow ? '16px' : '24px'
            }}
          >
            <Suspense fallback={<Skeleton active />}>{renderSection()}</Suspense>
          </div>
        </Content>
      </Layout>
      {isNarrow && (
        <Drawer
          placement="left"
          size={280}
          open={navOpen}
          onClose={() => setNavOpen(false)}
          closable={false}
          title={null}
          styles={{ body: { padding: 0, backgroundColor: '#F9F9F9' } }}
        >
          {sidebar}
        </Drawer>
      )}
    </Layout>
  )
}
