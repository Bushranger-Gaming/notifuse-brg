import { Checkbox } from 'antd'
import { useLingui } from '@lingui/react/macro'
import type { FixedValue } from './fixedValues'

interface FixedValuesProps {
  values: FixedValue[]
  on: boolean
  onChange: (on: boolean) => void
  /** People already in the CRM are updated too, and the server keeps a stricter value they already have. */
  updatesExisting: boolean
}

/**
 * The values a flow needs on a person (self-excluded false, marketing allowed true, account
 * disabled false), set for everybody of a cold import unless the person takes the tick away.
 */
export function FixedValues({ values, on, onChange, updatesExisting }: FixedValuesProps) {
  const { t } = useLingui()
  const list = values.map((value) => `${value.label}: ${value.value}`).join(', ')
  return (
    <div
      className="flex flex-col gap-1 rounded-md border border-solid border-[#e5e7eb] bg-white p-3"
      data-testid="fixed-values"
    >
      <Checkbox checked={on} onChange={(event) => onChange(event.target.checked)}>
        <span className="text-sm font-medium leading-[22px] text-[#1e1e1e]">{t`Set for everybody in this file: ${list}.`}</span>
      </Checkbox>
      <p className="!m-0 pl-6 text-xs leading-[18px] text-[#5f6775]">
        {on ? t`The emails of a flow only go to people with these values.` : t`No flow will email these people: the values a flow needs are not set.`}
      </p>
      {on && updatesExisting ? (
        <p className="!m-0 pl-6 text-xs leading-[18px] text-[#5f6775]" data-testid="fixed-values-update">
          {t`People already in the CRM keep the protection they have.`}
        </p>
      ) : null}
    </div>
  )
}
