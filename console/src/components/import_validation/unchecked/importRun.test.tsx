import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Modal } from 'antd'
import {
  Link,
  Outlet,
  RouterProvider,
  createBrowserHistory,
  createRootRoute,
  createRoute,
  createRouter,
  type RouterHistory
} from '@tanstack/react-router'
import { contentFingerprint } from '../../contacts/csvRows'
import { ApiError, ApiUnreachableError } from '../../../services/api/errors'
import { NewImportPage } from '../NewImportPage'
import { status } from '../fixtures'
import { forgetRuns } from './runsInFlight'

// The batch that did not get to the server is sent once more after a moment: a short one here.
vi.mock('../../contacts/importProgress', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../contacts/importProgress')>()),
  RETRY_AFTER_MS: 300
}))

// An import without checks, run through the page with the real router: the file is chosen, Warm / known is
// chosen, Start is pressed and confirmed, and the batches go to contacts.import.

const batchImport = vi.fn()
const downloadFailedEmails = vi.fn()

vi.mock('../../../contexts/AuthContext', () => ({
  useWorkspacePermissions: () => ({ permissions: { lists: { read: true, write: true } }, loading: false }),
  useAuth: () => ({
    user: { id: 'u1', email: 'adrian@example.test' },
    workspaces: [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' }, integrations: [] }]
  })
}))
vi.mock('../../../services/api/emailValidation', () => ({
  getEmailValidationStatus: async () => status({ on: false }),
  listEmailValidationJobs: async () => [],
  testEmailValidationConnection: vi.fn()
}))
vi.mock('../../../services/api/contacts', () => ({
  contactsApi: {
    stageVerifiedImport: async () => ({ dry_run: true, content_hash: 'a', total_rows: 0, new_rows: 0, already_in_job: 0, duplicates_in_file: 0, unusable: 0 }),
    batchImport: (...args: unknown[]) => batchImport(...args)
  }
}))
vi.mock('../../../services/api/automation', () => ({
  automationApi: { list: async () => ({ automations: [], total: 0, categories: [], uses_text: false }) }
}))
vi.mock('../../../services/api/list', () => ({
  listsApi: { list: async () => ({ lists: [{ id: 'list-1', name: 'Kanga players' }, { id: 'list-2', name: 'Kanga VIP' }] }) }
}))
vi.mock('../../contacts/failedEmails', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../../contacts/failedEmails')>()),
  downloadFailedEmails: (...args: unknown[]) => downloadFailedEmails(...args)
}))

const FILE = 'players.csv'
const KEY = `csv_upload_progress_ws1_${FILE}`
const HEADERS = ['email', 'first_name']
const MATCHES = { email: 'email', first_name: 'first_name' }

type Rows = string[][]
type User = ReturnType<typeof userEvent.setup>
const people = (count = 250): Rows => Array.from({ length: count }, (_, i) => [`player${i + 1}@example.test`, `Player${i + 1}`])
const toCsv = (rows: Rows, headers = HEADERS) => [headers, ...rows].map((row) => row.join(',')).join('\n')

type Request = { workspace_id: string; contacts: { email?: string; first_name?: string }[]; subscribe_to_lists?: string[] }

/** The server's answer to a batch: the address rules refuse the first two rows of each. */
const refuseTwo = (request: Request) => ({
  operations: request.contacts.slice(2).map(({ email }) => ({ email, action: 'create' })),
  rejected: request.contacts.slice(0, 2).map(({ email }, i) => ({
    row: i + 1,
    email,
    reason_code: 'typo_domain',
    reason: 'The domain looks like a typo',
    suggestion: 'player@example.com'
  }))
})
const takeAll = (request: Request) => ({
  operations: request.contacts.map(({ email }) => ({ email, action: 'create' })),
  rejected: []
})

let history: RouterHistory | undefined
let invalidated: unknown[] = []

function renderPage() {
  window.history.replaceState({}, '', '/console/workspace/ws1/contacts/import/new')
  const root = createRootRoute({ component: Outlet })
  const workspace = createRoute({ getParentRoute: () => root, path: '/console/workspace/$workspaceId' })
  const imports = createRoute({ getParentRoute: () => workspace, path: '/contacts/import', component: () => <p>The history of imports</p> })
  const page = createRoute({
    getParentRoute: () => workspace,
    path: '/contacts/import/new',
    component: () => (
      <>
        <Link to={'/console/workspace/$workspaceId/contacts/import' as never} params={{ workspaceId: 'ws1' } as never}>
          Menu entry
        </Link>
        <NewImportPage />
      </>
    )
  })
  history = createBrowserHistory()
  const router = createRouter({ routeTree: root.addChildren([workspace.addChildren([imports, page])]), history })
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  invalidated = []
  const invalidate = client.invalidateQueries.bind(client)
  client.invalidateQueries = ((filters: { queryKey?: unknown }) => {
    invalidated.push(filters?.queryKey)
    return invalidate(filters as never)
  }) as never
  return render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router as never} />
    </QueryClientProvider>
  )
}

/** The tab is closed or reloaded: nothing of it is left but what it saved in the browser. */
function reload() {
  cleanup()
  Modal.destroyAll()
  history?.destroy()
  forgetRuns()
}

async function choose(user: User, rows: Rows, lists: string[], headers = HEADERS) {
  const input = await waitFor(() => {
    const found = document.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(found).not.toBeNull()
    return found as HTMLInputElement
  })
  await user.upload(input, new File([toCsv(rows, headers)], FILE, { type: 'text/csv' }))
  await screen.findByTestId('file-chosen')
  if (lists.length > 0) {
    await user.click(within(screen.getByTestId('list-select')).getByRole('combobox'))
    for (const list of lists) await user.click(await screen.findByText(list, { selector: '.ant-select-item-option-content' }))
    await user.keyboard('{Escape}')
  }
}

async function pressStart(user: User) {
  await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
  await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
  await user.click(screen.getByTestId('start-import'))
  const dialog = await screen.findByRole('dialog')
  await user.click(within(dialog).getByRole('button', { name: 'Start import' }))
}

async function startImport(rows: Rows = people(), lists: string[] = ['Kanga players'], headers = HEADERS) {
  const user = userEvent.setup()
  renderPage()
  await choose(user, rows, lists, headers)
  await pressStart(user)
  return user
}

const resumeQuestion = () => screen.queryAllByRole('dialog').find((dialog) => dialog.textContent?.includes('Resume Previous Upload'))
const answerQuestion = async (user: User, answer: 'Resume' | 'Start New') => {
  await waitFor(() => expect(resumeQuestion()).toBeDefined())
  const question = resumeQuestion() as HTMLElement
  await user.click(within(question).getByRole('button', { name: answer }))
}

const state = (text: string) => waitFor(() => expect(screen.getByTestId('run-state')).toHaveTextContent(text), { timeout: 10000 })
const finished = () => state('Finished')
const saved = () => JSON.parse(localStorage.getItem(KEY) ?? 'null')
const requests = () => batchImport.mock.calls.map(([request]) => request as Request)
const addresses = () => requests().map((request) => request.contacts.map(({ email }) => email))
const settle = (ms = 100) => act(() => new Promise<void>((resolve) => setTimeout(resolve, ms)))
const downloaded = () => downloadFailedEmails.mock.calls[0][0] as { row: number; email: string; reason: string }[]

/** The progress the import window of before this page left for a file: the shape it wrote, 100 rows done. */
function seed(rows: Rows, extra: Record<string, unknown> = {}) {
  localStorage.setItem(
    KEY,
    JSON.stringify({
      fileName: FILE,
      currentRow: 100,
      totalRows: rows.length,
      currentBatch: 1,
      totalBatches: Math.ceil(rows.length / 100),
      mappings: MATCHES,
      selectedListIds: ['list-1'],
      timestamp: Date.now(),
      fingerprint: contentFingerprint(HEADERS, rows),
      successCount: 80,
      failureCount: 5,
      rejectedCount: 15,
      countsComplete: true,
      ...extra
    })
  )
}

/** The batches named are answered when release(n) is called; the others at once. */
function holdBatches(...held: number[]) {
  const waiting = new Map<number, () => void>()
  batchImport.mockImplementation((request: Request) => {
    const n = batchImport.mock.calls.length
    if (!held.includes(n)) return Promise.resolve(refuseTwo(request))
    return new Promise((resolve) => waiting.set(n, () => resolve(refuseTwo(request))))
  })
  return (n: number) => act(async () => waiting.get(n)?.())
}

beforeEach(() => {
  localStorage.clear()
  window.scrollTo = vi.fn() as never
  localStorage.setItem('auth_token', 'x')
  forgetRuns()
  batchImport.mockReset()
  batchImport.mockImplementation(async (request: Request) => refuseTwo(request))
  downloadFailedEmails.mockReset()
})
afterEach(() => {
  reload()
})

describe('an import without checks: from Start to the end', () => {
  it('runs in the page at once, in batches of 100, with the matches and the lists of the page', async () => {
    batchImport.mockImplementation(async (request: Request) => takeAll(request))
    await startImport()
    await finished()

    expect(requests().map((request) => request.contacts.length)).toEqual([100, 100, 50])
    expect(requests()[0]).toMatchObject({ workspace_id: 'ws1', subscribe_to_lists: ['list-1'] })
    expect(requests()[0].contacts[0]).toEqual({ email: 'player1@example.test', first_name: 'Player1' })
    expect(new Set(addresses().flat()).size).toBe(250)
    // The page is the run now: no file step, no matching.
    expect(document.querySelector('input[type="file"]')).toBeNull()
    expect(screen.queryByTestId('match-columns')).not.toBeInTheDocument()
    expect(screen.getByTestId('progress-heading')).toHaveTextContent('250 of 250 done')
    expect(screen.getByTestId('progress-percent')).toHaveTextContent('100%')
    expect(screen.getByTestId('progress-line')).toHaveTextContent('Took less than a minute.')
    expect(screen.getByTestId('step-add')).toHaveTextContent('250 added or updated')
    expect(screen.getByTestId('steps-about')).toHaveTextContent('All 250 rows are through.')
    expect(screen.getByTestId('run-subtitle').textContent).toMatch(
      /^Without checks · into Kanga players · started .+ by adrian · finished \d\d:\d\d$/
    )
    for (const id of ['not-added', 'keep-open', 'pause-import', 'resume-import', 'cancel-import']) {
      expect(screen.queryByTestId(id)).not.toBeInTheDocument()
    }
    expect(saved()).toBeNull()
  })

  it('reads the contacts and the lists again when it is over', async () => {
    await startImport()
    await finished()
    for (const key of ['contacts', 'lists', 'list-stats']) expect(invalidated).toContainEqual([key, 'ws1'])
  })

  it('says what runs while it runs, and to keep the tab open', async () => {
    const release = holdBatches(2)
    await startImport()
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(2))

    expect(screen.getByTestId('run-state')).toHaveTextContent('Running')
    expect(screen.getByTestId('keep-open')).toHaveTextContent('Keep this browser tab open')
    expect(screen.getByTestId('keep-open')).toHaveTextContent(
      'If you close it, it stops; choose the same file again, with the same list and columns, to go on from row 101.'
    )
    expect(screen.getByTestId('progress-heading')).toHaveTextContent('100 of 250 done')
    expect(screen.getByTestId('progress-percent')).toHaveTextContent('40%')
    expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '40')
    expect(screen.getByTestId('step-read')).toHaveTextContent('250 rows')
    expect(screen.getByTestId('step-add')).toHaveTextContent('98 so far')
    expect(screen.getByTestId('step-add')).toHaveTextContent('Not added so far: 2, listed below')
    expect(within(screen.getByTestId('not-added')).getByRole('heading')).toHaveTextContent('Not added so far: 2 rows')
    await release(2)
    await finished()
  })

  it('sends one import for two clicks on Start and two on its confirmation', async () => {
    const user = userEvent.setup()
    renderPage()
    await choose(user, people(), [])
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    const start = screen.getByTestId('start-import')
    act(() => {
      start.click()
      start.click()
    })
    const ok = within(await screen.findByRole('dialog')).getByRole('button', { name: 'Start import' })
    act(() => {
      ok.click()
      ok.click()
    })
    await finished()
    await settle()
    expect(addresses().flat()).toHaveLength(250)
    expect(requests()[0].subscribe_to_lists).toBeUndefined()
    expect(screen.getByTestId('step-add')).toHaveTextContent('Added to the CRM')
  })
})

describe('an import without checks: the rows that were not added', () => {
  it('lists the first three with line, address and reason, and has all of them in the download', async () => {
    const user = await startImport()
    await finished()

    expect(screen.getByTestId('step-add')).toHaveTextContent('244 added or updated')
    expect(screen.getByTestId('step-add')).toHaveTextContent('Not added: 6, listed below')
    const rows = screen.getAllByTestId('not-added-row')
    expect(rows).toHaveLength(3)
    expect(rows[0]).toHaveTextContent('Line 2')
    expect(rows[0]).toHaveTextContent('player1@example.test')
    expect(screen.getByTestId('not-added-more')).toHaveTextContent('and 3 more in the download')
    expect(screen.queryByTestId('resumed')).not.toBeInTheDocument()

    await user.click(screen.getByTestId('download-not-added'))
    expect(downloaded().map((row) => row.row)).toEqual([2, 3, 102, 103, 202, 203])
    expect(downloaded()[0]).toEqual({
      row: 2,
      email: 'player1@example.test',
      reason: 'The domain looks like a typo',
      suggestion: 'player@example.com',
      reason_code: 'typo_domain'
    })
  })

  it('names the right line and address of a row the server could not read, whose answer has no address', async () => {
    batchImport.mockImplementation(async (request: Request) => ({
      // The answer starts with the rows that failed, whatever their place, and leaves their address out.
      operations: [
        { email: '', action: 'error', error: 'invalid contact at index 4: email is required' },
        { email: 'player3@example.test', action: 'error', error: 'failed to upsert contact at index 2: value too long' },
        ...request.contacts.filter((_, i) => i !== 4 && i !== 2).map(({ email }) => ({ email, action: 'create' }))
      ],
      rejected: []
    }))
    const user = await startImport(people(10))
    await finished()

    expect(screen.getAllByTestId('not-added-row').map((row) => row.textContent)).toEqual([
      'Line 4player3@example.testThe CRM could not save this contact',
      "Line 6player5@example.testThe contact's details are not valid"
    ])
    await user.click(screen.getByTestId('download-not-added'))
    expect(downloaded()).toEqual([
      { row: 4, email: 'player3@example.test', reason: 'value too long', suggestion: '', reason_code: 'insert_failed' },
      { row: 6, email: 'player5@example.test', reason: 'a value in this row could not be read', suggestion: '', reason_code: 'invalid_contact' }
    ])
  })

  it('goes on after a batch that fails, and keeps its people in the list and the download with the reason', async () => {
    const quiet = vi.spyOn(console, 'error').mockImplementation(() => {})
    batchImport.mockImplementation(async (request: Request) => {
      if (batchImport.mock.calls.length === 2) throw new ApiError('Too many requests', 429)
      if (batchImport.mock.calls.length === 3) throw new ApiError('failed to check the email addresses', 500)
      return takeAll(request)
    })
    const user = await startImport()
    await finished()
    quiet.mockRestore()

    expect(batchImport).toHaveBeenCalledTimes(3)
    expect(screen.getByTestId('step-add')).toHaveTextContent('100 added or updated')
    expect(screen.getByTestId('step-add')).toHaveTextContent('Not added: 150, listed below')
    expect(screen.getAllByTestId('not-added-row')[0].textContent).toBe('Line 102player101@example.testToo many requests')
    await user.click(screen.getByTestId('download-not-added'))
    // All of them, not the first hundred.
    expect(downloaded()).toHaveLength(150)
    expect(downloaded()[149]).toMatchObject({ row: 251, email: 'player250@example.test', reason: 'failed to check the email addresses' })
  })

  it('counts lines in the file that was uploaded: the people left out and the rows without an address keep theirs', async () => {
    const rows = [
      ['player1@example.test', 'One', 'false'],
      ['player2@example.test', 'Two', 'true'],
      ['', 'Nobody', 'false'],
      ['player3@example.test', 'Three', 'false'],
      ['player4@example.test', 'Four', 'false'],
      ['player4@example.test', 'Again', 'false']
    ]
    await startImport(rows, [], [...HEADERS, 'IsSelfExcluded'])
    await finished()

    expect(addresses()).toEqual([['player1@example.test', 'player3@example.test', 'player4@example.test', 'player4@example.test']])
    expect(screen.getAllByTestId('not-added-row').map((row) => row.textContent?.slice(0, 6))).toEqual(['Line 2', 'Line 5'])
    expect(screen.getByTestId('step-read')).toHaveTextContent('6 rows')
    expect(screen.getByTestId('step-read')).toHaveTextContent('Left out: 1 who must not be mailed, 1 without an address · Repeated: 1')
  })
})

describe('an import without checks: pause, resume and cancel', () => {
  async function pauseAfterBatchOne() {
    const release = holdBatches(1)
    const user = await startImport()
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(1))
    await user.click(screen.getByTestId('pause-import'))
    await release(1)
    await waitFor(() => expect(saved()?.currentRow).toBe(100))
    await settle(400)
    return user
  }

  it('sends nothing while it is paused, and goes on with the next row on Resume', async () => {
    const user = await pauseAfterBatchOne()
    expect(batchImport).toHaveBeenCalledTimes(1)
    expect(screen.getByTestId('run-state')).toHaveTextContent('Paused')
    expect(screen.getByTestId('progress-line')).toHaveTextContent('Paused. Nobody more is added until you resume.')

    await user.click(screen.getByTestId('resume-import'))
    await finished()
    expect(addresses()[1][0]).toBe('player101@example.test')
    expect(new Set(addresses().flat()).size).toBe(250)
    expect(addresses().flat()).toHaveLength(250)
  })

  it('cancels a paused import without sending anything more', async () => {
    const user = await pauseAfterBatchOne()
    await user.click(screen.getByTestId('cancel-import'))
    await settle(300)
    expect(batchImport).toHaveBeenCalledTimes(1)
    expect(screen.getByTestId('run-state')).toHaveTextContent('Cancelled')
    expect(screen.getByTestId('resume-import')).toBeEnabled()
  })

  async function cancelDuringBatchTwo() {
    const release = holdBatches(2)
    const user = await startImport()
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(2))
    await user.click(screen.getByTestId('cancel-import'))
    return { user, release }
  }

  async function chooseAgainAndResume() {
    const user = await startImport()
    await answerQuestion(user, 'Resume')
    await finished()
    return user
  }

  it('saves the row and counts reached when Cancel is clicked, not those of the start of the run', async () => {
    await cancelDuringBatchTwo()
    expect(saved()).toMatchObject({ currentRow: 100, successCount: 98, failureCount: 0, rejectedCount: 2, countsComplete: true })
  })

  it('sends no batch after Cancel, and is not finished; the batch on its way is still counted', async () => {
    const { release } = await cancelDuringBatchTwo()
    await release(2)
    await waitFor(() => expect(saved()?.currentRow).toBe(200))
    expect(saved()).toMatchObject({ successCount: 196, rejectedCount: 4 })
    await settle()
    expect(batchImport).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('run-state')).toHaveTextContent('Cancelled')
    expect(screen.getByTestId('run-ended')).toHaveTextContent('Choose Resume to go on from row 201.')
    expect(saved()).not.toBeNull()
  })

  it('goes on after a reload: no row is sent twice and no total is lost', async () => {
    const { release } = await cancelDuringBatchTwo()
    await release(2)
    await waitFor(() => expect(saved()?.currentRow).toBe(200))
    reload()
    const user = await chooseAgainAndResume()

    expect(addresses().map((batch) => batch.length)).toEqual([100, 100, 50])
    expect(new Set(addresses().flat()).size).toBe(250)
    expect(addresses()[2][0]).toBe('player201@example.test')
    expect(screen.getByTestId('step-add')).toHaveTextContent('244 added or updated')
    expect(screen.getByTestId('step-add')).toHaveTextContent('Not added: 6')
    // The addresses of the first session are not kept, and the page says so.
    expect(screen.getByTestId('resumed')).toHaveTextContent('from line 202 of the uploaded file on')
    expect(screen.getByTestId('resumed')).toHaveTextContent('Not added before that: 4.')
    await user.click(screen.getByTestId('download-not-added'))
    expect(downloaded().map((row) => row.row)).toEqual([202, 203])
  })

  it('sees only the people who are left of the file, also after a resume, and still names their lines in the file', async () => {
    const headers = [...HEADERS, 'IsSelfExcluded']
    // Every tenth person of 270 is left out: 243 stay.
    const rows = people(270).map((row, i) => [...row, i % 10 === 0 ? 'true' : 'false'])
    const staying = rows.filter((row) => row[2] === 'false').map(([email]) => email)
    const release = holdBatches(2)
    const user = await startImport(rows, ['Kanga players'], headers)
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(2))
    await user.click(screen.getByTestId('cancel-import'))
    await release(2)
    await waitFor(() => expect(saved()?.currentRow).toBe(200))
    expect(saved().totalRows).toBe(243)
    reload()

    const again = await startImport(rows, ['Kanga players'], headers)
    await answerQuestion(again, 'Resume')
    await finished()
    expect(addresses().flat()).toEqual(staying)
    const line = rows.findIndex(([email]) => email === staying[200]) + 2
    expect(screen.getAllByTestId('not-added-row')[0]).toHaveTextContent(`Line ${line}${staying[200]}`)
    expect(screen.getByTestId('resumed')).toHaveTextContent(`from line ${line} of the uploaded file on`)
    expect(screen.getByTestId('step-read')).toHaveTextContent('270 rows')
    expect(screen.getByTestId('step-read')).toHaveTextContent('Left out: 27 who must not be mailed')
  })

  it('a reload before the batch on its way was answered sends that batch again, and counts it once', async () => {
    await cancelDuringBatchTwo()
    expect(saved()).toMatchObject({ currentRow: 100, successCount: 98, rejectedCount: 2 })
    reload()
    await chooseAgainAndResume()

    expect(addresses().map((batch) => batch.length)).toEqual([100, 100, 100, 50])
    expect(addresses()[2][0]).toBe('player101@example.test')
    expect(screen.getByTestId('step-add')).toHaveTextContent('244 added or updated')
    expect(screen.getByTestId('resumed')).toHaveTextContent('Not added before that: 2.')
  })

  it('cancelled during the last batch it finishes: the progress is cleared and nothing is offered after a reload', async () => {
    const release = holdBatches(3)
    const user = await startImport()
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(3))
    await user.click(screen.getByTestId('cancel-import'))
    expect(saved()).toMatchObject({ currentRow: 200, successCount: 196, rejectedCount: 4 })
    await release(3)
    await finished()
    expect(screen.getByTestId('step-add')).toHaveTextContent('244 added or updated')
    expect(saved()).toBeNull()

    reload()
    const again = userEvent.setup()
    renderPage()
    await choose(again, people(), ['Kanga players'])
    await settle()
    expect(batchImport).toHaveBeenCalledTimes(3) // nothing is sent unasked
    await pressStart(again)
    await finished()
    expect(resumeQuestion()).toBeUndefined()
  })

  it('a reload before the last batch was answered sends only that batch again, counted once', async () => {
    holdBatches(3)
    const user = await startImport()
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(3))
    await user.click(screen.getByTestId('cancel-import'))
    reload()
    await chooseAgainAndResume()
    expect(addresses().map((batch) => batch.length)).toEqual([100, 100, 50, 50])
    expect(addresses()[3][0]).toBe('player201@example.test')
    expect(screen.getByTestId('step-add')).toHaveTextContent('244 added or updated')
  })

  it('Resume waits for the cancelled batch, then goes on once, with every total and every row not added', async () => {
    const { user, release } = await cancelDuringBatchTwo()
    expect(screen.getByTestId('resume-import')).toBeDisabled()
    await release(2)
    await waitFor(() => expect(screen.getByTestId('resume-import')).toBeEnabled())
    expect(batchImport).toHaveBeenCalledTimes(2)

    const resume = screen.getByTestId('resume-import')
    act(() => {
      resume.click()
      resume.click()
    })
    await finished()
    await settle()
    expect(addresses().map((batch) => batch.length)).toEqual([100, 100, 50])
    expect(screen.getByTestId('step-add')).toHaveTextContent('244 added or updated')
    expect(screen.queryByTestId('resumed')).not.toBeInTheDocument()
    await user.click(screen.getByTestId('download-not-added'))
    expect(downloaded().map((row) => row.row)).toEqual([2, 3, 102, 103, 202, 203])
  })

  it('back on the page with the file, a new start waits for the batch on its way and then offers to go on', async () => {
    const { user, release } = await cancelDuringBatchTwo()
    await user.click(screen.getByTestId('back-to-file'))
    expect(screen.getByTestId('file-chosen')).toHaveTextContent(FILE)
    await pressStart(user)
    await settle()
    expect(batchImport).toHaveBeenCalledTimes(2)
    expect(resumeQuestion()).toBeUndefined()
    await release(2)
    await answerQuestion(user, 'Resume')
    await finished()
    expect(addresses()[2][0]).toBe('player201@example.test')
    expect(addresses().flat()).toHaveLength(250)
  })

  it('another file started after a cancel is not touched by the late answer of the first one', async () => {
    const { user, release } = await cancelDuringBatchTwo()
    await user.click(screen.getByTestId('back-to-file'))
    const other = Array.from({ length: 150 }, (_, i) => [`other${i + 1}@example.test`, `Other${i + 1}`])
    await user.upload(document.querySelector('input[type="file"]') as HTMLInputElement, new File([toCsv(other)], 'others.csv', { type: 'text/csv' }))
    await waitFor(() => expect(screen.getByTestId('file-chosen')).toHaveTextContent('others.csv'))
    await pressStart(user)
    await finished()
    await release(2)
    await settle()

    expect(screen.getByTestId('run-title')).toHaveTextContent('others.csv')
    expect(screen.getByTestId('progress-heading')).toHaveTextContent('150 of 150 done')
    expect(screen.getByTestId('step-add')).toHaveTextContent('146 added or updated')
    expect(saved()?.currentRow).toBe(200) // and the first file can still go on from where it got to
  })

  it('stops at the batch that finds the session signed out: nobody of it is counted, and it can go on', async () => {
    const quiet = vi.spyOn(console, 'error').mockImplementation(() => {})
    batchImport.mockImplementation(async (request: Request) => {
      if (batchImport.mock.calls.length === 2) throw new ApiError('Session expired', 401)
      return refuseTwo(request)
    })
    const user = await startImport()
    await state('Stopped')
    quiet.mockRestore()
    expect(batchImport).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('run-ended')).toHaveTextContent('Session expired Choose Resume to go on from row 101.')
    expect(saved()).toMatchObject({ currentRow: 100, failureCount: 0 })
    await user.click(screen.getByTestId('resume-import'))
    await finished()
    expect(addresses().map((batch) => batch[0])).toEqual([
      'player1@example.test',
      'player101@example.test',
      'player101@example.test',
      'player201@example.test'
    ])
  })
})

describe('an import without checks: the server cannot be reached', () => {
  const gone = () => new ApiUnreachableError('Failed to fetch', 'http://x')
  const proxy = (code: number) => new ApiError('An error occurred', code)
  let quiet: ReturnType<typeof vi.spyOn>
  beforeEach(() => {
    quiet = vi.spyOn(console, 'error').mockImplementation(() => {})
  })
  afterEach(() => quiet.mockRestore())

  /** The server answers until batch `from` is sent, and not again before back() is called. */
  function serverGoneFrom(from: number, failure: () => Error = gone) {
    let up = false
    batchImport.mockImplementation(async (request: Request) => {
      if (!up && batchImport.mock.calls.length >= from) throw failure()
      return refuseTwo(request)
    })
    return () => {
      up = true
    }
  }
  const firsts = () => addresses().map((batch) => batch[0])

  it.each<[string, () => Error]>([
    ['no answer at all', gone],
    ['a 502 of the proxy', () => proxy(502)],
    ['a 503 of the proxy', () => proxy(503)],
    ['a 504 of the proxy', () => proxy(504)]
  ])('stops before the batch that gets %s, after one more try, and Resume sends exactly that batch and the rest', async (_, failure) => {
    const back = serverGoneFrom(2, failure)
    const user = await startImport()
    await state('Stopped')
    await settle(500)

    // Batch 2 and its one repeat; the third batch is not tried.
    expect(firsts()).toEqual(['player1@example.test', 'player101@example.test', 'player101@example.test'])
    expect(screen.getByTestId('run-ended')).toHaveTextContent('The import stopped')
    expect(screen.getByTestId('run-ended')).toHaveTextContent("The server can't be reached. Choose Resume to go on from row 101.")
    expect(screen.getByTestId('progress-heading')).toHaveTextContent('100 of 250 done')
    expect(screen.getByTestId('step-add')).toHaveTextContent('Not added so far: 2, listed below')
    expect(saved()).toMatchObject({ currentRow: 100, successCount: 98, failureCount: 0, rejectedCount: 2 })

    back()
    await user.click(screen.getByTestId('resume-import'))
    await finished()
    expect(firsts().slice(3)).toEqual(['player101@example.test', 'player201@example.test'])
    expect(screen.getByTestId('step-add')).toHaveTextContent('244 added or updated')
    expect(screen.getByTestId('step-add')).toHaveTextContent('Not added: 6, listed below')
    expect(saved()).toBeNull()
  })

  it('goes on by itself when the one more try is answered, and tries once more again the next time', async () => {
    batchImport.mockImplementation(async (request: Request) => {
      if ([2, 4].includes(batchImport.mock.calls.length)) throw gone()
      return refuseTwo(request)
    })
    await startImport()
    await finished()
    expect(firsts()).toEqual([
      'player1@example.test',
      'player101@example.test',
      'player101@example.test',
      'player201@example.test',
      'player201@example.test'
    ])
    expect(screen.getByTestId('step-add')).toHaveTextContent('244 added or updated')
  })

  it('stops at the first batch too: nothing is done, no row is named, and Resume starts with it', async () => {
    const back = serverGoneFrom(1)
    const user = await startImport()
    await state('Stopped')
    expect(batchImport).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('run-ended').textContent?.trim()).toBe("The import stoppedThe server can't be reached. Choose Resume to start the import again.")
    expect(screen.getByTestId('progress-heading')).toHaveTextContent('0 of 250 done')
    expect(screen.queryByTestId('not-added')).not.toBeInTheDocument()
    expect(saved()).toBeNull()

    back()
    await user.click(screen.getByTestId('resume-import'))
    await finished()
    expect(addresses().slice(2).flat()).toEqual(people().map(([email]) => email))
  })

  it('offers to go on from that row after a reload', async () => {
    const back = serverGoneFrom(3)
    await startImport()
    await state('Stopped')
    expect(saved()?.currentRow).toBe(200)
    reload()
    back()
    batchImport.mockClear()
    const user = await startImport()
    await answerQuestion(user, 'Resume')
    await finished()
    expect(addresses().map((batch) => [batch[0], batch.length])).toEqual([['player201@example.test', 50]])
    expect(screen.getByTestId('step-add')).toHaveTextContent('244 added or updated')
  })

  it('can be cancelled while it waits for the one more try: nothing more is sent', async () => {
    serverGoneFrom(2)
    const user = await startImport()
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(2))
    await user.click(screen.getByTestId('cancel-import'))
    await waitFor(() => expect(screen.getByTestId('resume-import')).toBeEnabled())
    await settle(600)
    expect(batchImport).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('run-state')).toHaveTextContent('Cancelled')
    expect(saved()?.currentRow).toBe(100)
  })

  it('can be paused while it waits for the one more try: it is sent on Resume', async () => {
    const back = serverGoneFrom(2)
    const user = await startImport()
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(2))
    await user.click(screen.getByTestId('pause-import'))
    await settle(700)
    expect(batchImport).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('run-state')).toHaveTextContent('Paused')
    back()
    await user.click(screen.getByTestId('resume-import'))
    await finished()
    expect(firsts().slice(2)).toEqual(['player101@example.test', 'player201@example.test'])
  })

  it('goes on after a 500, which is a failure of that batch', async () => {
    serverGoneFrom(2, () => new ApiError('failed to check the email addresses', 500))
    await startImport()
    await finished()
    expect(batchImport).toHaveBeenCalledTimes(3)
    expect(screen.getByTestId('step-add')).toHaveTextContent('Not added: 152, listed below')
  })
})

describe('an import without checks: before the first answer', () => {
  it('names no row to go on from, neither on the page nor before leaving it', async () => {
    const release = holdBatches(1, 2)
    const user = await startImport()
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(1))
    const notice = screen.getByTestId('keep-open')
    expect(notice).toHaveTextContent('If you close it, it stops; the same file can be started again.')
    expect(notice).not.toHaveTextContent(/\brow\b/)
    await user.click(screen.getByText('Menu entry'))
    await screen.findByText('Leave and stop this import?')
    const question = screen.getByText(/The import runs in this page/)
    expect(question).toHaveTextContent('Everyone already added stays. The same file can be started again.')
    expect(question).not.toHaveTextContent(/\brow\b/)

    await release(1)
    await waitFor(() => expect(question).toHaveTextContent('to go on from row 101.'))
  })
})

describe('an import without checks: the progress an earlier session saved', () => {
  it('goes on at the saved row and carries the counts of the old window over', async () => {
    seed(people())
    const user = await startImport()
    await answerQuestion(user, 'Resume')
    await finished()

    expect(addresses().map((batch) => batch[0])).toEqual(['player101@example.test', 'player201@example.test'])
    // 80 + 98 + 48 added, 5 failed, 15 + 4 refused.
    expect(screen.getByTestId('step-add')).toHaveTextContent('226 added or updated')
    expect(screen.getByTestId('step-add')).toHaveTextContent('Not added: 24, listed below')
    expect(screen.getByTestId('resumed')).toHaveTextContent('This upload was resumed')
    expect(screen.getByTestId('resumed')).toHaveTextContent('from line 102 of the uploaded file on')
    expect(screen.getByTestId('resumed')).toHaveTextContent('Not added before that: 20. They are counted, but not in the list or the download.')
    await user.click(screen.getByTestId('download-not-added'))
    expect(downloaded().map((row) => row.row)).toEqual([102, 103, 202, 203])
  })

  it('says that the counts start at the resume when the saved progress had none', async () => {
    seed(people(), { successCount: undefined, failureCount: undefined, rejectedCount: undefined, countsComplete: undefined })
    const user = await startImport()
    await answerQuestion(user, 'Resume')
    await finished()
    expect(screen.getByTestId('step-add')).toHaveTextContent('146 added or updated')
    expect(screen.getByTestId('resumed')).toHaveTextContent('no complete counts, so the counts here also start at line 102.')
    expect(screen.getByTestId('resumed')).not.toHaveTextContent('Not added before that')
  })

  it('asks before anything is sent, and the Escape key does not answer; Start New starts from the first row', async () => {
    const confirm = vi.spyOn(Modal, 'confirm')
    seed(people())
    const user = await startImport()
    await waitFor(() => expect(resumeQuestion()).toBeDefined())
    // jsdom does not pass the key on to the box, so its setting is read; the browser test presses the key.
    expect(confirm.mock.calls.at(-1)?.[0]).toMatchObject({ title: 'Resume Previous Upload', keyboard: false, maskClosable: false })
    confirm.mockRestore()
    await settle()
    expect(resumeQuestion()).toBeDefined()
    expect(batchImport).not.toHaveBeenCalled()
    expect(saved()?.currentRow).toBe(100)
    await answerQuestion(user, 'Start New')
    await finished()
    expect(addresses()[0][0]).toBe('player1@example.test')
    expect(screen.getByTestId('step-add')).toHaveTextContent('244 added or updated')
  })

  it('offers it for the same lists in another order, and goes on into the lists of the page', async () => {
    seed(people(), { selectedListIds: ['list-1', 'list-2'] })
    const user = await startImport(people(), ['Kanga VIP', 'Kanga players'])
    await answerQuestion(user, 'Resume')
    await finished()
    expect(batchImport).toHaveBeenCalledTimes(2)
    expect(requests()[0].subscribe_to_lists).toEqual(['list-2', 'list-1'])
    expect(screen.getByTestId('step-add')).toHaveTextContent('Added to the lists')
  })

  it('writes numbers and a fingerprint after every batch, never an address or a name', async () => {
    vi.mocked(localStorage.setItem).mockClear()
    await startImport()
    await finished()
    const written = vi
      .mocked(localStorage.setItem)
      .mock.calls.filter(([key]) => key === KEY)
      .map(([, value]) => value)
    expect(written).toHaveLength(2)
    for (const value of written) {
      expect(value).not.toContain('@')
      expect(value).not.toContain('Player1')
    }
    expect(JSON.parse(written[1])).toEqual({
      fileName: FILE,
      currentRow: 200,
      totalRows: 250,
      currentBatch: 2,
      totalBatches: 3,
      mappings: MATCHES,
      selectedListIds: ['list-1'],
      timestamp: expect.any(Number),
      fingerprint: contentFingerprint(HEADERS, people()),
      successCount: 196,
      failureCount: 0,
      rejectedCount: 4,
      countsComplete: true
    })
  })

  it.each<[string, () => Record<string, unknown>]>([
    ['for other lists', () => ({ selectedListIds: ['list-2'] })],
    ['for other rows, as many of them', () => ({ fingerprint: contentFingerprint(HEADERS, people().map(([email, name]) => [`x${email}`, name])) })],
    ['with other matches', () => ({ mappings: { email: 'email' } })],
    ['without a fingerprint', () => ({ fingerprint: undefined })],
    ['more than 7 days ago', () => ({ timestamp: Date.now() - 8 * 24 * 60 * 60 * 1000 })]
  ])('does not offer progress saved %s: it starts at row 1 with the choices of the page', async (_, extra) => {
    seed(people(), extra())
    await startImport()
    await finished()
    expect(resumeQuestion()).toBeUndefined()
    expect(batchImport).toHaveBeenCalledTimes(3)
    expect(requests()[0].contacts[0]).toEqual({ email: 'player1@example.test', first_name: 'Player1' })
    expect(requests().every((request) => request.subscribe_to_lists?.join() === 'list-1')).toBe(true)
    expect(localStorage.getItem(KEY)).toBeNull()
  })

  it('never offers the progress of a paste, not even for the same addresses, and does not promise it either', async () => {
    const key = 'csv_upload_progress_ws1_Pasted addresses'
    const pasted = [['qa+a@example.test'], ['qa+b@example.test']]
    localStorage.setItem(
      key,
      JSON.stringify({
        fileName: 'Pasted addresses',
        currentRow: 1,
        totalRows: 2,
        currentBatch: 1,
        totalBatches: 1,
        mappings: { email: 'email' },
        selectedListIds: [],
        timestamp: Date.now(),
        fingerprint: contentFingerprint(['email'], pasted)
      })
    )
    batchImport.mockImplementation(() => new Promise(() => {}))
    const user = userEvent.setup()
    renderPage()
    await user.click(await screen.findByText('Paste addresses'))
    fireEvent.change(screen.getByTestId('paste-addresses'), { target: { value: pasted.join('\n') } })
    await waitFor(() => expect(screen.getByTestId('paste-count')).toHaveTextContent('2 addresses read'), { timeout: 3000 })
    await pressStart(user)
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(1))
    expect(resumeQuestion()).toBeUndefined()
    expect(addresses()).toEqual([['qa+a@example.test', 'qa+b@example.test']])
    expect(localStorage.getItem(key)).toBeNull()
    expect(screen.getByTestId('keep-open')).not.toHaveTextContent('choose the same file')
  })
})

describe('an import without checks: leaving the page', () => {
  /** True when the browser is told to ask before the tab is closed or reloaded. */
  const asksToClose = () => {
    const event = new Event('beforeunload', { cancelable: true })
    act(() => void window.dispatchEvent(event))
    return event.defaultPrevented
  }
  const leaveQuestion = () => screen.findByText('Leave and stop this import?')

  it('asks for a link of the console: Stay goes on, Leave stops and keeps the progress', async () => {
    const release = holdBatches(2)
    const user = await startImport()
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(2))
    await user.click(screen.getByText('Menu entry'))
    await leaveQuestion()
    expect(screen.getByText(/to go on from row 101\.$/, { selector: '.ant-modal-body p' })).toBeInTheDocument()
    expect(screen.queryByText('The history of imports')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Stay on this page' }))
    expect(screen.getByTestId('run-state')).toHaveTextContent('Running')

    await user.click(screen.getByText('Menu entry'))
    await leaveQuestion()
    await user.click(screen.getByRole('button', { name: 'Leave and stop it' }))
    expect(await screen.findByText('The history of imports')).toBeInTheDocument()
    await release(2)
    await waitFor(() => expect(saved()?.currentRow).toBe(200))
    await settle()
    expect(batchImport).toHaveBeenCalledTimes(2)
  })

  it('has the browser ask before the tab is closed or reloaded, running and paused, and not any more once cancelled', async () => {
    holdBatches(2)
    const user = userEvent.setup()
    renderPage()
    await choose(user, people(), [])
    expect(asksToClose()).toBe(false)
    await pressStart(user)
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(2))
    expect(asksToClose()).toBe(true)
    await user.click(screen.getByTestId('pause-import'))
    expect(asksToClose()).toBe(true)
    await user.click(screen.getByTestId('cancel-import'))
    expect(asksToClose()).toBe(false)
    await user.click(screen.getByText('Menu entry'))
    expect(await screen.findByText('The history of imports')).toBeInTheDocument()
  })

  it('asks for a link while it is paused, and nothing once it is finished', async () => {
    const release = holdBatches(1)
    const user = await startImport()
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(1))
    await user.click(screen.getByTestId('pause-import'))
    await user.click(screen.getByText('Menu entry'))
    await leaveQuestion()
    await user.click(screen.getByRole('button', { name: 'Stay on this page' }))
    await release(1)
    await user.click(screen.getByTestId('resume-import'))
    await finished()
    expect(asksToClose()).toBe(false)
    await user.click(screen.getByText('Menu entry'))
    expect(await screen.findByText('The history of imports')).toBeInTheDocument()
  })

  it('goes where the person was going when the import ends while the question is open', async () => {
    const release = holdBatches(3)
    const user = await startImport()
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(3))
    await user.click(screen.getByText('Menu entry'))
    await leaveQuestion()
    await release(3)
    expect(await screen.findByText('The history of imports')).toBeInTheDocument()
  })

  it('does not hold up the way to the sign-in page when the session has ended', async () => {
    holdBatches(2)
    const user = await startImport()
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(2))
    localStorage.removeItem('auth_token')
    expect(asksToClose()).toBe(false)
    await user.click(screen.getByText('Menu entry'))
    expect(await screen.findByText('The history of imports')).toBeInTheDocument()
  })
})
