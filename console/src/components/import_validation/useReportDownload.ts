import { useState } from 'react'
import { message } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { downloadEmailValidationReport } from '../../services/api/emailValidation'
import { downloadBlob } from '../../lib/download'

/**
 * Downloads the CSV report of a job (the only place, with the results table, that holds the
 * addresses). `busy` is the id of the job being fetched, so its button can show it.
 */
export function useReportDownload(workspaceId: string) {
  const { t } = useLingui()
  const [busy, setBusy] = useState<string | null>(null)

  const download = async (job: { id: string; name: string }) => {
    setBusy(job.id)
    try {
      const file = await downloadEmailValidationReport(workspaceId, job.id)
      downloadBlob(file.blob, file.filename ?? `${job.name}-report.csv`)
    } catch (failure) {
      message.error(failure instanceof Error ? failure.message : t`The report could not be downloaded`)
    } finally {
      setBusy(null)
    }
  }

  return { busy, download }
}
