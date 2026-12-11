import type { ConsoleSettings, WorkspaceSettings } from '../services/api/workspace'

/** What the console lists for a workspace, with the defaults filled in. */
export interface ConsoleSections {
  blog: boolean
  webAnalytics: boolean
  smtpBridge: boolean
  /** Where Help leads; empty when the workspace set none, which hides the Help menu. */
  helpUrl: string
}

/** Every optional section hidden and no help link: what a workspace that never saved the block gets. */
export const DEFAULT_CONSOLE_SECTIONS: ConsoleSections = {
  blog: false,
  webAnalytics: false,
  smtpBridge: false,
  helpUrl: ''
}

/** The sections a workspace shows. A missing block is the defaults, not "everything". */
export function getConsoleSections(
  settings: Pick<WorkspaceSettings, 'console'> | null | undefined
): ConsoleSections {
  const stored: ConsoleSettings | null | undefined = settings?.console
  if (!stored) return DEFAULT_CONSOLE_SECTIONS
  return {
    blog: stored.show_blog === true,
    webAnalytics: stored.show_web_analytics === true,
    smtpBridge: stored.show_smtp_bridge === true,
    helpUrl: typeof stored.help_url === 'string' ? stored.help_url.trim() : ''
  }
}
