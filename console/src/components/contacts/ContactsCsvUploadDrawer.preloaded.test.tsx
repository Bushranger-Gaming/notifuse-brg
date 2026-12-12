import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from 'antd'
import { ContactsCsvUploadDrawer, type PreloadedCsv } from './ContactsCsvUploadDrawer'
import { contentFingerprint } from './csvRows'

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

// The progress an earlier session left for this file: 100 rows done, with what the page would have
// had (the matches, the lists and the fingerprint of the rows).
function savedFor(file: PreloadedCsv, overrides: Record<string, unknown> = {}) {
  return {
    fileName: file.fileName,
    currentRow: 100,
    totalRows: file.rows.length,
    currentBatch: 2,
    totalBatches: Math.ceil(file.rows.length / 100),
    mappings: file.mappings,
    selectedListIds: file.listIds,
    timestamp: Date.now(),
    successCount: 100,
    failureCount: 0,
    rejectedCount: 0,
    countsComplete: true,
    fingerprint: contentFingerprint(file.headers, file.rows),
    ...overrides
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

  it('offers to carry on from the progress an earlier session saved for this very import, and goes on at the saved row', async () => {
    // The same rows, the same lists (another order) and the same matches.
    const file = { ...preloaded(), listIds: ['list-2', 'list-1'] }
    localStorage.setItem(KEY, JSON.stringify(savedFor(file, { selectedListIds: ['list-1', 'list-2'] })))
    renderDrawer(file)
    const user = userEvent.setup()

    // Nothing starts while the question is open.
    await user.click(await screen.findByRole('button', { name: 'Resume' }))
    await screen.findByText('Upload Complete', {}, { timeout: 10000 })

    // Rows 101 to 250 only: two batches, into the lists of the page.
    expect(batchImport).toHaveBeenCalledTimes(2)
    expect(batchImport.mock.calls[0][0].contacts[0].email).toBe('player101@example.test')
    expect(batchImport.mock.calls[0][0].subscribe_to_lists).toEqual(['list-2', 'list-1'])
  })

  it('writes a fingerprint with the progress, never the rows, and offers it to the same file in a new session', async () => {
    // The first batch is answered, the second never is: the session ends there.
    batchImport.mockReset()
    batchImport
      .mockResolvedValueOnce({ operations: [], rejected: [] })
      .mockImplementation(() => new Promise(() => {}))
    const first = renderDrawer()
    await waitFor(() => expect(localStorage.getItem(KEY)).not.toBeNull(), { timeout: 10000 })
    const written = localStorage.getItem(KEY) as string
    expect(JSON.parse(written).fingerprint).toBe(contentFingerprint(preloaded().headers, preloaded().rows))
    expect(JSON.parse(written).currentRow).toBe(100)
    expect(written).not.toContain('example.test')
    expect(written).not.toContain('Player1')
    first.unmount()

    batchImport.mockReset()
    batchImport.mockImplementation((request: { contacts: { email?: string }[] }) =>
      Promise.resolve({ operations: request.contacts.map((c) => ({ email: c.email, action: 'create' })), rejected: [] })
    )
    renderDrawer()
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: 'Resume' }))
    await screen.findByText('Upload Complete', {}, { timeout: 10000 })
    expect(batchImport.mock.calls[0][0].contacts[0].email).toBe('player101@example.test')
  })

  it('does not offer progress saved for other lists with the same name: it starts at row 1 in the page lists and clears the old one', async () => {
    // The page is about list-1; an earlier import of a file of this name went into list-9.
    localStorage.setItem(KEY, JSON.stringify(savedFor(preloaded(), { selectedListIds: ['list-9'] })))
    renderDrawer()

    await screen.findByText('Upload Complete', {}, { timeout: 10000 })

    expect(screen.queryByRole('button', { name: 'Resume' })).not.toBeInTheDocument()
    expect(batchImport).toHaveBeenCalledTimes(3)
    expect(batchImport.mock.calls[0][0].contacts[0].email).toBe('player1@example.test')
    expect(batchImport.mock.calls.every((call) => call[0].subscribe_to_lists.join() === 'list-1')).toBe(true)
    expect(localStorage.getItem(KEY)).toBeNull()
  })

  it('does not offer progress saved for other rows with the same name and the same row count', async () => {
    const earlier = preloaded()
    earlier.rows = earlier.rows.map((row, i) => [`other${i + 1}@example.test`, row[1]])
    localStorage.setItem(KEY, JSON.stringify(savedFor(earlier)))
    renderDrawer()

    await screen.findByText('Upload Complete', {}, { timeout: 10000 })

    expect(screen.queryByRole('button', { name: 'Resume' })).not.toBeInTheDocument()
    expect(batchImport.mock.calls[0][0].contacts[0].email).toBe('player1@example.test')
    expect(batchImport).toHaveBeenCalledTimes(3)
  })

  it('does not offer progress saved with other matches', async () => {
    localStorage.setItem(KEY, JSON.stringify(savedFor(preloaded(), { mappings: { email: 'email' } })))
    renderDrawer()

    await screen.findByText('Upload Complete', {}, { timeout: 10000 })

    expect(screen.queryByRole('button', { name: 'Resume' })).not.toBeInTheDocument()
    // The page's matches, not the earlier ones: the first name goes with the row.
    expect(batchImport.mock.calls[0][0].contacts[0]).toEqual({ email: 'player1@example.test', first_name: 'Player1' })
    expect(batchImport.mock.calls[0][0].contacts[0].email).toBe('player1@example.test')
  })

  it('does not take progress with no fingerprint for the same file', async () => {
    const saved = savedFor(preloaded())
    delete (saved as { fingerprint?: string }).fingerprint
    localStorage.setItem(KEY, JSON.stringify(saved))
    renderDrawer()

    await screen.findByText('Upload Complete', {}, { timeout: 10000 })

    expect(screen.queryByRole('button', { name: 'Resume' })).not.toBeInTheDocument()
    expect(batchImport.mock.calls[0][0].contacts[0].email).toBe('player1@example.test')
  })

  it('never offers progress for a paste, even for a paste of the same rows, lists and matches', async () => {
    const paste: PreloadedCsv = { ...preloaded(), fileName: 'Pasted addresses', isPaste: true }
    const pasteKey = 'csv_upload_progress_ws1_Pasted addresses'
    localStorage.setItem(pasteKey, JSON.stringify(savedFor(paste)))
    renderDrawer(paste)

    await screen.findByText('Upload Complete', {}, { timeout: 10000 })

    expect(screen.queryByRole('button', { name: 'Resume' })).not.toBeInTheDocument()
    expect(batchImport.mock.calls[0][0].contacts[0].email).toBe('player1@example.test')
    expect(batchImport).toHaveBeenCalledTimes(3)
  })

  it('does not offer an interrupted paste for a new paste', async () => {
    // A paste stopped after 100 rows; a new paste of other addresses comes later.
    const earlier: PreloadedCsv = { ...preloaded(250), fileName: 'Pasted addresses', isPaste: true }
    localStorage.setItem('csv_upload_progress_ws1_Pasted addresses', JSON.stringify(savedFor(earlier)))
    const next: PreloadedCsv = {
      fileName: 'Pasted addresses',
      headers: ['email'],
      rows: Array.from({ length: 5 }, (_, i) => [`fresh${i + 1}@example.test`]),
      mappings: { email: 'email' },
      listIds: ['list-1'],
      isPaste: true
    }
    renderDrawer(next)

    await screen.findByText('Upload Complete', {}, { timeout: 10000 })

    expect(screen.queryByRole('button', { name: 'Resume' })).not.toBeInTheDocument()
    expect(batchImport).toHaveBeenCalledTimes(1)
    expect(batchImport.mock.calls[0][0].contacts.map((c: { email: string }) => c.email)).toEqual([
      'fresh1@example.test',
      'fresh2@example.test',
      'fresh3@example.test',
      'fresh4@example.test',
      'fresh5@example.test'
    ])
  })

  it('starts from the first row when the earlier progress is set aside', async () => {
    localStorage.setItem(KEY, JSON.stringify(savedFor(preloaded())))
    renderDrawer()
    const user = userEvent.setup()

    await user.click(await screen.findByRole('button', { name: 'Start New' }))
    await waitFor(() => expect(batchImport).toHaveBeenCalled(), { timeout: 10000 })

    expect(batchImport.mock.calls[0][0].contacts[0].email).toBe('player1@example.test')
  })
})
