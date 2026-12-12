import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { formatCount } from '../../../lib/format'
import { useDurationText } from '../job/labels'
import { isActive, type UncheckedRun } from './useUncheckedImport'

const MINUTE = 60_000

/** How far an import without checks is: the rows gone through, the bar and what is left to wait. */
export function RunProgress({ run }: { run: UncheckedRun }) {
  const { t } = useLingui()
  const durationText = useDurationText()
  const total = run.file.rows.length
  const finished = run.status === 'finished'
  const rounded = total > 0 ? Math.round((run.row / total) * 100) : 100
  // 100 is said when it is over, not while the last people are still on their way.
  const percent = finished ? 100 : Math.min(rounded, 99)
  const notAdded = run.counts.rejected + run.counts.failed
  const known = run.counts.imported + notAdded
  // The rows gone through, split the way the people of them went. A row without an address is part of neither.
  const width = total > 0 ? (run.row / total) * 100 : 0
  const notAddedWidth = known > 0 ? width * (notAdded / known) : 0
  const done = formatCount(run.row)
  const all = formatCount(total)
  const name = run.file.fileName

  let line: string
  if (finished) {
    const ms = (run.endedAt ?? run.startedAt) - run.startedAt
    const minutes = Math.round(ms / MINUTE)
    const took = durationText(ms)
    line =
      minutes < 1
        ? t`Took less than a minute.`
        : minutes < 60
          ? t`${plural(minutes, { one: 'Took # minute.', other: 'Took # minutes.' })}`
          : t`Took ${took}.`
  } else if (run.status === 'paused') {
    line = t`Paused. Nobody more is added until you resume.`
  } else if (!isActive(run.status)) {
    line = t`Stopped. Everyone already added stays.`
  } else if (run.msPerRow === null) {
    line = t`The first people are on their way.`
  } else {
    const ms = run.msPerRow * (total - run.row)
    const minutes = Math.round(ms / MINUTE)
    const left = durationText(ms)
    line =
      minutes < 1
        ? t`Less than a minute to go.`
        : minutes < 60
          ? t`${plural(minutes, { one: 'About # minute to go.', other: 'About # minutes to go.' })}`
          : t`About ${left} to go.`
  }

  const legend = [
    { color: 'bg-[#52c41a]', label: t`Added or updated` },
    { color: 'bg-[#ff4d4f]', label: t`Not added` },
    ...(finished ? [] : [{ color: 'bg-[#e5e7eb]', label: t`Still to add` }])
  ]

  return (
    <section
      aria-label={t`Progress`}
      className="flex flex-col gap-3 rounded-md border border-solid border-[#e5e7eb] bg-white p-4"
      data-testid="import-progress"
    >
      <div className="flex flex-wrap items-baseline gap-x-3">
        <h2 className="!m-0 text-xl font-medium leading-7 tabular-nums text-[#1e1e1e]" data-testid="progress-heading">
          {t`${done} of ${all} done`}
        </h2>
        <span className="text-sm leading-[22px] text-[#5f6775]" data-testid="progress-percent">
          {percent}%
        </span>
      </div>
      <div
        role="progressbar"
        aria-label={t`Progress of ${name}`}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={percent}
        className="flex h-3 w-full overflow-hidden rounded-md bg-[#f3f4f6]"
      >
        <div className="bg-[#52c41a]" style={{ width: `${width - notAddedWidth}%` }} />
        {/* A few people of many would be a line too thin to see. */}
        <div className="shrink-0 bg-[#ff4d4f]" style={{ width: `${notAddedWidth}%`, minWidth: notAdded > 0 ? 3 : 0 }} />
      </div>
      <span className="sr-only" role="status" aria-live="polite">
        {t`${percent} percent done`}
      </span>
      <ul className="!m-0 flex list-none flex-wrap items-center gap-x-3.5 gap-y-1 p-0">
        {legend.map(({ color, label }) => (
          <li key={label} className="flex items-center gap-1.5 text-xs leading-[18px] text-[#4b5563]">
            <span aria-hidden className={`inline-block size-2 shrink-0 rounded-full ${color}`} />
            {label}
          </li>
        ))}
      </ul>
      <p className="!m-0 text-sm leading-[22px] text-[#1e1e1e]" data-testid="progress-line">
        {line}
      </p>
    </section>
  )
}
