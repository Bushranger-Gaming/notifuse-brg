import { useLingui } from '@lingui/react/macro'
import type { MarketingPause } from '../../services/api/marketingPause'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { formatInTimezone } from '../../lib/workspaceTimezone'

/** "Since 14:10 by Tony", on the workspace's clock, with the day when it was not today. */
export function usePausedSince(workspaceId: string, pause: MarketingPause | undefined): string {
  const { t } = useLingui()
  const timezone = useWorkspaceTimezone(workspaceId)
  const who = pause?.by_name || pause?.by || ''
  if (!pause?.since) return who ? t`By ${who}` : ''
  const day = (value: string | Date) => formatInTimezone(value, timezone, 'YYYY-MM-DD')
  const at = formatInTimezone(pause.since, timezone, day(pause.since) === day(new Date()) ? 'HH:mm' : 'D MMMM, HH:mm')
  return who ? t`Since ${at} by ${who}` : t`Since ${at}`
}
