import { useId } from 'react'
import { useLingui } from '@lingui/react/macro'
import type { ExistingContactsMode } from '../../services/api/emailValidation'

interface ExistingContactsChoiceProps {
  value: ExistingContactsMode
  onChange: (value: ExistingContactsMode) => void
  /** More than one list is chosen: the texts say "the lists". */
  several?: boolean
  /** No list is chosen: the people are added to the CRM only, and the texts leave the list out. */
  noList?: boolean
}

/** What a cold import does with people who are already in the CRM: leave them alone (the default) or update them. */
export function ExistingContactsChoice({ value, onChange, several = false, noList = false }: ExistingContactsChoiceProps) {
  const { t } = useLingui()
  const name = useId()
  const option = (mode: ExistingContactsMode, title: string, text: string) => (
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
      </span>
    </label>
  )
  return (
    <section className="flex flex-col gap-3" aria-labelledby="import-existing-heading" data-testid="existing-contacts">
      <h2 id="import-existing-heading" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
        {t`People already in the CRM`}
      </h2>
      <div role="radiogroup" aria-labelledby="import-existing-heading" className="flex flex-col gap-2.5">
        {option(
          'skip',
          t`Skip them (recommended)`,
          noList
            ? t`They are left alone: not checked and not changed. Only new people go through the checks.`
            : several
              ? t`They are left alone: not checked, not changed and not added to the lists. Only new people go through the checks.`
              : t`They are left alone: not checked, not changed and not added to the list. Only new people go through the checks.`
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
    </section>
  )
}
