import { useLingui } from '@lingui/react/macro'
import type { PauseHours } from './nightPause'

/** "Pauses 01:00 to 08:00" or "Never pauses". */
export function usePauseWords() {
  const { t } = useLingui()
  return (pause: PauseHours): string =>
    pause.mode === 'hours' ? t`Pauses ${pause.from} to ${pause.to}` : t`Never pauses`
}
