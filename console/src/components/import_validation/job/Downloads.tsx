import { useState } from 'react'
import { Button, message } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { FileText, Info } from 'lucide-react'
import {
  downloadEmailValidationReport,
  type EmailValidationJob
} from '../../../services/api/emailValidation'
import { downloadBlob } from '../../../lib/download'
import { formatCount } from '../../../lib/format'

interface DownloadsProps {
  workspaceId: string
  job: EmailValidationJob
  total: number
}

/**
 * What can be taken away from a finished or cancelled import: the report, one line per address.
 * Addresses are shown nowhere on the page itself.
 */
export function Downloads({ workspaceId, job, total }: DownloadsProps) {
  const { t } = useLingui()
  const [busy, setBusy] = useState(false)
  const lines = formatCount(total)

  const download = async () => {
    setBusy(true)
    try {
      const file = await downloadEmailValidationReport(workspaceId, job.id)
      downloadBlob(file.blob, file.filename ?? `${job.name}-report.csv`)
    } catch (failure) {
      message.error(failure instanceof Error ? failure.message : t`The report could not be downloaded`)
    } finally {
      setBusy(false)
    }
  }

  return (
    <section aria-labelledby="downloads-title" className="flex flex-col gap-3" data-testid="downloads">
      <h2 id="downloads-title" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
        {t`Downloads`}
      </h2>
      <div className="flex flex-col gap-3 rounded-md border border-solid border-[#e5e7eb] bg-white p-4 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
        <div className="flex min-w-0 items-start gap-3">
          <FileText aria-hidden size={20} strokeWidth={1.5} className="mt-0.5 shrink-0 text-[#5f6775]" />
          <div className="flex min-w-0 flex-col gap-1">
            <span className="text-sm font-medium leading-[22px] text-[#1e1e1e]">{t`Full report (CSV)`}</span>
            <span className="text-xs leading-[18px] text-[#5f6775]">
              {t`One line per address: the address, passed or rejected, the reason in words, when it was checked, the result, a suggested fix for typos and the stage. ${lines} lines.`}
            </span>
          </div>
        </div>
        <Button
          loading={busy}
          onClick={() => void download()}
          className="shrink-0 self-start sm:self-center"
          data-testid="download-report"
        >
          {t`Download full report`}
        </Button>
      </div>
      <p className="!m-0 flex items-start gap-1.5 text-xs leading-[18px] text-[#5f6775]">
        <Info aria-hidden size={14} strokeWidth={2} className="mt-0.5 shrink-0 text-[#6b7280]" />
        <span>
          {t`No addresses are shown on this page. They are in the report. The live feed only runs while an import is running.`}
        </span>
      </p>
    </section>
  )
}
