import type { ReactNode } from 'react'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { Check } from 'lucide-react'
import { formatCount } from '../../../lib/format'
import type { UncheckedRun } from './useUncheckedImport'

interface StepProps {
  done: boolean
  number: number
  /** The line to the next step: across on a wide screen, down on a narrow one. */
  joined?: boolean
  title: string
  tag?: string
  value: string
  about: string
  detail: ReactNode
  testId: string
}

function Step({ done, number, joined = false, title, tag, value, about, detail, testId }: StepProps) {
  return (
    <li className="flex min-w-0 gap-3 md:flex-1 md:flex-col md:gap-2.5" data-testid={testId}>
      <div className="flex shrink-0 flex-col items-center gap-1 md:flex-row md:gap-2 md:pr-2">
        <span
          aria-hidden
          className={`flex size-6 shrink-0 items-center justify-center rounded-full text-xs font-semibold leading-[18px] text-white ${done ? 'bg-[#52c41a]' : 'bg-[#7763f1]'}`}
        >
          {done ? <Check size={14} strokeWidth={2.5} /> : number}
        </span>
        {joined ? <span aria-hidden className="w-0.5 flex-1 bg-[#52c41a] md:h-0.5 md:w-auto" /> : null}
      </div>
      <div className={`flex min-w-0 flex-1 flex-col gap-0.5 pt-px md:flex-none md:pb-0 md:pr-4 md:pt-0 ${joined ? 'pb-4' : ''}`}>
        <div className="flex flex-wrap items-center gap-1.5">
          <h3 className="!m-0 text-sm font-medium leading-[22px] text-[#1e1e1e]">{title}</h3>
          {tag ? (
            <span className="inline-flex h-6 items-center rounded-[4px] border border-solid border-[#91caff] bg-[#e6f4ff] px-[7px] text-xs leading-[18px] text-[#0958d9]">
              {tag}
            </span>
          ) : null}
        </div>
        <p className="!m-0 text-xl font-medium leading-7 tabular-nums text-[#1e1e1e]">{value}</p>
        <p className="!m-0 text-xs leading-[18px] text-[#5f6775]">{about}</p>
        {detail ? <p className="!m-0 text-xs leading-[18px] text-[#4b5563]">{detail}</p> : null}
      </div>
    </li>
  )
}

/** What happens to the people of an import without checks: the file is read, and they are added. */
export function TwoSteps({ run }: { run: UncheckedRun }) {
  const { t } = useLingui()
  const { figures, listIds, rows } = run.file
  const finished = run.status === 'finished'
  const notAdded = run.counts.rejected + run.counts.failed
  const added = formatCount(run.counts.imported)
  const missed = formatCount(notAdded)
  const total = rows.length

  const out: string[] = []
  if (figures.leftOut > 0) {
    const leftOut = formatCount(figures.leftOut)
    out.push(t`${leftOut} who must not be mailed`)
  }
  if (figures.noAddress > 0) {
    const noAddress = formatCount(figures.noAddress)
    out.push(t`${noAddress} without an address`)
  }
  const outText = out.join(', ')
  const repeated = formatCount(figures.repeated)
  const readDetail = [out.length > 0 ? t`Left out: ${outText}` : '', figures.repeated > 0 ? t`Repeated: ${repeated}` : '']
    .filter(Boolean)
    .join(' · ')

  const listed = run.notAdded.length > 0
  const addedDetail =
    notAdded === 0
      ? ''
      : finished
        ? listed
          ? t`Not added: ${missed}, listed below`
          : t`Not added: ${missed}`
        : listed
          ? t`Not added so far: ${missed}, listed below`
          : t`Not added so far: ${missed}`

  return (
    <section
      aria-labelledby="steps-title"
      className="flex flex-col gap-3 rounded-md border border-solid border-[#e5e7eb] bg-white p-4 md:gap-4"
      data-testid="import-steps"
    >
      <div className="flex flex-col gap-0.5">
        <h2 id="steps-title" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">{t`What happens to each person`}</h2>
        <p className="!m-0 text-xs leading-[18px] text-[#4b5563]" data-testid="steps-about">
          {finished
            ? t`${plural(total, { one: 'The only row is through.', other: 'All # rows are through.' })}`
            : t`This import checks no mailboxes, so it has two steps.`}
        </p>
      </div>
      <ol className="!m-0 flex list-none flex-col p-0 md:flex-row">
        <Step
          done
          number={1}
          joined
          title={t`Read the file`}
          value={t`${plural(figures.fileRows, { one: '# row', other: '# rows' })}`}
          about={t`Repeated rows are one person. Rows without an address stay out.`}
          detail={readDetail}
          testId="step-read"
        />
        <Step
          done={finished}
          number={2}
          title={listIds.length === 0 ? t`Added to the CRM` : listIds.length > 1 ? t`Added to the lists` : t`Added to the list`}
          tag={run.status === 'running' ? t`Now` : undefined}
          value={finished ? t`${added} added or updated` : t`${added} so far`}
          about={t`New people are added, people we have are updated. No mailbox is checked.`}
          detail={addedDetail}
          testId="step-add"
        />
      </ol>
    </section>
  )
}
