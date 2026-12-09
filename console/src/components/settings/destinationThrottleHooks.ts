import { useEffect, useMemo, useState } from 'react'
import { useLingui } from '@lingui/react/macro'
import type { DestinationGroup, DestinationSlowdown } from '../../services/api/types'
import { filterActiveSlowdowns } from './destinationThrottle'

// How often a page left open drops a slowdown that has run out. A slowdown ends by itself, so the
// list cannot wait for the next workspace refresh to notice.
const EXPIRY_CHECK_MS = 30_000

/** The slowdowns of an integration that are still in force, re-checked as the clock moves. */
export const useActiveSlowdowns = (
  slowdowns: DestinationSlowdown[] | undefined
): DestinationSlowdown[] => {
  const [now, setNow] = useState(() => Date.now())

  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), EXPIRY_CHECK_MS)
    return () => clearInterval(timer)
  }, [])

  return useMemo(() => filterActiveSlowdowns(slowdowns, now), [slowdowns, now])
}

/** The human label for a throttle window, for the form's select and the card's summary. */
export const useThrottleWindowLabel = (): ((seconds: number) => string) => {
  const { t } = useLingui()
  return (seconds: number) => {
    switch (seconds) {
      case 60:
        return t`1 minute`
      case 300:
        return t`5 minutes`
      case 900:
        return t`15 minutes`
      case 3600:
        return t`60 minutes`
      default: {
        const minutes = Math.round(seconds / 60)
        return t`${minutes} minutes`
      }
    }
  }
}

/** The human label for a destination group. */
export const useDestinationGroupLabel = (): ((group: DestinationGroup) => string) => {
  const { t } = useLingui()
  return (group: DestinationGroup) => {
    switch (group) {
      case 'gmail':
        return t`Gmail`
      case 'microsoft':
        return t`Microsoft`
      case 'yahoo':
        return t`Yahoo`
      case 'apple':
        return t`Apple`
      default:
        return t`Other`
    }
  }
}
