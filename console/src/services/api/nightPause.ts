import { api } from './client'

/** What a sender, a flow or a broadcast can set for itself; `follow` is nothing of its own. */
export type NightPauseMode = 'follow' | 'hours' | 'never'

/** One level's own setting. The hours are "HH:MM" on the clock of the workspace's rule. */
export interface NightPauseSetting {
  mode: NightPauseMode
  from?: string
  to?: string
}

/** The workspace's own pause, the sending rule `night_pause`. */
export interface NightPauseRule {
  mode: 'hours' | 'never'
  from: string
  to: string
  /** The zone every pause of the workspace is read in. */
  time_zone: string
}

/** The pause that holds a level's emails now, and which level it comes from. */
export interface NightPauseInForce {
  mode: 'hours' | 'never'
  from?: string
  to?: string
  /** 'all' is the pause of all marketing: it has no end of its own, so resumes_at is absent. */
  source: 'campaign' | 'sender' | 'workspace' | 'all'
  paused_now: boolean
  /** When the pause ends; only while it holds. */
  resumes_at?: string
}

export type NightPauseKind = 'sender' | 'automation' | 'broadcast'

/** A level with a setting of its own that still sends. */
export interface NightPauseItem {
  type: NightPauseKind
  id: string
  name: string
  night_pause: NightPauseSetting
}

export interface NightPauseList {
  workspace: { rule: NightPauseRule; in_force: NightPauseInForce }
  items: NightPauseItem[]
}

export interface SetNightPauseRequest extends NightPauseSetting {
  workspace_id: string
  kind: NightPauseKind
  /** The id of the flow or the broadcast, or the domain of the sender. */
  id: string
}

export interface SetNightPauseResponse {
  night_pause: NightPauseSetting
  night_pause_in_force: NightPauseInForce
}

export const nightPauseApi = {
  list: (workspaceId: string) =>
    api.get<NightPauseList>(`/api/nightPause.list?workspace_id=${encodeURIComponent(workspaceId)}`),
  set: (data: SetNightPauseRequest) => api.post<SetNightPauseResponse>('/api/nightPause.set', data)
}
