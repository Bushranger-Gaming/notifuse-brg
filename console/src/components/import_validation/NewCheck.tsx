import { useMemo, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Button, Input, Segmented, Upload, message } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { CircleX, File as FileIcon } from 'lucide-react'
import { UploadOutlined } from '@ant-design/icons'
import { useDebounce } from 'use-debounce'
import type { EmailValidationJobRef } from '../../services/api/emailValidation'
import { checkEmailList } from '../../services/api/emailValidationChecks'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import { Notice } from './Notice'
import { StatusDot } from './ValidatorStatusChip'
import { ProblemDetails } from './ProblemDetails'
import { usePlainProblem } from './validatorProblem'
import { SettingsLink } from './SettingsLink'
import { checkQueryKeys } from './checkHooks'
import {
  fileSizeText,
  isProblem,
  pastedInput,
  readCheckFile,
  type CheckInput,
  type CheckInputProblem
} from './checkInput'
import { useValidatorStatus } from './hooks'
import { validatorState } from './jobDisplay'

type Source = 'paste' | 'upload'

/** A message in the file step: a dashed red box that says what is wrong and what to do. */
function ProblemBox({ title, children, testId }: { title: string; children?: string; testId: string }) {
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
      {children ? <p className="!m-0 text-center text-xs leading-[18px] text-[#4b5563]">{children}</p> : null}
    </div>
  )
}

function useProblemBox() {
  const { t } = useLingui()
  return (problem: CheckInputProblem) => {
    const name = problem.name
    switch (problem.kind) {
      case 'empty':
        return (
          <ProblemBox testId="check-problem-empty" title={t`This file has no addresses`}>
            {t`Put one address on each line, or the addresses in the first column. Choose another file.`}
          </ProblemBox>
        )
      case 'excel':
        return (
          <ProblemBox testId="check-problem-excel" title={t`This is not a CSV file`}>
            {t`${name} is an Excel file. Save it as CSV (comma separated) and upload it again.`}
          </ProblemBox>
        )
      case 'not_csv':
        return (
          <ProblemBox testId="check-problem-not-csv" title={t`This is not a CSV file`}>
            {t`${name} is not a CSV file. Save the list as CSV (comma separated) and upload it again.`}
          </ProblemBox>
        )
      case 'too_big':
        return problem.paste ? (
          <ProblemBox testId="check-problem-too-big" title={t`This list is too big`}>
            {t`The pasted list is over 30 MB. Split the list and check the parts one by one.`}
          </ProblemBox>
        ) : (
          <ProblemBox testId="check-problem-too-big" title={t`This file is too big`}>
            {t`${name} is over 30 MB. Split the list and check the parts one by one.`}
          </ProblemBox>
        )
      default: {
        // The browser's words when it gave some; otherwise the title says it, in the person's language.
        const detail = problem.message
        return (
          <ProblemBox testId="check-problem-unreadable" title={t`This file could not be read`}>
            {detail}
          </ProblemBox>
        )
      }
    }
  }
}

interface NewCheckProps {
  workspaceId: string
  /** Opens the results of a check: the one just started, or an earlier one. */
  onOpen: (jobId: string) => void
}

/**
 * The start of a check: paste addresses or choose a CSV, see how many will be checked (a dry run
 * that stages nothing), then start. Nothing is added to any contact list, and the page says so.
 */
export function NewCheck({ workspaceId, onOpen }: NewCheckProps) {
  const { t } = useLingui()
  const queryClient = useQueryClient()
  const timezone = useWorkspaceTimezone(workspaceId)
  const problemBox = useProblemBox()

  const statusQuery = useValidatorStatus(workspaceId)
  const validator = validatorState(statusQuery.data)
  const plainProblem = usePlainProblem()

  const [source, setSource] = useState<Source>('paste')
  const [pasteText, setPasteText] = useState('')
  const [pastedText] = useDebounce(pasteText, 500)
  const pastedResult = useMemo(
    () => pastedInput(pastedText, t`Pasted addresses`),
    // The label is part of the input only; a language change must not read the list again.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [pastedText]
  )
  // A pasted list over the limit is refused here, as a file is: nothing is sent.
  const pasted = pastedResult && !isProblem(pastedResult) ? pastedResult : null
  const pasteProblem = pastedResult && isProblem(pastedResult) ? pastedResult : null
  const [uploaded, setUploaded] = useState<CheckInput | null>(null)
  const [problem, setProblem] = useState<CheckInputProblem | null>(null)
  const [reading, setReading] = useState(false)
  const [name, setName] = useState('')
  const [startError, setStartError] = useState<string | null>(null)

  const input = source === 'paste' ? pasted : uploaded
  const typing = source === 'paste' && pasteText !== pastedText
  const activeProblem = source === 'upload' ? problem : pasteProblem

  const readFile = async (chosen: File) => {
    setReading(true)
    setProblem(null)
    setStartError(null)
    try {
      const result = await readCheckFile(chosen)
      if (isProblem(result)) {
        setUploaded(null)
        setProblem(result)
      } else {
        setUploaded(result)
      }
    } finally {
      setReading(false)
    }
  }

  // How many addresses are new, repeated or left out, asked before anything is staged. The dry run
  // stages nothing, and only the list itself travels.
  const dryRun = useQuery({
    queryKey: ['check-dry-run', workspaceId, input?.id],
    enabled: Boolean(input) && !activeProblem,
    queryFn: () => checkEmailList({ workspace_id: workspaceId, csv: (input as CheckInput).csv, dry_run: true }),
    staleTime: Infinity,
    gcTime: 0,
    retry: false
  })
  const split = input && !activeProblem ? dryRun.data : undefined
  const dryRunMessage = dryRun.error instanceof Error ? dryRun.error.message : ''

  // Set before anything else when Start is pressed: two clicks in the same tick would otherwise both
  // see an idle button (the loading state arrives one render later) and start two checks.
  const startPressed = useRef(false)
  const start = useMutation({
    mutationFn: () => {
      const label = name.trim() || (input?.source === 'upload' ? input.name : undefined)
      return checkEmailList({ workspace_id: workspaceId, name: label, csv: (input as CheckInput).csv })
    },
    onSuccess: async (result) => {
      await queryClient.invalidateQueries({ queryKey: checkQueryKeys.jobs(workspaceId) })
      if (!result.job_id) {
        startPressed.current = false
        setStartError(t`There was no address to check.`)
        return
      }
      const started = result.job?.name ?? ''
      message.success(t`Check started: ${started}`)
      onOpen(result.job_id)
    },
    onError: (failure) => {
      startPressed.current = false
      setStartError(failure instanceof Error ? failure.message : t`The server did not accept the check.`)
    }
  })

  // Why Start cannot be pressed, said beside it.
  let startDisabled = false
  let startHint = ''
  if (!input || activeProblem) {
    startDisabled = true
    startHint = activeProblem
      ? source === 'paste'
        ? t`Fix the list above to start.`
        : t`Fix the file above to start.`
      : t`Paste addresses or choose a file to start.`
  } else if (typing || dryRun.isLoading || dryRun.isFetching) {
    startDisabled = true
    startHint = t`Reading your list.`
  } else if (dryRun.isError) {
    startDisabled = true
    startHint = t`The list could not be read.`
  } else if (split && split.new_rows + (split.suppressed ?? 0) + (split.already_in_crm ?? 0) === 0) {
    // People the server leaves alone still make a check (a report of who was left alone): only a list with
    // nothing at all for the server to stage cannot start. The two lines say it in part 1's words.
    startDisabled = true
    startHint = t`There is no new address to check.`
  }

  const same: EmailValidationJobRef | undefined = split?.same_file_job
  const sameName = same?.name ?? ''
  const sameWhen = same ? formatInTimezone(same.created_at, timezone, 'ddd D MMM') : ''

  let validatorTitle: string
  let validatorDetail: string | null = null
  // The server's own words about a failure: kept behind a Details control, never on the page.
  let validatorRaw: string | null = null
  if (statusQuery.isError) {
    validatorTitle = t`The validator's status could not be read`
  } else if (validator === 'loading') {
    validatorTitle = t`Checking the validator`
  } else if (validator === 'ok') {
    validatorTitle = t`On and answering`
  } else if (validator === 'off') {
    validatorTitle = t`Switched off`
    validatorDetail = t`Switched off in Email validation settings.`
  } else if (validator === 'not_configured') {
    validatorTitle = t`Not set up`
    validatorDetail = t`No email validation is set up in Email validation settings.`
  } else {
    validatorTitle = t`Not answering`
    validatorRaw = statusQuery.data?.reachable_error || statusQuery.data?.last_test?.error || null
    validatorDetail = validatorRaw ? plainProblem(validatorRaw) : null
  }
  const validatorBlocked = !statusQuery.isError && validator !== 'ok' && validator !== 'loading'

  const beforeUpload = (chosen: File) => {
    void readFile(chosen)
    // The page reads the file itself; the upload component sends nothing.
    return false
  }

  const rowCount = split?.new_rows ?? 0
  const sizeText = input ? fileSizeText(input.sizeBytes) : ''

  return (
    <div className="flex flex-col gap-6" data-testid="new-check">
      <p className="!m-0 max-w-[720px] text-sm leading-[22px] text-[#5f6775]">
        {t`Run a list through the validator without importing it. Nothing is added to any contact list.`}
      </p>

      <div className="flex flex-col gap-8 xl:flex-row xl:items-start">
        <div className="flex min-w-0 flex-1 flex-col gap-6">
          <section className="flex w-full flex-col gap-3" aria-labelledby="check-list-heading">
            <h2 id="check-list-heading" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
              {t`List to check`}
            </h2>
            <Segmented<Source>
              className="self-start"
              aria-label={t`Where the addresses come from`}
              value={source}
              onChange={(next) => {
                setSource(next)
                setStartError(null)
              }}
              options={[
                { value: 'paste', label: t`Paste addresses` },
                { value: 'upload', label: t`Upload CSV` }
              ]}
            />

            {source === 'paste' ? (
              <div className="flex flex-col gap-1.5">
                <Input.TextArea
                  rows={10}
                  value={pasteText}
                  onChange={(event) => setPasteText(event.target.value)}
                  aria-label={t`Addresses`}
                  placeholder={t`One address per line`}
                  data-testid="check-paste"
                />
                <span className="text-xs leading-[18px] text-[#5f6775]">
                  {t`One address per line. A comma, semicolon or tab separated list works too: the first column is read.`}
                </span>
              </div>
            ) : uploaded ? (
              <div
                className="flex items-center gap-3 rounded-md border border-solid border-[#e5e7eb] bg-white p-3"
                data-testid="check-file-chosen"
              >
                <FileIcon aria-hidden size={20} strokeWidth={2} className="shrink-0 text-[#5f6775]" />
                <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="truncate text-sm font-medium leading-[22px] text-[#1e1e1e]" title={uploaded.name}>
                    {uploaded.name}
                  </span>
                  <span className="text-xs leading-[18px] text-[#5f6775]">{sizeText}</span>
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
                data-testid="check-dropzone"
              >
                <p className="ant-upload-drag-icon">
                  <UploadOutlined />
                </p>
                <p className="ant-upload-text">{t`Click or drag a CSV file to this area to upload`}</p>
                <p className="ant-upload-hint">{t`The addresses are read from the first column.`}</p>
              </Upload.Dragger>
            )}

            {activeProblem ? problemBox(activeProblem) : null}
          </section>

          <div className="flex flex-col gap-1.5">
            <label htmlFor="check-name" className="text-sm font-medium leading-[22px] text-[#1e1e1e]">
              {t`Name (optional)`}
            </label>
            <Input
              id="check-name"
              value={name}
              onChange={(event) => setName(event.target.value)}
              placeholder={t`Shown in Earlier checks`}
              maxLength={120}
              data-testid="check-name"
            />
          </div>

          {same ? (
            <Notice
              tone="info"
              title={t`This list was already checked`}
              data-testid="notice-check-same-file"
              actions={
                <Button onClick={() => onOpen(same.id)} data-testid="open-same-check">
                  {t`Open that check`}
                </Button>
              }
            >
              {t`${sameName} has the same content as a check started on ${sameWhen}. You can check it again.`}
            </Notice>
          ) : null}
        </div>

        <aside
          aria-label={t`This check`}
          className="flex w-full shrink-0 flex-col gap-4 rounded-md border border-solid border-[#e5e7eb] bg-white p-4 xl:w-[360px]"
          data-testid="check-panel"
        >
          <h2 className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">{t`This check`}</h2>

          <div className="flex flex-col gap-1.5" data-testid="check-validator">
            <span className="text-xs font-semibold leading-[18px] text-[#5f6775]">{t`Validator`}</span>
            <div className="flex items-center gap-2">
              <StatusDot state={statusQuery.isError ? 'error' : validator} />
              <span className="text-sm font-medium leading-[22px] text-[#1e1e1e]">{validatorTitle}</span>
            </div>
            {validatorDetail ? <span className="text-xs leading-[18px] text-[#5f6775]">{validatorDetail}</span> : null}
            <ProblemDetails raw={validatorRaw} testId="check-validator-details" />
            <SettingsLink workspaceId={workspaceId}>{t`Email validation settings`}</SettingsLink>
          </div>

          {validatorBlocked ? (
            <Notice tone="warn" title={t`The validator is not available now`} data-testid="notice-check-validator">
              {t`The free rules still decide what they can. A mailbox check waits, and starts by itself when the validator answers.`}
            </Notice>
          ) : null}

          <div className="h-px w-full bg-[#f0f0f0]" />

          <div className="flex flex-col gap-1.5" role="status" aria-live="polite" data-testid="check-split">
            <span className="text-xs font-semibold leading-[18px] text-[#5f6775]">{t`This list`}</span>
            {!input || activeProblem ? (
              <span className="text-sm leading-[22px] text-[#5f6775]">{t`Nothing read yet.`}</span>
            ) : typing || dryRun.isLoading || dryRun.isFetching ? (
              <span className="text-sm leading-[22px] text-[#5f6775]" aria-busy="true">
                {t`Reading your list…`}
              </span>
            ) : dryRun.isError ? (
              <span className="text-sm leading-[22px] text-[#cf1322]" data-testid="check-dry-run-error">
                {t`The list could not be read: ${dryRunMessage}`}
              </span>
            ) : split ? (
              <>
                <span className="text-sm leading-[22px] text-[#1e1e1e]" data-testid="check-new-count">
                  {t`${plural(rowCount, {
                    one: '# address will be checked',
                    other: '# addresses will be checked'
                  })}`}
                </span>
                {split.duplicates_in_file > 0 ? (
                  <span className="text-xs leading-[18px] text-[#4b5563]">
                    {t`${plural(split.duplicates_in_file, {
                      one: '# address is repeated in your list and is checked once.',
                      other: '# addresses are repeated in your list and are checked once.'
                    })}`}
                  </span>
                ) : null}
                {(split.suppressed ?? 0) > 0 ? (
                  <span className="text-xs leading-[18px] text-[#4b5563]" data-testid="check-suppressed">
                    {t`${plural(split.suppressed ?? 0, {
                      one: '# person is suppressed and is refused before any check.',
                      other: '# people are suppressed and are refused before any check.'
                    })}`}
                  </span>
                ) : null}
                {(split.already_in_crm ?? 0) > 0 ? (
                  <span className="text-xs leading-[18px] text-[#4b5563]" data-testid="check-already-in-crm">
                    {t`${plural(split.already_in_crm ?? 0, {
                      one: '# person is already in the CRM and is skipped.',
                      other: '# people are already in the CRM and are skipped.'
                    })}`}
                  </span>
                ) : null}
                {split.already_in_job > 0 ? (
                  <span className="text-xs leading-[18px] text-[#4b5563]" data-testid="check-already-in-job">
                    {t`${plural(split.already_in_job, {
                      one: '# address is already being checked and is left out.',
                      other: '# addresses are already being checked and are left out.'
                    })}`}
                  </span>
                ) : null}
                {split.unusable > 0 ? (
                  <span className="text-xs leading-[18px] text-[#5f6775]">
                    {t`${plural(split.unusable, {
                      one: '# line has no address and is left out.',
                      other: '# lines have no address and are left out.'
                    })}`}
                  </span>
                ) : null}
              </>
            ) : null}
          </div>

          <div className="h-px w-full bg-[#f0f0f0]" />

          <Notice tone="info" title={t`Nothing is added to any contact list`} data-testid="notice-nothing-added">
            {t`A check only reads the addresses and reports what it found. To add people, use Import contacts.`}
          </Notice>

          {startError ? (
            <Notice tone="error" title={t`The check could not be started`}>
              {startError}
            </Notice>
          ) : null}

          <Button
            type="primary"
            block
            loading={start.isPending}
            disabled={startDisabled}
            onClick={() => {
              if (startPressed.current) return
              startPressed.current = true
              setStartError(null)
              start.mutate()
            }}
            className="disabled:!bg-[#7763f1] disabled:!text-white disabled:opacity-50"
            data-testid="start-check"
          >
            {split && !startDisabled && rowCount > 0
              ? t`${plural(rowCount, { one: 'Check # address', other: 'Check # addresses' })}`
              : t`Start check`}
          </Button>
          <p className="!m-0 text-xs leading-[18px] text-[#5f6775]" data-testid="start-check-hint">
            {startDisabled ? startHint : t`You can leave this page. The check keeps running and shows under Earlier checks.`}
          </p>
        </aside>
      </div>
    </div>
  )
}
