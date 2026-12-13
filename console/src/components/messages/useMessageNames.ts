import { useMemo } from 'react'
import { useQuery } from '@tanstack/react-query'
import { automationApi } from '../../services/api/automation'
import { broadcastApi, type Broadcast } from '../../services/api/broadcast'
import { listsApi, type List } from '../../services/api/list'
import { templatesApi } from '../../services/api/template'

/** The server answers at most this many broadcasts at a time. */
const BROADCASTS_PER_PAGE = 100
/** Newest first, so past this many only the names of very old broadcasts are missing. */
const MAX_BROADCAST_PAGES = 10

const FIVE_MINUTES = 5 * 60 * 1000

async function loadBroadcasts(workspaceId: string): Promise<Broadcast[]> {
  const all: Broadcast[] = []
  for (let page = 0; page < MAX_BROADCAST_PAGES; page++) {
    const { broadcasts } = await broadcastApi.list({
      workspace_id: workspaceId,
      limit: BROADCASTS_PER_PAGE,
      offset: page * BROADCASTS_PER_PAGE
    })
    all.push(...(broadcasts ?? []))
    if ((broadcasts?.length ?? 0) < BROADCASTS_PER_PAGE) break
  }
  return all
}

/** Which names a page needs: it asks for no other. */
export interface NamesNeeded {
  automations: boolean
  broadcasts: boolean
  lists: boolean
  templates: boolean
}

export interface MessageNames {
  /**
   * Flow and template names by id. Undefined until they are loaded, or when they could not be. Both
   * are complete lists, so an id that is missing from them was deleted.
   */
  automations?: Map<string, string>
  templates?: Map<string, string>
  broadcasts: Map<string, Broadcast>
  lists: Map<string, List>
  /** Which of them could not be loaded: an empty choice is then not "there are none". */
  failed: NamesNeeded
}

/**
 * The names behind the ids of a message: its flow, broadcast, list and template. The messages API
 * answers ids only.
 */
export function useMessageNames(workspaceId: string, needed: NamesNeeded): MessageNames {
  const { data: automations, isError: automationsFailed } = useQuery({
    queryKey: ['automations', workspaceId, 'names'],
    queryFn: async () => {
      const response = await automationApi.list({ workspace_id: workspaceId })
      return (response.automations ?? []).map(({ id, name }) => ({ id, name }))
    },
    enabled: needed.automations,
    staleTime: FIVE_MINUTES
  })

  const { data: templates, isError: templatesFailed } = useQuery({
    queryKey: ['templates', workspaceId, 'names'],
    queryFn: async () => {
      const response = await templatesApi.list({ workspace_id: workspaceId })
      // The answer holds every template's whole body: only the names stay in memory.
      return (response.templates ?? []).map(({ id, name }) => ({ id, name }))
    },
    enabled: needed.templates,
    staleTime: FIVE_MINUTES
  })

  const { data: broadcasts, isError: broadcastsFailed } = useQuery({
    queryKey: ['broadcasts', workspaceId, 'names'],
    queryFn: () => loadBroadcasts(workspaceId),
    enabled: needed.broadcasts,
    staleTime: FIVE_MINUTES
  })

  const { data: lists, isError: listsFailed } = useQuery({
    queryKey: ['lists', workspaceId],
    queryFn: () => listsApi.list({ workspace_id: workspaceId }),
    enabled: needed.lists,
    staleTime: FIVE_MINUTES
  })

  return useMemo(
    () => ({
      automations: automations && new Map(automations.map(({ id, name }) => [id, name])),
      templates: templates && new Map(templates.map(({ id, name }) => [id, name])),
      broadcasts: new Map((broadcasts ?? []).map((broadcast) => [broadcast.id, broadcast])),
      lists: new Map((lists?.lists ?? []).map((list) => [list.id, list])),
      failed: {
        automations: automationsFailed,
        broadcasts: broadcastsFailed,
        lists: listsFailed,
        templates: templatesFailed
      }
    }),
    [automations, templates, broadcasts, lists, automationsFailed, broadcastsFailed, listsFailed, templatesFailed]
  )
}
