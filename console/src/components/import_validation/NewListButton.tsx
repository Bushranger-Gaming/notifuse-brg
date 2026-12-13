import { useState } from 'react'
import { Button, Input } from 'antd'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useLingui } from '@lingui/react/macro'
import { listsApi } from '../../services/api/list'
import type { List } from '../../services/api/types'
import { newListId } from '../../lib/generatedIds'
import { importQueryKeys } from './hooks'

interface NewListButtonProps {
  workspaceId: string
  lists: List[]
  /** The new list was made: the page chooses it. */
  onCreated: (listId: string) => void
}

/**
 * Makes a new list without leaving the import: a name is all it takes. It is a private list that
 * asks nobody to confirm, which is what people who are imported need; the Lists page has the rest.
 */
export function NewListButton({ workspaceId, lists, onCreated }: NewListButtonProps) {
  const { t } = useLingui()
  const queryClient = useQueryClient()
  const [open, setOpen] = useState(false)
  const [name, setName] = useState('')
  const trimmed = name.trim()
  const taken = lists.some((list) => list.name.trim().toLowerCase() === trimmed.toLowerCase())

  const create = useMutation({
    mutationFn: () =>
      listsApi.create({
        workspace_id: workspaceId,
        id: newListId(trimmed),
        name: trimmed,
        is_double_optin: false,
        is_public: false
      }),
    onSuccess: ({ list }) => {
      // The choice must find the list at once, before the lists are read again
      queryClient.setQueryData<List[]>(importQueryKeys.lists(workspaceId), (known) => [...(known ?? []), list])
      void queryClient.invalidateQueries({ queryKey: importQueryKeys.lists(workspaceId) })
      void queryClient.invalidateQueries({ queryKey: ['lists', workspaceId] })
      onCreated(list.id)
      setName('')
      setOpen(false)
    }
  })

  const submit = () => {
    if (trimmed && !taken && !create.isPending) create.mutate()
  }
  const close = () => {
    setOpen(false)
    setName('')
    create.reset()
  }

  if (!open) {
    return (
      <div>
        <Button onClick={() => setOpen(true)} data-testid="new-list">
          {t`Make a new list`}
        </Button>
      </div>
    )
  }

  const reason = create.error instanceof Error ? create.error.message : ''
  const problem = taken
    ? t`There is already a list with this name.`
    : create.isError
      ? t`The list could not be made: ${reason}`
      : ''
  return (
    <div className="flex flex-col gap-1">
      <div className="flex flex-wrap gap-2">
        <Input
          autoFocus
          className="!w-auto min-w-[200px] flex-1"
          aria-label={t`Name of the new list`}
          placeholder={t`Name of the new list`}
          maxLength={255}
          value={name}
          status={problem ? 'error' : undefined}
          onChange={(event) => {
            setName(event.target.value)
            if (create.isError) create.reset()
          }}
          onPressEnter={submit}
          data-testid="new-list-name"
        />
        <Button type="primary" onClick={submit} disabled={!trimmed || taken} loading={create.isPending}>
          {t`Make list`}
        </Button>
        <Button onClick={close} disabled={create.isPending}>
          {t`Cancel`}
        </Button>
      </div>
      {problem ? (
        <p className="!m-0 text-xs leading-[18px] text-[#cf1322]" role="alert">
          {problem}
        </p>
      ) : null}
    </div>
  )
}
