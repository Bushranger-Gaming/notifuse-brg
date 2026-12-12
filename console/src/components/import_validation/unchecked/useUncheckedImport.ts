import { useCallback, useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { message, type ModalFuncProps } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { contactsApi } from '../../../services/api/contacts'
import { ApiError, ApiUnreachableError } from '../../../services/api/errors'
import { formatInTimezone } from '../../../lib/workspaceTimezone'
import { contentFingerprint, mapRowToContact, progressIsForThisImport } from '../../contacts/csvRows'
import type { FailedEmailRow, ImportCounts } from '../../contacts/failedEmails'
import { BATCH_SIZE, RETRY_AFTER_MS, clearProgress, progressKey, readProgress, writeProgress } from '../../contacts/importProgress'
import {
  NO_COUNTS,
  carryOver,
  pointAfterBatch,
  pointFromSavedProgress,
  savedCounts,
  type ProcessedPoint,
  type ResumeGap
} from '../../contacts/importResume'
import { failedBatch, notAddedRows, readAnswer, type BatchOutcome, type SentBatch } from './batchAnswer'
import { runSettled, trackRun } from './runsInFlight'
import type { UncheckedFile } from './uncheckedFile'

/** `failed` is a run that ended on a fault of its own, with people left: it can be resumed like a cancelled one. */
export type RunStatus = 'running' | 'paused' | 'finished' | 'cancelled' | 'failed'

export interface UncheckedRun {
  file: UncheckedFile
  status: RunStatus
  /** Cancelled, and the last batch is still on its way: a resume waits for it. */
  stopping: boolean
  /** The rows gone through, from the first row of the import. */
  row: number
  counts: ImportCounts
  /** The rows not added that this tab knows of; an earlier session's are only in the counts. */
  notAdded: FailedEmailRow[]
  gap: ResumeGap | null
  startedAt: number
  endedAt: number | null
  /** How long the batches of this run took per row, the pauses left out. Null before the first answer. */
  msPerRow: number | null
  error: string | null
}

/** What stops and pauses a run: read by the loop before every batch, and never state of a render it has outlived. */
interface RunControl {
  cancelled: boolean
  paused: boolean
  /** Nothing of it is on its way any more: only then may another run take over from its row. */
  over: boolean
}

/** Paused counts as running: the people that are left are not added unless the tab stays. */
export function isActive(status: RunStatus): boolean {
  return status === 'running' || status === 'paused'
}

type Confirm = (config: ModalFuncProps) => { destroy: () => void }

/** The request did not get to the server, or the proxy in front of it answered in its place. */
function isUnreachable(failure: unknown): boolean {
  return failure instanceof ApiUnreachableError || (failure instanceof ApiError && [502, 503, 504].includes(failure.status))
}

const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

/**
 * An import without checks. It runs in this browser tab, a batch at a time through contacts.import,
 * and stops with the page. After every batch the progress is written to the browser's storage, so the
 * same file chosen again goes on from the row it got to.
 */
export function useUncheckedImport(workspaceId: string, timezone: string, confirm: Confirm) {
  const { t } = useLingui()
  const queryClient = useQueryClient()
  const [run, setRun] = useState<UncheckedRun | null>(null)
  const control = useRef<RunControl | null>(null)
  /** What this tab holds of the rows gone through, to go on from after a stop. */
  const held = useRef<ProcessedPoint | null>(null)
  const question = useRef<{ destroy: () => void } | null>(null)
  const alive = useRef(true)

  useEffect(() => {
    alive.current = true
    return () => {
      // The page is left: the batch on its way is counted when it is answered, and nothing more is sent.
      alive.current = false
      if (control.current) control.current.cancelled = true
      question.current?.destroy()
      question.current = null
    }
  }, [])

  const go = async (file: UncheckedFile, startRow: number, mine: RunControl) => {
    const total = file.rows.length
    const fingerprint = contentFingerprint(file.headers, file.rows)
    // The matches as this file has them: a column it does not have is no match.
    const mappings = Object.fromEntries(Object.entries(file.mappings).filter(([, column]) => file.headers.includes(column)))
    const carried = carryOver(startRow, file.fileName, held.current, file.lines[startRow])
    const counts = carried.counts
    const { rejectedRows, errors } = carried
    let row = startRow
    let workMs = 0
    let retried = false
    // A cancelled run may still wait for its last batch when another file is started: it no longer speaks for the page.
    const report = (change: Partial<UncheckedRun>) => {
      if (control.current === mine) setRun((now) => (now ? { ...now, ...change } : now))
    }

    try {
      while (row < total) {
        while (mine.paused && !mine.cancelled) await wait(100)
        if (mine.cancelled) break

        const end = Math.min(row + BATCH_SIZE, total)
        const sent: SentBatch = { contacts: [], lines: [] }
        for (let index = row; index < end; index++) {
          const contact = mapRowToContact(file.rows[index], file.headers, mappings)
          if (!contact.email || contact.email.trim() === '') continue
          sent.contacts.push(contact)
          sent.lines.push(file.lines[index])
        }

        const began = Date.now()
        let outcome: BatchOutcome
        try {
          outcome =
            sent.contacts.length === 0
              ? { counts: { ...NO_COUNTS }, rejected: [], errors: [] }
              : readAnswer(
                  await contactsApi.batchImport({
                    workspace_id: workspaceId,
                    contacts: sent.contacts,
                    subscribe_to_lists: file.listIds.length > 0 ? file.listIds : undefined
                  }),
                  sent
                )
        } catch (failure) {
          // Signed out: every batch after this one would be refused too. It stops here, before this batch.
          if (failure instanceof ApiError && failure.status === 401) throw failure
          // No server to be reached: the same batch is sent once more in a moment, and then the import stops before it.
          // The batch may have arrived after all, with only its answer lost. Sent again, it updates the same people and
          // adds nobody twice, so nobody of it is counted or listed until it is answered.
          if (isUnreachable(failure)) {
            if (retried && !mine.cancelled) throw failure
            retried = true
            const until = Date.now() + RETRY_AFTER_MS
            while (Date.now() < until && !mine.cancelled) await wait(100)
            continue
          }
          console.error('Error processing batch:', failure)
          // The other failures are of this batch: its people are listed as not added, and the import goes on.
          outcome = failedBatch(sent, failure instanceof Error ? failure.message : t`Unknown error`)
        }
        retried = false
        workMs += Date.now() - began

        row = end
        counts.imported += outcome.counts.imported
        counts.rejected += outcome.counts.rejected
        counts.failed += outcome.counts.failed
        rejectedRows.push(...outcome.rejected)
        errors.push(...outcome.errors)

        // What this tab holds, and what a later session can go on from: the row and the counts reached with it.
        if (control.current === mine) held.current = pointAfterBatch(file.fileName, row, counts, rejectedRows, errors, carried.gap)
        if (row < total) {
          writeProgress(workspaceId, {
            fileName: file.fileName,
            currentRow: row,
            totalRows: total,
            currentBatch: Math.ceil(row / BATCH_SIZE),
            totalBatches: Math.ceil(total / BATCH_SIZE),
            mappings: file.mappings,
            selectedListIds: file.listIds,
            timestamp: Date.now(),
            fingerprint,
            ...savedCounts(counts, carried.gap)
          })
        }
        report({
          row,
          counts: { ...counts },
          ...(outcome.rejected.length + outcome.errors.length > 0 ? { notAdded: notAddedRows(rejectedRows, errors) } : {}),
          msPerRow: workMs / (row - startRow)
        })
        await wait(0)
      }

      if (row >= total) {
        // Every row has been sent, a Cancel during the last batch included: there is nothing left to resume.
        clearProgress(workspaceId, file.fileName)
        if (control.current === mine) held.current = null
        report({ status: 'finished', stopping: false, endedAt: Date.now() })
        const name = file.fileName
        message.success(t`Import finished: ${name}`)
      } else {
        report({ stopping: false })
      }
    } catch (failure) {
      console.error('The import stopped:', failure)
      const error = isUnreachable(failure) ? t`The server can't be reached.` : failure instanceof Error ? failure.message : t`Unknown error`
      report({ status: 'failed', stopping: false, error })
    }
    mine.over = true
    for (const key of ['contacts', 'total-contacts', 'lists', 'list-stats']) {
      void queryClient.invalidateQueries({ queryKey: [key, workspaceId] })
    }
  }

  const launch = (file: UncheckedFile, startRow: number, startedAt: number) => {
    const point = startRow > 0 ? held.current : null
    const mine: RunControl = { cancelled: false, paused: false, over: false }
    control.current = mine
    setRun({
      file,
      status: 'running',
      stopping: false,
      row: startRow,
      counts: point ? { ...point.counts } : { ...NO_COUNTS },
      notAdded: point ? notAddedRows(point.rejectedRows, point.errors) : [],
      gap: point?.gap ?? null,
      startedAt,
      endedAt: null,
      msPerRow: null,
      error: null
    })
    trackRun(progressKey(workspaceId, file.fileName), go(file, startRow, mine))
  }

  /** Starts the import, after asking whether to go on when an earlier session got part of the way. True once it runs. */
  const begin = async (file: UncheckedFile): Promise<boolean> => {
    await runSettled(progressKey(workspaceId, file.fileName))
    if (!alive.current) return false

    // Offered only for this very import: the same content, lists and matches. A name says nothing (every
    // pasted list is called the same), and a paste is never resumed.
    const saved = file.isPaste ? null : readProgress(workspaceId, file.fileName)
    const same =
      saved !== null &&
      progressIsForThisImport(saved, {
        fingerprint: contentFingerprint(file.headers, file.rows),
        totalRows: file.rows.length,
        listIds: file.listIds,
        mappings: file.mappings
      })
    const goOn =
      saved !== null && same
        ? await new Promise<boolean>((answer) => {
            question.current = confirm({
              title: t`Resume Previous Upload`,
              content: t`A previous upload for "${file.fileName}" was found (${formatInTimezone(saved.timestamp, timezone, 'LLLL')}). Would you like to resume from where you left off?`,
              okText: t`Resume`,
              cancelText: t`Start New`,
              // Start New sends everybody again: only its own button does that, never the Escape key.
              keyboard: false,
              maskClosable: false,
              onOk: () => answer(true),
              onCancel: () => answer(false)
            })
          })
        : false
    if (!alive.current) return false

    const startRow = goOn && saved ? saved.currentRow : 0
    if (goOn && saved) {
      const here = held.current
      // This tab went through the rows itself: it goes on from what it holds, the rows not added included.
      if (!(here && here.fileName === file.fileName && here.upToRow === startRow)) {
        held.current = pointFromSavedProgress(saved, file.fileName, startRow, file.lines[startRow])
      }
    } else {
      clearProgress(workspaceId, file.fileName)
      held.current = null
    }
    launch(file, startRow, Date.now())
    return true
  }

  /** A run that ended in the same moment stays ended. */
  const whileActive = (change: Partial<UncheckedRun>) =>
    setRun((now) => (now && isActive(now.status) ? { ...now, ...change } : now))

  const pause = () => {
    if (!control.current || control.current.over) return
    control.current.paused = true
    whileActive({ status: 'paused' })
  }

  const resume = () => {
    if (!run || !control.current) return
    if (!control.current.over) {
      if (control.current.cancelled) return
      control.current.paused = false
      whileActive({ status: 'running' })
    } else if (run.status === 'cancelled' || run.status === 'failed') {
      launch(run.file, run.row, run.startedAt)
    }
  }

  const cancel = () => {
    if (!control.current || control.current.over) return
    control.current.cancelled = true
    whileActive({ status: 'cancelled', stopping: true })
  }

  /** Back to the page with the file: the progress stays, so a new start asks whether to go on. */
  const close = useCallback(() => setRun(null), [])

  return { run, begin, pause, resume, cancel, close }
}
