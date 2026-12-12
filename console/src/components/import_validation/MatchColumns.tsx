import { useState } from 'react'
import { Button, Select } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { ContactFieldOption } from '../contacts/useContactFields'
import { firstValues, type ImportFile } from './importFile'
import { isSafeguardColumn } from './leaveOut'

/** The Select value of a column that goes nowhere. */
const NOT_IMPORTED = '__not_imported__'

interface MatchColumnsProps {
  file: ImportFile
  fields: ReadonlyArray<ContactFieldOption>
  /** Contact field -> CSV column header. */
  mappings: Record<string, string>
  onChange: (mappings: Record<string, string>) => void
  /** The matching is the one the person ended with for a file like this one, not the page's own. */
  asBefore?: boolean
  /** Goes back to the page's own matching. */
  onMatchAgain?: () => void
}

/**
 * Matches the columns of the file to contact fields, with the first values of each column so a
 * wrong match is caught before the run. Columns that go nowhere are folded into one line until the
 * person asks for them; while no column holds the email they are all shown, so it can be picked.
 */
export function MatchColumns({ file, fields, mappings, onChange, asBefore = false, onMatchAgain }: MatchColumnsProps) {
  const { t } = useLingui()
  // Columns the person has worked on stay where they are, matched or not. While the fold is open the
  // columns stay where they were when it opened, so a row does not jump up when it is matched.
  const [touched, setTouched] = useState<ReadonlySet<string>>(new Set())
  const [opened, setOpened] = useState<ReadonlySet<string> | null>(null)

  const fieldOf = (header: string): string | undefined =>
    Object.keys(mappings).find((key) => mappings[key] === header)

  const options = [
    {
      label: t`Required Fields`,
      options: fields
        .filter((field) => field.key === 'email')
        .map((field) => ({ value: field.key, label: field.label }))
    },
    {
      label: t`Basic Information`,
      options: fields
        .filter((field) => field.key !== 'email' && !field.key.startsWith('custom_'))
        .map((field) => ({ value: field.key, label: field.label }))
    },
    {
      label: t`Custom Fields`,
      options: fields
        .filter((field) => field.key.startsWith('custom_'))
        .map((field) => ({ value: field.key, label: field.label }))
    }
  ]

  const choose = (header: string, field: string) => {
    if (!touched.has(header)) setTouched(new Set(touched).add(header))
    const next = { ...mappings }
    Object.keys(next).forEach((key) => {
      if (next[key] === header) delete next[key]
    })
    if (field !== NOT_IMPORTED) next[field] = header
    onChange(next)
  }

  const noEmail = !mappings.email
  const visible = (header: string) =>
    noEmail || (opened ? opened.has(header) : fieldOf(header) !== undefined || touched.has(header))
  // The columns that only leave people out are not part of the matching at all: not a row, not in the count.
  const columns = file.headers.filter((header) => !isSafeguardColumn(header))
  const shown = columns.filter(visible)
  const folded = columns.filter((header) => !visible(header))
  const foldedCount = folded.length

  const row = (header: string) => {
    const mapped = fieldOf(header)
    const values = firstValues(file, header, 2)
    // A column named by a field's technical key ("custom_string_3") is shown by the CRM's name for it;
    // the key stays as the hint on hover.
    const own = header.startsWith('custom_') ? fields.find((field) => field.key === header.trim().toLowerCase()) : undefined
    const name = own?.label ?? header
    const label = t`Goes to for the column ${name}`
    return (
      <div
        key={header}
        className="flex flex-col gap-1.5 border-0 border-b border-solid border-[#f0f0f0] py-3 md:min-h-[52px] md:flex-row md:items-center md:gap-0 md:p-2"
        data-testid={`match-row-${header}`}
      >
        <div className="flex w-full items-center gap-2 text-xs font-semibold leading-[18px] text-[#1e1e1e] md:w-40 md:shrink-0">
          <span className="min-w-0 truncate" title={header}>
            {name}
          </span>
          {mapped === 'email' ? (
            <span className="rounded border border-solid border-[#ffa39e] bg-[#fff1f0] px-1.5 text-xs font-normal text-[#cf1322] md:hidden">
              {t`required`}
            </span>
          ) : null}
        </div>
        <div
          className="min-w-0 flex-1 truncate pr-3 text-xs leading-[18px] text-[#5f6775]"
          title={values.join(', ')}
        >
          {values.join(', ')}
        </div>
        <div className="w-full md:w-[220px] md:shrink-0">
          <Select
            className="w-full"
            showSearch
            optionFilterProp="label"
            aria-label={label}
            value={mapped ?? NOT_IMPORTED}
            options={[
              { value: NOT_IMPORTED, label: t`Not imported` },
              ...options.map((group) => ({
                ...group,
                options: group.options.map((option) => ({
                  ...option,
                  disabled: Boolean(mappings[option.value]) && mappings[option.value] !== header
                }))
              }))
            ]}
            labelRender={(selected) => (
              <span className={selected.value === NOT_IMPORTED ? 'text-[#6b7280]' : ''}>
                {selected.label}
              </span>
            )}
            onChange={(value: string) => choose(header, value)}
          />
        </div>
      </div>
    )
  }

  return (
    <div className="flex w-full flex-col" data-testid="match-columns">
      {asBefore ? (
        <p className="!m-0 mb-2 flex flex-wrap items-center gap-x-1 text-xs leading-[18px] text-[#5f6775]" data-testid="matched-as-before">
          <span>{t`Matched as last time.`}</span>
          <Button type="link" size="small" className="!h-auto !p-0 !text-xs" onClick={onMatchAgain}>
            {t`Match again`}
          </Button>
        </p>
      ) : null}
      <div className="hidden h-9 items-center border-0 border-b border-solid border-[#e5e7eb] px-2 text-xs font-semibold leading-[18px] text-[#334155] md:flex">
        <div className="w-40 shrink-0">{t`CSV column`}</div>
        <div className="min-w-0 flex-1">{t`First values`}</div>
        <div className="w-[220px] shrink-0">{t`Goes to`}</div>
      </div>
      {shown.map(row)}
      {foldedCount > 0 ? (
        <>
          <p className="!m-0 mt-1 flex flex-wrap items-center gap-x-1 text-xs leading-[18px] text-[#5f6775]" data-testid="folded-columns">
            <span>
              {t`${plural(foldedCount, {
                one: '# column is not imported',
                other: '# columns are not imported'
              })}`}
            </span>
            <Button
              type="link"
              size="small"
              className="!h-auto !p-0 !text-xs"
              onClick={() => setOpened(opened ? null : new Set(shown))}
            >
              {opened ? t`Hide them` : t`Show them`}
            </Button>
          </p>
          {opened ? folded.map(row) : null}
        </>
      ) : null}
    </div>
  )
}
