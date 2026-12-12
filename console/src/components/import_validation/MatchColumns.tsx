import { useState } from 'react'
import { Button, Select } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { ContactFieldOption } from '../contacts/useContactFields'
import { firstValues, type ImportFile } from './importFile'

/** The Select value of a column that goes nowhere. */
const NOT_IMPORTED = '__not_imported__'

/** Columns shown before the rest are folded into one line. */
const VISIBLE_COLUMNS = 5

interface MatchColumnsProps {
  file: ImportFile
  fields: ReadonlyArray<ContactFieldOption>
  /** Contact field -> CSV column header. */
  mappings: Record<string, string>
  onChange: (mappings: Record<string, string>) => void
}

/**
 * Matches the columns of the file to contact fields, with the first values of each column so a
 * wrong match is caught before the run. Columns that go nowhere, past the first few, are folded
 * into one line until the person asks for them.
 */
export function MatchColumns({ file, fields, mappings, onChange }: MatchColumnsProps) {
  const { t } = useLingui()
  const [showAll, setShowAll] = useState(false)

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
    const next = { ...mappings }
    Object.keys(next).forEach((key) => {
      if (next[key] === header) delete next[key]
    })
    if (field !== NOT_IMPORTED) next[field] = header
    onChange(next)
  }

  const shown = file.headers.filter(
    (header, index) => showAll || index < VISIBLE_COLUMNS || fieldOf(header) !== undefined
  )
  const folded = file.headers.filter((header) => !shown.includes(header))
  const foldedNames = folded.slice(0, 4).join(', ') + (folded.length > 4 ? '…' : '')
  const foldedCount = folded.length

  return (
    <div className="flex w-full flex-col" data-testid="match-columns">
      <div className="hidden h-9 items-center border-0 border-b border-solid border-[#e5e7eb] px-2 text-xs font-semibold leading-[18px] text-[#334155] md:flex">
        <div className="w-40 shrink-0">{t`CSV column`}</div>
        <div className="min-w-0 flex-1">{t`First values`}</div>
        <div className="w-[220px] shrink-0">{t`Goes to`}</div>
      </div>
      {shown.map((header) => {
        const mapped = fieldOf(header)
        const values = firstValues(file, header, 2)
        const label = t`Goes to for the column ${header}`
        return (
          <div
            key={header}
            className="flex flex-col gap-1.5 border-0 border-b border-solid border-[#f0f0f0] py-3 md:min-h-[52px] md:flex-row md:items-center md:gap-0 md:p-2"
            data-testid={`match-row-${header}`}
          >
            <div className="flex w-full items-center gap-2 text-xs font-semibold leading-[18px] text-[#1e1e1e] md:w-40 md:shrink-0">
              <span className="min-w-0 truncate" title={header}>
                {header}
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
      })}
      {foldedCount > 0 ? (
        <p className="!m-0 mt-1 flex flex-wrap items-center gap-x-1 text-xs leading-[18px] text-[#5f6775]">
          <span>
            {t`${plural(foldedCount, {
              one: '# more column is not imported',
              other: '# more columns are not imported'
            })}`}{' '}
            ({foldedNames}).
          </span>
          <Button type="link" size="small" className="!h-auto !p-0 !text-xs" onClick={() => setShowAll(true)}>
            {t`Show all columns`}
          </Button>
        </p>
      ) : showAll && file.headers.length > VISIBLE_COLUMNS ? (
        <Button
          type="link"
          size="small"
          className="!h-auto !self-start !p-0 !text-xs"
          onClick={() => setShowAll(false)}
        >
          {t`Show fewer columns`}
        </Button>
      ) : null}
    </div>
  )
}
