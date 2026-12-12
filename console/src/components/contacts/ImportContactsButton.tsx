import React from 'react'
import { Button } from 'antd'
import { UploadOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'
import { useNavigate } from '@tanstack/react-router'

interface ImportContactsButtonProps {
  className?: string
  style?: React.CSSProperties
  type?: 'primary' | 'default' | 'dashed' | 'link' | 'text'
  size?: 'large' | 'middle' | 'small'
  workspaceId: string
  disabled?: boolean
}

export function ImportContactsButton({
  className,
  style,
  type = 'primary',
  size = 'middle',
  workspaceId,
  disabled = false
}: ImportContactsButtonProps) {
  const { t } = useLingui()
  const navigate = useNavigate()

  return (
    <Button
      type={type}
      icon={<UploadOutlined />}
      onClick={() => navigate({ to: '/console/workspace/$workspaceId/contacts/import/new', params: { workspaceId } })}
      className={className}
      style={style}
      size={size}
      disabled={disabled}
    >
      {t`Import from CSV`}
    </Button>
  )
}
