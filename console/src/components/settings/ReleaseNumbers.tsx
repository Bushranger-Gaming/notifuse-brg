import { useEffect, useState } from 'react'
import { Spin } from 'antd'
import { plural } from '@lingui/core/macro'
import { useLingui } from '@lingui/react/macro'

/** What a release would do, as the server counts it without doing it. */
export interface ReleaseForecast {
  /** Waiting emails that go out once it is done. */
  goingOut: number
  /** Emails of self-excluded and disabled players, cancelled across the whole queue. */
  cancelled: number
}

/**
 * The two numbers a person sees before letting held mail go: how many emails go out, and how
 * many are cancelled instead because the player excluded themselves or the account is
 * disabled. The server cancels them whether or not anyone looks here, so a count that could
 * not be read says so and does not stand in the way.
 *
 * Mounted inside the dialog, so it asks once each time the dialog is opened.
 */
export function ReleaseNumbers({
  ask,
  onSettled
}: {
  ask: () => Promise<ReleaseForecast>
  /** Called once the numbers are there, or could not be read: the confirm button waits for it. */
  onSettled: () => void
}) {
  const { t } = useLingui()
  const [forecast, setForecast] = useState<ReleaseForecast | 'reading' | 'failed'>('reading')

  useEffect(() => {
    let closed = false
    ask()
      .then((answer) => !closed && setForecast(answer))
      .catch(() => !closed && setForecast('failed'))
      .finally(() => !closed && onSettled())
    return () => {
      closed = true
    }
  // eslint-disable-next-line react-hooks/exhaustive-deps -- asked once per opening of the dialog
  }, [])

  if (forecast === 'reading') {
    return (
      <p className="flex items-center gap-2 text-gray-500">
        <Spin size="small" /> {t`Counting the waiting emails...`}
      </p>
    )
  }
  if (forecast === 'failed') {
    return (
      <p className="text-[#ad4e00]" data-testid="release-numbers">
        {t`The waiting emails could not be counted. Emails of players who excluded themselves or whose account is disabled are still cancelled first.`}
      </p>
    )
  }
  return (
    <div className="mb-4 rounded border border-gray-200 p-3" data-testid="release-numbers">
      <div>
        {t`${plural(forecast.goingOut, {
          one: '# waiting email goes out, within the daily limits.',
          other: '# waiting emails go out, within the daily limits.'
        })}`}
      </div>
      {forecast.cancelled > 0 && (
        <div className="mt-1">
          {t`${plural(forecast.cancelled, {
            one: '# email is cancelled: the player excluded themselves or the account is disabled. This is counted across the whole queue.',
            other:
              '# emails are cancelled: the players excluded themselves or their accounts are disabled. This is counted across the whole queue.'
          })}`}
        </div>
      )}
    </div>
  )
}
