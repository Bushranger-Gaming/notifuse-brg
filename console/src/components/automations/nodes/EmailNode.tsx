import React from 'react'
import { Handle, Position, useConnection, type NodeProps } from '@xyflow/react'
import { Mail } from 'lucide-react'
import { Tag } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { BaseNode } from './BaseNode'
import { nodeTypeColors, getNodeDescription } from './constants'
import { useAutomation } from '../context'
import type { AutomationFlowNode, Structural } from '../utils/flowConverter'
import type { EmailNodeConfig } from '../../../services/api/automation'
import type { Workspace } from '../../../services/api/types'
import { findMarketingSender, pinnedIntegrationId } from '../../../utils/marketingSenders'
import { useSenderPoolLabel } from '../../../hooks/useSenderPool'

type EmailNodeProps = NodeProps<AutomationFlowNode>

const nodeSenderEmail = (
  workspace: Workspace,
  integrationId: string | undefined,
  senderId: string
): string | undefined => {
  // A node that names the marketing integration sends through it as one that names none does
  const pinnedId = pinnedIntegrationId(workspace, integrationId)
  if (pinnedId) {
    return workspace.integrations
      ?.find((integration) => integration.id === pinnedId)
      ?.email_provider?.senders?.find((sender) => sender.id === senderId)?.email
  }
  // Without a marketing provider the workspace has nowhere to send through, so there is
  // nothing to route to either
  const marketingId = workspace.settings.marketing_email_provider_id
  if (!workspace.integrations?.some((integration) => integration.id === marketingId)) {
    return undefined
  }
  return findMarketingSender(workspace, senderId)?.sender.email
}

export const EmailNode: React.FC<EmailNodeProps> = ({ data, selected }) => {
  const { t } = useLingui()
  const { templates, workspace } = useAutomation()
  const poolLabel = useSenderPoolLabel()
  const config = data.config as Structural<EmailNodeConfig>
  const hasTemplate = !!config?.template_id
  const templateName = config?.template_id ? templates.find(tmpl => tmpl.id === config.template_id)?.name : undefined
  // The sender chosen on the node, looked up among the senders of the provider the node sends
  // through. A node that names an integration sends through it, so its senders are the ones to
  // look in. A node that names none sends through the marketing provider, and a sender that
  // another integration usable for marketing owns routes the send there: it is looked up across
  // them. A sender no such integration has is shown by its id, because the send fails on it.
  // A sender pool takes precedence over a sender on the node, and is shown as the pool it is.
  const senderLabel = config?.sender_pool
    ? poolLabel(config.sender_pool)
    : config?.sender_id
      ? (nodeSenderEmail(workspace, config.integration_id, config.sender_id) ?? config.sender_id)
      : undefined
  const connection = useConnection()
  const isConnecting = connection.inProgress
  const targetHandleSize = isConnecting ? 16 : 10
  const targetHandleColor = isConnecting ? '#22c55e' : data.isOrphan ? '#f97316' : '#3b82f6'
  const sourceHandleColor = data.isOrphan ? '#f97316' : '#3b82f6'

  return (
    <>
      <Handle
        type="target"
        position={Position.Top}
        style={{
          background: targetHandleColor,
          width: targetHandleSize,
          height: targetHandleSize,
          transition: 'all 0.15s ease'
        }}
      />
      <BaseNode
        type="email"
        label={t`Email`}
        description={getNodeDescription(data.config)}
        icon={<Mail size={16} color={selected ? undefined : nodeTypeColors.email} />}
        selected={selected}
        isOrphan={data.isOrphan}
        onDelete={data.onDelete}
      >
        {hasTemplate ? (
          <>
            <div>{templateName || t`Template set`}</div>
            {senderLabel && (
              <div className="truncate max-w-[200px]" title={senderLabel}>
                {senderLabel}
              </div>
            )}
          </>
        ) : (
          <div className="text-orange-500">{t`Select`}</div>
        )}
        {config?.priority === 'high' && (
          <div className="mt-1">
            <Tag color="purple" className="m-0">
              {t`High priority`}
            </Tag>
          </div>
        )}
      </BaseNode>
      <Handle
        type="source"
        position={Position.Bottom}
        style={{ background: sourceHandleColor, width: 10, height: 10 }}
      />
    </>
  )
}
