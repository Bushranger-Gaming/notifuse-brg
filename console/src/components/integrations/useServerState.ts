import { useLingui } from '@lingui/react/macro'
import type { EmailValidationServerStatus } from '../../services/api/emailValidation'
import { useProviderName } from '../import_validation/job/labels'
import { formatDayAndClock } from '../import_validation/time'

/** How a server stands: it checks, it would but something is wrong, or nobody asked it to. */
export type ServerTone = 'ok' | 'warn' | 'off'

export interface ServerState {
  tone: ServerTone
  /** One or two short sentences, on the workspace's clock. */
  line: string
}

/**
 * What one checker server does now, in words. The server says whether it can check and why not in its own English; the reasons
 * it is known to give are said here in the reader's language, a new one is shown as the server wrote it.
 */
export function useServerState(timezone: string | null | undefined) {
  const { t } = useLingui()
  const providerName = useProviderName()
  return (server: EmailValidationServerStatus): ServerState => {
    const why = server.why_not ?? ''
    if (why.startsWith('taken out')) return { tone: 'off', line: t`Taken out. Its numbers of today stay here.` }
    if (why === 'the validator is switched off') return { tone: 'off', line: t`The whole checker is switched off.` }
    if (!server.on) return { tone: 'off', line: t`Off. It gets no new people.` }
    if (why.startsWith('stopped by a fault')) {
      return { tone: 'warn', line: t`Stopped by a fault. A successful Test starts it again.` }
    }
    if (!server.can_ask && server.resting_until) {
      const until = formatDayAndClock(server.resting_until, timezone)
      return { tone: 'warn', line: t`It got no answer in time from the mail servers and rests until ${until}. Then it tries again by itself.` }
    }
    if (server.listed_at) {
      const since = formatDayAndClock(server.listed_at, timezone)
      return { tone: 'warn', line: t`Its address is on a block list since ${since}.` }
    }
    if (why === 'only failures for over an hour') return { tone: 'warn', line: t`No good answer for more than an hour.` }
    if (!server.can_ask) return { tone: 'warn', line: why === '' ? t`It can't check now.` : t`It can't check now: ${why}.` }

    const last = server.last_success_at
      ? t`Working. Last answer ${formatDayAndClock(server.last_success_at, timezone)}.`
      : t`On. No answer yet.`
    // microsoft_mail is Microsoft too, asked the other way: one name, said once.
    const waits = Object.entries(server.providers ?? {})
      .filter(([, day]) => (day.waits_for ?? []).length > 0)
      .map(([provider]) => providerName(provider === 'microsoft_mail' ? 'microsoft' : provider))
    const names = [...new Set(waits)].join(', ')
    return { tone: 'ok', line: names === '' ? last : `${last} ${t`Waits for the other servers at: ${names}.`}` }
  }
}
