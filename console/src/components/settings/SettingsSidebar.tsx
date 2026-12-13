import { Menu, Divider } from 'antd'
import {
  AuditOutlined,
  TeamOutlined,
  TagsOutlined,
  SettingOutlined,
  ExclamationCircleOutlined,
  LineChartOutlined,
  MailOutlined,
  SafetyCertificateOutlined,
  SlidersOutlined
} from '@ant-design/icons'
import { useLicense } from '../../hooks/useLicense'
import { useLingui } from '@lingui/react/macro'
import type { ConsoleSections } from '../../lib/consoleSections'

// The menu keys are cast to SettingsSection on click, so a stale key here reaches the router
// unchallenged. Keeping the sections as a runtime value lets a test walk the rendered menu and
// catch that; the type is derived from it so the two can never drift.
export const SETTINGS_SECTIONS = [
  'team',
  'integrations',
  'sending-rules',
  'sender-domains',
  'webhooks',
  'custom-fields',
  'smtp-bridge',
  'general',
  'blog',
  'web-analytics',
  'audit-logs',
  // Deployment-wide rather than workspace-wide, and rendered only for a root user — but listed
  // here unconditionally, because this array is what makes a URL valid and a root user must be
  // able to reach /settings/licence from the banner whatever workspace they are in.
  'licence',
  'danger-zone'
] as const

export type SettingsSection = (typeof SETTINGS_SECTIONS)[number]

interface SettingsSidebarProps {
  activeSection: SettingsSection
  onSectionChange: (section: SettingsSection) => void
  isOwner: boolean
  // Root, not owner: the licence covers the deployment, and the server's own licence endpoints
  // are gated on requireRootUser rather than on workspace ownership.
  isRoot: boolean
  /**
   * Which of the optional sections are listed. Blog, Web Analytics and SMTP Bridge are hidden
   * unless the workspace switched them on: they are not removed, a URL to one still opens it.
   */
  consoleSections: ConsoleSections
}

export function SettingsSidebar({
  activeSection,
  onSectionChange,
  isOwner,
  isRoot,
  consoleSections
}: SettingsSidebarProps) {
  const { t } = useLingui()
  const { has, entitlements } = useLicense()
  const hasNoLicence = entitlements?.state === 'none'

  const menuItems = [
    {
      key: 'team',
      icon: <TeamOutlined />,
      label: t`Team`
    },
    {
      key: 'integrations',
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
          className="lucide lucide-blocks-icon lucide-blocks"
        >
          <path d="M10 22V7a1 1 0 0 0-1-1H4a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-5a1 1 0 0 0-1-1H2" />
          <rect x="14" y="2" width="8" height="8" rx="1" />
        </svg>
      ),
      label: t`Integrations`
    },
    {
      key: 'sending-rules',
      icon: <SlidersOutlined />,
      label: t`Sending rules`
    },
    {
      key: 'sender-domains',
      icon: <MailOutlined />,
      label: t`Sender domains`
    },
    {
      key: 'webhooks',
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
          className="lucide lucide-webhook"
        >
          <path d="M18 16.98h-5.99c-1.1 0-1.95.94-2.48 1.9A4 4 0 0 1 2 17c.01-.7.2-1.4.57-2" />
          <path d="m6 17 3.13-5.78c.53-.97.1-2.18-.5-3.1a4 4 0 1 1 6.89-4.06" />
          <path d="m12 6 3.13 5.73C15.66 12.7 16.9 13 18 13a4 4 0 0 1 0 8" />
        </svg>
      ),
      label: t`Webhooks`
    },
    {
      key: 'blog',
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
          className="lucide lucide-pen-line-icon lucide-pen-line"
        >
          <path d="M13 21h8" />
          <path d="M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z" />
        </svg>
      ),
      label: t`Blog`
    },
    {
      key: 'web-analytics',
      icon: <LineChartOutlined />,
      label: t`Web Analytics`
    },
    {
      key: 'custom-fields',
      icon: <TagsOutlined />,
      label: t`Custom Fields`
    },
    {
      key: 'smtp-bridge',
      icon: <MailOutlined />,
      label: t`SMTP Bridge`
    },
    {
      key: 'general',
      icon: <SettingOutlined />,
      label: t`General`
    }
  ]

  const hiddenKeys = new Set<string>()
  if (!consoleSections.blog) hiddenKeys.add('blog')
  if (!consoleSections.webAnalytics) hiddenKeys.add('web-analytics')
  if (!consoleSections.smtpBridge) hiddenKeys.add('smtp-bridge')

  // Retention is an owner's decision; the log itself is read under Logs → Audit logs.
  // Without a licence no log is kept, so the page is not listed; its address still opens it.
  if (isOwner && (has('audit_logs') || activeSection === 'audit-logs')) {
    menuItems.push({
      key: 'audit-logs',
      icon: <AuditOutlined />,
      label: t`Audit logs`
    })
  }

  // The licence panel names the licensee and takes a key, so it follows the server's root gate
  // rather than workspace ownership.
  // A deployment that never had one is not offered one here: /settings/licence still opens the panel.
  if (isRoot && (!hasNoLicence || activeSection === 'licence')) {
    menuItems.push({
      key: 'licence',
      icon: <SafetyCertificateOutlined />,
      label: t`Licence`
    })
  }

  // Add danger zone only for owners
  if (isOwner) {
    menuItems.push({
      key: 'danger-zone',
      icon: <ExclamationCircleOutlined />,
      label: t`Danger Zone`
    })
  }

  return (
    <div style={{ height: '100%', display: 'flex', flexDirection: 'column' }}>
      <div className="text-xl font-medium pt-6 pl-6">{t`Settings`}</div>
      <Divider className="!my-4" />
      <Menu
        mode="inline"
        selectedKeys={[activeSection]}
        items={menuItems.filter((item) => !hiddenKeys.has(item.key))}
        onClick={({ key }) => onSectionChange(key as SettingsSection)}
        style={{ borderRight: 0, backgroundColor: '#F9F9F9' }}
      />
    </div>
  )
}
