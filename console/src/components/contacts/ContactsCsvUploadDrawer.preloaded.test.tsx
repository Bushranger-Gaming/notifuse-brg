import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from 'antd'
import { ContactsCsvUploadDrawer, type PreloadedCsv } from './ContactsCsvUploadDrawer'

const batchImport = vi.fn()
vi.mock('../../services/api/contacts', async (importOriginal) => {
  const original = await importOriginal<typeof import('../../services/api/contacts')>()
  return { ...original, contactsApi: { ...original.contactsApi, batchImport: (...a: unknown[]) => batchImport(...a) } }
})
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: {} }] })
}))

const FILE = 'known-players.csv'
const KEY = `csv_upload_progress_ws1_${FILE}`

// The file the Import and validation page read: 250 rows, imported in batches of 100.
function preloaded(rows = 250): PreloadedCsv {
  return {
    fileName: FILE,
    headers: ['email', 'first_name'],
    rows: Array.from({ length: rows }, (_, i) => [`player${i + 1}@example.test`, `Player${i + 1}`]),
    mappings: { email: 'email', first_name: 'first_name' },
    listIds: ['list-1']
  }
}

function renderDrawer(file: PreloadedCsv = preloaded(), onSuccess = vi.fn()) {
  return render(
    <App>
      <ContactsCsvUploadDrawer
        workspaceId="ws1"
        lists={[{ id: 'list-1', name: 'Kanga players' } as never]}
        isVisible
        onClose={vi.fn()}
        onSuccess={onSuccess}
        preloaded={file}
      />
    </App>
  )
}

beforeEach(() => {
  localStorage.clear()
  batchImport.mockReset()
  batchImport.mockImplementation((request: { contacts: { email?: string }[] }) =>
    Promise.resolve({
      operations: request.contacts.map((contact) => ({ email: contact.email, action: 'create' })),
      rejected: []
    })
  )
})
afterEach(() => localStorage.clear())

describe('ContactsCsvUploadDrawer: a file the page already read', () => {
  it('starts the import at once, with the matches and the lists made on the page, and asks for no file', async () => {
    const onSuccess = vi.fn()
    renderDrawer(preloaded(), onSuccess)

    await screen.findByText('Upload Complete', {}, { timeout: 10000 })

    // Three batches of at most 100 rows, none of the file asked for again.
    expect(batchImport).toHaveBeenCalledTimes(3)
    const first = batchImport.mock.calls[0][0]
    expect(first.workspace_id).toBe('ws1')
    expect(first.subscribe_to_lists).toEqual(['list-1'])
    expect(first.contacts).toHaveLength(100)
    expect(first.contacts[0]).toEqual({ email: 'player1@example.test', first_name: 'Player1' })
    expect(screen.getByText('250 imported, 0 rejected')).toBeInTheDocument()
    expect(onSuccess).toHaveBeenCalledTimes(1)
    expect(document.querySelector('input[type="file"]')).toBeNull()
  })

  it('does not show the matching step, which the page already did', async () => {
    renderDrawer(preloaded(30))
    await screen.findByText('Upload Complete', {}, { timeout: 10000 })
    expect(screen.queryByText('Email mapping required')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Start Upload' })).not.toBeInTheDocument()
  })

  it('offers to carry on from the progress an earlier session saved, and starts after the choice', async () => {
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
        successCount: 100,
        failureCount: 0,
        rejectedCount: 0,
        countsComplete: true
      })
    )
    renderDrawer()
    const user = userEvent.setup()

    // Nothing starts while the question is open.
    await user.click(await screen.findByRole('button', { name: 'Resume' }))
    await screen.findByText('Upload Complete', {}, { timeout: 10000 })

    // Rows 101 to 250 only: two batches.
    expect(batchImport).toHaveBeenCalledTimes(2)
    expect(batchImport.mock.calls[0][0].contacts[0].email).toBe('player101@example.test')
  })

  it('starts from the first row when the earlier progress is set aside', async () => {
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
        timestamp: Date.now()
      })
    )
    renderDrawer()
    const user = userEvent.setup()

    await user.click(await screen.findByRole('button', { name: 'Start New' }))
    await waitFor(() => expect(batchImport).toHaveBeenCalled(), { timeout: 10000 })

    expect(batchImport.mock.calls[0][0].contacts[0].email).toBe('player1@example.test')
  })
})
