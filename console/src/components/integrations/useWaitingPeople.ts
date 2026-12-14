import { useCallback, useEffect, useRef, useState } from 'react'
import {
  getEmailValidationStatus,
  type EmailValidationHotmailAnswer,
  type EmailValidationServerStatus,
  type EmailValidationSpecialAnswer
} from '../../services/api/emailValidation'
import type { EmailValidationLaneStop } from '../../services/api/emailValidationJob'
import type { Provider } from './providerChoices'

/** How many people wait at each provider, as far as the server has said so. */
export type Waiting =
  | { kind: 'loading' }
  | { kind: 'failed' }
  | {
      kind: 'ready'
      byGroup: Record<string, number>
      lane?: EmailValidationLaneStop
      /** The same stop of the checks at Microsoft's mail server; absent when the server does not say. */
      mailLane?: EmailValidationLaneStop
      /** Whether Microsoft's special reply is still trusted; absent when the server does not say. */
      specialAnswer?: EmailValidationSpecialAnswer
      /** How a yes from hotmail.com is read; absent when it is believed or the server does not say. */
      hotmailAnswer?: EmailValidationHotmailAnswer
      /** What each checker server does now; absent when the server does not say. */
      servers?: EmailValidationServerStatus[]
    }

async function fetchWaiting(workspaceId: string): Promise<Waiting> {
  try {
    const status = await getEmailValidationStatus(workspaceId)
    return status.waiting_by_group
      ? {
          kind: 'ready',
          byGroup: status.waiting_by_group,
          lane: status.microsoft_lane,
          mailLane: status.microsoft_mail_lane,
          specialAnswer: status.special_answer,
          hotmailAnswer: status.hotmail_answer,
          servers: status.servers
        }
      : { kind: 'failed' }
  } catch {
    return { kind: 'failed' }
  }
}

/**
 * The people of running and paused uploads who still wait, read from the validator's status. The number is read when
 * the form opens and again whenever `read` is called (Off chosen, Save pressed); an answer that is not a number
 * counts as unreadable, never as zero. A read that was overtaken by a later one is not shown.
 */
export function useWaitingPeople(workspaceId: string, enabled: boolean) {
  const [waiting, setWaiting] = useState<Waiting>(enabled ? { kind: 'loading' } : { kind: 'ready', byGroup: {} })
  const latest = useRef(0)

  /** A fresh read: the number shows as loading until it comes back, and what it found is returned. */
  const read = useCallback(async (): Promise<Waiting> => {
    const mine = ++latest.current
    setWaiting({ kind: 'loading' })
    const answer = await fetchWaiting(workspaceId)
    if (mine === latest.current) setWaiting(answer)
    return answer
  }, [workspaceId])

  useEffect(() => {
    if (!enabled) return
    const mine = ++latest.current
    void fetchWaiting(workspaceId).then((answer) => {
      if (mine === latest.current) setWaiting(answer)
    })
  }, [enabled, workspaceId])

  return { waiting, read }
}

/** The people waiting at one provider; null while the number loads or when it could not be read. */
export const waitingAt = (waiting: Waiting, provider: Provider): number | null =>
  waiting.kind === 'ready' ? waiting.byGroup[provider] ?? 0 : null
