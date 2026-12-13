import { useId } from 'react'
import { Button } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { formatCount } from '../../lib/format'
import type { ExistingContactsMode } from '../../services/api/emailValidation'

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
  /** How many are imported when the people already in the CRM are skipped, for the choice of "Import all anyway" in force. Null while that is not counted. */
  left: number | null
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
  // Said here and not in helpers: the translation macro only sees `t` where useLingui() returned it.
  let question = ''
  let imported: string | undefined
  if (asked) {
    const count = formatCount(asked.count)
    const total = formatCount(asked.total)
    // A file of one person reads "1 of 1 person", not "1 of 1 people".
    if (asked.total === 1) question = t`${count} of ${total} person is already in the CRM. Update or skip that person?`
    else if (asked.count === 1) question = t`${count} of ${total} people is already in the CRM. Update or skip that person?`
    else question = t`${count} of ${total} people are already in the CRM. Update them or skip them?`
  }
  if (asked && asked.left !== null) {
    const count = formatCount(asked.left)
    if (asked.left === 0) imported = t`Nobody is left to import.`
    else imported = asked.left === 1 ? t`${count} person is left to import.` : t`${count} people are left to import.`
  }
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
        {asked ? question : t`People already in the CRM`}
      </h2>
      {/* The question shows up after the file is read, away from where the eyes are: a screen reader is told once, while it
          is unanswered. The region is always there, so that it is the text coming into it that is announced. */}
      <div role="status" aria-live="polite" className="sr-only" data-testid="existing-announce">
        {asked && value === null ? question : ''}
      </div>
      <div role="radiogroup" aria-labelledby="import-existing-heading" aria-required={asked ? true : undefined} className="flex flex-col gap-2.5">
        {option(
          'skip',
          asked ? t`Skip them` : t`Skip them (recommended)`,
          noList
            ? t`They are left alone: not checked and not changed. Only new people go through the checks.`
            : several
              ? t`They are left alone: not checked, not changed and not added to the lists. Only new people go through the checks.`
              : t`They are left alone: not checked, not changed and not added to the list. Only new people go through the checks.`,
          imported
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

/** Where the choice is made: people of the file are already in the CRM and are skipped, so they will not get into the chosen list. */
function SkippedNotice({ skipped, several, onUpdate }: { skipped: SkippedPeople; several: boolean; onUpdate: () => void }) {
  const { t } = useLingui()
  const count = formatCount(skipped.count)
  const total = formatCount(skipped.total)
  const listName = skipped.listName
  const one = skipped.count === 1
  const title =
    skipped.total === 1
      ? t`${count} of ${total} person is already in the CRM.`
      : one
        ? t`${count} of ${total} people is already in the CRM.`
        : t`${count} of ${total} people are already in the CRM.`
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
  return (
    <p className="!m-0 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs leading-[18px] text-[#5f6775]" data-testid="existing-skipped-quiet">
      <span>
        {title} {body}
      </span>
      <Button size="small" onClick={onUpdate} data-testid="existing-skipped-update">
        {t`Update them`}
      </Button>
    </p>
  )
}
