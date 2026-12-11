import { Alert } from 'antd'
import { useLingui } from '@lingui/react/macro'
import type { ResumeGap } from './importResume'

// Said on the result screen of an import that was resumed from progress saved by an earlier page
// session. The counts are saved with the progress, but the rejected rows are player addresses and
// are never saved, so the failed-emails file and the error list begin at the resume, and the
// screen says so rather than presenting them as the whole file.
export function ImportResumeNotice({ gap }: { gap: ResumeGap | null }) {
  const { t } = useLingui()
  if (!gap) return null

  return (
    <Alert
      type="info"
      showIcon
      title={t`This upload was resumed`}
      description={
        <>
          <div>
            {t`The failed-emails file and the error list cover only the rows processed from row ${gap.fromFileRow.toLocaleString()} of the uploaded file on: the addresses of earlier rows are not kept between sessions.`}
          </div>
          {gap.unlistedRejected > 0 && (
            <div>
              {t`Rows rejected before that: ${gap.unlistedRejected.toLocaleString()}. They are counted above but are not in the file.`}
            </div>
          )}
          {gap.countsMissing && (
            <div>
              {t`The progress saved by the earlier session had no complete counts, so the counts above also cover only the rows from row ${gap.fromFileRow.toLocaleString()} on.`}
            </div>
          )}
        </>
      }
      style={{ marginBottom: 24 }}
    />
  )
}
