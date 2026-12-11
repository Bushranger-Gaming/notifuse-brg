import { useState } from 'react'
import { Alert, Button, Input, Typography, App } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { Workspace } from '../../services/api/types'
import { workspaceService } from '../../services/api/workspace'
import { SettingsSectionHeader } from './SettingsSectionHeader'

const { Text } = Typography

interface DeleteWorkspaceSectionProps {
  workspace: Workspace
  onDeleteSuccess: () => void
}

export function DeleteWorkspaceSection({
  workspace,
  onDeleteSuccess
}: DeleteWorkspaceSectionProps) {
  const { t } = useLingui()
  const [deletingWorkspace, setDeletingWorkspace] = useState(false)
  const [confirmWorkspaceId, setConfirmWorkspaceId] = useState('')
  const { message } = App.useApp()
  const idMatches = confirmWorkspaceId === workspace.id

  const handleDeleteWorkspace = async () => {
    if (confirmWorkspaceId !== workspace.id) {
      message.error(t`Workspace ID does not match`)
      return
    }

    setDeletingWorkspace(true)
    try {
      await workspaceService.delete({ id: workspace.id })
      message.success(t`Workspace deleted successfully`)
      onDeleteSuccess()
    } catch (error) {
      console.error('Failed to delete workspace', error)
      message.error(t`Failed to delete workspace`)
    } finally {
      setDeletingWorkspace(false)
    }
  }

  return (
    <>
      <SettingsSectionHeader title={t`Danger Zone`} description={t`This action cannot be undone.`} />

      <div>
        {/* Red, because this is the one page where a click cannot be taken back. */}
        <Alert
          type="error"
          showIcon
          style={{ marginTop: 16, marginBottom: 16 }}
          title={t`This will permanently delete the workspace "${workspace.name}" and all of its data. To confirm, please enter the workspace ID:`}
          description={<Text code>{workspace.id}</Text>}
        />

        <Input
          value={confirmWorkspaceId}
          onChange={(e) => setConfirmWorkspaceId(e.target.value)}
          placeholder={t`Enter workspace ID`}
          // Red as soon as something is typed that is not the ID, so a typo reads as a typo.
          status={confirmWorkspaceId !== '' && !idMatches ? 'error' : undefined}
          style={{ marginBottom: 16 }}
        />

        <Button
          danger
          type="primary"
          loading={deletingWorkspace}
          disabled={!idMatches}
          onClick={handleDeleteWorkspace}
        >
          {t`Delete Workspace`}
        </Button>
      </div>
    </>
  )
}
