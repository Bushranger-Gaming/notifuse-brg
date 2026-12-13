import { useState } from 'react'
import { Alert, App, Button, ConfigProvider, Form, Input, InputNumber, Modal, Switch, Tooltip } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { useIsNarrow } from '../../hooks/useIsNarrow'
import { calendarDaysUntil, formatInTimezone, resolveWorkspaceTimezone } from '../../lib/workspaceTimezone'
import type { SenderDomainView } from '../../services/api/senderDomains'
import type { WorkspaceMember } from '../../services/api/workspace'
import { OkDot } from './SenderDomainStateControls'
import {
  BOUNCE_GATE_MIN_SENDS,
  BOUNCE_GATE_PERCENT,
  dayOf,
  isSenderDomainHeld,
  timeIfToday,
  writerName
} from './senderDomainRows'
import {
  FIRST_STEP_DAY,
  MAX_BAD_DAY_CUT_PCT,
  MAX_MIN_USE_PCT,
  MAX_STOP_THRESHOLD_PCT,
  MIN_STOP_THRESHOLD_PCT,
  bounceBar,
  cityOf,
  endsToday,
  stopApplies,
  formatPercent,
  heldByIntegrationRate,
  historyBars,
  isPercentIn,
  isStoppedToday,
  isWholeFrom,
  sendingDayOf,
  sendingDayStart,
  stepRows,
  stopsSummary,
  tomorrowNote,
  tomorrowsLimit,
  validateSteps,
  warmupProgress
} from './warmupRules'
import type { SendingDay, StepDraft, StepFaults, UntilFault } from './warmupRules'

const PURPLE = '#7763F1'
const GREEN = '#52c41a'
const RED = '#ff4d4f'
const CARD = 'mb-4 rounded border border-gray-200 bg-white p-4'
const TITLE = 'm-0 text-base font-medium'
const HELP = 'text-gray-500'
const FAULT = 'mt-1 text-[#cf1322]'
/** The box of a number a person types: narrow, as the design draws it. */
const NUMBER = '!w-11 !px-0 [&_input]:!h-[26px] [&_input]:!px-0 [&_input]:!text-center [&_input]:!text-xs'

/** The words a reason must have before a stop is switched off. */
const MIN_REASON_LENGTH = 10

interface WarmupPanelProps {
  view: SenderDomainView
  /** Whose clock every time on the cards is read on. */
  timezone: string
  canManage: boolean
  /** The workspace's people: who switched the stop is stored by id. */
  members: readonly WorkspaceMember[]
  /** The domain's own cap field, which only shows while warm-up is off. */
  capField: React.ReactNode
  /** When the sending day turns, from the sending rules; absent while they are read or cannot be read. */
  sendingDay?: SendingDay
}

/** A switch whose change is asked about first: it hands the change to `ask`, which commits it or not. */
function AskingSwitch({
  checked,
  onChange,
  ask,
  label,
  disabled
}: {
  checked?: boolean
  onChange?: (value: boolean) => void
  ask: (next: boolean, commit: () => void) => void
  label: string
  disabled: boolean
}) {
  return (
    <Switch
      checked={checked}
      disabled={disabled}
      aria-label={label}
      onChange={(next) => ask(next, () => onChange?.(next))}
    />
  )
}

/** A rule that refuses a number ok does not accept, with the words shown beside the field. */
const check = (ok: (value: number | null | undefined) => boolean, message: string) => ({
  validator: (_rule: unknown, value: number | null | undefined) =>
    ok(value) ? Promise.resolve() : Promise.reject(new Error(message))
})

function Stat({ label, value }: { label: string; value: number | undefined }) {
  if (value === undefined) return null
  return (
    <div className="min-w-0">
      <div className={HELP}>{label}</div>
      <div className="mt-1 text-base font-medium">{value.toLocaleString()}</div>
    </div>
  )
}

function WarmupCard({ view, timezone, canManage, capField, sendingDay }: WarmupPanelProps) {
  const { t } = useLingui()
  const { modal } = App.useApp()
  const form = Form.useFormInstance()
  const switchedOn = Form.useWatch('warmup_enabled', form) ?? view.warmup_enabled ?? false
  const startCap = Form.useWatch('warmup_start_cap', form)
  const steps: StepDraft[] = Form.useWatch('warmup_steps', form) ?? []
  const cut = Form.useWatch('warmup_bad_day_cut_pct', form)
  const minUse = Form.useWatch('warmup_min_use_pct', form)
  const dailyCap = Form.useWatch('daily_cap', form)

  const day = sendingDay && sendingDayStart(timezone, sendingDay)
  const threshold = view.bounce_stop_threshold_pct ?? BOUNCE_GATE_PERCENT
  const progress = view.warmup_enabled && switchedOn ? warmupProgress(view.warmup_day, view.warmup_steps) : undefined
  const showNumbers = Boolean(view.warmup_enabled) && switchedOn
  const note = showNumbers ? tomorrowNote(view) : undefined
  const tomorrow = tomorrowsLimit(view)
  // Said of what is in force: not while the switch stands at something not saved yet.
  const heldByRate = Boolean(view.warmup_enabled) === switchedOn ? heldByIntegrationRate(view) : undefined
  const rows = stepRows(steps)
  const faults: StepFaults[] = validateSteps(steps)

  let progressWords: string | undefined
  if (progress?.kind === 'inside') {
    const { day: current, total } = progress
    progressWords = t`Day ${current} of ${total}`
  } else if (progress?.kind === 'beyond') {
    const { day: current, growthPct } = progress
    progressWords = t`Day ${current}, growing ${growthPct}% a day`
  }

  const ask = (next: boolean, commit: () => void) => {
    const own = (typeof dailyCap === 'number' ? dailyCap : view.daily_cap).toLocaleString()
    const start = typeof startCap === 'number' ? startCap : view.warmup_start_cap
    if (next) {
      const startText = start?.toLocaleString()
      modal.confirm({
        title: t`Switch warm-up on?`,
        content:
          startText === undefined
            ? t`The limit starts at the start limit and grows from there. The domain's own cap of ${own} does not apply while warm-up is on.`
            : t`The limit starts at ${startText} emails a day and grows from there. The domain's own cap of ${own} does not apply while warm-up is on.`,
        okText: t`Switch on`,
        cancelText: t`Cancel`,
        onOk: commit
      })
      return
    }
    modal.confirm({
      title: t`Switch warm-up off?`,
      content: t`The domain's own cap of ${own} emails a day applies from now on.`,
      okText: t`Switch off`,
      cancelText: t`Cancel`,
      onOk: () => {
        // The scale is greyed from here on, so an unsaved change to it is not kept behind it.
        form.setFieldsValue({
          warmup_start_cap: view.warmup_start_cap ?? null,
          warmup_steps: view.warmup_steps?.map((step) => ({
            until_day: step.until_day ?? null,
            growth_pct: step.growth_pct
          })),
          warmup_bad_day_cut_pct: view.warmup_bad_day_cut_pct ?? null,
          warmup_min_use_pct: view.warmup_min_use_pct ?? null
        })
        commit()
      }
    })
  }

  const untilMessage = (fault: UntilFault, index: number): string => {
    const before = steps[index - 1]?.until_day
    switch (fault) {
      case 'missing':
        return t`Enter the last day`
      case 'not_whole':
        return t`The last day is a whole number`
      case 'too_small':
        return t`The last day is day ${FIRST_STEP_DAY} or later`
      case 'not_rising':
        return t`The last day comes after day ${before}`
      default:
        return t`The last step has no last day`
    }
  }

  const stepMessage = (index: number): string | undefined =>
    [
      faults[index]?.until && untilMessage(faults[index].until as UntilFault, index),
      faults[index]?.growth && t`The growth is a number from 0 to 100`
    ]
      .filter(Boolean)
      .join('. ') || undefined

  const startOk = isWholeFrom(startCap, 1)
  const cutOk = isPercentIn(cut, 0, MAX_BAD_DAY_CUT_PCT)
  const useOk = isPercentIn(minUse, 0, MAX_MIN_USE_PCT)
  const startMessage = t`The start limit is a whole number from 1`
  const cutMessage = t`The cut is a number from 0 to ${MAX_BAD_DAY_CUT_PCT}`
  const useMessage = t`The share is a number from 0 to ${MAX_MIN_USE_PCT}`

  return (
    <section aria-label={t`Daily limit and warm-up`} data-testid="warmup-card" className={CARD}>
      <div className="flex flex-wrap items-start justify-between gap-x-3 gap-y-1">
        <h3 className={TITLE}>{t`Daily limit and warm-up`}</h3>
        <div className="flex items-center gap-3">
          {progressWords && (
            <span className="font-semibold text-gray-600" data-testid="warmup-progress">
              {progressWords}
            </span>
          )}
          <Form.Item name="warmup_enabled" valuePropName="checked" noStyle>
            <AskingSwitch ask={ask} label={t`Warm-up`} disabled={!canManage} />
          </Form.Item>
        </div>
      </div>
      <p className={`!mb-3 !mt-2 ${HELP}`}>
        {t`Warm-up raises the daily limit step by step, so mail providers learn to trust a domain.`}
      </p>

      {/* Off, the scale stays in sight, greyed: what switching it on would do. */}
      <ConfigProvider componentDisabled={!switchedOn || !canManage}>
        <div className={switchedOn ? undefined : 'opacity-60 [&_input]:!text-gray-600'} data-testid="warmup-scale">
          {showNumbers && view.feedback_missing && (
            <div
              className="mb-3 rounded border border-[#ffd591] bg-[#fff7e6] px-3 py-2 text-[#ad4e00]"
              data-testid="warmup-cannot-judge"
            >
              {t`We don't receive delivery results for this domain yet, so its limit stays the same. Check the delivery webhook of its integration.`}
            </div>
          )}

          {showNumbers && view.warmup_hold && (
            <div
              className="mb-3 rounded border border-[#ffd591] bg-[#fff7e6] px-3 py-2 text-[#ad4e00]"
              data-testid="warmup-held-by-hand"
            >
              {t`Held by hand: the limit does not grow until the hold is taken off.`}
            </div>
          )}

          <div className="mb-3">
            <div className={`mb-1 ${HELP}`}>{t`Start limit`}</div>
            <div className="flex items-center gap-2">
              <Form.Item name="warmup_start_cap" noStyle rules={[check((v) => isWholeFrom(v, 1), startMessage)]}>
                <InputNumber
                  controls={false}
                  className="!w-24"
                  aria-label={t`Start limit`}
                  status={startOk ? undefined : 'error'}
                />
              </Form.Item>
              <span>{t`a day`}</span>
            </div>
            {!startOk && <div className={FAULT}>{startMessage}</div>}
          </div>

          <div className={`mb-1 ${HELP}`}>{t`How the limit grows`}</div>
          <Form.List name="warmup_steps">
            {(fields) =>
              fields.map((field, index) => {
                const last = index === fields.length - 1
                const position = index + 1
                const row = rows[index]
                const message = stepMessage(index)
                return (
                  <div key={field.key} className="mb-2" data-testid="warmup-step">
                    <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                      <span>{last ? t`From day` : t`Days`}</span>
                      <span
                        className="inline-flex h-7 min-w-11 items-center justify-center rounded border border-gray-200 bg-gray-50 px-2"
                        data-testid="step-first-day"
                      >
                        {row?.from ?? ''}
                      </span>
                      {!last && (
                        <>
                          <span>{t`to`}</span>
                          <Form.Item
                            name={[field.name, 'until_day']}
                            noStyle
                            rules={[
                              ({ getFieldValue }) => ({
                                validator: () => {
                                  const fault = validateSteps(getFieldValue('warmup_steps') ?? [])[index]?.until
                                  return fault
                                    ? Promise.reject(new Error(untilMessage(fault, index)))
                                    : Promise.resolve()
                                }
                              })
                            ]}
                          >
                            <InputNumber
                              controls={false}
                              className={NUMBER}
                              aria-label={t`Last day of step ${position}`}
                              status={faults[index]?.until ? 'error' : undefined}
                            />
                          </Form.Item>
                        </>
                      )}
                      <span className="-ml-1.5">{t`: grow`}</span>
                      <Form.Item
                        name={[field.name, 'growth_pct']}
                        noStyle
                        rules={[check((v) => isPercentIn(v, 0, 100), t`The growth is a number from 0 to 100`)]}
                      >
                        <InputNumber
                          controls={false}
                          className={NUMBER}
                          aria-label={t`Growth of step ${position}`}
                          status={faults[index]?.growth ? 'error' : undefined}
                        />
                      </Form.Item>
                      <span>{last ? t`% a day, with no end` : t`% a day`}</span>
                    </div>
                    {message && <div className={FAULT}>{message}</div>}
                  </div>
                )
              })
            }
          </Form.List>

          <div className="mb-2 mt-4 flex flex-wrap items-center gap-x-2 gap-y-1">
            <span>{t`After a bad day: cut the next day's limit by`}</span>
            <Form.Item name="warmup_bad_day_cut_pct" noStyle rules={[check((v) => isPercentIn(v, 0, MAX_BAD_DAY_CUT_PCT), cutMessage)]}>
              <InputNumber
                controls={false}
                className={NUMBER}
                aria-label={t`Cut after a bad day`}
                status={cutOk ? undefined : 'error'}
              />
            </Form.Item>
            <span>{t`%, never below the start limit.`}</span>
          </div>
          {!cutOk && <div className={`mb-2 ${FAULT}`}>{cutMessage}</div>}
          <div className="mb-3 flex flex-wrap items-center gap-x-2 gap-y-1">
            <span>{t`Grow only when at least`}</span>
            <Form.Item name="warmup_min_use_pct" noStyle rules={[check((v) => isPercentIn(v, 0, MAX_MIN_USE_PCT), useMessage)]}>
              <InputNumber
                controls={false}
                className={NUMBER}
                aria-label={t`Share of the limit used`}
                status={useOk ? undefined : 'error'}
              />
            </Form.Item>
            <span>{t`% of the limit was used that day.`}</span>
          </div>
          {!useOk && <div className={`mb-2 ${FAULT}`}>{useMessage}</div>}

          <div className={`mb-4 space-y-0.5 ${HELP}`}>
            <p className="!m-0">
              {t`A bad day: the ${threshold}% stop was reached, or too many emails were delayed, blocked or marked as spam.`}
            </p>
            <p className="!m-0">
              {t`After a near miss, or with too few emails to judge, the limit stays the same.`}
            </p>
            <p className="!m-0">{t`Changes here count from tomorrow. Today's limit stays as it is.`}</p>
            {day && (
              <p className="!m-0" data-testid="sending-day">
                {t`A sending day starts at ${day.time} ${day.city} time (${day.utc} UTC) and ends at ${day.time} the next day.`}
              </p>
            )}
          </div>

        </div>
      </ConfigProvider>

      {!switchedOn && (
        <>
          <p className="!mb-3 !mt-0 font-medium" data-testid="warmup-off">
            {t`Warm-up is off. The domain's own daily cap applies.`}
          </p>
          {capField}
        </>
      )}

      {switchedOn && (
        <>
          {progress?.kind === 'inside' && (
            <div
              role="progressbar"
              aria-label={t`Warm-up progress`}
              aria-valuemin={0}
              aria-valuemax={progress.total}
              aria-valuenow={progress.day}
              className="mb-4 flex gap-1"
            >
              {Array.from({ length: progress.total }, (_, index) => (
                <span
                  key={index}
                  data-filled={index < progress.day}
                  className="h-1 min-w-0 flex-1 rounded-full"
                  style={{ backgroundColor: index < progress.day ? PURPLE : '#f0f0f0' }}
                />
              ))}
            </div>
          )}

          {showNumbers && (
            <>
              <div className="grid grid-cols-3 gap-3" data-testid="warmup-numbers">
                <Stat label={t`Today's limit`} value={view.todays_cap} />
                <Stat label={t`Sent so far today`} value={view.sent_today} />
                <Stat label={t`Tomorrow's limit`} value={tomorrow} />
              </div>
              {note?.kind === 'both' && (
                <p className={`!mb-0 !mt-3 ${HELP}`} data-testid="tomorrow-note">
                  {t`Tomorrow: ${note.clean.toLocaleString()} if today goes well, ${note.bad.toLocaleString()} after a bad day.`}
                </p>
              )}
              {note?.kind === 'held_by_hand' && (
                <p className={`!mb-0 !mt-3 ${HELP}`} data-testid="tomorrow-note">
                  {t`Tomorrow: stays at ${note.limit.toLocaleString()}, because the warm-up is held by hand. Without the hold it would grow to ${note.grown.toLocaleString()} if today goes well.`}
                  {note.bad !== undefined && ` ${t`After a bad day: ${note.bad.toLocaleString()}.`}`}
                </p>
              )}
              {note?.kind === 'bad_day' && (
                <p className={`!mb-0 !mt-3 ${HELP}`} data-testid="tomorrow-note">
                  {t`Tomorrow: ${note.limit.toLocaleString()}, because today was a bad day.`}
                </p>
              )}
              {note?.kind === 'held' && (
                <div className={`mt-3 ${HELP}`} data-testid="tomorrow-note">
                  <p className="!m-0">
                    {note.reason
                      ? t`The limit stayed the same: ${note.reason}`
                      : t`The limit stayed the same.`}
                  </p>
                  {note.clean !== undefined && note.bad !== undefined && (
                    <p className="!m-0">
                      {t`Tomorrow: ${note.clean.toLocaleString()} if today goes well, ${note.bad.toLocaleString()} after a bad day.`}
                    </p>
                  )}
                </div>
              )}
            </>
          )}
        </>
      )}
      {heldByRate && (
        <p className="!mb-0 !mt-3 text-[#ad4e00]" data-testid="held-by-rate">
          {heldByRate.perDay === undefined
            ? t`Held back by the limit per minute on the integration.`
            : t`Held back by the limit per minute on the integration (about ${heldByRate.perDay.toLocaleString()} a day).`}
        </p>
      )}
    </section>
  )
}

function BounceStopCard({ view, timezone, canManage, members, sendingDay }: WarmupPanelProps) {
  const { t } = useLingui()
  const isNarrow = useIsNarrow()
  const form = Form.useFormInstance()
  const switchedOn = Form.useWatch('bounce_stop_enabled', form) ?? stopApplies(view) ?? true
  const typed = Form.useWatch('bounce_stop_threshold_pct', form)
  const [asking, setAsking] = useState<null | (() => void)>(null)
  const [reason, setReason] = useState('')

  const zone = resolveWorkspaceTimezone(timezone)
  const turns = sendingDay && sendingDayStart(timezone, sendingDay)
  const city = cityOf(zone)
  const threshold = view.bounce_stop_threshold_pct ?? BOUNCE_GATE_PERCENT
  const stopped = isStoppedToday(view)
  const rate = view.hard_bounce_rate_today ?? (stopped ? view.bounce_stop_today_rate : undefined)
  const bar = bounceBar(rate, threshold)
  // The pair the stop itself counts: the emails somebody reports on, which can be fewer than the day's.
  const today = view.bounce_stop_today
  const countedSent = today?.sent ?? view.sent_today
  const countedBounced = today?.hard_bounced ?? view.hard_bounced_today
  const counts =
    countedBounced !== undefined && countedSent !== undefined
      ? { bounced: countedBounced.toLocaleString(), sent: countedSent.toLocaleString() }
      : undefined
  const leftOut = today?.left_out ?? 0
  const silent = (today?.no_results ?? []).join(', ')
  const thresholdOk = isPercentIn(typed, MIN_STOP_THRESHOLD_PCT, MAX_STOP_THRESHOLD_PCT)
  const thresholdMessage = t`The stop is a number from ${MIN_STOP_THRESHOLD_PCT} to ${MAX_STOP_THRESHOLD_PCT}`
  const domain = view.domain

  const ask = (next: boolean, commit: () => void) => {
    if (next) {
      form.setFieldValue('bounce_stop_reason', undefined)
      commit()
      return
    }
    setReason('')
    setAsking(() => commit)
  }

  const close = () => {
    setAsking(null)
    setReason('')
  }

  const turnOff = () => {
    if (!asking) return
    form.setFieldValue('bounce_stop_reason', reason.trim())
    asking()
    close()
  }

  const status = () => {
    if (stopped && view.state_resumes_at) {
      const resumes = view.state_resumes_at
      const at = formatInTimezone(resumes, zone, 'HH:mm')
      const utc = formatInTimezone(resumes, 'UTC', 'HH:mm')
      const daysAway = calendarDaysUntil(resumes, zone)
      const dayWord = daysAway <= 0 ? t`today` : daysAway === 1 ? t`tomorrow` : dayOf(resumes, zone)
      const parts: string[] = []
      if (rate !== undefined) {
        const percent = formatPercent(rate)
        parts.push(t`${percent}% bounced`)
      }
      if (view.bounce_stop_at) {
        const since =
          timeIfToday(view.bounce_stop_at, zone) ??
          `${dayOf(view.bounce_stop_at, zone)} ${formatInTimezone(view.bounce_stop_at, zone, 'HH:mm')}`
        parts.push(t`since ${since}`)
      }
      const head = t`Stopped until ${at} ${dayWord}`
      return (
        <div
          className="rounded border border-[#ffa39e] bg-[#fff1f0] px-3 py-2"
          data-testid="bounce-status"
          data-status="stopped"
        >
          <div className="flex items-start gap-1.5 font-medium">
            <span aria-hidden="true" className="mt-1.5 h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: RED }} />
            <span>{parts.length > 0 ? `${head}: ${parts.join(', ')}` : head}</span>
          </div>
          <div className="mt-1">{t`Starts again at ${at} ${city} (${utc} UTC).`}</div>
          {counts && (
            <div className="mt-1">{t`${counts.bounced} of ${counts.sent} emails bounced.`}</div>
          )}
        </div>
      )
    }
    if (stopApplies(view) === false) {
      const why = view.bounce_stop_reason
      const on = view.bounce_stop_changed_at ? dayOf(view.bounce_stop_changed_at, zone) : undefined
      const by = writerName(view.bounce_stop_changed_by, members)
      const switchedOffLine = !why
        ? undefined
        : on && by
          ? t`Switched off on ${on} by ${by}: ${why}`
          : on
            ? t`Switched off on ${on}: ${why}`
            : t`Switched off: ${why}`
      return (
        <div
          className="rounded border border-[#ffd591] bg-[#fff7e6] px-3 py-2"
          data-testid="bounce-status"
          data-status="no-stop"
        >
          <div className="flex items-center gap-1.5 font-medium">
            <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-[#fa8c16]" />
            {t`Sending, with no daily stop`}
          </div>
          <div className="mt-1">
            {t`If many emails bounce, this domain keeps sending. Gmail and Microsoft can then block it.`}
          </div>
          {view.bounce_stop_skipped_platform && (
            <div className="mt-1">{t`Emails sent through ${view.bounce_stop_skipped_platform} are left out of the stop.`}</div>
          )}
          {switchedOffLine && (
            <div className="mt-1 break-words" data-testid="bounce-off-why">
              {switchedOffLine}
            </div>
          )}
        </div>
      )
    }
    if (view.bounce_stop_blind) {
      return (
        <div
          className="rounded border border-[#ffd591] bg-[#fff7e6] px-3 py-2"
          data-testid="bounce-status"
          data-status="blind"
        >
          <div className="flex items-center gap-1.5 font-medium">
            <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-[#fa8c16]" />
            {t`Sending, but the stop can't see bounces`}
          </div>
          <div className="mt-1">
            {t`Nobody reports delivery results for this domain, so the stop can't work and the domain isn't protected.`}
          </div>
          {silent && <div className="mt-1 break-words">{t`No result per email from: ${silent}.`}</div>}
        </div>
      )
    }
    let detail: string
    if (rate === undefined) {
      const left = leftOut.toLocaleString()
      detail = leftOut > 0 ? t`None of today's ${left} emails count towards the stop yet.` : t`No emails sent yet today.`
    } else {
      const percent = formatPercent(rate)
      const first = counts
        ? t`${percent}% bounced so far today (${counts.bounced} of ${counts.sent}).`
        : t`${percent}% bounced so far today.`
      const second =
        rate < threshold
          ? t`That is under the ${threshold}% stop.`
          : (countedSent ?? 0) >= BOUNCE_GATE_MIN_SENDS
            ? // The engine looks every few minutes: the domain is over, and not stopped yet.
              t`That reaches the ${threshold}% stop: the domain stops at the next check, within minutes.`
            : t`The stop only counts once the domain has sent ${BOUNCE_GATE_MIN_SENDS} emails that day.`
      detail = `${first} ${second}`
    }
    return (
      <div className="rounded border border-gray-200 bg-gray-50 px-3 py-2" data-testid="bounce-status" data-status="sending">
        <div className="font-medium">
          {isSenderDomainHeld(view) ? (
            <span className="inline-flex items-center gap-1.5">{t`Not stopped by bounces`}</span>
          ) : (
            <OkDot>{t`Sending`}</OkDot>
          )}
        </div>
        <div className="mt-1">{detail}</div>
        {rate !== undefined && leftOut > 0 && (
          <div className="mt-1 break-words" data-testid="bounce-left-out">
            {silent
              ? t`${leftOut.toLocaleString()} more emails today don't count: no delivery results from ${silent}.`
              : t`${leftOut.toLocaleString()} more emails today don't count towards the stop.`}
          </div>
        )}
      </div>
    )
  }

  return (
    <section aria-label={t`Stop for the day when bounces are high`} data-testid="bounce-card" className={CARD}>
      <div className="flex items-start justify-between gap-3">
        <h3 className={TITLE}>{t`Stop for the day when bounces are high`}</h3>
        <Form.Item name="bounce_stop_enabled" valuePropName="checked" noStyle>
          <AskingSwitch ask={ask} label={t`Daily stop`} disabled={!canManage} />
        </Form.Item>
      </div>
      <Form.Item name="bounce_stop_reason" hidden noStyle>
        <Input />
      </Form.Item>

      <div className={`mb-4 mt-3 flex gap-x-3 gap-y-1 ${isNarrow ? 'flex-wrap' : 'items-start'}`}>
        <div className="flex shrink-0 items-center gap-2 pt-0.5">
          <span className={HELP}>{t`Stop at`}</span>
          <Form.Item
            name="bounce_stop_threshold_pct"
            noStyle
            rules={[
              check(
                (value) => isPercentIn(value, MIN_STOP_THRESHOLD_PCT, MAX_STOP_THRESHOLD_PCT),
                thresholdMessage
              )
            ]}
          >
            <InputNumber
              controls={false}
              className="!w-16"
              aria-label={t`Stop at`}
              disabled={!switchedOn || !canManage}
              status={thresholdOk ? undefined : 'error'}
            />
          </Form.Item>
        </div>
        <span className={`min-w-0 pt-1.5 ${HELP}`}>
          {t`% of emails bounced today. This only counts once the domain has sent ${BOUNCE_GATE_MIN_SENDS} emails that day.`}
        </span>
      </div>
      {!thresholdOk && <div className={`-mt-2 mb-3 ${FAULT}`}>{thresholdMessage}</div>}

      {/* With the stop off there is nothing to measure against. */}
      {switchedOn && (
        <>
          <div
            role="progressbar"
            aria-label={t`Bounces today against the stop`}
            aria-valuemin={0}
            aria-valuemax={threshold * 2}
            aria-valuenow={Math.min(rate ?? 0, threshold * 2)}
            className="relative mb-1 h-2 rounded-full bg-gray-100"
          >
            <div
              data-testid="bounce-fill"
              data-over={bar.over}
              className="h-2 rounded-full"
              style={{ width: `${bar.fillPercent}%`, backgroundColor: bar.over ? RED : GREEN }}
            />
            <div
              aria-hidden="true"
              className="absolute -top-1 h-4 w-0.5 bg-gray-900"
              style={{ left: `${bar.markPercent}%` }}
            />
          </div>
          <div className={`mb-3 flex justify-between ${HELP}`}>
            <span>0%</span>
            <span>{t`${threshold}% stop`}</span>
            <span>{`${threshold * 2}%`}</span>
          </div>
        </>
      )}

      {status()}

      <Modal
        open={asking !== null}
        onCancel={close}
        width={560}
        title={t`Turn off the daily stop for ${domain}?`}
        footer={
          <div className="flex justify-end gap-2">
            <Button type="primary" onClick={close}>
              {t`Keep it on`}
            </Button>
            <Button disabled={reason.trim().length < MIN_REASON_LENGTH} onClick={turnOff}>
              {t`Turn it off`}
            </Button>
          </div>
        }
      >
        {turns && (
          <p>{t`With the stop on, a domain that reaches ${threshold}% stops until the sending day ends at ${turns.time} ${turns.city} time.`}</p>
        )}
        <p>
          {t`Without it, this domain keeps sending even when ${threshold}% or more of its emails bounce. Gmail and Microsoft can then block the domain, and every flow that sends from it.`}
        </p>
        <Alert
          type="warning"
          showIcon
          className="!mb-4"
          title={t`Shown on the domain while the stop is off`}
          description={t`Your reason is saved with your name and the time.`}
        />
        <label className="mb-1 block" htmlFor="bounce-stop-off-reason">
          {t`Reason (required)`}
        </label>
        <Input.TextArea
          id="bounce-stop-off-reason"
          rows={4}
          maxLength={500}
          placeholder={t`For example: running a one-off test with a clean list.`}
          value={reason}
          onChange={(event) => setReason(event.target.value)}
        />
        <div className={`mt-1 ${HELP}`}>{t`Saved with your name. At least ${MIN_REASON_LENGTH} characters.`}</div>
      </Modal>
    </section>
  )
}

/** The server's default, for the days' dates while the rules cannot be read. */
const DEFAULT_SENDING_DAY: SendingDay = sendingDayOf({})

function HistoryCard({
  view,
  timezone,
  sendingDay = DEFAULT_SENDING_DAY
}: Pick<WarmupPanelProps, 'view' | 'timezone' | 'sendingDay'>) {
  const { t } = useLingui()
  const bars = historyBars(view.history, sendingDay, timezone)
  if (bars.length === 0) return null
  const summary = stopsSummary(view.history, sendingDay, timezone)
  const first = bars[0]
  const lastLabel = bars[bars.length - 1].label

  let stops: string | undefined
  if (summary) {
    if (summary.count === 0) {
      stops =
        stopApplies(view) === false
          ? t`No stops in the last 14 days. With the stop off, none could happen.`
          : t`No stops in the last 14 days.`
    } else {
      const times = summary.count === 1 ? t`once` : summary.count === 2 ? t`twice` : t`${summary.count} times`
      const list = summary.days
        .map((stop) => {
          const percent = formatPercent(stop.pct)
          return t`${stop.label} at ${percent}%`
        })
        .join(', ')
      stops = t`Stopped ${times} in the last 14 days: ${list}.`
    }
  }

  const barText = (bar: (typeof bars)[number]) => {
    const sent = bar.sent.toLocaleString()
    const percent = formatPercent(bar.bouncedPct)
    const parts = [t`${bar.label}: ${sent} sent`]
    if (bar.limit !== undefined) {
      const limit = bar.limit.toLocaleString()
      parts.push(t`limit ${limit}`)
    }
    parts.push(t`${percent}% bounced`)
    if (bar.happened) parts.push(bar.happened)
    return parts.join(', ')
  }

  const key = (look: React.ReactNode, word: string) => (
    <span className="inline-flex items-center gap-1.5">
      {look}
      {word}
    </span>
  )

  return (
    <section aria-label={t`Last 14 days`} data-testid="history-card" className={CARD}>
      <h3 className={TITLE}>{t`Last 14 days`}</h3>
      <div className="mt-3 flex h-14 items-end justify-between gap-1" data-testid="history-bars">
        {bars.map((bar) => {
          const text = barText(bar)
          const look =
            bar.kind === 'none'
              ? { height: 2, backgroundColor: '#d9d9d9' }
              : bar.kind === 'stopped'
                ? { height: `${Math.max(bar.heightPercent, 6)}%`, backgroundColor: RED }
                : bar.kind === 'held'
                  ? {
                      height: `${Math.max(bar.heightPercent, 12)}%`,
                      border: `2px solid ${PURPLE}`,
                      backgroundColor: '#fff'
                    }
                  : { height: `${Math.max(bar.heightPercent, 6)}%`, backgroundColor: PURPLE }
          return (
            <Tooltip key={bar.date} title={text}>
              <div
                role="img"
                tabIndex={0}
                aria-label={text}
                data-kind={bar.kind}
                data-testid="history-bar"
                className="min-w-0 max-w-4 flex-1 rounded-sm"
                style={look}
              />
            </Tooltip>
          )
        })}
      </div>
      <div className={`mt-1 flex justify-between ${HELP}`}>
        <span>{first.label}</span>
        <span>{endsToday(view.history, sendingDay) ? t`${lastLabel} (today)` : lastLabel}</span>
      </div>
      <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1" data-testid="history-legend">
        {key(<span aria-hidden="true" className="h-2 w-2 rounded-full" style={{ backgroundColor: PURPLE }} />, t`Sent`)}
        {key(
          <span aria-hidden="true" className="h-2 w-2 rounded-full" style={{ backgroundColor: RED }} />,
          t`Stopped (a bad day)`
        )}
        {key(
          <span
            aria-hidden="true"
            className="h-2 w-2 rounded-full bg-white"
            style={{ border: `2px solid ${PURPLE}` }}
          />,
          t`Stayed the same`
        )}
        {key(<span aria-hidden="true" className="h-0.5 w-2 bg-gray-300" />, t`No emails`)}
      </div>
      {stops && (
        <p className={`!mb-0 !mt-2 ${HELP}`} data-testid="history-stops">
          {stops}
        </p>
      )}
    </section>
  )
}

/**
 * The three cards of a sender domain's drawer under its state: the daily limit and its
 * warm-up, the stop for the day when bounces are high, and the last 14 days. It sits inside
 * the drawer's Form and writes the form's fields only: the drawer's Save sends them. Every
 * limit shown is one the server answered; nothing here works one out.
 */
export function WarmupPanel(props: WarmupPanelProps) {
  const { view } = props
  return (
    <div className="text-xs" data-testid="warmup-panel">
      <WarmupCard {...props} />
      {stopApplies(view) !== undefined && <BounceStopCard {...props} />}
      <HistoryCard view={view} timezone={props.timezone} sendingDay={props.sendingDay} />
    </div>
  )
}
