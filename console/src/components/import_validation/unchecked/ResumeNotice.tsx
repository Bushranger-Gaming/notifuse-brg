import { useLingui } from '@lingui/react/macro'
import { formatCount } from '../../../lib/format'
import type { ResumeGap } from '../../contacts/importResume'
import { Notice } from '../Notice'

/**
 * Said of an import that was resumed from progress saved by an earlier page session. The counts are
 * saved with the progress, but the rows not added are player addresses and are never saved, so the
 * list and the file of them begin at the resume, and the page says so rather than presenting them as
 * the whole file.
 */
export function ResumeNotice({ gap }: { gap: ResumeGap | null }) {
  const { t } = useLingui()
  if (!gap) return null
  const line = formatCount(gap.fromFileRow)
  const unlisted = formatCount(gap.unlisted)

  return (
    <Notice tone="info" icon={false} title={t`This upload was resumed`} data-testid="resumed">
      <p className="!m-0">
        {t`Rows that were not added are listed from line ${line} of the uploaded file on: the addresses of earlier ones are not kept between sessions.`}
      </p>
      {gap.unlisted > 0 ? <p className="!m-0">{t`Not added before that: ${unlisted}. They are counted, but not in the list or the download.`}</p> : null}
      {gap.countsMissing ? (
        <p className="!m-0">
          {t`The progress saved by the earlier session had no complete counts, so the counts here also start at line ${line}.`}
        </p>
      ) : null}
    </Notice>
  )
}
