import { Button, Input, Segmented, Upload } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { File as FileIcon, CircleX } from 'lucide-react'
import { UploadOutlined } from '@ant-design/icons'
import { formatCount } from '../../lib/format'
import { formatFileSize, type FileProblem, type ImportFile } from './importFile'

export type FileSource = 'upload' | 'paste'

interface ImportFileStepProps {
  source: FileSource
  onSourceChange: (source: FileSource) => void
  file: ImportFile | null
  problem: FileProblem | null
  /** The email column is not matched: the file has no column the page can take as addresses. */
  noEmailColumn: boolean
  reading: boolean
  onFile: (file: File) => void
  pasteText: string
  onPasteChange: (text: string) => void
}

/** A message in the File step: a dashed red box that says what is wrong and what to do. */
function FileError({ title, children, testId }: { title: string; children: string; testId: string }) {
  return (
    <div
      role="alert"
      data-testid={testId}
      className="flex w-full flex-col items-center gap-1.5 rounded-md border border-dashed border-[#ffa39e] bg-[#fff1f0] p-4"
    >
      <div className="flex items-center gap-2">
        <CircleX aria-hidden size={16} strokeWidth={2} className="shrink-0 text-[#ff4d4f]" />
        <span className="text-sm font-medium leading-[22px] text-[#1e1e1e]">{title}</span>
      </div>
      <p className="!m-0 text-center text-xs leading-[18px] text-[#4b5563]">{children}</p>
    </div>
  )
}

/** The File step: choose a CSV, or paste addresses, and see what was read from it. */
export function ImportFileStep({
  source,
  onSourceChange,
  file,
  problem,
  noEmailColumn,
  reading,
  onFile,
  pasteText,
  onPasteChange
}: ImportFileStepProps) {
  const { t } = useLingui()

  // No `accept`: the upload component would drop any other file without a word, and the page's own
  // message ("This is not a CSV file") is what says what to do about an Excel sheet.
  const beforeUpload = (chosen: File) => {
    onFile(chosen)
    // The page reads the file itself; the upload component sends nothing.
    return false
  }

  let problemNode = null
  if (problem) {
    const name = problem.name
    switch (problem.kind) {
      case 'empty':
        problemNode = (
          <FileError testId="file-problem-empty" title={t`This file has no rows`}>
            {t`A CSV needs a header row and at least one address. Choose another file.`}
          </FileError>
        )
        break
      case 'excel':
        problemNode = (
          <FileError testId="file-problem-excel" title={t`This is not a CSV file`}>
            {t`${name} is an Excel file. Save it as CSV (comma separated) and upload it again.`}
          </FileError>
        )
        break
      case 'not_csv':
        problemNode = (
          <FileError testId="file-problem-not-csv" title={t`This is not a CSV file`}>
            {t`${name} is not a CSV file. Save the list as CSV (comma separated) and upload it again.`}
          </FileError>
        )
        break
      default: {
        const message = problem.message
        problemNode = (
          <FileError testId="file-problem-unreadable" title={t`This file could not be read`}>
            {message}
          </FileError>
        )
      }
    }
  } else if (file && noEmailColumn) {
    const columns = formatCount(file.headers.length)
    problemNode = (
      <FileError testId="file-problem-no-email" title={t`No column looks like an email address`}>
        {t`None of the ${columns} columns holds addresses. Pick the email column in Match columns, or check that the first row is the header.`}
      </FileError>
    )
  }

  const rowCount = file?.rows.length ?? 0
  const rowsText = t`${plural(rowCount, { one: '# row', other: '# rows' })}`
  const addressesRead = t`${plural(rowCount, { one: '# address read', other: '# addresses read' })}`
  const headerNote = file?.headerRowFound ? t`header row found` : t`no header row`
  const fileInfo = file ? [rowsText, formatFileSize(file.sizeBytes), headerNote].join(' · ') : ''

  return (
    <section className="flex w-full flex-col gap-3" aria-labelledby="import-file-heading">
      <h2 id="import-file-heading" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
        {t`File`}
      </h2>
      <Segmented<FileSource>
        className="self-start"
        aria-label={t`Where the addresses come from`}
        value={source}
        onChange={onSourceChange}
        options={[
          { value: 'upload', label: t`Upload CSV` },
          { value: 'paste', label: t`Paste addresses` }
        ]}
      />

      {source === 'upload' ? (
        file ? (
          <div
            className="flex items-center gap-3 rounded-md border border-solid border-[#e5e7eb] bg-white p-3"
            data-testid="file-chosen"
          >
            <FileIcon aria-hidden size={20} strokeWidth={2} className="shrink-0 text-[#5f6775]" />
            <div className="flex min-w-0 flex-1 flex-col gap-0.5">
              <span className="truncate text-sm font-medium leading-[22px] text-[#1e1e1e]" title={file.name}>
                {file.name}
              </span>
              <span className="text-xs leading-[18px] text-[#5f6775]">{fileInfo}</span>
            </div>
            <Upload showUploadList={false} beforeUpload={beforeUpload}>
              <Button size="small" type="text">
                {t`Replace file`}
              </Button>
            </Upload>
          </div>
        ) : (
          <Upload.Dragger
            multiple={false}
            showUploadList={false}
            beforeUpload={beforeUpload}
            disabled={reading}
            data-testid="file-dropzone"
          >
            <p className="ant-upload-drag-icon">
              <UploadOutlined />
            </p>
            <p className="ant-upload-text">{t`Click or drag a CSV file to this area to upload`}</p>
            <p className="ant-upload-hint">{t`The CSV file should have headers in the first row.`}</p>
          </Upload.Dragger>
        )
      ) : (
        <div className="flex flex-col gap-1.5">
          <Input.TextArea
            rows={8}
            value={pasteText}
            onChange={(event) => onPasteChange(event.target.value)}
            aria-label={t`Addresses`}
            placeholder={t`One address per line`}
            data-testid="paste-addresses"
          />
          {file ? (
            <span className="text-xs leading-[18px] text-[#5f6775]" data-testid="paste-count">
              {addressesRead}
            </span>
          ) : null}
        </div>
      )}

      {problemNode}
    </section>
  )
}
