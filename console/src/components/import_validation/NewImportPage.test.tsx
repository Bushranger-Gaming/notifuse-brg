import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { message } from 'antd'
import { NewImportPage } from './NewImportPage'
import { counts, job, status } from './fixtures'
import type { EmailValidationStageResult, EmailValidationStatusBlock } from '../../services/api/emailValidation'

const stage = vi.fn()
const getStatus = vi.fn()
const testConnection = vi.fn()
const listJobs = vi.fn()
const navigate = vi.fn()
const openDrawerWithFile = vi.fn()

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ workspaceId: 'ws1' }),
  useNavigate: () => navigate,
  Link: ({ children, to, params }: { children: React.ReactNode; to: string; params: Record<string, string> }) => (
    <a href={to.replace('$workspaceId', params.workspaceId).replace('$section', params.section ?? '')}>{children}</a>
  )
}))
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({
    workspaces: [
      {
        id: 'ws1',
        settings: { timezone: 'Australia/Brisbane' },
        integrations: [{ id: 'int-1', type: 'email_validation', name: 'Email validation' }]
      }
    ]
  })
}))
vi.mock('../../services/api/emailValidation', () => ({
  getEmailValidationStatus: (...args: unknown[]) => getStatus(...args),
  listEmailValidationJobs: (...args: unknown[]) => listJobs(...args),
  testEmailValidationConnection: (...args: unknown[]) => testConnection(...args)
}))
vi.mock('../../services/api/contacts', () => ({
  contactsApi: { stageVerifiedImport: (...args: unknown[]) => stage(...args) }
}))
vi.mock('../../services/api/list', () => ({
  listsApi: {
    list: async () => ({
      lists: [
        { id: 'list-cold', name: 'Kanga cold – Dec' },
        { id: 'list-players', name: 'Kanga players' }
      ]
    })
  }
}))
vi.mock('../contacts/ContactsCsvUploadProvider', () => ({
  useContactsCsvUpload: () => ({ openDrawerWithFile })
}))

const CSV = [
  'email,first_name,last_name,country,source',
  'qa+cold0001@example.test,Ava,Reed,AU,dec-cold',
  'qa+cold0002@example.test,Noah,Cole,AU,dec-cold',
  'qa+cold0003@example.test,Mia,Lane,NZ,dec-cold'
].join('\n')

function split(overrides: Partial<EmailValidationStageResult> = {}): EmailValidationStageResult {
  return {
    dry_run: true,
    content_hash: 'abc',
    total_rows: 3,
    new_rows: 3,
    already_in_job: 0,
    duplicates_in_file: 0,
    unusable: 0,
    ...overrides
  }
}

/** The server answers a dry run with the split and a real start with the job. */
function answerStage(dry: EmailValidationStageResult = split()) {
  stage.mockImplementation(async (params: { dry_run?: boolean; name?: string }) =>
    params.dry_run
      ? dry
      : { ...dry, dry_run: false, job_id: 'job-new', job: job({ id: 'job-new', name: params.name ?? 'Upload' }) }
  )
}

function renderPage(block: EmailValidationStatusBlock | Error = status()) {
  if (block instanceof Error) getStatus.mockRejectedValue(block)
  else getStatus.mockResolvedValue(block)
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <NewImportPage />
    </QueryClientProvider>
  )
}

async function chooseFile(content = CSV, name = 'cold-batch-dec.csv') {
  const user = userEvent.setup()
  const input = await waitFor(() => {
    const found = document.querySelector('input[type="file"]') as HTMLInputElement | null
    expect(found).not.toBeNull()
    return found as HTMLInputElement
  })
  await user.upload(input, new File([content], name, { type: 'text/csv' }))
  return user
}

beforeEach(() => {
  stage.mockReset()
  getStatus.mockReset()
  testConnection.mockReset()
  listJobs.mockReset()
  navigate.mockReset()
  openDrawerWithFile.mockReset()
  vi.mocked(message.success).mockClear()
  vi.mocked(message.error).mockClear()
  listJobs.mockResolvedValue([])
  answerStage()
})
afterEach(() => {
  vi.useRealTimers()
})

describe('NewImportPage: the page', () => {
  it('opens on the File step with Cold (verified) chosen and Start waiting for a file', async () => {
    renderPage()

    expect(screen.getByRole('heading', { level: 1, name: 'New import' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Imports' })).toHaveAttribute('href', '/console/workspace/ws1/contacts/import')
    expect(screen.getByTestId('file-dropzone')).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /Cold \(verified\)/ })).toBeChecked()
    expect(screen.getByRole('radio', { name: /Warm \/ known/ })).not.toBeChecked()
    expect(screen.getByTestId('start-import')).toBeDisabled()
    expect(screen.getByTestId('start-hint')).toHaveTextContent('Choose a file or paste addresses to start.')
    // No file, so no stage call: the dry run needs addresses.
    expect(stage).not.toHaveBeenCalled()
  })

  it('says what the cold import does to each address, with no pace or duration of its own', async () => {
    const { container } = renderPage()

    expect(screen.getByText('Free rules')).toBeInTheDocument()
    expect(screen.getByText('Mailbox probe')).toBeInTheDocument()
    expect(screen.getByText('Inserted or rejected')).toBeInTheDocument()
    expect(screen.getByText('Already delivered')).toBeInTheDocument()
    // Contacts at a provider the checker cannot judge are added, marked not checked.
    expect(screen.getByText(/Addresses at a mail provider we cannot check, such as Yahoo, are added and marked not checked/)).toBeInTheDocument()
    expect(container.textContent).not.toMatch(/per minute|an hour|Expected time|of checking/i)
  })
})

describe('NewImportPage: reading a file', () => {
  it('shows what was read and matches the columns on its own, with the first values of each', async () => {
    renderPage()
    await chooseFile()

    const chosen = await screen.findByTestId('file-chosen')
    expect(chosen).toHaveTextContent('cold-batch-dec.csv')
    expect(chosen).toHaveTextContent('3 rows')
    expect(chosen).toHaveTextContent('header row found')

    const rows = screen.getByTestId('match-columns')
    expect(within(rows).getByTestId('match-row-email')).toHaveTextContent('qa+cold0001@example.test, qa+cold0002@example.test')
    // The email column is matched without asking.
    expect(within(screen.getByTestId('match-row-email')).getByRole('combobox')).toHaveAccessibleName('Goes to for the column email')
    expect(screen.getByTestId('match-row-first_name')).toHaveTextContent('Ava, Noah')
  })

  it('asks the server for the split with the addresses only, before anything is staged', async () => {
    renderPage()
    await chooseFile()

    await waitFor(() => expect(stage).toHaveBeenCalledTimes(1))
    expect(stage).toHaveBeenCalledWith({
      workspace_id: 'ws1',
      contacts: [
        { email: 'qa+cold0001@example.test' },
        { email: 'qa+cold0002@example.test' },
        { email: 'qa+cold0003@example.test' }
      ],
      dry_run: true
    })
    expect(await screen.findByTestId('this-import')).toHaveTextContent('3 addresses will be checked')
  })

  it('says a file with no rows, an Excel file and a file with no email column cannot be imported', async () => {
    renderPage()
    await chooseFile('', 'empty.csv')
    expect(await screen.findByTestId('file-problem-empty')).toHaveTextContent('This file has no rows')
    expect(screen.getByTestId('start-import')).toBeDisabled()
  })

  it('refuses an Excel file with what to do about it', async () => {
    renderPage()
    await chooseFile('x', 'cold-batch.xlsx')
    const problem = await screen.findByTestId('file-problem-excel')
    expect(problem).toHaveTextContent('This is not a CSV file')
    expect(problem).toHaveTextContent('cold-batch.xlsx is an Excel file. Save it as CSV (comma separated) and upload it again.')
    expect(screen.getByTestId('start-import')).toBeDisabled()
  })

  it('says when no column looks like an email address, and leaves Start disabled', async () => {
    renderPage()
    await chooseFile('id,name,city\n1,Ava,Perth\n2,Noah,Hobart')
    const problem = await screen.findByTestId('file-problem-no-email')
    expect(problem).toHaveTextContent('No column looks like an email address')
    expect(problem).toHaveTextContent('None of the 3 columns holds addresses.')
    expect(screen.getByTestId('start-import')).toBeDisabled()
    expect(stage).not.toHaveBeenCalled()
  })

  it('reads pasted addresses as a one-column file', async () => {
    renderPage()
    const user = userEvent.setup()
    await user.click(screen.getByText('Paste addresses'))
    await user.type(screen.getByTestId('paste-addresses'), 'qa+a@example.test{enter}qa+b@example.test')

    await waitFor(() => expect(screen.getByTestId('paste-count')).toHaveTextContent('2 addresses read'), { timeout: 3000 })
    await waitFor(() => expect(stage).toHaveBeenCalledWith(expect.objectContaining({ dry_run: true, contacts: [{ email: 'qa+a@example.test' }, { email: 'qa+b@example.test' }] })))
  })
})

describe('NewImportPage: addresses an import already holds', () => {
  it('says how many are already in an import, and leaves them out unless asked', async () => {
    answerStage(split({ total_rows: 5, new_rows: 1, already_in_job: 4 }))
    renderPage()
    const user = await chooseFile()

    const notice = await screen.findByTestId('notice-already-in-job')
    expect(notice).toHaveTextContent('4 of 5 addresses are already in an import')
    expect(screen.getByRole('radio', { name: /Import only the 1 new addresses/ })).toBeChecked()
    expect(screen.getByTestId('start-import')).toHaveTextContent('Start import (1 address)')

    await user.click(screen.getByRole('radio', { name: /Import all 5 anyway/ }))
    expect(screen.getByTestId('start-import')).toHaveTextContent('Start import (5 addresses)')
    // The choice is made here; the server is not asked again for it.
    expect(stage).toHaveBeenCalledTimes(1)
  })

  it('says the file was already imported, and offers to open that import or import anyway', async () => {
    listJobs.mockResolvedValue([
      job({ id: 'earlier', name: 'cold-batch-3.csv', created_by: 'adrian@example.test', created_at: '2026-12-09T22:00:00Z', list_ids: ['list-cold'], counts: counts({ total: 3, inserted: 2250 }) })
    ])
    answerStage(
      split({
        new_rows: 0,
        already_in_job: 3,
        same_file_job: { id: 'earlier', name: 'cold-batch-3.csv', state: 'finished', created_at: '2026-12-09T22:00:00Z' }
      })
    )
    renderPage()
    const user = await chooseFile()

    const notice = await screen.findByTestId('notice-same-file')
    expect(notice).toHaveTextContent('This file was already imported')
    await waitFor(() => expect(notice).toHaveTextContent('cold-batch-3.csv has the same content as an import started on Thu 10 Dec by adrian (2,250 added to Kanga cold – Dec).'))
    // Every address is already held: nothing to start until the person says otherwise.
    expect(screen.getByTestId('start-import')).toBeDisabled()

    await user.click(within(notice).getByRole('button', { name: 'Import anyway' }))
    expect(screen.getByTestId('start-import')).toBeEnabled()
    expect(screen.getByTestId('start-import')).toHaveTextContent('Start import (3 addresses)')

    await user.click(within(notice).getByRole('button', { name: 'Open that import' }))
    expect(navigate).toHaveBeenCalledWith({ to: '/console/workspace/$workspaceId/contacts/import', params: { workspaceId: 'ws1' } })
  })

  it('counts the addresses of earlier imports that are checked first, and the rows that cannot be used', async () => {
    listJobs.mockResolvedValue([job({ id: 'busy', state: 'running', counts: counts({ total: 500, staged: 480, unknown_retrying: 20 }) })])
    answerStage(split({ unusable: 2 }))
    renderPage()
    await chooseFile()

    const panel = await screen.findByTestId('this-import')
    await waitFor(() => expect(panel).toHaveTextContent('500 addresses of earlier imports are checked first.'))
    expect(panel).toHaveTextContent('2 rows have no usable address and are rejected.')
  })

  it('says the file could not be checked against earlier imports, and does not start', async () => {
    stage.mockRejectedValue(new Error('a request carries at most 250000 addresses'))
    renderPage()
    await chooseFile()

    expect(await screen.findByTestId('dry-run-error')).toHaveTextContent('a request carries at most 250000 addresses')
    expect(screen.getByTestId('start-import')).toBeDisabled()
  })
})

describe('NewImportPage: starting a cold import', () => {
  it('stages the whole file in a job named after it, in the chosen list, and shows it under Imports', async () => {
    renderPage()
    const user = await chooseFile()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    await user.click(within(screen.getByTestId('list-select')).getByRole('combobox'))
    await user.click(await screen.findByText('Kanga cold – Dec', { selector: '.ant-select-item-option-content' }))
    await user.click(screen.getByTestId('start-import'))

    await waitFor(() => expect(stage).toHaveBeenCalledTimes(2))
    const started = stage.mock.calls[1][0]
    expect(started).toMatchObject({
      workspace_id: 'ws1',
      name: 'cold-batch-dec.csv',
      subscribe_to_lists: ['list-cold'],
      import_all_anyway: false
    })
    expect(started.dry_run).toBeUndefined()
    expect(started.contacts).toHaveLength(3)
    expect(started.contacts[0]).toEqual({
      email: 'qa+cold0001@example.test',
      first_name: 'Ava',
      last_name: 'Reed',
      country: 'AU'
    })
    await waitFor(() => expect(navigate).toHaveBeenCalledWith({ to: '/console/workspace/$workspaceId/contacts/import', params: { workspaceId: 'ws1' } }))
    expect(message.success).toHaveBeenCalledWith('Import started: cold-batch-dec.csv')
  })

  it('imports everything when asked to, and says so to the server', async () => {
    answerStage(split({ total_rows: 5, new_rows: 1, already_in_job: 4 }))
    renderPage()
    const user = await chooseFile()
    await user.click(await screen.findByRole('radio', { name: /Import all 5 anyway/ }))
    await user.click(screen.getByTestId('start-import'))

    await waitFor(() => expect(stage).toHaveBeenCalledTimes(2))
    expect(stage.mock.calls[1][0].import_all_anyway).toBe(true)
  })

  it('shows what the server said when it does not take the import, and stays on the page', async () => {
    renderPage()
    const user = await chooseFile()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    stage.mockRejectedValue(new Error('Insufficient permissions: write access to contacts required'))
    await user.click(screen.getByTestId('start-import'))

    expect(await screen.findByText('The import could not be started')).toBeInTheDocument()
    expect(screen.getByText('Insufficient permissions: write access to contacts required')).toBeInTheDocument()
    expect(navigate).not.toHaveBeenCalled()
  })
})

describe('NewImportPage: a validator that cannot take the import', () => {
  it('blocks a cold import while the validator is switched off, and says how to start anyway', async () => {
    renderPage(status({ on: false }))
    await chooseFile()

    const blocked = await screen.findByTestId('notice-start-blocked')
    expect(blocked).toHaveTextContent('Cold (verified) cannot start: the validator is switched off')
    expect(blocked).toHaveTextContent('or choose Warm / known to add the addresses without checks')
    expect(screen.getByTestId('validator-block')).toHaveTextContent('Reacher is switched off')
    expect(screen.getByTestId('start-import')).toBeDisabled()
    expect(screen.getByTestId('start-hint')).toHaveTextContent('Start unlocks as soon as the validator is on and a test succeeds.')
    // Switched off: a test cannot help, so there is none to press.
    expect(screen.queryByTestId('test-connection')).not.toBeInTheDocument()
  })

  it('blocks a cold import while the validator does not answer, and offers Test connection', async () => {
    renderPage(status({ reachable: false, last_test: { at: '2026-12-11T04:11:00Z', ok: false, error: 'Unreachable' } }))
    await chooseFile()

    expect(await screen.findByTestId('notice-start-blocked')).toHaveTextContent('Cold (verified) cannot start: Reacher did not answer the last test')
    expect(screen.getByTestId('validator-block')).toHaveTextContent('Reacher is not answering')
    // Said in plain words; the server's own words are behind Details.
    expect(screen.getByTestId('validator-block')).toHaveTextContent("Last test: The validator's address can't be reached")
    expect(screen.getByTestId('validator-details')).toHaveTextContent('Unreachable')
    expect(screen.getByTestId('start-import')).toBeDisabled()
    expect(screen.getByTestId('start-hint')).toHaveTextContent('Start unlocks as soon as a test connection succeeds.')
  })

  it('says a refused token and a raw resolver error in plain words, and keeps the raw text behind Details', async () => {
    const raw = 'the probe could not be reached: dial tcp: lookup validator.invalid on 127.0.0.11:53: no such host'
    renderPage(status({ reachable: false, reachable_error: raw, last_test: undefined }))
    await chooseFile()

    const block = await screen.findByTestId('validator-block')
    await waitFor(() => expect(block).toHaveTextContent("The validator's address can't be reached"))
    // The raw text is in the page, behind a closed Details control, and not in the visible sentence.
    const details = screen.getByTestId('validator-details')
    expect(details.tagName).toBe('DETAILS')
    expect(details).not.toHaveAttribute('open')
    expect(details).toHaveTextContent('dial tcp')
    const visible = block.cloneNode(true) as HTMLElement
    visible.querySelector('details')?.remove()
    expect(visible.textContent).not.toMatch(/dial tcp|no such host/)
  })

  it('says a refused access token in plain words', async () => {
    renderPage(status({ reachable: undefined, last_test: { at: '2026-12-11T04:11:00Z', ok: false, error: 'Access token rejected' } }))
    await chooseFile()

    expect(await screen.findByTestId('validator-block')).toHaveTextContent('Last test: The validator refused the access token')
    expect(screen.getByTestId('validator-details')).toHaveTextContent('Access token rejected')
  })

  it('tests the stored integration and reads the status again, so Start can unlock', async () => {
    renderPage(status({ reachable: false }))
    const user = await chooseFile()
    const test = await screen.findByTestId('test-connection')
    // The checker answers from now on: the test succeeds and the status read after it is good.
    testConnection.mockResolvedValue({ reachable: true, status: 'safe', duration_ms: 120, test_address: 'qa@example.test' })
    getStatus.mockResolvedValue(status())

    await user.click(test)

    await waitFor(() => expect(testConnection).toHaveBeenCalledWith({ workspace_id: 'ws1', integration_id: 'int-1' }))
    await waitFor(() => expect(message.success).toHaveBeenCalledWith('The validator answered.'))
    await waitFor(() => expect(screen.getByTestId('validator-block')).toHaveTextContent('Reacher is on and reachable'))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
  })

  it('says a test that did not reach the validator, in the server\'s words', async () => {
    testConnection.mockResolvedValue({ reachable: false, error: 'Access token rejected', error_code: 'access_rejected', duration_ms: 20, test_address: 'qa@example.test' })
    renderPage(status({ reachable: false }))
    const user = await chooseFile()

    await user.click(await screen.findByTestId('test-connection'))

    await waitFor(() => expect(message.error).toHaveBeenCalledWith('The validator refused the access token'))
  })

  it('says there is no validator set up when the workspace has no integration', async () => {
    renderPage(status({ configured: false, on: false, reachable: undefined, last_test: undefined }))
    await chooseFile()

    expect(await screen.findByTestId('notice-start-blocked')).toHaveTextContent('Cold (verified) cannot start: no email validation is set up')
    expect(screen.getByTestId('start-import')).toBeDisabled()
  })

  it('shows the validator as ready, and Start open, when it is on and answering', async () => {
    // 15:00 on 11 Dec in Brisbane: the validator's last test at 14:02 was today.
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-11T05:00:00Z'))
    renderPage(status())
    await chooseFile()

    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    const block = screen.getByTestId('validator-block')
    expect(block).toHaveTextContent('Reacher is on and reachable')
    expect(block).toHaveTextContent('Last test OK · today')
    expect(screen.queryByTestId('notice-start-blocked')).not.toBeInTheDocument()
    expect(screen.getByTestId('start-hint')).toHaveTextContent('You can close this page. The import keeps running and shows under Imports.')
  })
})

describe('NewImportPage: Warm / known', () => {
  it('is never blocked: Start opens the import of today, with the file and the matches already made', async () => {
    renderPage(status({ on: false }))
    const user = await chooseFile()
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))

    expect(screen.queryByTestId('notice-start-blocked')).not.toBeInTheDocument()
    expect(screen.getByTestId('warm-note')).toHaveTextContent('with no checks')
    expect(screen.getByTestId('start-import')).toBeEnabled()

    await user.click(screen.getByTestId('start-import'))

    expect(openDrawerWithFile).toHaveBeenCalledTimes(1)
    const [workspaceId, , file] = openDrawerWithFile.mock.calls[0]
    expect(workspaceId).toBe('ws1')
    expect(file.fileName).toBe('cold-batch-dec.csv')
    expect(file.headers).toEqual(['email', 'first_name', 'last_name', 'country', 'source'])
    expect(file.rows).toHaveLength(3)
    expect(file.mappings).toEqual({ email: 'email', first_name: 'first_name', last_name: 'last_name', country: 'country' })
    // Nothing is staged: warm adds the rows itself, as it always did. (The dry run made while
    // Cold was chosen stages nothing either.)
    expect(stage.mock.calls.filter(([request]) => !request.dry_run)).toHaveLength(0)
  })
})
