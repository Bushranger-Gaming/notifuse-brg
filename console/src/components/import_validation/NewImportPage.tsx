import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { App, Modal, Select, message } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { ArrowLeft } from 'lucide-react'
import { useDebounce } from 'use-debounce'
import { useAuth, useWorkspacePermissions } from '../../contexts/AuthContext'
import { formatCount } from '../../lib/format'
import { contactsApi } from '../../services/api/contacts'
import { testEmailValidationConnection } from '../../services/api/emailValidation'
import type { EmailValidationJobRef, ExistingContactsMode } from '../../services/api/emailValidation'
import { useWorkspaceTimezone } from '../../hooks/useWorkspaceTimezone'
import { mapRowToContact } from '../contacts/csvRows'
import { useContactFields } from '../contacts/useContactFields'
import { isArchiveFile } from './archiveFile'
import { BeforeYouStart } from './BeforeYouStart'
import { DuplicateNotices } from './DuplicateNotices'
import { ImportFileStep, type FileSource } from './ImportFileStep'
import { ExistingContactsChoice, type AskedPeople } from './ExistingContactsChoice'
import { FixedValues } from './FixedValues'
import { FlowsPreview } from './FlowsPreview'
import { LeftOutNotice } from './LeftOutNotice'
import { MatchColumns } from './MatchColumns'
import { NewListButton } from './NewListButton'
import { ModeCards, type ImportMode } from './ModeCards'
import { importQueryKeys, useImportJobs, useImportLists, useValidatorStatus } from './hooks'
import { flowsForImport, startsLiveFlows, type ImportFlows } from './flows'
import { flowValuesMissing } from './fixedValues'
import { leaveOut } from './leaveOut'
import { rememberMatches, rememberedMatches } from './rememberedMatches'
import { UncheckedImport } from './unchecked/UncheckedImport'
import { uncheckedFile } from './unchecked/uncheckedFile'
import { useUncheckedImport } from './unchecked/useUncheckedImport'
import { useWorkspaceFlows } from './useWorkspaceFlows'
import {
  addressesOf,
  autoMapColumns,
  parseCsvFile,
  parsePastedAddresses,
  type FileProblem,
  type ImportFile
} from './importFile'
import { rowsAhead, validatorState } from './jobDisplay'
import { usePlainProblem } from './validatorProblem'

/** The page of an earlier import. */
function useJobTarget(workspaceId: string) {
  const navigate = useNavigate()
  return (job: EmailValidationJobRef) =>
    navigate({ to: '/console/workspace/$workspaceId/contacts/import/jobs/$jobId', params: { workspaceId, jobId: job.id } })
}

/**
 * The start page of an import: the file, the list, the column matches and how the addresses are
 * checked, with the validator's state and Start beside them. A cold import is staged in a job that
 * the server checks in the background; a warm one runs in this page itself, which then shows how far it is.
 */
export function NewImportPage() {
  const { t } = useLingui()
  const { workspaceId } = useParams({ from: '/console/workspace/$workspaceId' })
  // The Import button of a list comes here with the list chosen: read once, once the lists are known.
  const { list: listFromLink } = useSearch({ from: '/console/workspace/$workspaceId/contacts/import/new' })
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  // The hook, not the static Modal: the confirmation then wears the console's theme.
  const { modal: appModal } = App.useApp()
  const confirm = typeof appModal.confirm === 'function' ? appModal.confirm : Modal.confirm
  const { workspaces, user } = useAuth()
  const workspace = workspaces.find((candidate) => candidate.id === workspaceId)
  const timezone = useWorkspaceTimezone(workspaceId)
  const fields = useContactFields(workspace)
  const unchecked = useUncheckedImport(workspaceId, timezone, confirm)
  const openJob = useJobTarget(workspaceId)

  const { data: lists } = useImportLists(workspaceId)
  const { permissions } = useWorkspacePermissions(workspaceId)
  const statusQuery = useValidatorStatus(workspaceId)
  const { data: jobs } = useImportJobs(workspaceId)
  const flowsQuery = useWorkspaceFlows(workspaceId)
  const validator = validatorState(statusQuery.data)

  const [source, setSource] = useState<FileSource>('upload')
  const [uploaded, setUploaded] = useState<ImportFile | null>(null)
  const [problem, setProblem] = useState<FileProblem | null>(null)
  const [reading, setReading] = useState(false)
  const [pasteText, setPasteText] = useState('')
  const [pastedText] = useDebounce(pasteText, 500)
  const pasted = useMemo(
    () => parsePastedAddresses(pastedText, t`Pasted addresses`),
    // The label is part of the file only; a language change must not read the list again.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [pastedText]
  )
  const file = source === 'paste' ? pasted : uploaded

  const [listIds, setListIds] = useState<string[]>([])
  const linkRead = useRef(false)
  useEffect(() => {
    if (linkRead.current || !listFromLink || !lists) return
    linkRead.current = true
    // An id that is not a list of this workspace is ignored.
    if (lists.some((list) => list.id === listFromLink)) setListIds([listFromLink])
  }, [lists, listFromLink])
  const [mappings, setMappings] = useState<Record<string, string>>({})
  // The file the columns were last matched for.
  const [matchedFile, setMatchedFile] = useState<ImportFile['id'] | undefined>(undefined)
  // The matching is the one a file with these headers ended with last time, not the page's own.
  const [asBefore, setAsBefore] = useState(false)
  // The values the flows need are set for everybody of a cold import, unless the person says no.
  const [fixedOn, setFixedOn] = useState(true)
  const [mode, setMode] = useState<ImportMode>('cold')
  const [importAll, setImportAll] = useState(false)
  // People already in the CRM: left alone unless asked.
  const [existing, setExisting] = useState<ExistingContactsMode>('skip')
  // When most of the file is already in the CRM the choice is a question. The dry run's numbers that raised it are kept: the
  // answer changes what the dry run counts, and the question must not change or come back because of that.
  const [asked, setAsked] = useState<AskedPeople | null>(null)
  const [answered, setAnswered] = useState(false)
  const [askedFor, setAskedFor] = useState<string | null>(null)
  const [blindConfirmed, setBlindConfirmed] = useState(false)
  const [starting, setStarting] = useState(false)
  const [startError, setStartError] = useState<string | null>(null)
  const [testing, setTesting] = useState(false)
  // Set before anything else when Start is pressed and cleared when the press is over (the confirmation
  // included), so two clicks in the same tick can never send two imports.
  const busy = useRef(false)
  const [checkingFlows, setCheckingFlows] = useState(false)
  // Alive while the page is: the confirmation and what is done after an answer come back are tied to it.
  const alive = useRef(true)
  const confirmation = useRef<{ destroy: () => void } | null>(null)
  useEffect(() => {
    alive.current = true
    return () => {
      // The browser's Back button, or any other way out, closes the question: it must not stay
      // open over another page with an OK that still starts this import.
      alive.current = false
      confirmation.current?.destroy()
      confirmation.current = null
    }
  }, [])

  // The people the file is left with: who must not be mailed is left out before anything goes to the server.
  // It goes by person: rows with the same address, in the column matched to Email too, are one person.
  const left = useMemo(() => (file ? leaveOut(file.headers, file.rows, mappings.email ? [mappings.email] : []) : null), [file, mappings.email])
  const people = useMemo(
    () => (file && left ? (left.rows === file.rows ? file : { ...file, rows: left.rows }) : null),
    [file, left]
  )
  const everybodyLeftOut = Boolean(left && left.total > 0 && left.rows.length === 0)

  // A file read, or a list pasted, is matched to the contact fields on its own to begin with, or as the
  // last file with the same headers ended up.
  const fileId = file?.id
  const matchedBefore = (read: ImportFile, automatic: Record<string, string>) =>
    read.source === 'upload' && read.headerRowFound
      ? rememberedMatches(workspaceId, read.headers, new Set(fields.map((field) => field.key)), automatic)
      : null
  if (fileId !== matchedFile) {
    // Adjusted while rendering, so the file is never drawn without its columns: matched afterwards, it would be there for an
    // instant with nothing matched, and a good file would be said to need fixing.
    const automatic = file ? autoMapColumns(file, fields) : {}
    const before = file ? matchedBefore(file, automatic) : null
    setMatchedFile(fileId)
    setMappings(before ?? automatic)
    setAsBefore(Boolean(before))
    setFixedOn(true)
    setImportAll(false)
    setStartError(null)
    // Matched again for a new file, not for a change of the labels the fields carry.
  }

  const readFile = async (chosen: File) => {
    setReading(true)
    setProblem(null)
    try {
      const result = await parseCsvFile(chosen)
      if ('headers' in result) {
        setUploaded(result)
      } else {
        setUploaded(null)
        setProblem(result)
      }
    } finally {
      setReading(false)
    }
  }

  // "Start without seeing the flows" is for the moment the flows could not be read. Once they have
  // been read, it is spent: a later failure asks again.
  useEffect(() => {
    setBlindConfirmed(false)
  }, [flowsQuery.dataUpdatedAt])

  const changeMappings = (next: Record<string, string>) => {
    setMappings(next)
    setAsBefore(false)
  }
  const matchAgain = () => {
    if (file) changeMappings(autoMapColumns(file, fields))
  }

  const emailColumn = mappings.email
  const noEmailColumn = Boolean(file) && !emailColumn && !problem

  // The split "N new / M already in a job / same file", asked before anything is staged. Only the
  // addresses travel: the dry run stages nothing and does not need the other columns.
  const askable = mode === 'cold' && Boolean(people?.rows.length) && Boolean(emailColumn) && !problem
  const askDryRun = (all: boolean) =>
    contactsApi.stageVerifiedImport({
      workspace_id: workspaceId,
      contacts: addressesOf(people as ImportFile, emailColumn).map((email) => ({ email })),
      dry_run: true,
      existing_contacts: existing,
      ...(all ? { import_all_anyway: true } : {})
    })
  // The answer belongs to this file and this email column; other lists and fixed values leave it be.
  const askKey = file && emailColumn ? `${file.id}:${emailColumn}` : null
  if (askKey !== askedFor) {
    // Adjusted while rendering, so no dry run is sent for the new file with the old answer. Every file starts from Skip and
    // unanswered, also the first one: a click on "Update them" before any file was there must not decide what its dry run
    // counts, or the question would never be asked.
    setAskedFor(askKey)
    setExisting('skip')
    setAsked(null)
    setAnswered(false)
  }
  const dryRun = useQuery({
    queryKey: ['import-dry-run', workspaceId, file?.id, emailColumn, existing],
    enabled: askable,
    queryFn: () => askDryRun(false),
    staleTime: Infinity,
    gcTime: 0,
    retry: false
  })
  // "Import all anyway" is asked of the server again, with the flag: the people an earlier import holds may be in the CRM
  // or on the suppression list by now, and only the server knows how many. Asked once the choice is made, and kept: putting the
  // choice back and making it again does not ask again, as long as the file and the choice of existing people are the same.
  const dryRunAll = useQuery({
    queryKey: ['import-dry-run', workspaceId, file?.id, emailColumn, existing, 'all'],
    enabled: askable && importAll,
    queryFn: () => askDryRun(true),
    staleTime: Infinity,
    gcTime: 0,
    retry: false
  })
  const split = mode === 'cold' ? dryRun.data : undefined
  // What the page and Start say will be imported: the answer for the choice made.
  const counted = mode === 'cold' ? (importAll ? dryRunAll.data : dryRun.data) : undefined
  const toStage = counted ? counted.new_rows : null

  const dryRunMessage = dryRun.error instanceof Error ? dryRun.error.message : ''
  const dryRunAllMessage = dryRunAll.error instanceof Error ? dryRunAll.error.message : ''
  // A warm import, and a cold one that updates people already in the CRM, write to existing
  // contacts too: flows triggered by a contact being updated may start for them. So does a cold
  // import on a server that does not count the people already in the CRM (the answer has no
  // already_in_crm): such a server does not skip them either, whatever was chosen.
  const serverSkipsExisting = split !== undefined && split.already_in_crm !== undefined
  const updatesExisting = mode === 'warm' || existing === 'update' || !serverSkipsExisting
  const flows = flowsQuery.data ? flowsForImport(flowsQuery.data, listIds, { updatesExisting }) : null
  const flowsFailed = flowsQuery.isError
  const several = listIds.length > 1
  const noList = listIds.length === 0
  const listNames = new Map((lists ?? []).map((list) => [list.id, list.name]))
  // People of the file who are already in the CRM are skipped: with a list chosen they would not get into it, and
  // the page says so where the choice is made. The numbers are the dry run's own.
  const inCrm = split?.already_in_crm ?? 0
  const usable = split ? Math.max(inCrm, split.total_rows - split.unusable - split.duplicates_in_file) : 0
  if (askKey === askedFor && !asked && mode === 'cold' && existing === 'skip' && file && !problem && split && inCrm > 0 && inCrm * 2 >= usable) {
    // Only a server that counts them (already_in_crm is there) can raise it, and only from its answer for Skip.
    setAsked({ count: inCrm, total: usable, left: split.new_rows })
  }
  // What skipping leaves to import is said for the choice of "Import all anyway" in force. With it on, that is its own answer, asked
  // with Skip; until that is there (or when Update was chosen, which it was not asked with) no number is said.
  const leftAfterSkip = !asked ? null : !importAll ? asked.left : existing === 'skip' && dryRunAll.data ? dryRunAll.data.new_rows : null
  const skippedPeople =
    mode === 'cold' && existing === 'skip' && !noList && file && !problem && split && inCrm > 0
      ? {
          count: inCrm,
          total: usable,
          listName: listNames.get(listIds[0]) ?? ''
        }
      : null

  // The server's words about a failed test, said in plain words; what it said stays with the server.
  const plainProblem = usePlainProblem()

  const testConnection = async () => {
    setTesting(true)
    try {
      const integration = (workspace?.integrations ?? []).find(
        (candidate) => candidate.type === 'email_validation'
      )
      const result = await testEmailValidationConnection({
        workspace_id: workspaceId,
        integration_id: integration?.id
      })
      if (result.reachable) {
        message.success(t`The validator answered.`)
      } else {
        message.error(plainProblem(result.error, true))
      }
      await queryClient.invalidateQueries({ queryKey: importQueryKeys.status(workspaceId) })
    } catch (failure) {
      message.error(failure instanceof Error ? failure.message : t`The test could not be run.`)
    } finally {
      setTesting(false)
    }
  }

  // The values the flows need, for the people of a cold import: only those no column of the file fills.
  const flowValues = mode === 'cold' && file && !problem ? flowValuesMissing(fields, mappings) : []
  const fixedValues =
    fixedOn && flowValues.length > 0 ? Object.fromEntries(flowValues.map((value) => [value.key, value.value])) : null

  const performStart = async () => {
    if (!file || !people || !emailColumn) return
    setStartError(null)
    // The matching the person ended with is kept for the next file with the same headers (names only).
    if (file.source === 'upload' && file.headerRowFound) {
      rememberMatches(workspaceId, file.headers, mappings, autoMapColumns(file, fields))
    }
    if (mode === 'warm') {
      // It runs in this page: the people that are left, and nobody else, are what it ever sees.
      setStarting(true)
      try {
        await unchecked.begin(uncheckedFile(file, people.rows, mappings, listIds))
      } finally {
        setStarting(false)
      }
      return
    }
    setStarting(true)
    try {
      const contacts = people.rows
        .map((row) => Object.assign(mapRowToContact(row, file.headers, mappings), fixedValues))
        .filter((contact) => Boolean(contact.email))
      const result = await contactsApi.stageVerifiedImport({
        workspace_id: workspaceId,
        contacts,
        subscribe_to_lists: listIds.length > 0 ? listIds : undefined,
        name: file.source === 'upload' ? file.name : undefined,
        import_all_anyway: importAll,
        existing_contacts: existing
      })
      await queryClient.invalidateQueries({ queryKey: importQueryKeys.jobs(workspaceId) })
      const name = result.job?.name ?? file.name
      message.success(t`Import started: ${name}`)
      // The import has started either way; the page takes the person to its own page (or, when every address
      // was already in a job and nothing was staged, to the history) only if they are still on it.
      const jobId = result.job?.id || result.job_id
      if (alive.current) {
        await (jobId
          ? navigate({ to: '/console/workspace/$workspaceId/contacts/import/jobs/$jobId', params: { workspaceId, jobId } })
          : navigate({ to: '/console/workspace/$workspaceId/contacts/import', params: { workspaceId } }))
      }
    } catch (failure) {
      setStartError(failure instanceof Error ? failure.message : t`The server did not accept the import.`)
    } finally {
      setStarting(false)
    }
  }

  // The flows as they are now: the answer on the page can be an hour old, and somebody may have
  // switched a flow on since. Null when they could not be read.
  const readFlowsAgain = async (): Promise<ImportFlows | null> => {
    const answer = await flowsQuery.refetch()
    if (answer.isError || !answer.data) return null
    return flowsForImport(answer.data, listIds, { updatesExisting })
  }

  // The last word before an import that needs one: a warm import adds people without a check on their mailboxes, a
  // list from the archive should be checked first, an import into no list starts no flow that starts from a list, and
  // the live flows it starts are named again, from a fresh read of the automations (none when they could not be read).
  // One confirmation for all of it, never two in a row.
  const confirmThenStart = (fresh: ImportFlows | null) => {
    const starts = (fresh?.starts ?? []).map((flow) => flow.name).join(', ')
    const names = (fresh?.mayStart ?? []).map((flow) => flow.name).join(', ')
    const archive = mode === 'warm' && file !== null && isArchiveFile(file)
    let pressed = false
    const begin = async () => {
      if (pressed || !alive.current) return
      pressed = true
      try {
        await performStart()
        // A start made without seeing the flows used up the tick.
        if (!fresh && alive.current) setBlindConfirmed(false)
      } finally {
        busy.current = false
      }
    }
    confirmation.current = confirm({
      title: t`Start this import?`,
      width: 520,
      // A list from the archive: the way on is to go back and check it; adding it unchecked is the other button,
      // pressed on purpose (the Escape key and a click outside the box do not press it).
      ...(archive ? { keyboard: false, maskClosable: false } : {}),
      content: (
        <div className="flex flex-col gap-2">
          {archive ? (
            <p className="!m-0 text-sm font-medium" data-testid="confirm-archive">
              {t`This list comes from the archive. Check the addresses first: choose Cold (verified).`}
            </p>
          ) : null}
          {mode === 'warm' ? (
            <p className="!m-0 text-sm font-medium" data-testid="confirm-unchecked">
              {t`These people are added without checking their mailboxes.`}
            </p>
          ) : null}
          {noList ? (
            <p className="!m-0 text-sm" data-testid="confirm-no-list">
              {t`No list is chosen. Flows that start from a list won't email these people.`}
            </p>
          ) : null}
          {fresh && fresh.starts.length > 0 ? (
            <p className="!m-0 text-sm font-medium" data-testid="confirm-live">
              {t`These live flows start for the people this import adds: ${starts}. People will get emails because of it.`}
            </p>
          ) : null}
          {fresh && fresh.mayStart.length > 0 ? (
            <p className="!m-0 text-sm" data-testid="confirm-may">
              {t`May also start: ${names}. Whether they start depends on who is already in the CRM and on segments, so this can't be predicted exactly.`}
            </p>
          ) : null}
        </div>
      ),
      okText: archive ? t`Choose Cold (verified)` : t`Start import`,
      cancelText: archive ? t`Add without checking` : t`Cancel`,
      onOk: archive
        ? () => {
            setMode('cold')
            busy.current = false
          }
        : begin,
      onCancel: archive
        ? begin
        : () => {
            busy.current = false
          }
    })
  }

  const start = async () => {
    if (busy.current) return
    busy.current = true
    let handedOver = false
    setCheckingFlows(true)
    try {
      const fresh = await readFlowsAgain()
      // The page was left while the flows were read: nothing is asked and nothing starts.
      if (!alive.current) return
      if (!fresh && !blindConfirmed) {
        // The flows cannot be read now: the page says so above and asks for the tick box.
        return
      }
      if (mode === 'warm' || noList || (fresh && startsLiveFlows(fresh))) {
        handedOver = true
        confirmThenStart(fresh)
        return
      }
      await performStart()
      // A start made without seeing the flows used up the tick.
      if (!fresh && alive.current) setBlindConfirmed(false)
    } finally {
      setCheckingFlows(false)
      if (!handedOver) busy.current = false
    }
  }

  // Nobody is left to import: the real reasons, each with its number, and what can be chosen about them.
  let nothingLeftHint = ''
  if (counted && counted.new_rows === 0) {
    const inJob = importAll ? 0 : (split?.already_in_job ?? 0)
    const inCrm = counted.already_in_crm ?? 0
    const refused = counted.suppressed ?? 0
    const unusable = counted.unusable
    const parts = [t`Nobody is left to import.`]
    if (inJob > 0) {
      parts.push(t`${plural(inJob, { one: '# address is already in an import.', other: '# addresses are already in an import.' })}`)
    }
    if (inCrm > 0) {
      parts.push(t`${plural(inCrm, { one: '# person is already in the CRM.', other: '# people are already in the CRM.' })}`)
    }
    if (refused > 0) {
      parts.push(t`${plural(refused, { one: '# person is suppressed.', other: '# people are suppressed.' })}`)
    }
    if (unusable > 0) {
      parts.push(t`${plural(unusable, { one: '# row has no usable address.', other: '# rows have no usable address.' })}`)
    }
    if (inJob > 0) parts.push(t`Choose Import all anyway to send them through again.`)
    if (inCrm > 0 && existing === 'skip') parts.push(t`Choose Update them to import the people already in the CRM.`)
    nothingLeftHint = parts.join(' ')
  }

  // Why Start cannot be pressed, when the page does not already say so beside it.
  let startDisabled = false
  let startHint = ''
  if (!file) {
    startDisabled = true
    startHint = t`Choose a file or paste addresses to start.`
  } else if (problem || noEmailColumn) {
    startDisabled = true
    startHint = t`Fix the file above to start.`
  } else if (everybodyLeftOut) {
    startDisabled = true
    startHint = t`Everybody in this file is left out, so nobody is left to import.`
  } else if (mode === 'cold') {
    if (statusQuery.isError) {
      startDisabled = true
      startHint = t`The validator's status could not be read.`
    } else if (validator !== 'ok') {
      startDisabled = true
      startHint = validator === 'loading' ? t`Checking the validator.` : ''
    } else if (dryRun.isLoading || dryRun.isFetching) {
      startDisabled = true
      startHint = t`Checking the file against earlier imports.`
    } else if (dryRun.isError) {
      startDisabled = true
      startHint = t`The file could not be checked against earlier imports.`
    } else if (asked && !answered) {
      startDisabled = true
      const count = formatCount(asked.count)
      startHint =
        asked.count === 1
          ? t`Say above whether the person already in the CRM is updated or skipped.`
          : t`Say above whether the ${count} people already in the CRM are updated or skipped.`
    } else if (importAll && (dryRunAll.isLoading || dryRunAll.isFetching)) {
      startDisabled = true
      startHint = t`Counting everyone for Import all anyway.`
    } else if (importAll && dryRunAll.isError) {
      startDisabled = true
      startHint = t`Import all anyway could not be counted.`
    } else if (toStage === 0 && counted) {
      startDisabled = true
      startHint = nothingLeftHint
    }
  }
  if (!startDisabled) {
    if (flowsQuery.isLoading) {
      startDisabled = true
      startHint = t`Looking up the flows that start from these lists.`
    } else if (flowsFailed && !blindConfirmed) {
      startDisabled = true
      startHint = t`Confirm above that you want to start without seeing the flows.`
    }
  }
  const startLabel =
    mode === 'cold' && split && split.already_in_job > 0 && toStage !== null && toStage > 0
      ? t`${plural(toStage, {
          one: 'Start import (# address)',
          other: 'Start import (# addresses)'
        })}`
      : t`Start import`

  if (unchecked.run) {
    return (
      <UncheckedImport
        workspaceId={workspaceId}
        timezone={timezone}
        run={unchecked.run}
        listNames={unchecked.run.file.listIds.flatMap((id) => listNames.get(id) ?? [])}
        startedBy={user?.email}
        onPause={unchecked.pause}
        onResume={unchecked.resume}
        onCancel={unchecked.cancel}
        onClose={unchecked.close}
      />
    )
  }

  return (
    <div className="flex flex-col gap-6" data-testid="new-import-page">
      <div className="flex flex-col gap-2">
        <Link
          to="/console/workspace/$workspaceId/contacts/import"
          params={{ workspaceId }}
          className="inline-flex items-center gap-1.5 self-start text-sm leading-[22px] !font-normal !text-[#7763f1]"
          data-testid="back-to-imports"
        >
          <ArrowLeft aria-hidden size={14} strokeWidth={2} />
          {t`Imports`}
        </Link>
        <h1 className="!m-0 !text-2xl !leading-8 font-medium text-[#1e1e1e]">{t`New import`}</h1>
        <p className="!m-0 max-w-[720px] text-sm leading-[22px] text-[#5f6775]">
          {t`Upload a CSV or paste addresses, choose the list, match the columns and decide how the addresses are checked.`}
        </p>
      </div>

      <div className="flex flex-col gap-8 xl:flex-row xl:items-start">
        <div className="flex min-w-0 flex-1 flex-col gap-7">
          <ImportFileStep
            source={source}
            onSourceChange={setSource}
            file={file}
            problem={problem}
            noEmailColumn={noEmailColumn}
            reading={reading}
            onFile={(chosen) => void readFile(chosen)}
            pasteText={pasteText}
            onPasteChange={setPasteText}
          />

          {file && !problem && left ? <LeftOutNotice result={left} /> : null}

          {split && file && !problem && (split.same_file_job || split.already_in_job > 0) ? (
            <DuplicateNotices
              split={split}
              jobs={jobs}
              listNames={listNames}
              timezone={timezone}
              importAll={importAll}
              onImportAll={setImportAll}
              onOpenJob={openJob}
            />
          ) : null}

          {dryRun.isError && mode === 'cold' ? (
            <p className="!m-0 text-xs leading-[18px] text-[#cf1322]" role="alert" data-testid="dry-run-error">
              {t`The file could not be checked against earlier imports: ${dryRunMessage}`}
            </p>
          ) : null}

          {dryRunAll.isError && importAll && mode === 'cold' ? (
            <p className="!m-0 text-xs leading-[18px] text-[#cf1322]" role="alert" data-testid="dry-run-all-error">
              {t`Import all anyway could not be counted: ${dryRunAllMessage}`}
            </p>
          ) : null}

          <section className="flex flex-col gap-3" aria-labelledby="import-list-heading">
            <div className="flex flex-col gap-1">
              <h2 id="import-list-heading" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
                {t`Add to list`}
              </h2>
              <p className="!m-0 text-xs leading-[18px] text-[#5f6775]">
                {noList
                  ? t`Contacts that pass are added to the CRM only, to no list. Rejected addresses are not added anywhere.`
                  : several
                    ? t`Contacts that pass are added to these lists. Rejected addresses are not added anywhere.`
                    : t`Contacts that pass are added to this list. Rejected addresses are not added anywhere.`}
              </p>
            </div>
            <Select
              mode="multiple"
              allowClear
              className="w-full"
              aria-label={t`Add to list`}
              placeholder={t`Choose a list`}
              value={listIds}
              onChange={setListIds}
              optionFilterProp="label"
              options={(lists ?? []).map((list) => ({ value: list.id, label: list.name }))}
              maxTagCount="responsive"
              data-testid="list-select"
            />
            {lists && permissions?.lists?.write ? (
              <NewListButton
                workspaceId={workspaceId}
                lists={lists}
                onCreated={(id) => setListIds((chosen) => [...chosen, id])}
              />
            ) : null}
          </section>

          <FlowsPreview
            mode={mode}
            listNames={listNames}
            loading={flowsQuery.isLoading}
            failed={flowsFailed}
            onRetry={() => void flowsQuery.refetch()}
            flows={flows}
            confirmedBlind={blindConfirmed}
            onConfirmedBlindChange={setBlindConfirmed}
          />

          {mode === 'cold' ? (
            <ExistingContactsChoice
              value={asked && !answered ? null : existing}
              onChange={(chosen) => {
                setExisting(chosen)
                setAnswered(true)
              }}
              several={several}
              noList={noList}
              skipped={skippedPeople}
              asked={asked && { ...asked, left: leftAfterSkip }}
            />
          ) : null}

          {file && !problem ? (
            <section className="flex flex-col gap-3" aria-labelledby="import-match-heading">
              <div className="flex flex-col gap-1">
                <h2 id="import-match-heading" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
                  {t`Match columns`}
                </h2>
                <p className="!m-0 text-xs leading-[18px] text-[#5f6775]">
                  {t`Match your CSV columns to contact fields. Email is required.`}
                </p>
              </div>
              <MatchColumns
                key={file.id}
                file={people ?? file}
                fields={fields}
                mappings={mappings}
                onChange={changeMappings}
                asBefore={asBefore}
                onMatchAgain={matchAgain}
              />
            </section>
          ) : null}

          {flowValues.length > 0 ? (
            <FixedValues values={flowValues} on={fixedOn} onChange={setFixedOn} updatesExisting={existing === 'update'} />
          ) : null}

          <section className="flex flex-col gap-3" aria-labelledby="import-mode-heading">
            <h2 id="import-mode-heading" className="!m-0 text-base font-medium leading-6 text-[#1e1e1e]">
              {t`How to check the addresses`}
            </h2>
            <ModeCards mode={mode} onChange={setMode} several={several} noList={noList} />
          </section>
        </div>

        <BeforeYouStart
          workspaceId={workspaceId}
          mode={mode}
          status={statusQuery.data}
          statusFailed={statusQuery.isError}
          validator={validator}
          split={counted}
          allAnyway={importAll}
          existing={existing}
          existingAsked={Boolean(asked) && !answered}
          toStage={toStage}
          rowsAhead={rowsAhead(jobs ?? [])}
          testing={testing}
          onTestConnection={() => void testConnection()}
          starting={starting || checkingFlows}
          startLabel={startLabel}
          startDisabled={startDisabled}
          startHint={startHint}
          startError={startError}
          onStart={() => void start()}
        />
      </div>
    </div>
  )
}
