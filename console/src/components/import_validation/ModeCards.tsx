import { useId, type ReactNode } from 'react'
import { useLingui } from '@lingui/react/macro'

export type ImportMode = 'cold' | 'warm'

interface ModeCardsProps {
  mode: ImportMode
  onChange: (mode: ImportMode) => void
  /** More than one list is chosen: the text says "the lists". */
  several?: boolean
  /** No list is chosen: the text says the address goes into the CRM. */
  noList?: boolean
}

function Step({ index, title, children }: { index: number; title: string; children: ReactNode }) {
  return (
    <li className="flex items-start gap-2.5">
      <span
        aria-hidden
        className="flex size-5 shrink-0 items-center justify-center rounded-[10px] border border-solid border-[#e5e7eb] bg-white text-xs font-medium leading-[18px] text-[#4b5563]"
      >
        {index}
      </span>
      <div className="flex min-w-0 flex-1 flex-col gap-0.5 text-xs leading-[18px]">
        <span className="font-semibold text-[#1e1e1e]">{title}</span>
        <span className="text-[#4b5563]">{children}</span>
      </div>
    </li>
  )
}

/**
 * How the addresses are checked: Cold (verified), which checks addresses before they go into
 * the list (except at a provider whose checks are off), or Warm / known, which adds every row as the console always did, with no checks.
 */
export function ModeCards({ mode, onChange, several = false, noList = false }: ModeCardsProps) {
  const { t } = useLingui()
  const name = useId()
  const cold = mode === 'cold'
  return (
    <div role="radiogroup" aria-label={t`How to check the addresses`} className="flex flex-col gap-3">
      <label
        className={`flex cursor-pointer flex-col gap-3 rounded-md border-solid p-4 ${
          cold ? 'border-[1.5px] border-[#7763f1] bg-[#f0eefe]' : 'border border-[#e5e7eb] bg-white'
        }`}
        data-testid="mode-cold"
      >
        <div className="flex items-start gap-2.5">
          <input
            type="radio"
            name={name}
            value="cold"
            checked={cold}
            onChange={() => onChange('cold')}
            className="mt-[3px] size-4 shrink-0 cursor-pointer accent-[#7763f1]"
          />
          <div className="flex min-w-0 flex-1 flex-col gap-1">
            <span className="text-sm font-medium leading-[22px] text-[#1e1e1e]">{t`Cold (verified)`}</span>
            <span className="text-xs leading-[18px] text-[#4b5563]">
              {noList
                ? t`Addresses are checked before they are added to the CRM, except at a provider whose checks are off: those people are added and marked not checked. Slower: it runs at the validator's pace.`
                : several
                  ? t`Addresses are checked before they go into the lists, except at a provider whose checks are off: those people are added and marked not checked. Slower: it runs at the validator's pace.`
                  : t`Addresses are checked before they go into the list, except at a provider whose checks are off: those people are added and marked not checked. Slower: it runs at the validator's pace.`}
            </span>
          </div>
        </div>
        {cold ? (
          <>
            <div className="h-px w-full bg-[#f0f0f0]" />
            <div className="flex flex-col gap-2.5">
              <span className="text-xs font-semibold leading-[18px] text-[#1e1e1e]">
                {t`What happens to each address`}
              </span>
              <ol className="!m-0 flex list-none flex-col gap-2.5 p-0">
                <Step index={1} title={t`Free rules`}>
                  {t`Syntax, disposable, role address, typo, no mail server. Invalid addresses stop here.`}
                </Step>
                <Step index={2} title={t`Mailbox check`}>
                  {t`Reacher asks the mail server, within the limits set in Email validation settings. Yahoo and Microsoft start with their checks off.`}
                </Step>
                <Step index={3} title={t`Inserted or rejected`}>
                  {t`Safe and risky addresses are inserted. Invalid ones are rejected with the reason. An unknown answer is asked once more. If it is still unknown, the person is rejected or, at some providers, added as not checked. At a provider whose checks are off, everybody is added as not checked.`}
                </Step>
                <Step index={4} title={t`Already delivered`}>
                  {t`An address with a past delivery skips the probe and passes.`}
                </Step>
              </ol>
            </div>
          </>
        ) : null}
      </label>

      <label
        className={`flex cursor-pointer items-start gap-2.5 rounded-md border-solid p-4 ${
          cold ? 'border border-[#e5e7eb] bg-white' : 'border-[1.5px] border-[#7763f1] bg-[#f0eefe]'
        }`}
        data-testid="mode-warm"
      >
        <input
          type="radio"
          name={name}
          value="warm"
          checked={!cold}
          onChange={() => onChange('warm')}
          className="mt-[3px] size-4 shrink-0 cursor-pointer accent-[#7763f1]"
        />
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <span className="text-sm font-medium leading-[22px] text-[#1e1e1e]">{t`Warm / known`}</span>
          <span className="text-xs leading-[18px] text-[#4b5563]">
            {t`Adds every row as it does today, with no checks. Use it for people who signed up or already got mail from you.`}
          </span>
        </div>
      </label>
    </div>
  )
}
