import dayjs from '../../lib/dayjs'
import type { NightPauseRule, NightPauseSetting } from '../../services/api/nightPause'

/** The hours a pause starts with where nobody has named any: the server's own default. */
export const DEFAULT_HOURS = { from: '01:00', to: '08:00' }

/** What a setting comes to: its own hours or never, or the workspace's where it follows. */
export interface PauseHours {
  mode: 'hours' | 'never'
  from?: string
  to?: string
}

/** Whether a setting can be saved: hours that end at another time than they start. */
export function isValidPause(setting: NightPauseSetting): boolean {
  return setting.mode !== 'hours' || Boolean(setting.from && setting.to && setting.from !== setting.to)
}

/** The setting as it is sent: hours only where they count. */
export function cleanSetting(setting: NightPauseSetting): NightPauseSetting {
  return setting.mode === 'hours'
    ? { mode: 'hours', from: setting.from, to: setting.to }
    : { mode: setting.mode }
}

/** Whether two settings do the same; hours kept beside "never" or "follow" say nothing. */
export function samePause(a: NightPauseSetting, b: NightPauseSetting): boolean {
  return a.mode === b.mode && (a.mode !== 'hours' || (a.from === b.from && a.to === b.to))
}

/** What a level's own setting comes to under the workspace's rule. */
export function pauseOf(setting: NightPauseSetting, rule: NightPauseRule): PauseHours {
  const own = setting.mode === 'follow' ? rule : setting
  return own.mode === 'hours' ? { mode: 'hours', from: own.from, to: own.to } : { mode: 'never' }
}

/** An hour of the pause's clock as UTC, on the date it is now: "01:00" in Brisbane is "15:00". */
export function hourInUtc(time: string, timeZone: string, now: Date = new Date()): string {
  const date = dayjs(now).tz(timeZone).format('YYYY-MM-DD')
  return dayjs.tz(`${date} ${time}`, timeZone).utc().format('HH:mm')
}
