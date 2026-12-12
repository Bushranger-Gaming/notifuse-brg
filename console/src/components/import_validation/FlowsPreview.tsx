import { Button, Checkbox, Skeleton } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { Pause, Zap } from 'lucide-react'
import { Notice } from './Notice'
import type { ImportFlow, ImportFlows } from './flows'
import type { ImportMode } from './ModeCards'

interface FlowsPreviewProps {
  mode: ImportMode
  listNames: Map<string, string>
  loading: boolean
  /** The flows could not be read: the page cannot say what starts. */
  failed: boolean
  onRetry: () => void
  flows: ImportFlows | null
  /** The person has said to start although the flows could not be seen. */
  confirmedBlind: boolean
  onConfirmedBlindChange: (confirmed: boolean) => void
}

/** The flows a live import starts are people getting emails: they get a box that cannot be missed. */
function LiveChip() {
  const { t } = useLingui()
  return (
    <span className="inline-flex items-center gap-1 rounded-full bg-[#f6ffed] px-2 text-xs font-medium leading-[18px] text-[#237804]">
      <span aria-hidden className="size-1.5 rounded-full bg-[#52c41a]" />
      {t`Live`}
    </span>
  )
}

function useTriggerText(listNames: Map<string, string>) {
  const { t } = useLingui()
  return (flow: ImportFlow): string => {
    if (flow.trigger === 'contact_created') return t`when a contact is created`
    const list = flow.listId ? (listNames.get(flow.listId) ?? flow.listId) : ''
    return t`when someone joins ${list}`
  }
}

/**
 * What the import will start, worked out from the workspace's automations and their triggers: the
 * live flows that start for the people who join (the one thing on this page that sends email
 * because of the import), the ones that may, and the paused and draft ones that will not.
 */
export function FlowsPreview({
  mode,
  listNames,
  loading,
  failed,
  onRetry,
  flows,
  confirmedBlind,
  onConfirmedBlindChange
}: FlowsPreviewProps) {
  const { t } = useLingui()
  const triggerText = useTriggerText(listNames)

  let body = null
  if (loading) {
    body = (
      <div aria-busy="true" data-testid="flows-loading">
        <Skeleton active title={false} paragraph={{ rows: 2 }} />
      </div>
    )
  } else if (failed || !flows) {
    body = (
      <div className="flex flex-col gap-3" data-testid="flows-failed">
        <Notice
          tone="warn"
          title={t`The flows could not be loaded`}
          actions={
            <Button size="small" onClick={onRetry}>
              {t`Try again`}
            </Button>
          }
        >
          {t`Flows may start from this import and this page cannot tell which. Check Automations before you start.`}
        </Notice>
        <Checkbox checked={confirmedBlind} onChange={(event) => onConfirmedBlindChange(event.target.checked)}>
          {t`I have checked Automations: start the import without seeing the flows.`}
        </Checkbox>
      </div>
    )
  } else {
    const { starts, mayStart, paused, drafts } = flows
    const none = starts.length === 0 && mayStart.length === 0 && paused.length === 0 && drafts.length === 0
    const names = mayStart.map((flow) => flow.name).join(', ')
    body = (
      <div className="flex flex-col gap-3" data-testid="flows-result">
        {starts.length > 0 ? (
          <div
            role="status"
            data-testid="flows-live"
            className="flex flex-col gap-2 rounded-md border-2 border-solid border-[#faad14] bg-[#fff7e6] p-3"
          >
            <div className="flex items-center gap-2">
              <Zap aria-hidden size={16} strokeWidth={2} className="shrink-0 text-[#d46b08]" />
              <span className="text-sm font-semibold leading-[22px] text-[#1e1e1e]">
                {t`${plural(starts.length, {
                  one: 'A live flow starts from this import',
                  other: '# live flows start from this import'
                })}`}
              </span>
            </div>
            <ul className="!m-0 flex list-none flex-col gap-1.5 p-0">
              {starts.map((flow) => (
                <li key={flow.id} className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-sm leading-[22px] text-[#1e1e1e]">
                  <span className="font-medium">{flow.name}</span>
                  <LiveChip />
                  <span className="text-xs text-[#5f6775]">{triggerText(flow)}</span>
                </li>
              ))}
            </ul>
            <p className="!m-0 text-xs leading-[18px] text-[#4b5563]">
              {mode === 'cold'
                ? t`People join as they're checked, so people will get emails because of this import. A flow can have its own conditions, so not everyone added will get it.`
                : t`People join as the file is read, so people will get emails because of this import. A flow can have its own conditions, so not everyone added will get it.`}
            </p>
          </div>
        ) : null}

        {mayStart.length > 0 ? (
          <p className="!m-0 text-xs leading-[18px] text-[#4b5563]" data-testid="flows-may">
            {t`May also start: ${names}. Whether they start depends on who is already in the CRM and on segments, so this can't be predicted exactly.`}
          </p>
        ) : null}

        {paused.length > 0 ? (
          <ul className="!m-0 flex list-none flex-col gap-1 p-0" data-testid="flows-paused">
            {paused.map((flow) => {
              const name = flow.name
              return (
                <li key={flow.id} className="flex items-start gap-1.5 text-xs leading-[18px] text-[#5f6775]">
                  <Pause aria-hidden size={12} strokeWidth={2} className="mt-[3px] shrink-0 text-[#fa8c16]" />
                  <span>{t`${name} is paused: people added now won't get it.`}</span>
                </li>
              )
            })}
          </ul>
        ) : null}

        {drafts.length > 0 ? (
          <ul className="!m-0 flex list-none flex-col gap-1 p-0" data-testid="flows-drafts">
            {drafts.map((flow) => {
              const name = flow.name
              return (
                <li key={flow.id} className="text-xs leading-[18px] text-[#5f6775]">
                  {t`${name} is a draft: it starts nobody.`}
                </li>
              )
            })}
          </ul>
        ) : null}

        {none ? (
          <p className="!m-0 text-sm leading-[22px] text-[#1e1e1e]" data-testid="flows-none">
            {t`No flow starts from these lists.`}
          </p>
        ) : null}
      </div>
    )
  }

  return (
    <section className="flex flex-col gap-3" aria-labelledby="import-flows-heading" data-testid="flows-preview">
      <h2 id="import-flows-heading" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
        {t`What this import starts`}
      </h2>
      {body}
    </section>
  )
}
