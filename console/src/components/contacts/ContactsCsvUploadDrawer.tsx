import React, { useState, useRef, useEffect } from 'react'
import {
  Button,
  Drawer,
  Upload,
  Select,
  Progress,
  Space,
  Typography,
  Alert,
  message,
  Modal,
  Tag
} from 'antd'
import {
  UploadOutlined,
  PauseCircleOutlined,
  PlayCircleOutlined,
  CloseCircleOutlined,
  UserAddOutlined,
  DownloadOutlined
} from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import type { UploadProps } from 'antd'
import Papa from 'papaparse'
import type { ParseResult } from 'papaparse'
import { Contact } from '../../services/api/contacts'
import { contactsApi } from '../../services/api/contacts'
import { List } from '../../services/api/types'
import { useAuth } from '../../contexts/AuthContext'
import { getCustomFieldLabel } from '../../hooks/useCustomFieldLabel'
import { downloadFailedEmails, toFailedEmailRows } from './failedEmails'
import type { FailedEmailRow } from './failedEmails'
import {
  carryOver,
  pointAfterBatch,
  pointFromSavedProgress,
  savedCounts
} from './importResume'
import type { ImportErrorDetail, ProcessedPoint, ResumeGap } from './importResume'
import { ImportResumeNotice } from './ImportResumeNotice'

const { Text } = Typography
const { Option } = Select
const { Dragger } = Upload

// Batch size for processing
const BATCH_SIZE = 100
const PREVIEW_ROWS = 15
const PROGRESS_SAVE_INTERVAL = 10000 // 10 seconds

// Function to generate a unique storage key for each workspace+file combination
const getProgressStorageKey = (workspaceId: string, fileName: string): string => {
  return `csv_upload_progress_${workspaceId}_${fileName}`
}

export interface ContactsCsvUploadDrawerProps {
  workspaceId: string
  lists?: List[]
  selectedList?: string
  onSuccess?: () => void
  isVisible: boolean
  onClose: () => void
}

// Create context is moved to ContactsCsvUploadProvider.tsx

interface CsvData {
  headers: string[]
  rows: unknown[][]
  preview: unknown[][]
}

interface SavedProgress {
  fileName: string
  currentRow: number
  totalRows: number
  currentBatch: number
  totalBatches: number
  mappings: Record<string, string>
  selectedListIds: string[]
  timestamp: number
  // What the batches so far came to. Numbers only: the rejected rows are player addresses and are
  // never saved. A progress saved before these existed has none, and a resume says so.
  successCount?: number
  failureCount?: number
  rejectedCount?: number
  countsComplete?: boolean
}

// The control of one run of the upload loop. The loop runs for many renders, so what stops it
// cannot be React state read from the render it started in (that stays what it was when the run
// began): it is this object, which Cancel flips and the loop reads before and after every batch.
interface RunControl {
  cancelled: boolean
}

// What a save writes when the caller has fresher values than the render it was built in.
interface ProgressSnapshot {
  currentRow: number
  currentBatch: number
  successCount: number
  failureCount: number
  rejectedCount: number
  gap: ResumeGap | null
}

export function ContactsCsvUploadDrawer({
  workspaceId,
  lists = [],
  selectedList,
  onSuccess,
  isVisible,
  onClose
}: ContactsCsvUploadDrawerProps) {
  const { t } = useLingui()
  // Get workspace for custom field labels
  const { workspaces } = useAuth()
  const currentWorkspace = workspaces.find((workspace) => workspace.id === workspaceId)

  // Define contact fields for mapping with custom labels
  const contactFields = [
    { key: 'email', label: t`Email`, required: true },
    { key: 'external_id', label: t`External ID` },
    { key: 'first_name', label: t`First Name` },
    { key: 'last_name', label: t`Last Name` },
    { key: 'phone', label: t`Phone` },
    { key: 'country', label: t`Country` },
    { key: 'timezone', label: t`Timezone` },
    { key: 'language', label: t`Language` },
    { key: 'address_line_1', label: t`Address Line 1` },
    { key: 'address_line_2', label: t`Address Line 2` },
    { key: 'postcode', label: t`Postcode` },
    { key: 'state', label: t`State` },
    { key: 'job_title', label: t`Job Title` },
    { key: 'tracking_opens_consent', label: t`Opens tracking consent (granted or denied)` },
    { key: 'tracking_clicks_consent', label: t`Clicks tracking consent (granted or denied)` },
    { key: 'custom_string_1', label: getCustomFieldLabel('custom_string_1', currentWorkspace) },
    { key: 'custom_string_2', label: getCustomFieldLabel('custom_string_2', currentWorkspace) },
    { key: 'custom_string_3', label: getCustomFieldLabel('custom_string_3', currentWorkspace) },
    { key: 'custom_string_4', label: getCustomFieldLabel('custom_string_4', currentWorkspace) },
    { key: 'custom_string_5', label: getCustomFieldLabel('custom_string_5', currentWorkspace) },
    { key: 'custom_string_6', label: getCustomFieldLabel('custom_string_6', currentWorkspace) },
    { key: 'custom_string_7', label: getCustomFieldLabel('custom_string_7', currentWorkspace) },
    { key: 'custom_string_8', label: getCustomFieldLabel('custom_string_8', currentWorkspace) },
    { key: 'custom_string_9', label: getCustomFieldLabel('custom_string_9', currentWorkspace) },
    { key: 'custom_string_10', label: getCustomFieldLabel('custom_string_10', currentWorkspace) },
    { key: 'custom_string_11', label: getCustomFieldLabel('custom_string_11', currentWorkspace) },
    { key: 'custom_string_12', label: getCustomFieldLabel('custom_string_12', currentWorkspace) },
    { key: 'custom_string_13', label: getCustomFieldLabel('custom_string_13', currentWorkspace) },
    { key: 'custom_string_14', label: getCustomFieldLabel('custom_string_14', currentWorkspace) },
    { key: 'custom_string_15', label: getCustomFieldLabel('custom_string_15', currentWorkspace) },
    { key: 'custom_number_1', label: getCustomFieldLabel('custom_number_1', currentWorkspace) },
    { key: 'custom_number_2', label: getCustomFieldLabel('custom_number_2', currentWorkspace) },
    { key: 'custom_number_3', label: getCustomFieldLabel('custom_number_3', currentWorkspace) },
    { key: 'custom_number_4', label: getCustomFieldLabel('custom_number_4', currentWorkspace) },
    { key: 'custom_number_5', label: getCustomFieldLabel('custom_number_5', currentWorkspace) },
    { key: 'custom_number_6', label: getCustomFieldLabel('custom_number_6', currentWorkspace) },
    { key: 'custom_number_7', label: getCustomFieldLabel('custom_number_7', currentWorkspace) },
    { key: 'custom_number_8', label: getCustomFieldLabel('custom_number_8', currentWorkspace) },
    { key: 'custom_number_9', label: getCustomFieldLabel('custom_number_9', currentWorkspace) },
    { key: 'custom_number_10', label: getCustomFieldLabel('custom_number_10', currentWorkspace) },
    { key: 'custom_number_11', label: getCustomFieldLabel('custom_number_11', currentWorkspace) },
    { key: 'custom_number_12', label: getCustomFieldLabel('custom_number_12', currentWorkspace) },
    { key: 'custom_number_13', label: getCustomFieldLabel('custom_number_13', currentWorkspace) },
    { key: 'custom_number_14', label: getCustomFieldLabel('custom_number_14', currentWorkspace) },
    { key: 'custom_number_15', label: getCustomFieldLabel('custom_number_15', currentWorkspace) },
    { key: 'custom_datetime_1', label: getCustomFieldLabel('custom_datetime_1', currentWorkspace) },
    { key: 'custom_datetime_2', label: getCustomFieldLabel('custom_datetime_2', currentWorkspace) },
    { key: 'custom_datetime_3', label: getCustomFieldLabel('custom_datetime_3', currentWorkspace) },
    { key: 'custom_datetime_4', label: getCustomFieldLabel('custom_datetime_4', currentWorkspace) },
    { key: 'custom_datetime_5', label: getCustomFieldLabel('custom_datetime_5', currentWorkspace) },
    { key: 'custom_datetime_6', label: getCustomFieldLabel('custom_datetime_6', currentWorkspace) },
    { key: 'custom_datetime_7', label: getCustomFieldLabel('custom_datetime_7', currentWorkspace) },
    { key: 'custom_datetime_8', label: getCustomFieldLabel('custom_datetime_8', currentWorkspace) },
    { key: 'custom_datetime_9', label: getCustomFieldLabel('custom_datetime_9', currentWorkspace) },
    { key: 'custom_datetime_10', label: getCustomFieldLabel('custom_datetime_10', currentWorkspace) },
    { key: 'custom_datetime_11', label: getCustomFieldLabel('custom_datetime_11', currentWorkspace) },
    { key: 'custom_datetime_12', label: getCustomFieldLabel('custom_datetime_12', currentWorkspace) },
    { key: 'custom_datetime_13', label: getCustomFieldLabel('custom_datetime_13', currentWorkspace) },
    { key: 'custom_datetime_14', label: getCustomFieldLabel('custom_datetime_14', currentWorkspace) },
    { key: 'custom_datetime_15', label: getCustomFieldLabel('custom_datetime_15', currentWorkspace) },
    { key: 'custom_json_1', label: getCustomFieldLabel('custom_json_1', currentWorkspace) },
    { key: 'custom_json_2', label: getCustomFieldLabel('custom_json_2', currentWorkspace) },
    { key: 'custom_json_3', label: getCustomFieldLabel('custom_json_3', currentWorkspace) },
    { key: 'custom_json_4', label: getCustomFieldLabel('custom_json_4', currentWorkspace) },
    { key: 'custom_json_5', label: getCustomFieldLabel('custom_json_5', currentWorkspace) }
  ]
  // Replace form with direct state management
  const [mappings, setMappings] = useState<Record<string, string>>({})
  const [selectedListIds, setSelectedListIds] = useState<string[]>(
    selectedList ? [selectedList] : []
  )

  const [csvData, setCsvData] = useState<CsvData | null>(null)
  // Add a ref to store parsed CSV data temporarily during parsing/restoration
  const parsedCsvDataRef = useRef<CsvData | null>(null)
  const [fileName, setFileName] = useState<string>('')
  const [uploading, setUploading] = useState<boolean>(false)
  const [uploadProgress, setUploadProgress] = useState<number>(0)
  const [currentBatch, setCurrentBatch] = useState<number>(0)
  const [totalBatches, setTotalBatches] = useState<number>(0)
  const [currentRow, setCurrentRow] = useState<number>(0)
  const [totalRows, setTotalRows] = useState<number>(0)
  const [paused, setPaused] = useState<boolean>(false)
  const [processingCancelled, setProcessingCancelled] = useState<boolean>(false)
  const [uploadError, setUploadError] = useState<string | null>(null)
  const [savedProgressExists, setSavedProgressExists] = useState<boolean>(false)
  const [uploadComplete, setUploadComplete] = useState<boolean>(false)
  const [successCount, setSuccessCount] = useState<number>(0)
  const [failureCount, setFailureCount] = useState<number>(0)
  // Rows the address check left out. Held in memory only, to build the failed-emails file in the
  // browser once the import is done: the server never stores it, because it holds player addresses.
  const [rejectedRows, setRejectedRows] = useState<FailedEmailRow[]>([])
  // How many rows the check rejected in all, the ones of earlier batches included. It is the
  // number the result screen shows; rejectedRows is only what is held to build the file from.
  const [rejectedCount, setRejectedCount] = useState<number>(0)
  // Set when the failed-emails file and the error list cannot cover the whole file, because the
  // import was resumed from progress saved by an earlier page session.
  const [resumeGap, setResumeGap] = useState<ResumeGap | null>(null)
  // What this page session holds of the batches processed so far, to carry on from after a stop.
  const processedRef = useRef<ProcessedPoint | null>(null)
  // The run of the upload loop that is still in flight, if any. After a Cancel it is still there
  // until its last batch has been answered and counted, and a new start has to wait for that:
  // started earlier it would send that batch's rows again from a row that is not yet updated.
  const activeRunRef = useRef<RunControl | null>(null)
  const [stopping, setStopping] = useState<boolean>(false)
  const [errorDetails, setErrorDetails] = useState<ImportErrorDetail[]>([])
  const progressSaveInterval = useRef<number | null>(null)
  const uploadRef = useRef<{
    abort: () => void
    resume: () => void
    isPaused: boolean
  }>({
    abort: () => {},
    resume: () => {},
    isPaused: false
  })

  // Initialize with selectedList when provided
  useEffect(() => {
    if (selectedList) {
      setSelectedListIds([selectedList])
    }
  }, [selectedList])

  // Save progress to localStorage. The upload loop passes its own snapshot: the state this
  // function closes over is that of the render the upload started in. The counts travel with the
  // row they were reached at, so a resume never counts a batch twice.
  const saveProgress = (snapshot?: ProgressSnapshot) => {
    if (!fileName || !csvData) return

    try {
      // With no snapshot the progress is what the page session holds of the rows processed (the
      // live ref, written after every batch), never the state this function closed over: Cancel,
      // Pause and the close of the drawer call it from renders that may be older than the batch
      // in flight.
      const live = processedRef.current
      const now: ProgressSnapshot =
        snapshot ??
        (live && live.fileName === fileName
          ? {
              currentRow: live.upToRow,
              currentBatch: Math.max(1, Math.ceil(live.upToRow / BATCH_SIZE)),
              successCount: live.counts.imported,
              failureCount: live.counts.failed,
              rejectedCount: live.counts.rejected,
              gap: live.gap
            }
          : { currentRow, currentBatch, successCount, failureCount, rejectedCount, gap: resumeGap })
      const progressData: SavedProgress = {
        fileName,
        currentRow: now.currentRow,
        totalRows,
        currentBatch: now.currentBatch,
        totalBatches,
        mappings,
        selectedListIds,
        timestamp: Date.now(),
        ...savedCounts(
          { imported: now.successCount, failed: now.failureCount, rejected: now.rejectedCount },
          now.gap
        )
      }

      localStorage.setItem(
        getProgressStorageKey(workspaceId, fileName),
        JSON.stringify(progressData)
      )
    } catch (error) {
      console.error('Error saving progress:', error)
    }
  }

  // Check for saved progress
  const checkForSavedProgress = (filename: string) => {
    try {
      const savedData = localStorage.getItem(getProgressStorageKey(workspaceId, filename))
      if (savedData) {
        const savedProgress: SavedProgress = JSON.parse(savedData)

        // Check if the filename matches and it's recent (within 7 days)
        const isRecent = Date.now() - savedProgress.timestamp < 7 * 24 * 60 * 60 * 1000

        // Validate the saved progress data
        const isValid =
          savedProgress &&
          typeof savedProgress.fileName === 'string' &&
          typeof savedProgress.currentRow === 'number' &&
          typeof savedProgress.totalRows === 'number' &&
          typeof savedProgress.currentBatch === 'number' &&
          typeof savedProgress.totalBatches === 'number' &&
          typeof savedProgress.mappings === 'object' &&
          Array.isArray(savedProgress.selectedListIds)

        if (savedProgress.fileName === filename && isRecent && isValid) {
          // Additional validation: ensure the currentRow is within bounds
          if (savedProgress.currentRow >= 0 && savedProgress.currentRow < savedProgress.totalRows) {
            setSavedProgressExists(true)
            return savedProgress
          }
        }
      }
    } catch (error) {
      console.error('Error checking for saved progress:', error)
    }

    setSavedProgressExists(false)
    return null
  }

  // Handle restore progress with direct CSV data parameter
  const handleRestoreProgress = (savedProgress: SavedProgress, directCsvData?: CsvData) => {
    // console.log('handleRestoreProgress csvData state', csvData)
    // console.log('handleRestoreProgress parsedCsvDataRef', parsedCsvDataRef.current)
    // console.log('handleRestoreProgress directCsvData', directCsvData)
    // console.log('handleRestoreProgress savedProgress', savedProgress)

    // Use data from parameter, ref, or state in that order of preference
    const dataToUse = directCsvData || parsedCsvDataRef.current || csvData

    // Safety check
    if (!dataToUse) {
      console.error('Cannot restore progress: CSV data is not available from any source')
      message.error(t`Cannot restore progress: CSV data is not available`)
      return
    }

    if (!savedProgress) {
      console.error('Cannot restore progress: No saved progress data')
      return
    }

    // Validate mappings against current CSV headers
    const validMappings: Record<string, string> = {}
    if (savedProgress.mappings) {
      Object.entries(savedProgress.mappings).forEach(([field, column]) => {
        // Ensure the column exists in the current CSV file
        if (column && typeof column === 'string' && dataToUse.headers.includes(column)) {
          validMappings[field] = column
        }
      })
    }

    // Ensure email mapping is still valid
    if (!validMappings.email) {
      message.warning(
        t`Email mapping from previous session is invalid for this CSV. Please map fields manually.`
      )
      // Set minimal valid state for continuation
      setCurrentRow(0)
      setTotalRows(dataToUse.rows.length)
      setCurrentBatch(1)
      setTotalBatches(Math.ceil(dataToUse.rows.length / BATCH_SIZE))
      setUploadProgress(0)
      return
    }

    // Update state with validated mappings
    setMappings(validMappings)
    setSelectedListIds(savedProgress.selectedListIds || [])

    // Validate current row is within bounds
    const startRow =
      savedProgress.currentRow >= 0 && savedProgress.currentRow < dataToUse.rows.length
        ? savedProgress.currentRow
        : 0

    // Set state for resuming
    setCurrentRow(startRow)
    setTotalRows(dataToUse.rows.length)
    setCurrentBatch(savedProgress.currentBatch > 0 ? savedProgress.currentBatch : 1)
    setTotalBatches(Math.ceil(dataToUse.rows.length / BATCH_SIZE))
    setUploadProgress(Math.round((startRow / dataToUse.rows.length) * 100))

    // The counts come with the saved progress; the rejected rows do not (they are addresses). A
    // page session that still holds the batches it processed itself needs neither: it carries on
    // from what it holds, rejected rows included.
    const held = processedRef.current
    const heldHere = held && held.fileName === savedProgress.fileName && held.upToRow === startRow
    if (!heldHere) {
      const point = pointFromSavedProgress(savedProgress, savedProgress.fileName, startRow)
      processedRef.current = startRow > 0 ? point : null
      setSuccessCount(point.counts.imported)
      setFailureCount(point.counts.failed)
      setRejectedCount(point.counts.rejected)
    }

    message.success(t`Previous upload progress restored`)
  }

  const handleCloseDrawer = () => {
    if (uploading) {
      Modal.confirm({
        title: t`Cancel Upload?`,
        content:
          t`Are you sure you want to cancel the upload process? Progress will be saved and you can resume later.`,
        onOk: () => {
          if (uploading && !processingCancelled) {
            saveProgress()
          }
          cancelUpload()
          onClose()
        }
      })
    } else {
      // If upload is complete, make sure to clear saved progress
      if (uploadComplete && fileName) {
        clearSavedProgress(fileName)
      }
      onClose()
    }
  }

  const beforeUpload = (file: File) => {
    const isCsv = file.type === 'text/csv' || file.name.endsWith('.csv')
    if (!isCsv) {
      message.error(t`You can only upload CSV files!`)
      return Upload.LIST_IGNORE
    }

    setFileName(file.name)

    // Parse CSV file first
    Papa.parse<string[]>(file, {
      header: false,
      complete: (results: ParseResult<string[]>) => {
        if (results.data && results.data.length > 0) {
          const headers = results.data[0]
          const rows = results.data.slice(1)
          const preview = rows.slice(0, PREVIEW_ROWS)

          const csvDataObj = {
            headers,
            rows,
            preview
          }

          // Store data in both state and ref
          setCsvData(csvDataObj)
          parsedCsvDataRef.current = csvDataObj

          // Set total rows
          setTotalRows(rows.length)

          // Auto-map fields if column names match contact field names
          const initialMappings: Record<string, string> = {}
          headers.forEach((header) => {
            const matchingField = contactFields.find(
              (field) =>
                field.key.toLowerCase() === header.toLowerCase() ||
                field.label.toLowerCase() === header.toLowerCase()
            )
            if (matchingField) {
              initialMappings[matchingField.key] = header
            }
          })

          // Apply initial mappings first
          setMappings(initialMappings)

          // Now that CSV data is available in the ref, check for saved progress
          const savedProgress = checkForSavedProgress(file.name)
          // console.log('savedProgress', savedProgress)

          // If there's saved progress, show modal to ask user
          if (savedProgress && !savedProgressExists) {
            Modal.confirm({
              title: t`Resume Previous Upload`,
              content: t`A previous upload for "${file.name}" was found (${formatInTimezone(savedProgress.timestamp, undefined, 'LLLL')}). Would you like to resume from where you left off?`,
              okText: t`Resume`,
              cancelText: t`Start New`,
              onOk: () => {
                if (savedProgress) {
                  handleRestoreProgress(savedProgress, csvDataObj)
                }
              },
              onCancel: () => {
                // Start fresh - clear saved progress
                // console.log('Starting fresh, clearing progress for:', file.name)

                // Use our improved clearSavedProgress function
                clearSavedProgress(file.name)

                // Set the initial mappings
                setMappings(initialMappings)
              }
            })
          }
        } else {
          message.error(t`The CSV file appears to be empty or invalid.`)
        }
      },
      error: (error: Error) => {
        message.error(t`Error parsing CSV: ${error.message}`)
      }
    })

    return false // Prevent default upload behavior
  }

  const uploadProps: UploadProps = {
    name: 'file',
    multiple: false,
    accept: '.csv',
    showUploadList: false,
    beforeUpload
  }

  // Clear saved progress
  const clearSavedProgress = (specificFileName?: string) => {
    try {
      const fileToUse = specificFileName || fileName

      if (!fileToUse) {
        console.warn('No filename provided to clearSavedProgress')
        return
      }

      // console.log('Clearing progress for:', fileToUse)
      localStorage.removeItem(getProgressStorageKey(workspaceId, fileToUse))
      setSavedProgressExists(false)
      // Nothing is carried on from the rows processed before: the next start is a fresh one.
      processedRef.current = null

      // Reset progress-related state
      setCurrentRow(0)
      const dataToUse = csvData || parsedCsvDataRef.current
      if (dataToUse) {
        setTotalRows(dataToUse.rows.length)
        setTotalBatches(Math.ceil(dataToUse.rows.length / BATCH_SIZE))
      }
      setCurrentBatch(1)
      setUploadProgress(0)

      // console.log('Successfully cleared progress')
    } catch (error) {
      console.error('Error clearing saved progress:', error)
    }
  }

  useEffect(() => {
    // If CSV data is updated after initial processing, sync the ref
    if (csvData) {
      parsedCsvDataRef.current = csvData
    }
  }, [csvData])

  const startUpload = async () => {
    // A run cancelled a moment ago may still be counting its last batch.
    if (activeRunRef.current) return
    try {
      // Validate email mapping is set
      if (!mappings.email) {
        message.error(t`Email field mapping is required`)
        return
      }

      // Use data from either state or ref
      const dataToUse = csvData || parsedCsvDataRef.current

      if (!dataToUse) {
        message.error(t`No CSV data available`)
        return
      }

      // Ensure mappings use valid headers from the current CSV data
      const validMappings: Record<string, string> = {}
      Object.entries(mappings).forEach(([field, column]) => {
        if (column && dataToUse.headers.includes(column)) {
          validMappings[field] = column
        }
      })

      // Check if email mapping is still valid
      if (!validMappings.email) {
        message.error(t`Email mapping is missing or invalid`)
        return
      }

      const run: RunControl = { cancelled: false }
      activeRunRef.current = run
      // The run is over: nothing of it is in flight any more, and a new start may begin.
      const endRun = () => {
        if (activeRunRef.current === run) activeRunRef.current = null
        setStopping(false)
      }

      setUploading(true)
      setProcessingCancelled(false)
      setPaused(false)
      setUploadError(null)
      setUploadComplete(false)

      // A start at row 0 begins empty. A resume carries on from what the rows before it came to:
      // the counts always, and the rejected rows and failures when this page session processed
      // them itself. After a resume from an earlier page session the file and the error list start
      // at the resume, and the result screen says so (resumeGap).
      const startRow = currentRow
      const carried = carryOver(startRow, fileName, processedRef.current)
      setSuccessCount(carried.counts.imported)
      setFailureCount(carried.counts.failed)
      setRejectedCount(carried.counts.rejected)
      setRejectedRows([...carried.rejectedRows])
      setErrorDetails([...carried.errors])
      setResumeGap(carried.gap)

      // Calculate total rows and batches if starting fresh
      if (startRow === 0) {
        const totalBatches = Math.ceil(dataToUse.rows.length / BATCH_SIZE)
        setTotalRows(dataToUse.rows.length)
        setTotalBatches(totalBatches)
      }

      // Start auto-saving progress
      startProgressSaveInterval()

      // Process in batches
      let rowIndex = startRow
      let batch = currentBatch || 1
      let successCount = carried.counts.imported
      let failureCount = carried.counts.failed
      let rejectedTotal = carried.counts.rejected
      const rejectedAll: FailedEmailRow[] = [...carried.rejectedRows]
      const errors: ImportErrorDetail[] = [...carried.errors]

      // "Imported 1,240 contacts, 37 rejected (download the failed emails below)" and the
      // failures that were neither: one sentence, built the same way at both ways out of the loop.
      const finishMessage = () => {
        if (rejectedTotal > 0 && failureCount > 0) {
          return t`Imported ${successCount.toLocaleString()} contacts, ${rejectedTotal.toLocaleString()} rejected, ${failureCount.toLocaleString()} failed (see details below)`
        }
        if (rejectedTotal > 0) {
          return t`Imported ${successCount.toLocaleString()} contacts, ${rejectedTotal.toLocaleString()} rejected (download the failed emails below)`
        }
        return failureCount > 0
          ? t`Imported ${successCount.toLocaleString()} contacts (${failureCount.toLocaleString()} failed, see details below)`
          : t`Imported ${successCount.toLocaleString()} contacts`
      }

      const processNextBatch = async () => {
        if (run.cancelled) {
          uploadRef.current.isPaused = false
          setUploading(false)
          endRun()
          return
        }

        setCurrentBatch(batch)
        const end = Math.min(rowIndex + BATCH_SIZE, dataToUse.rows.length)

        // Safeguard against out-of-bounds access
        if (rowIndex >= dataToUse.rows.length) {
          setUploadComplete(true)
          setUploading(false)
          stopProgressSaveInterval()
          clearSavedProgress(fileName) // Clear progress when reaching the end
          endRun()

          // Call onSuccess callback if provided
          if (onSuccess) {
            onSuccess()
          }

          message.success(finishMessage())
          return
        }

        const batchRows = dataToUse.rows.slice(rowIndex, end)

        const contacts: Partial<Contact>[] = batchRows.map((row) => {
          const contact: Partial<Contact> = {}

          // Map CSV columns to contact fields using validated mappings
          Object.entries(validMappings).forEach(([contactField, csvColumn]) => {
            if (csvColumn) {
              const columnIndex = dataToUse.headers.indexOf(csvColumn)
              if (columnIndex !== -1 && row[columnIndex] !== undefined) {
                let value = row[columnIndex]

                // Handle special field types
                if (contactField.startsWith('custom_json_') && value) {
                  try {
                    value = JSON.parse(String(value))
                  } catch {
                    // Set to null if not valid JSON
                    value = null
                  }
                } else if (
                  (contactField === 'tracking_opens_consent' ||
                    contactField === 'tracking_clicks_consent') &&
                  typeof value === 'string'
                ) {
                  // "Granted" and " denied " are what spreadsheets hold; an empty
                  // cell stays empty and keeps the stored consent.
                  value = value.trim().toLowerCase()
                } else if (contactField.startsWith('custom_number_')) {
                  if (typeof value === 'string' && value.trim() !== '') {
                    const numValue = Number(value)
                    // Handle NaN values
                    value = isNaN(numValue) ? null : numValue
                  } else {
                    value = null
                  }
                }

                ;(contact as Record<string, unknown>)[contactField] = value !== '' ? value : null
              }
            }
          })

          return contact
        })

        // Filter out contacts without email. fileLines keeps, for each row that stays, its row
        // number in the uploaded file (the header is row 1), which is what the error list and the
        // failed-emails file name.
        const validContacts: Partial<Contact>[] = []
        const fileLines: number[] = []
        contacts.forEach((contact, i) => {
          if (contact.email) {
            validContacts.push(contact)
            fileLines.push(rowIndex + i + 2)
          }
        })

        // Check if paused before processing
        while (uploadRef.current.isPaused && !run.cancelled) {
          await new Promise((resolve) => setTimeout(resolve, 100))
        }

        if (run.cancelled) {
          uploadRef.current.isPaused = false
          setUploading(false)
          endRun()
          return
        }

        try {
          // Use batch import API for both cases (with or without lists)
          const batchResult = await contactsApi.batchImport({
            workspace_id: workspaceId,
            contacts: validContacts,
            subscribe_to_lists:
              selectedListIds && selectedListIds.length > 0 ? selectedListIds : undefined
          })

          // Process results from batch operation
          if (batchResult.error) {
            // Batch-level error - mark all contacts as failed
            failureCount += validContacts.length
            setFailureCount(failureCount)

            validContacts.forEach((contact, i) => {
              if (errors.length < 100) {
                errors.push({
                  line: rowIndex + i + 2,
                  email: contact.email || 'Unknown',
                  error: batchResult.error || 'Batch operation failed'
                })
              }
            })
            setErrorDetails(errors)
          } else {
            // Rows the address check left out: counted apart from the failures, and kept for the
            // failed-emails file. An answer without the array is a server that predates the check.
            const batchRejected = toFailedEmailRows(batchResult.rejected ?? [], fileLines)
            if (batchRejected.length > 0) {
              rejectedAll.push(...batchRejected)
              rejectedTotal += batchRejected.length
              setRejectedRows([...rejectedAll])
              setRejectedCount(rejectedTotal)
            }

            // Process per-contact results. An operation is matched to its row by address, since
            // the rows the check rejected are not among the operations.
            const lineByEmail = new Map<string, number>()
            validContacts.forEach((contact, i) => {
              const key = String(contact.email).trim().toLowerCase()
              if (!lineByEmail.has(key)) lineByEmail.set(key, fileLines[i])
            })
            batchResult.operations.forEach((operation, i) => {
              const csvLineNumber =
                lineByEmail.get((operation.email || '').trim().toLowerCase()) ?? rowIndex + i + 2

              if (operation.action === 'error') {
                failureCount++
                if (errors.length < 100) {
                  errors.push({
                    line: csvLineNumber,
                    email: operation.email || validContacts[i]?.email || 'Unknown',
                    error: operation.error || 'Unknown error'
                  })
                }
              } else {
                successCount++
              }
            })

            setSuccessCount(successCount)
            setFailureCount(failureCount)
            setErrorDetails(errors)
          }
        } catch (error) {
          console.error('Error processing batch:', error)
          // Mark all contacts in this batch as failed
          failureCount += validContacts.length
          setFailureCount(failureCount)

          validContacts.forEach((contact, i) => {
            if (errors.length < 100) {
              errors.push({
                line: rowIndex + i + 2,
                email: contact.email || 'Unknown',
                error: error instanceof Error ? error.message : 'Unknown error'
              })
            }
          })
          setErrorDetails(errors)
        }

        rowIndex = end
        setCurrentRow(rowIndex)
        const progress = Math.min(Math.round((rowIndex / totalRows) * 100), 100)
        setUploadProgress(progress)

        // What this page session now holds of the rows processed, for a resume after a stop...
        processedRef.current = pointAfterBatch(
          fileName,
          rowIndex,
          { imported: successCount, failed: failureCount, rejected: rejectedTotal },
          rejectedAll,
          errors,
          carried.gap
        )

        // ...and the progress saved after each batch: the row and the counts reached with it.
        saveProgress({
          currentRow: rowIndex,
          currentBatch: batch,
          successCount,
          failureCount,
          rejectedCount: rejectedTotal,
          gap: carried.gap
        })

        // Cancelled while this batch was in flight: it has been answered and counted, and the
        // progress just saved is the row and counts after it. Nothing else is started, and the
        // upload is not complete. Unless that was the last batch: every row has then been sent,
        // so the upload is complete whatever was clicked, and it ends below with the result
        // screen and the saved progress cleared. A progress saved at the end of the file would be
        // refused by a restore (the row is not before the last), and the file would start again
        // from the first row.
        if (run.cancelled && rowIndex < dataToUse.rows.length) {
          setUploading(false)
          stopProgressSaveInterval()
          endRun()
          return
        }

        if (rowIndex < totalRows) {
          batch++
          // Use a try/catch here to prevent unhandled errors during batch processing
          try {
            setTimeout(processNextBatch, 0) // Continue with next batch
          } catch (batchError) {
            console.error('Error processing batch:', batchError)
            setUploadError(
              `Batch processing error: ${batchError instanceof Error ? batchError.message : 'Unknown error'}`
            )
            setUploading(false)
            stopProgressSaveInterval()
            endRun()
          }
        } else {
          // Upload is complete
          setUploadComplete(true)
          setUploading(false)
          stopProgressSaveInterval()
          clearSavedProgress(fileName) // Clear progress as it's now complete
          endRun()

          // Call onSuccess callback if provided
          if (onSuccess) {
            onSuccess()
          }

          message.success(finishMessage())
        }
      }

      // Setup abort and resume controls
      uploadRef.current = {
        // Cancel saves the progress itself (cancelUpload, from the live ref) before it gets here:
        // saving again from this closure would write the row and counts of the start of the run.
        abort: () => {
          run.cancelled = true
          setProcessingCancelled(true)
        },
        resume: () => {
          uploadRef.current.isPaused = false
          setPaused(false)
        },
        isPaused: false
      }

      try {
        await processNextBatch()
      } catch (batchError) {
        console.error('Error starting batch processing:', batchError)
        setUploadError(
          `Batch processing error: ${batchError instanceof Error ? batchError.message : 'Unknown error'}`
        )
        setUploading(false)
        stopProgressSaveInterval()
        endRun()
      }
    } catch (error) {
      console.error('CSV upload failed:', error)
      stopProgressSaveInterval()
      setUploading(false)
      activeRunRef.current = null
      setStopping(false)
      setUploadError(t`Upload failed: ${error instanceof Error ? error.message : 'Unknown error'}`)
      message.error(t`Upload failed. Please try again.`)
    }
  }

  const pauseUpload = () => {
    uploadRef.current.isPaused = true
    setPaused(true)
    saveProgress() // Save progress on pause
  }

  const resumeUpload = () => {
    uploadRef.current.resume()
  }

  const cancelUpload = () => {
    saveProgress() // Save progress before cancelling: the row and counts of the last answered batch
    uploadRef.current.abort()
    setUploading(false)
    // A batch may still be in flight: it is counted when it answers, and a new start waits for that.
    setStopping(activeRunRef.current !== null)
    stopProgressSaveInterval()
  }

  // Start progress auto-save interval
  const startProgressSaveInterval = () => {
    if (progressSaveInterval.current) {
      clearInterval(progressSaveInterval.current)
    }

    progressSaveInterval.current = window.setInterval(() => {
      if (uploading && !processingCancelled) {
        saveProgress()
      }
    }, PROGRESS_SAVE_INTERVAL)
  }

  // Stop progress auto-save interval
  const stopProgressSaveInterval = () => {
    if (progressSaveInterval.current) {
      clearInterval(progressSaveInterval.current)
      progressSaveInterval.current = null
    }
  }

  // Cleanup on unmount
  useEffect(() => {
    return () => {
      stopProgressSaveInterval()

      // Clear saved progress on unmount if upload was completed
      if (uploadComplete && fileName) {
        clearSavedProgress(fileName)
      }
    }
  // eslint-disable-next-line react-hooks/exhaustive-deps -- clearSavedProgress is stable
  }, [uploadComplete, fileName])

  return (
    <Drawer
      title={t`Import Contacts from CSV`}
      placement="right"
      onClose={handleCloseDrawer}
      open={isVisible}
      size={700}
      mask={{ closable: false }}
      styles={{
        body: {
          padding: '24px'
        }
      }}
      extra={
        <Space>
          {!uploading && !uploadComplete && csvData && (
            <Button type="primary" onClick={startUpload} disabled={stopping}>
              {currentRow > 0 ? t`Resume Upload` : t`Start Upload`}
            </Button>
          )}
          {uploading && !paused && (
            <Button icon={<PauseCircleOutlined />} onClick={pauseUpload}>
              {t`Pause`}
            </Button>
          )}
          {uploading && paused && (
            <Button icon={<PlayCircleOutlined />} onClick={resumeUpload}>
              {t`Resume`}
            </Button>
          )}
          {uploading && (
            <Button danger icon={<CloseCircleOutlined />} onClick={cancelUpload}>
              {t`Cancel`}
            </Button>
          )}
          {uploadComplete && (
            <Button
              type="primary"
              onClick={() => {
                // Ensure progress is cleared from localStorage
                clearSavedProgress(fileName)

                onClose()
              }}
            >
              {t`Close`}
            </Button>
          )}
        </Space>
      }
      footer={null}
    >
      {!csvData && !uploading && !uploadComplete && (
        <Dragger {...uploadProps}>
          <p className="ant-upload-drag-icon">
            <UploadOutlined />
          </p>
          <p className="ant-upload-text">{t`Click or drag a CSV file to this area to upload`}</p>
          <p className="ant-upload-hint">{t`The CSV file should have headers in the first row.`}</p>
        </Dragger>
      )}

      {savedProgressExists && csvData && !uploading && !uploadComplete && (
        <Alert
          description={t`You're continuing a previous upload session of "${fileName}". The upload will resume from row ${currentRow + 1} of ${totalRows}.`}
          type="info"
          showIcon
          style={{ marginBottom: 24 }}
          action={
            <Button
              size="small"
              danger
              onClick={() => {
                clearSavedProgress()
              }}
            >
              {t`Start Fresh`}
            </Button>
          }
        />
      )}

      {uploading && (
        <div style={{ marginTop: 24, marginBottom: 24 }}>
          <Progress percent={uploadProgress} status={paused ? 'exception' : undefined} />
          <div style={{ marginTop: 12, textAlign: 'center' }}>
            <Text>
              {t`Processing batch ${currentBatch} of ${totalBatches} (${currentRow.toLocaleString()} of ${totalRows.toLocaleString()} rows)`}
              {paused && t` (Paused)`}
            </Text>
          </div>
        </div>
      )}

      {uploadError && (
        <Alert
          title={t`Upload Error`}
          description={uploadError}
          type="error"
          style={{ marginTop: 16, marginBottom: 24 }}
        />
      )}

      {uploadComplete && (
        <div style={{ marginTop: 24, marginBottom: 24 }}>
          <Alert
            title={t`Upload Complete`}
            description={
              <>
                <div>
                  {t`${successCount.toLocaleString()} imported, ${rejectedCount.toLocaleString()} rejected`}
                </div>
                <div>
                  {t`Processed ${totalRows.toLocaleString()} contacts: ${successCount.toLocaleString()} successful, ${failureCount.toLocaleString()} failed`}
                </div>
                {rejectedRows.length > 0 && (
                  <div style={{ marginTop: 12 }}>
                    <Button
                      icon={<DownloadOutlined />}
                      onClick={() => downloadFailedEmails(rejectedRows)}
                    >
                      {t`Download failed emails (.csv)`}
                    </Button>
                  </div>
                )}
              </>
            }
            type={failureCount === 0 && rejectedCount === 0 ? 'success' : 'warning'}
            showIcon
            style={{ marginBottom: 24 }}
          />

          <ImportResumeNotice gap={resumeGap} />

          {failureCount > 0 && (
            <>
              <Typography.Title level={4}>
                {t`Errors (${Math.min(failureCount, 100)} of ${failureCount.toLocaleString()} shown)`}
              </Typography.Title>
              <div style={{ overflowY: 'auto', maxHeight: '400px' }}>
                <table style={{ width: '100%', borderCollapse: 'collapse' }}>
                  <thead>
                    <tr>
                      <th
                        style={{
                          border: '1px solid #f0f0f0',
                          padding: '8px',
                          background: '#fafafa',
                          textAlign: 'left'
                        }}
                      >
                        {t`Line`}
                      </th>
                      <th
                        style={{
                          border: '1px solid #f0f0f0',
                          padding: '8px',
                          background: '#fafafa',
                          textAlign: 'left'
                        }}
                      >
                        {t`Email`}
                      </th>
                      <th
                        style={{
                          border: '1px solid #f0f0f0',
                          padding: '8px',
                          background: '#fafafa',
                          textAlign: 'left'
                        }}
                      >
                        {t`Error`}
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {errorDetails.map((error, index) => (
                      <tr key={index}>
                        <td style={{ border: '1px solid #f0f0f0', padding: '8px' }}>
                          {error.line}
                        </td>
                        <td style={{ border: '1px solid #f0f0f0', padding: '8px' }}>
                          {error.email}
                        </td>
                        <td style={{ border: '1px solid #f0f0f0', padding: '8px' }}>
                          {error.error}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </>
          )}
        </div>
      )}

      {csvData && !uploading && !uploadComplete && (
        <div
          style={
            {
              '--form-item-margin-bottom': '12px',
              '--label-font-weight': '500'
            } as React.CSSProperties
          }
        >
          {fileName && (
            <div style={{ marginBottom: 24 }}>
              <Text strong>{t`File`}: </Text>
              <Text>{fileName}</Text>
              <Text style={{ marginLeft: 8 }}>({csvData.rows.length.toLocaleString()} {t`rows`})</Text>
              {currentRow > 0 && (
                <Text type="success" style={{ marginLeft: 8 }}>
                  {t`Will resume from row ${currentRow.toLocaleString()}`}
                </Text>
              )}
            </div>
          )}

          {lists && lists.length > 0 && (
            <div
              style={{
                background: '#f8f8f8',
                padding: '16px',
                borderRadius: '4px',
                marginBottom: '24px'
              }}
            >
              <div>
                <label
                  style={{
                    display: 'block',
                    marginBottom: '8px',
                    fontWeight: 500
                  }}
                >
                  <UserAddOutlined /> {t`Add to Lists`}
                </label>
                <Select
                  mode="multiple"
                  placeholder={t`Select lists to add contacts to`}
                  style={{ width: '100%' }}
                  allowClear
                  value={selectedListIds}
                  onChange={(values) => setSelectedListIds(values)}
                  optionFilterProp="children"
                  tagRender={(props) => {
                    const { label, closable, onClose } = props
                    return (
                      <Tag
                        color="blue"
                        closable={closable}
                        onClose={onClose}
                        style={{ marginRight: 3 }}
                      >
                        {label}
                      </Tag>
                    )
                  }}
                >
                  {lists.map((list) => (
                    <Option key={list.id} value={list.id}>
                      {list.name}
                    </Option>
                  ))}
                </Select>
                <div style={{ fontSize: '12px', color: '#8c8c8c', marginTop: '4px' }}>
                  {t`Contacts will be added to these lists on import (optional)`}
                </div>
              </div>
            </div>
          )}

          <div
            style={{
              background: '#f8f8f8',
              padding: '16px',
              borderRadius: '4px',
              marginBottom: '12px'
            }}
          >
            <p style={{ marginBottom: '16px' }}>
              <Text>
                {t`Map your CSV columns to contact fields. The`} <Text strong>{t`Email`}</Text> {t`field is required.`}
              </Text>
            </p>

            {/* Validation indicator for email field */}
            {!mappings.email && (
              <Alert title={t`Email mapping required`} type="warning" showIcon className="!mb-4" />
            )}

            {csvData.headers.map((header, headerIndex) => {
              // Check if this header is currently mapped to the email field
              const isEmailMapped = mappings.email === header

              // Find contact field this header is mapped to (if any)
              const mappedToField = Object.entries(mappings).find(
                ([, value]) => value === header
              )?.[0]

              // Get up to 5 sample values for this column
              const sampleValues = csvData.preview
                .slice(0, 5)
                .map((row) => row[headerIndex])
                .filter((val) => val !== undefined && val !== null && val !== '')

              return (
                <div key={header} style={{ marginBottom: '16px' }}>
                  <div style={{ marginBottom: '8px' }}>
                    <label
                      style={{
                        display: 'block',
                        fontWeight: 500,
                        marginBottom: '8px'
                      }}
                    >
                      <Text strong>{header}</Text>
                      {isEmailMapped && (
                        <Tag variant="filled" color="red" style={{ marginLeft: 8 }}>
                          {t`Email (Required)`}
                        </Tag>
                      )}
                    </label>
                    <div
                      style={{ display: 'flex', flexDirection: 'row', alignItems: 'flex-start' }}
                    >
                      <Select
                        placeholder={t`Select field to map to`}
                        value={mappedToField}
                        style={{ width: '200px', marginRight: '12px' }}
                        status={header === mappings.email ? '' : ''}
                        onChange={(value) => {
                          const currentMappings = { ...mappings }

                          // Remove this column from any existing mappings
                          Object.keys(currentMappings).forEach((key) => {
                            if (currentMappings[key] === header) {
                              delete currentMappings[key]
                            }
                          })

                          // Add the new mapping if a field is selected
                          if (value) {
                            currentMappings[value] = header
                          }

                          setMappings(currentMappings)
                        }}
                        allowClear
                      >
                        <Select.OptGroup label={t`Required Fields`}>
                          <Option
                            key="email"
                            value="email"
                            disabled={mappings.email && mappings.email !== header}
                          >
                            {t`Email`}
                          </Option>
                        </Select.OptGroup>

                        <Select.OptGroup label={t`Basic Information`}>
                          {contactFields
                            .filter(
                              (field) => field.key !== 'email' && !field.key.startsWith('custom_')
                            )
                            .map((field) => (
                              <Option
                                key={field.key}
                                value={field.key}
                                disabled={mappings[field.key] && mappings[field.key] !== header}
                              >
                                {field.label}
                              </Option>
                            ))}
                        </Select.OptGroup>

                        <Select.OptGroup label={t`Custom Fields`}>
                          {contactFields
                            .filter((field) => field.key.startsWith('custom_'))
                            .map((field) => (
                              <Option
                                key={field.key}
                                value={field.key}
                                disabled={mappings[field.key] && mappings[field.key] !== header}
                              >
                                {field.label}
                              </Option>
                            ))}
                        </Select.OptGroup>
                      </Select>

                      <div
                        style={{
                          minWidth: '300px',
                          background: 'white',
                          border: '1px solid #f0f0f0',
                          borderRadius: '4px',
                          padding: '4px 8px'
                        }}
                      >
                        {sampleValues.length > 0 ? (
                          <>
                            <Text
                              type="secondary"
                              style={{ fontSize: '12px', display: 'block', marginBottom: '4px' }}
                            >
                              {t`Sample values`}:
                            </Text>
                            {sampleValues.map((value, i) => (
                              <div
                                key={i}
                                style={{
                                  fontSize: '13px',
                                  color: '#333',
                                  whiteSpace: 'nowrap',
                                  overflow: 'hidden',
                                  textOverflow: 'ellipsis',
                                  marginBottom: '2px'
                                }}
                              >
                                {String(value).substring(0, 40)}
                                {String(value).length > 40 ? '...' : ''}
                              </div>
                            ))}
                          </>
                        ) : (
                          <Text type="secondary" style={{ fontSize: '12px' }}>
                            {t`No sample values available`}
                          </Text>
                        )}
                      </div>
                    </div>
                  </div>
                </div>
              )
            })}
          </div>
        </div>
      )}
    </Drawer>
  )
}
