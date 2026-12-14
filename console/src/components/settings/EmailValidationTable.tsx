import { useState } from 'react'
import { App, Button, Spin, Switch, Table, Tooltip } from 'antd'
import type { TableColumnsType } from 'antd'
import { EditOutlined, InfoCircleOutlined } from '@ant-design/icons'
import { plural } from '@lingui/core/macro'
import { useLingui } from '@lingui/react/macro'
import type { Integration } from '../../services/api/types'
import type { EmailValidationSettings, Workspace } from '../../services/api/workspace'
import { workspaceService } from '../../services/api/workspace'
import {
  testEmailValidationConnection,
  validationTestVerdict,
  type TestEmailValidationResult
} from '../../services/api/emailValidation'
import { useIsNarrow } from '../../hooks/useIsNarrow'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import { readLane } from '../integrations/mailServer'
import { hostOf } from '../integrations/servers'
import { CheckerServersToday } from './CheckerServersToday'
import { MUTED, PINNED, TABLE_LOOK, TwoLines } from './settingsTable'

/** The checks a minute in all: of the servers that are on together, or today's one number where the server names none. */
const checksAMinute = (settings: EmailValidationSettings | undefined): number =>
  Array.isArray(settings?.servers)
    ? settings.servers.reduce((sum, server) => sum + (server.enabled === false ? 0 : readLane(server.checks_per_minute)), 0)
    : readLane(settings?.mail_lane_per_minute)

/** The checker servers by id, called as the form calls them: by their name, or by the host of their address. */
const serverNames = (integrations: readonly Integration[]): Record<number, string> =>
  Object.fromEntries(
    integrations.flatMap((integration) =>
      (integration.email_validation_settings?.servers ?? []).map((server) => [server.id ?? 1, server.name || hostOf(server.endpoint_url ?? '')])
    )
  )

/** What the last connection test said, kept until the next one; memory only. */
type LastTest =
  | { kind: 'running' }
  | { kind: 'done'; result: TestEmailValidationResult; at: string }

interface EmailValidationTableProps {
  workspace: Workspace
  isOwner: boolean
  /** Dates read on the workspace's clock, never the browser's. */
  timezone: string
  onSave: (updatedWorkspace: Workspace) => Promise<void>
  /** The Add integration dropdown, rendered right of the summary line. */
  addButton?: React.ReactNode
  /** Opens the drawer that adds the validation integration. */
  onAdd: () => void
  onEdit: (integration: Integration) => void
}

/**
 * Settings, Integrations, Email validation: the workspace's mailbox probe (a card on a
 * phone) with its switch, its checks a minute, its daily cap, its Cloudflare Access token and what the
 * last connection test said. The switch and the test write through the same calls the
 * integration's form uses, so there is one place that knows how each is saved.
 */
export function EmailValidationTable({
  workspace,
  isOwner,
  timezone,
  onSave,
  addButton,
  onAdd,
  onEdit
}: EmailValidationTableProps) {
  const { t } = useLingui()
  const { modal, message } = App.useApp()
  const isNarrow = useIsNarrow()
  // What the last test of each integration said, by integration id. Kept in memory only:
  // the server stores nothing of a test, so a reload starts unwritten.
  const [lastTests, setLastTests] = useState<Record<string, LastTest | undefined>>({})

  const integrations = (workspace.integrations ?? []).filter(
    (integration) => integration.type === 'email_validation'
  )

  const runTest = async (integration: Integration) => {
    try {
      setLastTests((current) => ({ ...current, [integration.id]: { kind: 'running' } }))
      // Nothing is typed here, so the endpoint and the token fall back to the stored ones.
      const result = await testEmailValidationConnection({
        workspace_id: workspace.id,
        integration_id: integration.id
      })
      setLastTests((current) => ({
        ...current,
        [integration.id]: { kind: 'done', result, at: new Date().toISOString() }
      }))
    } catch (error) {
      // The request itself failed: the server's own verdicts, even the bad ones, are a result.
      setLastTests((current) => ({ ...current, [integration.id]: undefined }))
      message.error(
        error instanceof Error && error.message
          ? error.message
          : t`The connection test could not be run`
      )
    }
  }

  /** The switch asks first, then saves through the same update the form uses, secret untyped. */
  const askAndSwitch = (integration: Integration, settings: EmailValidationSettings) => {
    const next = !(settings.enabled !== false)
    const switchIt = async () => {
      try {
        // The update takes every setting, so it is built on what the server holds now: another
        // owner may have changed the checks a minute or the cap since this page was read.
        const { workspace: current } = await workspaceService.get(workspace.id)
        const stored = current.integrations?.find((one) => one.id === integration.id)
        if (!stored?.email_validation_settings) {
          throw new Error(t`This integration was deleted. Reload the page.`)
        }
        await workspaceService.updateIntegration({
          workspace_id: workspace.id,
          integration_id: integration.id,
          name: stored.name,
          // The secret the server keeps is never sent, and a blank one on update is how it is
          // told to keep it.
          email_validation_settings: { ...stored.email_validation_settings, enabled: next }
        })
      } catch (error) {
        message.error(error instanceof Error ? error.message : t`Failed to switch the integration`)
        return
      }
      try {
        const response = await workspaceService.get(workspace.id)
        await onSave(response.workspace)
      } catch {
        // The switch was written; only the page is behind.
        message.warning(t`The switch is saved, but the page could not be refreshed. Reload it.`)
      }
    }
    modal.confirm({
      title: next ? t`Switch on ${integration.name}?` : t`Switch off ${integration.name}?`,
      content: next
        ? t`Verified uploads check addresses again before a contact is inserted.`
        : t`Verified uploads wait and nothing is inserted unchecked.`,
      okText: next ? t`Switch on` : t`Switch off`,
      cancelText: t`Cancel`,
      onOk: switchIt
    })
  }

  const columns: TableColumnsType<Integration> = [
    {
      title: t`Integration`,
      key: 'integration',
      fixed: 'left',
      className: PINNED,
      width: 220,
      onHeaderCell: () => ({ style: { verticalAlign: 'bottom' } }),
      render: (_, integration) => (
        <TwoLines
          first={<span className="font-semibold">{integration.name}</span>}
          second={<EndpointHost integration={integration} />}
        />
      )
    },
    {
      title: t`On`,
      key: 'on',
      width: 64,
      render: (_, integration) => {
        const settings = integration.email_validation_settings
        if (!settings) {
          return <span className={MUTED}>{t`Not set up`}</span>
        }
        return (
          <Switch
            size="small"
            checked={settings.enabled !== false}
            disabled={!isOwner}
            aria-label={t`Switch ${integration.name}`}
            data-testid="validation-switch"
            onClick={() => askAndSwitch(integration, settings)}
          />
        )
      }
    },
    {
      title: t`Checks / min`,
      key: 'checks',
      width: 100,
      align: 'right',
      // The checks a minute in all providers: missing, 0 or out of range on the wire reads as 4.
      render: (_, integration) => checksAMinute(integration.email_validation_settings).toLocaleString()
    },
    {
      title: t`Daily cap`,
      key: 'dailyCap',
      width: 110,
      render: (_, integration) => {
        const cap = integration.email_validation_settings?.daily_cap ?? 0
        return cap > 0 ? (
          cap.toLocaleString()
        ) : (
          <span className={`whitespace-nowrap ${MUTED}`}>{t`No daily cap`}</span>
        )
      }
    },
    {
      title: t`Cloudflare Access`,
      key: 'cloudflare',
      width: 150,
      render: (_, integration) =>
        integration.email_validation_settings?.access_client_id ? (
          t`Configured`
        ) : (
          <span className={MUTED}>{t`Not configured`}</span>
        )
    },
    {
      title: t`Last test`,
      key: 'lastTest',
      width: 190,
      render: (_, integration) => (
        <LastTestCell state={lastTests[integration.id]} timezone={timezone} />
      )
    },
    {
      title: <span className="sr-only">{t`Actions`}</span>,
      key: 'actions',
      fixed: 'right',
      className: PINNED,
      width: 190,
      align: 'right',
      render: (_, integration) => (
        <div className="flex justify-end gap-1">
          <Button
            size="small"
            disabled={!isOwner}
            loading={lastTests[integration.id]?.kind === 'running'}
            onClick={() => void runTest(integration)}
            aria-label={t`Test connection for ${integration.name}`}
          >
            {t`Test connection`}
          </Button>
          {isOwner ? (
            <Button
              type="text"
              size="small"
              icon={<EditOutlined />}
              aria-label={t`Edit ${integration.name}`}
              onClick={() => onEdit(integration)}
            />
          ) : (
            // The member's button opens the same drawer, whose fields are disabled.
            <Button
              type="text"
              size="small"
              icon={<InfoCircleOutlined />}
              aria-label={t`Details of ${integration.name}`}
              onClick={() => onEdit(integration)}
            />
          )}
        </div>
      )
    }
  ]

  return (
    <div>
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div className="text-xs text-gray-600" data-testid="email-validation-summary">
          {t`${plural(integrations.length, { one: '# integration', other: '# integrations' })}`}
        </div>
        {addButton}
      </div>

      {integrations.length === 0 ? (
        <div className="py-8 text-center" data-testid="email-validation-empty">
          <div className="text-sm font-medium">{t`No validation integration yet`}</div>
          <div className={`mx-auto mt-1 max-w-[420px] text-xs ${MUTED}`}>
            {t`Validation checks an address before it is mailed. Add Reacher to ask the mail server whether a mailbox exists.`}
          </div>
          {isOwner && (
            <Button className="!mt-3" onClick={onAdd}>
              {t`Add Reacher`}
            </Button>
          )}
        </div>
      ) : isNarrow ? (
        <div className="space-y-3">
          {integrations.map((integration) => (
            <ValidationCard
              key={integration.id}
              integration={integration}
              isOwner={isOwner}
              lastTest={lastTests[integration.id]}
              timezone={timezone}
              onSwitch={() => {
                const settings = integration.email_validation_settings
                if (settings) askAndSwitch(integration, settings)
              }}
              onTest={() => void runTest(integration)}
              onEdit={() => onEdit(integration)}
            />
          ))}
        </div>
      ) : (
        <Table
          rowKey="id"
          size="small"
          className={TABLE_LOOK}
          dataSource={integrations}
          columns={columns}
          pagination={false}
          scroll={{ x: 'max-content' }}
          onRow={() => ({ style: { height: 48 } })}
        />
      )}
      {integrations.some((integration) => Array.isArray(integration.email_validation_settings?.servers)) ? (
        <CheckerServersToday
          workspaceId={workspace.id}
          timezone={timezone}
          savedAt={integrations.map((integration) => integration.updated_at).join()}
          names={serverNames(integrations)}
        />
      ) : null}
    </div>
  )
}

/** The host of the endpoint, the part an operator recognises; a word when there is none. */
function EndpointHost({ integration }: { integration: Integration }) {
  const { t } = useLingui()
  const endpoint = integration.email_validation_settings?.endpoint_url
  let host: string | undefined
  try {
    host = endpoint ? new URL(endpoint).hostname : undefined
  } catch {
    host = undefined
  }
  return <span className={MUTED}>{host || t`No endpoint`}</span>
}

/** What the last connection test said: reached, or why not, with how long it took. */
function LastTestCell({ state, timezone }: { state: LastTest | undefined; timezone: string }) {
  const { t } = useLingui()
  if (!state) {
    return <span className={`whitespace-nowrap ${MUTED}`}>{t`Not tested yet`}</span>
  }
  if (state.kind === 'running') {
    return (
      <span className="inline-flex items-center gap-2 whitespace-nowrap">
        <Spin size="small" /> {t`Testing...`}
      </span>
    )
  }
  const { result } = state
  const verdict = validationTestVerdict(result)
  const duration = t`${result.duration_ms.toLocaleString()} ms`
  const at = formatInTimezone(state.at, timezone, 'D MMM HH:mm')
  if (verdict.kind === 'ok') {
    return (
      <TwoLines
        first={<span className="text-[#389e0d]">{t`OK · ${duration}`}</span>}
        second={at}
      />
    )
  }
  if (verdict.kind === 'access_rejected') {
    return (
      <Tooltip title={result.error}>
        <span>
          <TwoLines
            first={<span className="text-[#cf1322]">{t`Access token rejected · ${duration}`}</span>}
            second={at}
          />
        </span>
      </Tooltip>
    )
  }
  if (verdict.kind === 'unreachable') {
    return (
      <Tooltip title={result.error}>
        <span>
          <TwoLines
            first={<span className="text-[#ad4e00]">{t`Unreachable · ${duration}`}</span>}
            second={at}
          />
        </span>
      </Tooltip>
    )
  }
  return (
    <Tooltip title={verdict.message || result.error}>
      <span>
        <TwoLines
          first={
            <span className="text-[#ad4e00]">{verdict.message || t`Could not reach the probe`}</span>
          }
          second={at}
        />
      </span>
    </Tooltip>
  )
}

/** The validation integration on a phone, with the same words as the table. */
function ValidationCard({
  integration,
  isOwner,
  lastTest,
  timezone,
  onSwitch,
  onTest,
  onEdit
}: {
  integration: Integration
  isOwner: boolean
  lastTest: LastTest | undefined
  timezone: string
  onSwitch: () => void
  onTest: () => void
  onEdit: () => void
}) {
  const { t } = useLingui()
  const settings = integration.email_validation_settings
  const fact = (label: string, value: React.ReactNode) => (
    <div className="min-w-0">
      <div className={`mb-0.5 font-medium ${MUTED}`}>{label}</div>
      <div className="break-words">{value}</div>
    </div>
  )
  return (
    <section
      aria-label={integration.name}
      data-testid="email-validation-card"
      className="rounded border border-gray-200 p-4 text-xs"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="min-w-0 break-words text-sm font-medium">{integration.name}</span>
        {settings ? (
          <Switch
            size="small"
            checked={settings.enabled !== false}
            disabled={!isOwner}
            aria-label={t`Switch ${integration.name}`}
            onClick={onSwitch}
          />
        ) : (
          <span className={MUTED}>{t`Not set up`}</span>
        )}
      </div>
      <div className="mt-1">
        <EndpointHost integration={integration} />
      </div>
      <div className="mt-3 grid grid-cols-2 gap-3 border-t border-gray-100 pt-3">
        {fact(t`Checks / min`, checksAMinute(settings).toLocaleString())}
        {fact(
          t`Daily cap`,
          (settings?.daily_cap ?? 0) > 0 ? (settings?.daily_cap ?? 0).toLocaleString() : t`No daily cap`
        )}
        {fact(
          t`Cloudflare Access`,
          settings?.access_client_id ? t`Configured` : <span className={MUTED}>{t`Not configured`}</span>
        )}
        {fact(t`Last test`, <LastTestCell state={lastTest} timezone={timezone} />)}
      </div>
      <div className="mt-4 flex flex-wrap gap-2">
        <Button
          size="small"
          disabled={!isOwner}
          loading={lastTest?.kind === 'running'}
          onClick={onTest}
        >
          {t`Test connection`}
        </Button>
        <Button size="small" onClick={onEdit}>
          {isOwner ? t`Edit` : t`Details`}
        </Button>
      </div>
    </section>
  )
}
