import { useEffect, useId, useRef } from 'react'
import { InputNumber } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { useProviderName } from '../import_validation/job/labels'
import type { EmailValidationGroupSettings } from '../../services/api/workspace'
import { groupPaceInRange, readGroupPace, type PaceRow, type PaceRefusal } from './providerPace'

const LINE = '!m-0 text-xs leading-[18px] text-[#4b5563]'
const ERROR = '!m-0 text-xs leading-[18px] text-[#cf1322]'
const LABEL = 'text-sm leading-[22px] text-[#1e1e1e]'

/** What a stopped save puts in focus: the number fields of the rows have these two. */
interface Focusable {
  focus: () => void
  nativeElement: HTMLElement | null
}

interface PaceFieldProps {
  group: string
  label: string
  disabled: boolean
  /** What was typed; undefined when the field was never touched, null while it is emptied. */
  typed: number | null | undefined
  /** The number in force with nothing typed: what the stored group reads as, 2 by default. */
  inForce: number
  /** The checks a minute in all, as typed: a number above it is allowed, but only this many start. */
  laneChecks: number
  /**
   * What the number counts for where the checker servers are answered: for each server while the
   * list holds more than one, for all checks together with one. The line is left out on the older
   * form (the fields of today), which always counts for all checks together.
   */
  perServer: boolean | undefined
  /** The server's sentence for a save it refused over this group's pace. */
  sentence: string | undefined
  onChange: (group: string, value: number | null) => void
  onSettle: (group: string) => void
  inputRef: (node: Focusable | null) => void
}

/**
 * One provider group's number field. A typed number outside 1 to 60 is said under the field and
 * stops Save; it is never corrected here. A number above the checks a minute in all is allowed,
 * with the quiet line under the field that says how many really start.
 */
function PaceField({ group, label, disabled, typed, inForce, laneChecks, perServer, sentence, onChange, onSettle, inputRef }: PaceFieldProps) {
  const { t } = useLingui()
  const id = useId()
  const quietId = useId()
  const helpId = useId()
  const errorId = useId()
  const shown = typed ?? inForce
  const invalid = typed != null && !groupPaceInRange(typed)
  const quiet = groupPaceInRange(shown) && shown > laneChecks
  const describedBy = [quiet ? quietId : '', perServer !== undefined ? helpId : '', invalid || sentence ? errorId : '']
    .filter(Boolean)
    .join(' ')
  return (
    <div className="flex flex-col gap-1" data-testid={`pace-${group}`}>
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
        <label htmlFor={id} className={LABEL}>
          {label}
        </label>
        <InputNumber
          ref={inputRef}
          id={id}
          step={1}
          value={typed === undefined ? inForce : typed}
          disabled={disabled}
          aria-describedby={describedBy || undefined}
          aria-invalid={invalid || sentence !== undefined || undefined}
          onChange={(value) => onChange(group, value)}
          onBlur={() => onSettle(group)}
          style={{ width: 120 }}
        />
      </div>
      {invalid || sentence ? (
        <p id={errorId} className={ERROR} role="alert" data-testid={`pace-${group}-error`}>
          {invalid ? t`Enter a whole number from 1 to 60` : sentence}
        </p>
      ) : null}
      {quiet ? (
        <p id={quietId} className={LINE} data-testid={`pace-${group}-lane`}>
          {/* With a list of servers the number counts for each server, and the bound is the largest
              of their own numbers, so the line names the servers and not the field of today. */}
          {perServer === undefined
            ? t`Only ${plural(laneChecks, {
                one: '# a minute can start: the checks a minute in all.',
                other: '# a minute can start: the checks a minute in all.'
              })}`
            : t`Only ${plural(laneChecks, {
                one: '# a minute can start on each server.',
                other: '# a minute can start on each server.'
              })}`}
        </p>
      ) : null}
      {perServer !== undefined ? (
        <p id={helpId} className={LINE}>
          {perServer ? t`For each checker server.` : t`For all checks together.`}
        </p>
      ) : null}
    </div>
  )
}

export interface ProviderPaceProps {
  isOwner: boolean
  /** The rows to show, already ordered: every group the status or the stored settings names. */
  rows: readonly PaceRow[]
  stored?: Record<string, EmailValidationGroupSettings>
  /** What was typed, by group; a group not in it shows the number in force. */
  value: Record<string, number | null>
  onChange: (group: string, value: number | null) => void
  /** A number field was left: an emptied one goes back to the number in force. */
  onSettle: (group: string) => void
  /** The checks a minute in all, as typed: a group above it is told how many really start. */
  laneChecks: number
  /** What each group's number counts for (see PaceFieldProps); undefined on the older form. */
  perServer: boolean | undefined
  /** The group whose pace the server refused, with its sentence; typing in its field clears it. */
  refusal: PaceRefusal | null
  /** A number outside 1 to 60 stopped Save: its field is put in focus. `n` grows with every stop. */
  stop: { n: number; group: string } | null
}

/**
 * The checks a minute of each provider group, right under the checks a minute in all. One row per
 * group the validator's status or the stored settings names; only while neither is there Gmail,
 * Apple, Microsoft's line and other stand in. Microsoft has its own pace above, Yahoo cannot be checked. Every field
 * takes a whole number from 1 to 60 and shows the number in force with nothing typed.
 */
export function ProviderPace({
  isOwner,
  rows,
  stored,
  value,
  onChange,
  onSettle,
  laneChecks,
  perServer,
  refusal,
  stop
}: ProviderPaceProps) {
  const { t } = useLingui()
  const nameOf = useProviderName()
  const headingId = useId()
  const helpId = useId()
  const fieldRefs = useRef<Partial<Record<string, Focusable | null>>>({})
  // Every stop focuses its field again, also on a later press with the same wrong number. The
  // fields are always rendered, so the focus needs no state of its own between render and effect.
  const seenStop = useRef(stop?.n ?? 0)

  useEffect(() => {
    if (!stop || stop.n === seenStop.current) return
    seenStop.current = stop.n
    const field = fieldRefs.current[stop.group]
    if (!field) return
    field.focus()
    const element = field.nativeElement
    // jsdom has no scrollIntoView; what it lacks is skipped, not thrown.
    if (element && typeof element.scrollIntoView === 'function') element.scrollIntoView({ block: 'center' })
  }, [stop])

  return (
    <section
      aria-labelledby={headingId}
      aria-describedby={helpId}
      className="mb-6 flex flex-col gap-2.5"
      data-testid="provider-pace"
    >
      <div className="flex flex-col gap-0.5">
        <h4 id={headingId} className="!m-0 text-sm font-medium leading-[22px] text-[#1e1e1e]">
          {t`Checks a minute for each provider`}
        </h4>
        <p id={helpId} className={LINE}>
          {t`2 for each checker server; with more than one, 2 times their number. All together never more than the checks a minute in all.`}
        </p>
      </div>
      {rows.map((row) =>
        row.field ? (
          <PaceField
            key={row.group}
            group={row.group}
            label={nameOf(row.group)}
            disabled={!isOwner}
            typed={row.group in value ? value[row.group] : undefined}
            inForce={readGroupPace(stored?.[row.group])}
            laneChecks={laneChecks}
            perServer={perServer}
            sentence={refusal?.group === row.group ? refusal.sentence : undefined}
            onChange={onChange}
            onSettle={onSettle}
            inputRef={(node) => {
              fieldRefs.current[row.group] = node
            }}
          />
        ) : (
          <p key={row.group} className={LINE} data-testid={`pace-${row.group}`}>
            {t`Microsoft has its own pace, above under Providers.`}
          </p>
        )
      )}
    </section>
  )
}
