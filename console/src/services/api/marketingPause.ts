import { api } from './client'

/** The switch that holds every email of every flow and broadcast of a workspace. */
export interface MarketingPause {
  on: boolean
  /** When it was last switched on or off; absent when nobody ever used it. */
  since?: string
  /** Who did it: an email address, or a user id for a user without one. */
  by: string
  by_name: string
  reason: string
  /** How many emails are due and held by it: only when asked for, and after a switch. */
  waiting?: number
}

/** The longest reason the server keeps. */
export const MARKETING_PAUSE_REASON_MAX = 200

export const marketingPauseApi = {
  get: (workspaceId: string, count = false) => {
    const query = new URLSearchParams({ workspace_id: workspaceId })
    if (count) query.append('count', '1')
    return api.get<MarketingPause>(`/api/marketingPause.get?${query.toString()}`)
  },
  set: (workspaceId: string, on: boolean, reason = '') =>
    api.post<MarketingPause>('/api/marketingPause.set', { workspace_id: workspaceId, on, ...(reason ? { reason } : {}) })
}
