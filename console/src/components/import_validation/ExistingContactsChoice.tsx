import { useId } from 'react'
import { Button } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { formatCount } from '../../lib/format'
import type { ExistingContactsMode } from '../../services/api/emailValidation'
import { Notice } from './Notice'

/** People of the file who are already in the CRM and are skipped, while lists are chosen, from the dry run. */
export interface SkippedPeople {
  /** How many are already in the CRM. */
  count: number
  /** The people who could be imported: the file's usable, different addresses. */
  total: number
  /** The chosen list's name; not used for several lists. */
  listName: string
}

/** The numbers of the dry run that found most of the file already in the CRM, kept for the question. */
export interface AskedPeople {
  /** How many are already in the CRM. */
  count: number
  /** The people who could be imported: the file's usable, different addresses. */
  total: number
  /** How many are imported when the people already in the CRM are skipped. */
  left: number
}

interface ExistingContactsChoiceProps {
  /** Null while the question is open: nothing is preselected. */
  value: ExistingContactsMode | null
  onChange: (value: ExistingContactsMode) => void
  /** More than one list is chosen: the texts say "the lists". */
  several?: boolean
  /** No list is chosen: the people are added to the CRM only, and the texts leave the list out. */
  noList?: boolean
  /** Set for a cold import that skips people already in the CRM while a list is chosen: they would not get into it. */
  skipped?: SkippedPeople | null
  /** Set when most of the file is already in the CRM: the choice is then a question with no answer to begin with. */
  asked?: AskedPeople | null
}

/** What a cold import does with people who are already in the CRM: leave them alone (the default) or update them. */
export function ExistingContactsChoice({ value, onChange, several = false, noList = false, skipped = null, asked = null }: ExistingContactsChoiceProps) {
  const { t } = useLingui()
  const name = useId()
  const option = (mode: ExistingContactsMode, title: string, text: string, result?: string) => (
    <label className="flex cursor-pointer items-start gap-2.5" data-testid={`existing-${mode}`}>
      <input
        type="radio"
        name={name}
        checked={value === mode}
        onChange={() => onChange(mode)}
        className="mt-[3px] size-4 shrink-0 cursor-pointer accent-[#7763f1]"
      />
      <span className="flex flex-col gap-0.5">
        <span className="text-sm leading-[22px] text-[#1e1e1e]">{title}</span>
        <span className="text-xs leading-[18px] text-[#5f6775]">{text}</span>
        {result ? (
          <span className="text-xs font-medium leading-[18px] text-[#1e1e1e]" data-testid={`existing-${mode}-result`}>
            {result}
          </span>
        ) : null}
      </span>
    </label>
  )
  return (
    <section className="flex flex-col gap-3" aria-labelledby="import-existing-heading" data-testid="existing-contacts">
      <h2 id="import-existing-heading" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
        {asked ? questionTitle(asked, t) : t`People already in the CRM`}
      </h2>
      <div role="radiogroup" aria-labelledby="import-existing-heading" aria-required={asked ? true : undefined} className="flex flex-col gap-2.5">
        {option(
          'skip',
          asked ? t`Skip them` : t`Skip them (recommended)`,
          noList
            ? t`They are left alone: not checked and not changed. Only new people go through the checks.`
            : several
              ? t`They are left alone: not checked, not changed and not added to the lists. Only new people go through the checks.`
              : t`They are left alone: not checked, not changed and not added to the list. Only new people go through the checks.`,
          asked ? importedAfterSkip(asked.left, t) : undefined
        )}
        {option(
          'update',
          t`Update them`,
          noList
            ? t`They go through the same steps as new people and are updated from the file.`
            : several
              ? t`They go through the same steps as new people, are updated from the file and added to the lists.`
              : t`They go through the same steps as new people, are updated from the file and added to the list.`
        )}
      </div>
      {skipped && !asked ? <SkippedNotice skipped={skipped} several={several} onUpdate={() => onChange('update')} /> : null}
    </section>
  )
}

/**
 * Where the choice is made: people of the file are already in the CRM and are skipped, so they will not get into the
 * chosen list. A yellow notice when they are at least half of the people who could be imported, a quiet line otherwise.
 */
function SkippedNotice({ skipped, several, onUpdate }: { skipped: SkippedPeople; several: boolean; onUpdate: () => void }) {
  const { t } = useLingui()
  const count = formatCount(skipped.count)
  const total = formatCount(skipped.total)
  const listName = skipped.listName
  const one = skipped.count === 1
  const title = one ? t`${count} of ${total} people is already in the CRM.` : t`${count} of ${total} people are already in the CRM.`
  let body: string
  if (several) {
    body = one
      ? t`That person is skipped and won't get into the chosen lists. Choose Update them to check them and add them to the lists.`
      : t`They are skipped and won't get into the chosen lists. Choose Update them to check them and add them to the lists.`
  } else {
    body = one
      ? t`That person is skipped and won't get into ${listName}. Choose Update them to check them and add them to the list.`
      : t`They are skipped and won't get into ${listName}. Choose Update them to check them and add them to the list.`
  }
  const update = (
    <Button size="small" onClick={onUpdate} data-testid="existing-skipped-update">
      {t`Update them`}
    </Button>
  )
  if (skipped.count * 2 >= skipped.total) {
    return (
      <Notice tone="warn" title={title} actions={update} data-testid="existing-skipped">
        {body}
      </Notice>
    )
  }
  return (
    <p className="!m-0 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs leading-[18px] text-[#5f6775]" data-testid="existing-skipped-quiet">
      <span>
        {title} {body}
      </span>
      {update}
    </p>
  )
}

type Translate = ReturnType<typeof useLingui>['t']

/** The question that replaces the quiet default: the numbers are those of the dry run that raised it. */
function questionTitle({ count: n, total: all }: AskedPeople, t: Translate) {
  const count = formatCount(n)
  const total = formatCount(all)
  return n === 1
    ? t`${count} of ${total} people is already in the CRM. Update or skip that person?`
    : t`${count} of ${total} people are already in the CRM. Update them or skip them?`
}

/** What skipping leaves to import, said in numbers. */
function importedAfterSkip(left: number, t: Translate) {
  const count = formatCount(left)
  if (left === 0) return t`Nobody is left to import.`
  return left === 1 ? t`${count} person is imported.` : t`${count} people are imported.`
}
