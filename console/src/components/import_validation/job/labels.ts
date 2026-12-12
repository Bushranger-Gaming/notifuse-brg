import { useLingui } from '@lingui/react/macro'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import { jobStatus, splitDuration } from '../jobDisplay'

/** The words of a job's state, and of why a running job is not moving: the history says the same. */
export function useStatusLabel() {
  const { t } = useLingui()
  return (job: Pick<EmailValidationJob, 'state' | 'waiting_reason'>): string => {
    const status = jobStatus(job)
    switch (status.kind) {
      case 'finished':
        return t`Finished`
      case 'cancelled':
        return t`Cancelled`
      case 'paused':
        return t`Paused`
      case 'running':
        return t`Running`
      default:
        switch (status.reason) {
          case 'validator_off':
            return t`Waiting: validator off`
          case 'validator_unreachable':
            return t`Waiting: validator not answering`
          case 'daily_cap':
            return t`Waiting for the daily cap`
          case 'queued':
            return t`Queued behind another import`
          default:
            return t`Waiting`
        }
    }
  }
}

// Intl.ListFormat is in every browser the console runs in, but not in the TypeScript lib it builds with.
type ListFormatter = new (
  locale: string,
  options: { style: 'long'; type: 'conjunction' }
) => { format: (list: readonly string[]) => string }

/** A list of names as a sentence in the reader's language: "A, B and C". */
export function joinNames(names: readonly string[], locale: string): string {
  if (names.length < 2) return names[0] ?? ''
  const ListFormat = (Intl as unknown as { ListFormat?: ListFormatter }).ListFormat
  try {
    if (ListFormat) return new ListFormat(locale, { style: 'long', type: 'conjunction' }).format(names)
  } catch {
    // An unknown locale reads as a plain comma list.
  }
  return names.join(', ')
}

/** A duration in the units the history uses: "4 min", "3 h 05 m", "1 d 10 h". */
export function useDurationText() {
  const { t } = useLingui()
  return (ms: number): string => {
    const { days, hours, minutes } = splitDuration(ms)
    if (days > 0) return t`${days} d ${hours} h`
    if (hours > 0) {
      const paddedMinutes = String(minutes).padStart(2, '0')
      return t`${hours} h ${paddedMinutes} m`
    }
    if (minutes > 0) return t`${minutes} min`
    return t`Under 1 min`
  }
}
