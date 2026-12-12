import React from 'react'
import { Button, Tooltip } from 'antd'
import { UploadOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'
import { useNavigate } from '@tanstack/react-router'
import { List } from '../../services/api/types'

interface ImportContactsToListButtonProps {
  list: List
  workspaceId: string
  size?: 'large' | 'middle' | 'small'
  type?: 'default' | 'primary' | 'dashed' | 'link' | 'text'
  className?: string
  style?: React.CSSProperties
  disabled?: boolean
}

export function ImportContactsToListButton({
  list,
  workspaceId,
  size = 'small',
  type = 'text',
  className,
  style,
  disabled = false
}: ImportContactsToListButtonProps) {
  const { t } = useLingui()
  const navigate = useNavigate()

  // The start page of an import, with this list chosen.
  const handleClick = () => {
    navigate({ to: '/console/workspace/$workspaceId/contacts/import/new', params: { workspaceId }, search: { list: list.id } })
  }

  return (
    <Button type={type} size={size} onClick={handleClick} className={className} style={style} disabled={disabled}>
      <Tooltip title={t`Import Contacts to List`}>
        <UploadOutlined />
      </Tooltip>
    </Button>
  )
}
