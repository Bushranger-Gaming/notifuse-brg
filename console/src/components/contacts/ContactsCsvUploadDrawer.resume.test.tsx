import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from 'antd'
import { ContactsCsvUploadDrawer } from './ContactsCsvUploadDrawer'

const batchImport = vi.fn()
vi.mock('../../services/api/contacts', async (importOriginal) => {
  const original = await importOriginal<typeof import('../../services/api/contacts')>()
  return { ...original, contactsApi: { ...original.contactsApi, batchImport: (...a: unknown[]) => batchImport(...a) } }
})
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: {} }] })
}))
const downloadFailedEmails = vi.fn()
vi.mock('./failedEmails', async (importOriginal) => {
  const original = await importOriginal<typeof import('./failedEmails')>()
  return { ...original, downloadFailedEmails: (...a: unknown[]) => downloadFailedEmails(...a) }
})

const FILE = 'players.csv'
const KEY = `csv_upload_progress_ws1_${FILE}`

// A file of 250 rows (one column, the address), imported in batches of 100.
function csvFile(rows = 250): File {
  const lines = ['email']
  for (let i = 1; i <= rows; i++) lines.push(`player${i}@example.com`)
  return new File([lines.join('\n')], FILE, { type: 'text/csv' })
}

// The server's answer to a batch: the first two rows of each batch are rejected by the check.
function answerBatch(request: { contacts: { email?: string }[] }) {
  const contacts = request.contacts
  return Promise.resolve({
    operations: contacts.slice(2).map((c) => ({ email: c.email, action: 'create' })),
    rejected: contacts.slice(0, 2).map((c, i) => ({
      row: i + 1,
      email: c.email,
      reason_code: 'typo_domain',
      reason: 'The domain looks like a typo',
      suggestion: ''
    }))
  })
}

function seedSavedProgress(extra: Record<string, unknown>) {
  localStorage.setItem(
    KEY,
    JSON.stringify({
      fileName: FILE,
      currentRow: 100,
      totalRows: 250,
      currentBatch: 2,
      totalBatches: 3,
      mappings: { email: 'email' },
      selectedListIds: [],
      timestamp: Date.now(),
      ...extra
    })
  )
}

async function resumeFromSavedProgress() {
  const user = userEvent.setup()
  render(
    <App>
      <ContactsCsvUploadDrawer workspaceId="ws1" isVisible onClose={vi.fn()} />
    </App>
  )
  const input = document.querySelector('input[type="file"]') as HTMLInputElement
  await user.upload(input, csvFile())
  // "A previous upload for players.csv was found ... resume from where you left off?"
  await user.click(await screen.findByRole('button', { name: 'Resume' }))
  await user.click(await screen.findByRole('button', { name: 'Resume Upload' }))
  await screen.findByText('Upload Complete', {}, { timeout: 10000 })
}

beforeEach(() => {
  localStorage.clear()
  batchImport.mockReset()
  downloadFailedEmails.mockReset()
  batchImport.mockImplementation(answerBatch)
})
afterEach(() => {
  localStorage.clear()
})

describe('ContactsCsvUploadDrawer: resuming an import', () => {
  it('carries the earlier counts over and says the failed-emails file starts at the resume', async () => {
    // The earlier session processed 100 rows: 80 imported, 5 failed, 15 rejected.
    seedSavedProgress({ successCount: 80, failureCount: 5, rejectedCount: 15, countsComplete: true })

    await resumeFromSavedProgress()

    // Two more batches ran (rows 101 to 250): 2 rows rejected in each.
    expect(batchImport).toHaveBeenCalledTimes(2)
    // The counts are the earlier ones plus the new ones: 80 + 98 + 48 imported, 15 + 4 rejected.
    expect(screen.getByText('226 imported, 19 rejected')).toBeInTheDocument()
    // The notice says what the file does not cover, in plain words.
    expect(screen.getByText('This upload was resumed')).toBeInTheDocument()
    expect(screen.getByText(/cover only the rows processed from row 102 of the uploaded file on/)).toBeInTheDocument()
    expect(screen.getByText(/Rows rejected before that: 15\. They are counted above but are not in the file\./)).toBeInTheDocument()

    // The file holds the four rows rejected since the resume, numbered by their row in the upload.
    await userEvent.click(screen.getByRole('button', { name: /Download failed emails/ }))
    expect(downloadFailedEmails).toHaveBeenCalledTimes(1)
    const rows = downloadFailedEmails.mock.calls[0][0] as { row: number; email: string }[]
    expect(rows.map((r) => r.row)).toEqual([102, 103, 202, 203])
    expect(rows[0].email).toBe('player101@example.com')
  })

  it('says that the counts start at the resume when the saved progress had none', async () => {
    seedSavedProgress({})

    await resumeFromSavedProgress()

    expect(screen.getByText('146 imported, 4 rejected')).toBeInTheDocument()
    expect(screen.getByText(/no complete counts, so the counts above also cover only the rows from row 102 on/)).toBeInTheDocument()
    expect(screen.queryByText(/Rows rejected before that/)).not.toBeInTheDocument()
  })

  it('never writes an address to the saved progress', async () => {
    seedSavedProgress({ successCount: 80, failureCount: 5, rejectedCount: 15, countsComplete: true })
    vi.mocked(localStorage.setItem).mockClear()

    await resumeFromSavedProgress()

    const written = vi.mocked(localStorage.setItem).mock.calls.map(([, value]) => String(value))
    expect(written.length).toBeGreaterThan(0)
    for (const value of written) expect(value).not.toContain('@')
    // What was written after the first resumed batch carries the counts reached with its row.
    const afterFirstBatch = written.map((v) => JSON.parse(v)).find((p) => p.currentRow === 200)
    expect(afterFirstBatch).toMatchObject({ successCount: 80 + 98, rejectedCount: 15 + 2, countsComplete: true })
  })

  it('a start from the first row needs no notice and lists every rejected row', async () => {
    const user = userEvent.setup()
    render(
      <App>
        <ContactsCsvUploadDrawer workspaceId="ws1" isVisible onClose={vi.fn()} />
      </App>
    )
    await user.upload(document.querySelector('input[type="file"]') as HTMLInputElement, csvFile())
    await user.click(await screen.findByRole('button', { name: 'Start Upload' }))
    await screen.findByText('Upload Complete', {}, { timeout: 10000 })

    expect(screen.getByText('244 imported, 6 rejected')).toBeInTheDocument()
    expect(screen.queryByText('This upload was resumed')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /Download failed emails/ }))
    const rows = downloadFailedEmails.mock.calls[0][0] as { row: number }[]
    expect(rows.map((r) => r.row)).toEqual([2, 3, 102, 103, 202, 203])
  })
})

// Cancel stops the run, saves the row and counts reached (not the ones of the render the upload
// started in), and a resume from that never sends a row twice or loses a total. These go through
// the real drawer: the upload loop, Cancel, the saved progress, a remount (the page reloaded) and
// the resume from what was saved.
describe('ContactsCsvUploadDrawer: cancel, reload and resume', () => {
  // The batches the server was sent, as the addresses of each, in order.
  let sent: string[][]
  // The answers held back: batch n is answered when release(n) is called.
  let held: Map<number, () => void>
  let holdBatches: number[]

  const savedProgress = () => {
    const raw = localStorage.getItem(KEY)
    return raw ? JSON.parse(raw) : null
  }

  beforeEach(() => {
    sent = []
    held = new Map()
    holdBatches = []
    batchImport.mockImplementation((request: { contacts: { email?: string }[] }) => {
      sent.push(request.contacts.map((c) => String(c.email)))
      const n = sent.length
      const answer = answerBatch(request)
      if (!holdBatches.includes(n)) return answer
      return new Promise((resolve) => held.set(n, () => void answer.then(resolve)))
    })
  })

  async function startAndCancelDuringBatchTwo() {
    holdBatches = [2]
    const user = userEvent.setup()
    const view = render(
      <App>
        <ContactsCsvUploadDrawer workspaceId="ws1" isVisible onClose={vi.fn()} />
      </App>
    )
    await user.upload(document.querySelector('input[type="file"]') as HTMLInputElement, csvFile())
    await user.click(await screen.findByRole('button', { name: 'Start Upload' }))
    // Batch 1 is answered and counted; batch 2 is in flight when Cancel is clicked.
    await waitFor(() => expect(sent).toHaveLength(2))
    await user.click(screen.getByRole('button', { name: /Cancel/ }))
    return { user, view }
  }

  async function remountAndResume() {
    const user = userEvent.setup()
    render(
      <App>
        <ContactsCsvUploadDrawer workspaceId="ws1" isVisible onClose={vi.fn()} />
      </App>
    )
    await user.upload(document.querySelector('input[type="file"]') as HTMLInputElement, csvFile())
    await user.click(await screen.findByRole('button', { name: 'Resume' }))
    await user.click(await screen.findByRole('button', { name: 'Resume Upload' }))
    await screen.findByText('Upload Complete', {}, { timeout: 10000 })
    return user
  }

  it('saves the row and counts reached when Cancel is clicked, not those of the start of the run', async () => {
    await startAndCancelDuringBatchTwo()

    // Batch 1 (rows 1 to 100) was answered: 98 imported, 2 rejected. Batch 2 is still in flight.
    expect(savedProgress()).toMatchObject({
      currentRow: 100,
      successCount: 98,
      failureCount: 0,
      rejectedCount: 2,
      countsComplete: true
    })
  })

  it('stops the run: no batch is sent after Cancel, and the upload is not complete', async () => {
    await startAndCancelDuringBatchTwo()

    held.get(2)!()
    // The batch in flight is answered and counted, and the progress is saved after it.
    await waitFor(() => expect(savedProgress()?.currentRow).toBe(200))
    expect(savedProgress()).toMatchObject({ successCount: 196, rejectedCount: 4 })
    await new Promise((resolve) => setTimeout(resolve, 100))

    expect(sent).toHaveLength(2) // the third batch was never started
    expect(screen.queryByText('Upload Complete')).not.toBeInTheDocument()
    expect(savedProgress()).not.toBeNull() // and the progress was not cleared as if it had finished
  })

  it('a resume after a reload sends no row twice and loses no total', async () => {
    const { view } = await startAndCancelDuringBatchTwo()
    held.get(2)!()
    await waitFor(() => expect(savedProgress()?.currentRow).toBe(200))
    view.unmount() // the page is reloaded: nothing of the first session is kept but the saved progress

    await remountAndResume()

    // Every row of the file was sent exactly once, in three batches.
    expect(sent.map((batch) => batch.length)).toEqual([100, 100, 50])
    const all = sent.flat()
    expect(all).toHaveLength(250)
    expect(new Set(all).size).toBe(250)
    expect(sent[2][0]).toBe('player201@example.com')
    // Nothing of the first session is lost from the totals: 98 + 98 + 48 imported, 2 + 2 + 2 rejected.
    expect(screen.getByText('244 imported, 6 rejected')).toBeInTheDocument()
    // The addresses of the first session are not kept, and the screen says so.
    expect(screen.getByText(/cover only the rows processed from row 202 of the uploaded file on/)).toBeInTheDocument()
    expect(screen.getByText(/Rows rejected before that: 4\./)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: /Download failed emails/ }))
    expect((downloadFailedEmails.mock.calls[0][0] as { row: number }[]).map((r) => r.row)).toEqual([202, 203])
  })

  it('a reload before the batch in flight was answered sends that batch again, and counts it once', async () => {
    const { view } = await startAndCancelDuringBatchTwo()
    // The page goes before batch 2 is answered: it is not in the saved progress, and is never counted by the first session.
    expect(savedProgress()).toMatchObject({ currentRow: 100, successCount: 98, rejectedCount: 2 })
    view.unmount()

    await remountAndResume()

    expect(sent.map((batch) => batch.length)).toEqual([100, 100, 100, 50]) // batch 2 was sent twice...
    expect(sent[2][0]).toBe('player101@example.com')
    // ...and its rows were imported and rejected once in the totals: 98 + 98 + 48 and 2 + 2 + 2.
    expect(screen.getByText('244 imported, 6 rejected')).toBeInTheDocument()
    expect(screen.getByText(/Rows rejected before that: 2\./)).toBeInTheDocument()
  })

  it('cancelled during the last batch, the upload completes: the result screen, the progress cleared, nothing sent again after a reload', async () => {
    holdBatches = [3]
    const user = userEvent.setup()
    const first = render(
      <App>
        <ContactsCsvUploadDrawer workspaceId="ws1" isVisible onClose={vi.fn()} />
      </App>
    )
    await user.upload(document.querySelector('input[type="file"]') as HTMLInputElement, csvFile())
    await user.click(await screen.findByRole('button', { name: 'Start Upload' }))
    await waitFor(() => expect(sent).toHaveLength(3)) // batches 1 and 2 are counted; the last (rows 201 to 250) is in flight
    await user.click(screen.getByRole('button', { name: /Cancel/ }))
    expect(savedProgress()).toMatchObject({ currentRow: 200, successCount: 196, rejectedCount: 4 })

    held.get(3)!()

    // Every row has been sent: the upload is complete, whatever was clicked. The totals are whole.
    await screen.findByText('Upload Complete', {}, { timeout: 10000 })
    expect(screen.getByText('244 imported, 6 rejected')).toBeInTheDocument()
    expect(sent.map((batch) => batch.length)).toEqual([100, 100, 50])
    expect(new Set(sent.flat()).size).toBe(250)
    // The progress is cleared, not left at the end of the file for a restore to refuse.
    expect(savedProgress()).toBeNull()

    // After a reload nothing is offered, and nothing is sent unasked.
    first.unmount()
    render(
      <App>
        <ContactsCsvUploadDrawer workspaceId="ws1" isVisible onClose={vi.fn()} />
      </App>
    )
    await user.upload(document.querySelector('input[type="file"]') as HTMLInputElement, csvFile())
    await screen.findByRole('button', { name: 'Start Upload' })
    await new Promise((resolve) => setTimeout(resolve, 100))
    expect(screen.queryByText(/Resume Previous Upload/)).not.toBeInTheDocument()
    expect(sent).toHaveLength(3)
  })

  it('a reload before the last batch was answered sends only that batch again, counted once', async () => {
    holdBatches = [3]
    const user = userEvent.setup()
    const first = render(
      <App>
        <ContactsCsvUploadDrawer workspaceId="ws1" isVisible onClose={vi.fn()} />
      </App>
    )
    await user.upload(document.querySelector('input[type="file"]') as HTMLInputElement, csvFile())
    await user.click(await screen.findByRole('button', { name: 'Start Upload' }))
    await waitFor(() => expect(sent).toHaveLength(3))
    await user.click(screen.getByRole('button', { name: /Cancel/ }))
    expect(savedProgress()).toMatchObject({ currentRow: 200 })
    first.unmount() // the page goes before the last batch is answered

    await remountAndResume()

    // Not from the first row: batches 1 and 2 were sent once, the last twice.
    expect(sent.map((batch) => batch.length)).toEqual([100, 100, 50, 50])
    expect(sent[3][0]).toBe('player201@example.com')
    expect(screen.getByText('244 imported, 6 rejected')).toBeInTheDocument()
  })

  it('in the same session, a new start waits for the cancelled batch, then carries on with every total and rejected row', async () => {
    const { user } = await startAndCancelDuringBatchTwo()

    // While batch 2 is in flight a new start would send its rows again from a row not yet updated.
    expect(screen.getByRole('button', { name: 'Resume Upload' })).toBeDisabled()
    held.get(2)!()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Resume Upload' })).toBeEnabled())
    expect(sent).toHaveLength(2)

    await user.click(screen.getByRole('button', { name: 'Resume Upload' }))
    await screen.findByText('Upload Complete', {}, { timeout: 10000 })

    expect(sent.map((batch) => batch.length)).toEqual([100, 100, 50])
    expect(new Set(sent.flat()).size).toBe(250)
    expect(screen.getByText('244 imported, 6 rejected')).toBeInTheDocument()
    // This page session processed every row itself: no notice, and the file lists all six.
    expect(screen.queryByText('This upload was resumed')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /Download failed emails/ }))
    expect((downloadFailedEmails.mock.calls[0][0] as { row: number }[]).map((r) => r.row)).toEqual([2, 3, 102, 103, 202, 203])
  })
})
