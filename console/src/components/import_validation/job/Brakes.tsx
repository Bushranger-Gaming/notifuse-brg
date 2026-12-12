import { useLingui } from '@lingui/react/macro'
import type { EmailValidationBrake } from '../../../services/api/emailValidationJob'
import { formatCount } from '../../../lib/format'
import { Notice } from '../Notice'
import { formatDayAndClock } from '../time'
import { useProviderName } from './labels'

interface BrakesNoticeProps {
  brakes: readonly EmailValidationBrake[]
  timezone: string
}

/**
 * Providers whose answers are not trusted for now: too many of their last answers said invalid, which
 * is more than is normal. Their addresses are asked again later and nobody is rejected on them alone.
 * One notice names each provider, with its own count.
 */
export function BrakesNotice({ brakes, timezone }: BrakesNoticeProps) {
  const { t } = useLingui()
  const providerName = useProviderName()
  return (
    <Notice tone="info" title={t`Some answers are not trusted for now`} data-testid="notice-brakes">
      <ul className="!m-0 flex list-none flex-col gap-0.5 p-0">
        {brakes.map((brake) => {
          const invalid = formatCount(brake.invalid)
          const of = formatCount(brake.of)
          const name = providerName(brake.provider_group)
          const since = brake.since ? formatDayAndClock(brake.since, timezone) : ''
          const counted =
            brake.provider_group === 'other'
              ? t`${invalid} of the last ${of} answers for other providers said invalid.`
              : t`${invalid} of the last ${of} ${name} answers said invalid.`
          return (
            <li key={brake.provider_group} data-testid={`brake-${brake.provider_group}`}>
              {counted} {since ? t`We have not trusted them since ${since} (${timezone}).` : ''}
            </li>
          )
        })}
      </ul>
      <p className="!m-0 mt-1">
        {t`That is more than is normal, so we don't trust them now: these addresses are asked again later, and nobody is rejected on them alone.`}
      </p>
    </Notice>
  )
}
