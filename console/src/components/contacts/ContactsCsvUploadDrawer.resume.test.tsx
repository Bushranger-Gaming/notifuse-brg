import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen } from '@testing-library/react'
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
