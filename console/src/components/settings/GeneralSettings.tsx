import { useCallback, useEffect, useState } from 'react'
import { Form, Input, Select, App, Switch, Descriptions, Radio } from 'antd'
import { CheckCircleOutlined, CloseCircleOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'
import { Workspace } from '../../services/api/types'
import { workspaceService } from '../../services/api/workspace'
import { TIMEZONE_OPTIONS } from '../../lib/timezones'
import { resolveWorkspaceTimezone } from '../../lib/workspaceTimezone'
import { LANGUAGE_OPTIONS } from '../../lib/languages'
import { LogoInput } from './LogoInput'
import { SettingsSaveBar } from './SettingsSaveBar'
import { SettingsSectionHeader } from './SettingsSectionHeader'
import { WORKSPACE_NAME_MAX_LENGTH } from '../../constants/limits'
import { getEmailTrackingPolicy, TRACKING_DOCS_URL } from '../../lib/emailTracking'
import type { UnknownTrackingConsent } from '../../services/api/workspace'
import { getConsoleSections } from '../../lib/consoleSections'

interface GeneralSettingsProps {
  workspace: Workspace | null
  onWorkspaceUpdate: (workspace: Workspace) => void
  isOwner: boolean
}

interface GeneralSettingsFormValues {
  name: string
  website_url?: string
  logo_url?: string
  timezone: string
  opens_tracking_enabled: boolean
  clicks_tracking_enabled: boolean
  unknown_consent: UnknownTrackingConsent
  custom_endpoint_url?: string
  languages?: string[]
  default_language?: string
  // What the console lists: the optional menu sections, and where Help leads.
  console_show_blog: boolean
  console_show_web_analytics: boolean
  console_show_smtp_bridge: boolean
  console_help_url?: string
}

/**
 * The stored workspace as the form holds it. Both the initial load and Discard
 * read from here, so "restore what was saved" can never drift from "what was
 * loaded".
 */
function toFormValues(workspace: Workspace | null): GeneralSettingsFormValues {
  const tracking = getEmailTrackingPolicy(workspace?.settings)
  const sections = getConsoleSections(workspace?.settings)
  return {
    name: workspace?.name || '',
    website_url: workspace?.settings.website_url || '',
    logo_url: workspace?.settings.logo_url || '',
    // The picker's default reads the workspace's zone, falling back to the browser's —
    // never pinned to UTC for a workspace that has not chosen one yet
    timezone: resolveWorkspaceTimezone(workspace?.settings.timezone),
    opens_tracking_enabled: tracking.opens_enabled,
    clicks_tracking_enabled: tracking.clicks_enabled,
    unknown_consent: tracking.unknown_consent,
    custom_endpoint_url: workspace?.settings.custom_endpoint_url || '',
    languages: workspace?.settings.languages || ['en'],
    default_language: workspace?.settings.default_language || 'en',
    console_show_blog: sections.blog,
    console_show_web_analytics: sections.webAnalytics,
    console_show_smtp_bridge: sections.smtpBridge,
    console_help_url: sections.helpUrl
  }
}

export function GeneralSettings({ workspace, onWorkspaceUpdate, isOwner }: GeneralSettingsProps) {
  const { t } = useLingui()
  const [savingSettings, setSavingSettings] = useState(false)
  const [formTouched, setFormTouched] = useState(false)
  const [form] = Form.useForm<GeneralSettingsFormValues>()
  const { message } = App.useApp()

  useEffect(() => {
    // Only set form values if user is owner (form will be rendered)
    if (!isOwner) return

    // Set form values from workspace data whenever workspace changes
    form.setFieldsValue(toFormValues(workspace))
    setFormTouched(false)
  }, [workspace, form, isOwner])

  // resetFields() would empty the form: the values arrive through
  // setFieldsValue above, so the form has no initialValues to reset to.
  const handleDiscard = useCallback(() => {
    form.setFieldsValue(toFormValues(workspace))
    setFormTouched(false)
  }, [form, workspace])

  const handleSaveSettings = async (values: GeneralSettingsFormValues) => {
    if (!workspace) return

    setSavingSettings(true)
    try {
      await workspaceService.update({
        ...workspace,
        name: values.name,
        settings: {
          ...workspace.settings,
          website_url: values.website_url,
          logo_url: (values.logo_url as string | null | undefined) || null,
          cover_url: workspace?.settings.cover_url || null,
          timezone: values.timezone,
          // The single switch stays in step for readers that only know it.
          email_tracking_enabled: values.opens_tracking_enabled || values.clicks_tracking_enabled,
          email_tracking: {
            opens_enabled: values.opens_tracking_enabled,
            clicks_enabled: values.clicks_tracking_enabled,
            unknown_consent: values.unknown_consent
          },
          // Emptied means emptied. workspaces.update keeps every setting its body leaves
          // out, and undefined is dropped by JSON.stringify — so sending it restored the
          // very domain the operator was migrating off. An empty string is a value the
          // body carries, and both the server and every reader here treat it as unset.
          custom_endpoint_url: values.custom_endpoint_url || '',
          languages: values.languages || ['en'],
          default_language: values.default_language || 'en',
          // Always sent whole: the server keeps the stored block only when the key is missing,
          // and an emptied help link has to clear it.
          console: {
            show_blog: values.console_show_blog === true,
            show_web_analytics: values.console_show_web_analytics === true,
            show_smtp_bridge: values.console_show_smtp_bridge === true,
            help_url: (values.console_help_url || '').trim()
          }
        }
      })

      // Refresh the workspace data
      const response = await workspaceService.get(workspace.id)

      // Update the parent component with the new workspace data
      onWorkspaceUpdate(response.workspace)

      setFormTouched(false)
      message.success(t`Workspace settings updated successfully`)
    } catch (error: unknown) {
      console.error('Failed to update workspace settings', error)
      // Extract the actual error message from the API response
      const errorMessage = (error as Error)?.message || t`Failed to update workspace settings`
      message.error(errorMessage)
    } finally {
      setSavingSettings(false)
    }
  }

  const handleFormChange = () => {
    setFormTouched(true)
  }

  const trackingPolicy = getEmailTrackingPolicy(workspace?.settings)
  const renderEnabled = (enabled: boolean) =>
    enabled ? (
      <span style={{ color: '#52c41a' }}>
        <CheckCircleOutlined style={{ marginRight: '8px' }} />
        {t`Enabled`}
      </span>
    ) : (
      <span style={{ color: '#ff4d4f' }}>
        <CloseCircleOutlined style={{ marginRight: '8px' }} />
        {t`Disabled`}
      </span>
    )

  if (!isOwner) {
    // Render read-only settings for non-owner users
    return (
      <>
        <SettingsSectionHeader
          title={t`General Settings`}
          description={t`General settings for your workspace`}
        />

        <Descriptions
          bordered
          column={1}
          size="small"
          styles={{ label: { width: '200px', fontWeight: '500' } }}
        >
          <Descriptions.Item label={t`Workspace Name`}>
            {workspace?.name || t`Not set`}
          </Descriptions.Item>

          <Descriptions.Item label={t`Website URL`}>
            {workspace?.settings.website_url || t`Not set`}
          </Descriptions.Item>

          <Descriptions.Item label={t`Logo`}>
            {workspace?.settings.logo_url ? (
              <img
                src={workspace.settings.logo_url}
                alt={t`Workspace logo`}
                style={{ height: '24px', width: 'auto', objectFit: 'contain' }}
              />
            ) : (
              t`Not set`
            )}
          </Descriptions.Item>

          <Descriptions.Item label={t`Timezone`}>
            {resolveWorkspaceTimezone(workspace?.settings.timezone)}
          </Descriptions.Item>

          <Descriptions.Item label={t`Email opens tracking`}>
            {renderEnabled(trackingPolicy.opens_enabled)}
          </Descriptions.Item>

          <Descriptions.Item label={t`Email clicks tracking`}>
            {renderEnabled(trackingPolicy.clicks_enabled)}
          </Descriptions.Item>

          <Descriptions.Item label={t`Contacts without recorded consent`}>
            {trackingPolicy.unknown_consent === 'no_track' ? t`Not tracked` : t`Tracked`}
          </Descriptions.Item>

          <Descriptions.Item label={t`Custom Endpoint URL`}>
            <div>{workspace?.settings.custom_endpoint_url || t`Default (API endpoint)`}</div>
          </Descriptions.Item>
        </Descriptions>
      </>
    )
  }

  return (
    <>
      <SettingsSectionHeader
        title={t`General Settings`}
        description={t`General settings for your workspace`}
      />

      <Form
        form={form}
        layout="vertical"
        onFinish={handleSaveSettings}
        onValuesChange={handleFormChange}
        // The save control floats over the page, so a rejected field can sit
        // anywhere off screen when it is pressed.
        scrollToFirstError
      >
        <Form.Item
          name="name"
          label={t`Workspace Name`}
          rules={[
            { required: true, message: t`Please enter workspace name` },
            {
              max: WORKSPACE_NAME_MAX_LENGTH,
              message: t`Workspace name must be at most ${WORKSPACE_NAME_MAX_LENGTH} characters long`
            }
          ]}
        >
          <Input
            placeholder={t`Enter workspace name`}
            maxLength={WORKSPACE_NAME_MAX_LENGTH}
            showCount
          />
        </Form.Item>

        <Form.Item
          name="website_url"
          label={t`Website URL`}
          rules={[{ type: 'url' as const, message: t`Please enter a valid URL` }]}
        >
          <Input placeholder="https://example.com" />
        </Form.Item>

        <LogoInput />

        <Form.Item
          name="timezone"
          label={t`Timezone`}
          rules={[{ required: true, message: t`Please select a timezone` }]}
        >
          <Select options={TIMEZONE_OPTIONS} showSearch optionFilterProp="label" />
        </Form.Item>

        <Form.Item
          name="languages"
          label={t`Supported Languages`}
          tooltip={t`Languages available for template translations in this workspace`}
        >
          <Select
            mode="multiple"
            options={LANGUAGE_OPTIONS}
            showSearch
            optionFilterProp="label"
            placeholder={t`Select supported languages`}
            onChange={(values: string[]) => {
              const currentDefault = form.getFieldValue('default_language')
              if (currentDefault && !values.includes(currentDefault)) {
                form.setFieldsValue({ default_language: values[0] || 'en' })
              }
              handleFormChange()
            }}
          />
        </Form.Item>

        <Form.Item
          name="default_language"
          label={t`Default Language`}
          tooltip={t`The primary language for template content. Translations are stored for other languages.`}
        >
          <Select
            options={(form.getFieldValue('languages') || ['en']).map((code: string) => {
              const opt = LANGUAGE_OPTIONS.find((o) => o.value === code)
              return opt || { label: code, value: code }
            })}
            showSearch
            optionFilterProp="label"
          />
        </Form.Item>

        <Form.Item
          name="opens_tracking_enabled"
          label={t`Email opens tracking`}
          tooltip={t`When enabled, emails carry an invisible image that records when they are opened`}
          valuePropName="checked"
        >
          <Switch />
        </Form.Item>

        <Form.Item
          name="clicks_tracking_enabled"
          label={t`Email clicks tracking`}
          tooltip={t`When enabled, links in emails go through a redirect that records each click`}
          valuePropName="checked"
        >
          <Switch />
        </Form.Item>

        <Form.Item
          name="unknown_consent"
          label={t`Contacts without recorded consent`}
          help={
            <div className="mb-4">
              {t`A contact's own consent always wins. This choice applies to contacts whose consent to open and click tracking is not recorded. Some regulators, such as the Italian Garante and the French CNIL, expect tracking to require consent.`}{' '}
              <a href={TRACKING_DOCS_URL} target="_blank" rel="noopener noreferrer">
                {t`Learn more`}
              </a>
            </div>
          }
        >
          <Radio.Group>
            <Radio value="track">{t`Track`}</Radio>
            <Radio value="no_track">{t`Do not track`}</Radio>
          </Radio.Group>
        </Form.Item>

        <Form.Item
          name="custom_endpoint_url"
          label={t`Custom Endpoint URL`}
          tooltip={t`Custom domain for email links (unsubscribe, tracking, notification center). By default, the config API endpoint is used. Leave empty to use the default.`}
          rules={[{ type: 'url' as const, message: t`Please enter a valid URL` }]}
          help={
            <div className="mb-4">
              <div>
                {t`Configure a custom domain for email links, notification center, and web publications. DNS verification will be performed before saving to ensure you control this domain.`}
              </div>
              <div
                style={{
                  marginTop: 8,
                  fontFamily: 'monospace',
                  fontSize: '12px',
                  background: '#f5f5f5',
                  padding: '4px 8px',
                  borderRadius: '4px'
                }}
              >
                <strong>{t`DNS Record Required:`}</strong>
                <br />
                {t`Type:`} CNAME
                <br />
                {t`Name:`}{' '}
                {(() => {
                  try {
                    const customUrl = form.getFieldValue('custom_endpoint_url')
                    if (customUrl) {
                      return new URL(customUrl).hostname
                    }
                    return 'blog.yourdomain.com'
                  } catch {
                    return 'blog.yourdomain.com'
                  }
                })()}
                <br />
                {t`Value:`}{' '}
                {(() => {
                  try {
                    const apiEndpoint = window.API_ENDPOINT || 'http://localhost:3000'
                    return new URL(apiEndpoint).hostname
                  } catch {
                    return 'your-api-endpoint.com'
                  }
                })()}
                <br />
                <span style={{ color: '#999', fontSize: '11px' }}>
                  {t`DNS verification prevents domain squatting`}
                </span>
              </div>
            </div>
          }
        >
          <Input placeholder="https://api.yourdomain.com" />
        </Form.Item>

        <div className="mt-8 mb-1 text-sm font-medium">{t`Sections in the console menus`}</div>
        <div className="mb-4 text-xs text-gray-500">
          {t`A section that is switched off is hidden from the menus. Its pages still open from a direct link.`}
        </div>

        <Form.Item name="console_show_blog" label={t`Blog`} valuePropName="checked">
          <Switch />
        </Form.Item>

        <Form.Item name="console_show_web_analytics" label={t`Web Analytics`} valuePropName="checked">
          <Switch />
        </Form.Item>

        <Form.Item name="console_show_smtp_bridge" label={t`SMTP Bridge`} valuePropName="checked">
          <Switch />
        </Form.Item>

        <Form.Item
          name="console_help_url"
          label={t`Help link`}
          extra={t`Where the Help menu leads, such as your runbook or support page. Leave it empty to hide the Help menu.`}
          rules={[
            {
              // Trimmed first, as it is when saved: stray spaces around a pasted link are not an error.
              validator: (_: unknown, value?: string) =>
                !value || /^https?:\/\/\S+$/i.test(value.trim())
                  ? Promise.resolve()
                  : Promise.reject(new Error(t`Please enter a valid URL`))
            }
          ]}
        >
          <Input placeholder="https://" />
        </Form.Item>
      </Form>

      {/* Last child on purpose — see SettingsSaveBar for why. */}
      <SettingsSaveBar
        dirty={isOwner && formTouched}
        saving={savingSettings}
        onSave={() => form.submit()}
        onDiscard={handleDiscard}
        leaveWarning={t`Your workspace settings have not been saved. Leaving this page discards them.`}
      />
    </>
  )
}
