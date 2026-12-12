import { useLingui } from '@lingui/react/macro'
import { Notice } from './Notice'

/** The Check a list tab. Its page is the next piece of this area; until then it says so. */
export function CheckListComingNext() {
  const { t } = useLingui()
  return (
    <div data-testid="check-coming-next" className="max-w-[720px]">
      <Notice tone="info" title={t`Check a list is coming next`}>
        {t`You will be able to run a list through the validator without importing it. Until then nothing is lost: an import still checks addresses before they go into a list, except at a provider whose checks are off.`}
      </Notice>
    </div>
  )
}

/** The Validation status tab. Its page is the next piece of this area; until then it says so. */
export function ValidationStatusComingNext() {
  const { t } = useLingui()
  return (
    <div data-testid="status-coming-next" className="max-w-[720px]">
      <Notice tone="info" title={t`Validation status is coming next`}>
        {t`The probe's details and the totals of the last 30 days will be here. The chip at the top of the page already says whether the validator is on and how its last test went.`}
      </Notice>
    </div>
  )
}
