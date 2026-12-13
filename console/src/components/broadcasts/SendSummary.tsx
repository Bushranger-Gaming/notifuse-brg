import { useMemo, type ReactNode } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Alert, Button, Spin } from 'antd'
import { plural } from '@lingui/core/macro'
import { useLingui } from '@lingui/react/macro'
import type { Broadcast } from '../../services/api/broadcast'
import { senderDomainService } from '../../services/api/senderDomains'
import type { Workspace } from '../../services/api/types'
import { useSendingRules } from '../../hooks/useSendingRules'
import { formatCount } from '../../lib/format'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import { estimateSend, sendingAddresses } from './sendEstimate'
import type { useRecipients } from './useRecipients'

interface SendSummaryProps {
  broadcast: Broadcast
  workspace: Workspace | undefined
  workspaceId: string
  listName?: string
  recipients: ReturnType<typeof useRecipients>
  /** When the send starts: now, or the time it is scheduled for; undefined while none is chosen. */
  startsAt: Date | undefined
  /** The zone the day is named in. */
  timezone: string
}

const Row = ({ label, children }: { label: string; children: ReactNode }) => (
  <div className="flex gap-3 py-2">
    <dt className="w-20 shrink-0 text-gray-500">{label}</dt>
    <dd className="m-0 min-w-0 flex-1 break-words">{children}</dd>
  </div>
)

/** Who gets the broadcast, from which sender, and when the last email is likely to leave. */
export function SendSummary({
  broadcast,
  workspace,
  workspaceId,
  listName,
  recipients,
  startsAt,
  timezone
}: SendSummaryProps) {
  const { t } = useLingui()
  const addresses = useMemo(() => sendingAddresses(broadcast, workspace), [broadcast, workspace])
  const { data: rules, isPending: rulesPending } = useSendingRules(workspaceId)
  const domains = useQuery({
    queryKey: ['sender-domains', workspaceId, 'send-question'],
    queryFn: () => senderDomainService.list(workspaceId),
    staleTime: 0,
    gcTime: 0,
    retry: false
  })

  const people = recipients.data
  const count = formatCount(people)
  const segments = broadcast.audience?.segments?.length ?? 0
  const list = listName ?? ''
  // An A/B test goes to a part of the people; the rest wait for the winner
  const test = broadcast.test_settings?.enabled ? broadcast.test_settings : undefined
  const firstPeople = people !== undefined && test ? Math.ceil((people * test.sample_percentage) / 100) : people
  const firstCount = formatCount(firstPeople)

  let who: ReactNode
  if (people !== undefined) {
    who = (
      <>
        <span className="font-medium" data-testid="send-people">
          {people === 1 ? t`1 person` : t`${count} people`}
        </span>
        {list ? <span className="text-gray-500"> {segments > 0 ? t`on the list ${list}, in the chosen segments` : t`on the list ${list}`}</span> : null}
        {people > 0 && test ? (
          <div className="text-xs text-gray-500">
            {t`First the A/B test, to ${firstCount} of them. The rest get the winner once it is chosen.`}
          </div>
        ) : null}
        {people > 0 ? (
          <div className="text-xs text-gray-500">{t`Blocked addresses are left out while it sends, so it can be a few fewer.`}</div>
        ) : null}
      </>
    )
  } else if (recipients.isError) {
    who = (
      <span role="alert">
        {t`The number of people could not be counted.`}{' '}
        <Button type="link" size="small" className="!px-0" onClick={() => void recipients.refetch()}>
          {t`Try again`}
        </Button>
      </span>
    )
  } else {
    who = <Spin size="small" />
  }

  // All marketing is paused: no limit of a sender says when the emails leave, a person does
  const { paused_now: pausedNow, source: pauseSource } = broadcast.night_pause_in_force ?? {}
  const allPaused = pausedNow === true && pauseSource === 'all'

  const estimate =
    firstPeople !== undefined && addresses && domains.data && rules && startsAt
      ? estimateSend(firstPeople, addresses, domains.data.sender_domains, startsAt, new Date(), rules.sending_rules.sending_day_reset_utc ?? '22:00')
      : undefined

  let done: ReactNode = null
  if (allPaused) {
    done = <span data-testid="send-done">{t`Not before marketing is resumed`}</span>
  } else if (estimate?.status === 'day') {
    const date = formatInTimezone(estimate.day, timezone, 'dddd D MMMM')
    const isToday = formatInTimezone(estimate.day, timezone, 'YYYY-MM-DD') === formatInTimezone(new Date(), timezone, 'YYYY-MM-DD')
    const days = estimate.days + 1
    done = (
      <>
        <span className="font-medium" data-testid="send-done">
          {isToday ? t`Probably today` : t`Probably on ${date}`}
        </span>
        {estimate.days > 0 ? (
          <span className="text-gray-500"> {t`${plural(days, { one: 'spread over # sending day', other: 'spread over # sending days' })}`}</span>
        ) : null}
        <div className="text-xs text-gray-500">
          {t`An estimate from what the sender may send in a day. Other flows and broadcasts of the same sender make it later.`}
        </div>
      </>
    )
  } else if (estimate?.status === 'stopped') {
    done = <span data-testid="send-done">{t`Not before the sender is released`}</span>
  } else if (people === undefined || ((domains.isPending || rulesPending) && startsAt)) {
    done = recipients.isError ? t`Not known` : <Spin size="small" />
  } else if (!startsAt) {
    done = <span className="text-gray-500">{t`Choose a date and a time first`}</span>
  } else {
    done = <span data-testid="send-done">{t`Not known: the limits of the sender could not be read`}</span>
  }

  const stopped = estimate?.status === 'stopped' ? estimate.domains.join(', ') : ''
  return (
    <div className="mb-4" data-testid="send-summary">
      <dl className="m-0 divide-y divide-gray-200 border-y border-gray-200">
        <Row label={t`To`}>{who}</Row>
        <Row label={t`From`}>
          {addresses ? (
            addresses.map(({ email, share }) => (
              <div key={email}>
                {email}
                {addresses.length > 1 ? <span className="text-gray-500"> {Number((share * 100).toFixed(1))}%</span> : null}
              </div>
            ))
          ) : (
            <span className="text-[#cf1322]">{t`No sender: choose one in the broadcast or its template.`}</span>
          )}
        </Row>
        {people === 0 || !addresses ? null : <Row label={test ? t`Test done` : t`Done`}>{done}</Row>}
      </dl>
      {people === 0 ? (
        <Alert className="!mt-3" type="warning" showIcon title={t`Nobody would get this broadcast. Check its list and segments.`} />
      ) : null}
      {allPaused ? (
        <Alert className="!mt-3" type="warning" showIcon title={t`All marketing is paused. The emails wait until somebody resumes it.`} />
      ) : null}
      {stopped ? (
        <Alert className="!mt-3" type="warning" showIcon title={t`${stopped} is not sending now. The emails wait until it sends again.`} />
      ) : null}
    </div>
  )
}
