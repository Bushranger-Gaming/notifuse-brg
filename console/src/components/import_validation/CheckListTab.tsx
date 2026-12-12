import { useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { CheckView } from './CheckView'
import { EarlierChecks } from './EarlierChecks'
import { NewCheck } from './NewCheck'

/**
 * The Check a list tab. Without a check chosen it is the start of one (paste or upload, then start)
 * with the earlier checks under it; with one chosen (the `job` in the address, which holds no
 * address of a person) it is that check's results. Nothing is added to any contact list.
 */
export function CheckListTab() {
  const { workspaceId } = useParams({ from: '/console/workspace/$workspaceId' })
  const navigate = useNavigate()
  const { job } = useSearch({ strict: false }) as { job?: string }

  const open = (jobId: string) =>
    void navigate({
      to: '/console/workspace/$workspaceId/contacts/import/check',
      params: { workspaceId },
      search: { job: jobId }
    })

  if (job) {
    return (
      <div data-testid="check-list-tab">
        <CheckView key={job} workspaceId={workspaceId} jobId={job} />
      </div>
    )
  }

  return (
    <div className="flex flex-col gap-8" data-testid="check-list-tab">
      <NewCheck workspaceId={workspaceId} onOpen={open} />
      <EarlierChecks workspaceId={workspaceId} />
    </div>
  )
}
