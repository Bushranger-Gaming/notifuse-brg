import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { message, Modal } from 'antd'
import Papa from 'papaparse'
import { NewImportPage } from './NewImportPage'
import { ARCHIVE_HEADERS, archiveRows } from './archiveExport'
import { counts, flow, job, status } from './fixtures'
import { forgetRuns } from './unchecked/runsInFlight'
import type { EmailValidationStageResult, EmailValidationStatusBlock } from '../../services/api/emailValidation'

const stage = vi.fn()
const getStatus = vi.fn()
const testConnection = vi.fn()
const listJobs = vi.fn()
const navigate = vi.fn()
const batchImport = vi.fn()
const listFlows = vi.fn()
// The labels the workspace gives its custom fields (Settings), set by the test.
let customLabels: Record<string, string> = {}
// The search of the page's address (`?list=<id>`), set by the test.
let linkSearch: { list?: string } = {}

vi.mock('@tanstack/react-router', () => ({
  useParams: () => ({ workspaceId: 'ws1' }),
  useSearch: () => linkSearch,
  useNavigate: () => navigate,
  useBlocker: () => ({ status: 'idle' }),
  Link: ({ children, to, params }: { children: React.ReactNode; to: string; params: Record<string, string> }) => (
    <a href={to.replace('$workspaceId', params.workspaceId).replace('$section', params.section ?? '')}>{children}</a>
  )
}))
vi.mock('../../contexts/AuthContext', () => ({
  useWorkspacePermissions: () => ({ permissions: { lists: { read: true, write: true } }, loading: false }),
  useAuth: () => ({
    workspaces: [
      {
        id: 'ws1',
        settings: { timezone: 'Australia/Brisbane', custom_field_labels: customLabels },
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
  contactsApi: {
    stageVerifiedImport: (...args: unknown[]) => stage(...args),
    batchImport: (...args: unknown[]) => batchImport(...args)
  }
}))
vi.mock('../../services/api/automation', () => ({
  automationApi: { list: (...args: unknown[]) => listFlows(...args) }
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
function answerStage(dry: EmailValidationStageResult = split(), all?: EmailValidationStageResult) {
  stage.mockImplementation(async (params: { dry_run?: boolean; name?: string; import_all_anyway?: boolean }) =>
    params.dry_run
      ? params.import_all_anyway && all
        ? all
        : dry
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
  customLabels = {}
  linkSearch = {}
  localStorage.clear()
  stage.mockReset()
  getStatus.mockReset()
  testConnection.mockReset()
  listJobs.mockReset()
  navigate.mockReset()
  forgetRuns()
  batchImport.mockReset()
  batchImport.mockImplementation(async (request: { contacts: { email: string }[] }) => ({
    operations: request.contacts.map(({ email }) => ({ email, action: 'create' })),
    rejected: []
  }))
  vi.mocked(message.success).mockClear()
  vi.mocked(message.error).mockClear()
  listJobs.mockResolvedValue([])
  listFlows.mockReset()
  listFlows.mockResolvedValue({ automations: [], total: 0, categories: [], uses_text: false })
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
    expect(screen.getByText('Mailbox check')).toBeInTheDocument()
    expect(screen.getByText('Inserted or rejected')).toBeInTheDocument()
    expect(screen.getByText('Already delivered')).toBeInTheDocument()
    // True for every provider: an unknown answer is asked once more, then the person is rejected or, at some providers, added
    // as not checked; at a provider whose checks are off everybody is added as not checked (Yahoo and Microsoft start that way).
    const card = screen.getByTestId('mode-cold')
    expect(card).toHaveTextContent('If it is still unknown, the person is rejected or, at some providers, added as not checked.')
    expect(card).toHaveTextContent('At a provider whose checks are off, everybody is added as not checked.')
    expect(card).toHaveTextContent('Yahoo and Microsoft start with their checks off.')
    expect(card).not.toHaveTextContent('Unknown is retried once, then rejected')
    expect(card).not.toHaveTextContent('Every address is checked')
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
      dry_run: true,
      existing_contacts: 'skip'
    })
    const panel = await screen.findByTestId('this-import')
    // new_rows is everybody new, not everybody who will be asked at a provider: it is said as people, not as checks.
    expect(screen.getByTestId('people-count')).toHaveTextContent('3 people are new.')
    expect(panel).not.toHaveTextContent('will be checked')
    expect(screen.getByTestId('split-provider-note')).toHaveTextContent(
      'People at a provider whose checks are off are added without a check. Yahoo and Microsoft start with their checks off. They join mixed in with the checked people. If nobody in the file can be checked, they all join at once.'
    )
    expect(screen.getByTestId('split-delivered-note')).toHaveTextContent('People we already delivered to need no check.')
  })

  it('says one new person with the singular, and leaves the notes about checks out when nobody is new', async () => {
    answerStage(split({ total_rows: 1, new_rows: 1 }))
    const { unmount } = renderPage()
    await chooseFile()
    expect(await screen.findByTestId('people-count')).toHaveTextContent('1 person is new.')
    unmount()

    stage.mockReset()
    answerStage(split({ total_rows: 3, new_rows: 0, already_in_crm: 3 }))
    renderPage()
    await chooseFile()
    expect(await screen.findByTestId('people-count')).toHaveTextContent('0 people are new.')
    expect(screen.queryByTestId('split-provider-note')).not.toBeInTheDocument()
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

describe('NewImportPage: addresses an import already holds, said in the singular for one', () => {
  it('says "The address is already in an import" for a file of one address that is held', async () => {
    answerStage(split({ total_rows: 1, new_rows: 0, already_in_job: 1 }))
    renderPage()
    await chooseFile()

    const notice = await screen.findByTestId('notice-already-in-job')
    expect(notice).toHaveTextContent('The address is already in an import')
    expect(notice.textContent).not.toMatch(/1 of 1/)
    expect(screen.getByTestId('start-import').textContent).toBe('Start import')
  })

  it('says "1 of 5 addresses is" and "the 1 that is already in an import is left out" when one of five is held', async () => {
    answerStage(split({ total_rows: 5, new_rows: 4, already_in_job: 1 }))
    renderPage()
    await chooseFile()

    const notice = await screen.findByTestId('notice-already-in-job')
    expect(notice).toHaveTextContent('1 of 5 addresses is already in an import')
    expect(notice.textContent).not.toMatch(/are already/)
    expect(screen.getByRole('radio', { name: /Import only the 4 new addresses/ })).toBeChecked()
    expect(screen.getByText('The 1 that is already in an import is left out.')).toBeInTheDocument()
  })

  it('keeps the plural for several that are held', async () => {
    answerStage(split({ total_rows: 5, new_rows: 2, already_in_job: 3 }))
    renderPage()
    await chooseFile()

    expect(await screen.findByTestId('notice-already-in-job')).toHaveTextContent('3 of 5 addresses are already in an import')
    expect(screen.getByText('The 3 that are already in an import are left out.')).toBeInTheDocument()
  })
})

describe('NewImportPage: addresses an import already holds', () => {
  it('says how many are already in an import, and leaves them out unless asked', async () => {
    answerStage(split({ total_rows: 5, new_rows: 1, already_in_job: 4 }))
    renderPage()
    const user = await chooseFile()

    const notice = await screen.findByTestId('notice-already-in-job')
    expect(notice).toHaveTextContent('4 of 5 addresses are already in an import')
    expect(screen.getByRole('radio', { name: /Import only the 1 new address(?!es)/ })).toBeChecked()
    expect(screen.getByTestId('start-import')).toHaveTextContent('Start import (1 address)')
    expect(screen.getByTestId('people-count')).toHaveTextContent('1 person is new.')
    expect(stage).toHaveBeenCalledTimes(1)
    expect(stage.mock.calls[0][0].import_all_anyway).toBeUndefined()

    await user.click(screen.getByRole('radio', { name: /Import all anyway/ }))
    // Not new_rows + already_in_job (5): the server is asked again with the flag, and its answer is what the page says.
    await waitFor(() => expect(stage).toHaveBeenCalledTimes(2))
    expect(stage.mock.calls[1][0]).toMatchObject({ dry_run: true, import_all_anyway: true, existing_contacts: 'skip' })
  })

  it('shows the answer for Import all anyway, not new plus already in an import, and keeps both answers', async () => {
    // Of the 4 an import holds, 1 is in the CRM now and 1 is suppressed: only 2 of them are imported again.
    answerStage(
      split({ total_rows: 5, new_rows: 1, already_in_job: 4 }),
      split({ total_rows: 5, new_rows: 3, already_in_job: 0, already_in_crm: 1, suppressed: 1 })
    )
    renderPage()
    const user = await chooseFile()
    await screen.findByTestId('notice-already-in-job')

    await user.click(screen.getByRole('radio', { name: /Import all anyway/ }))
    await waitFor(() => expect(screen.getByTestId('people-count')).toHaveTextContent('3 people will be imported, those already in an import included.'))
    expect(screen.getByTestId('start-import')).toHaveTextContent('Start import (3 addresses)')
    expect(screen.getByTestId('start-import')).not.toHaveTextContent('Start import (5 addresses)')
    expect(screen.getByTestId('split-in-crm')).toHaveTextContent('1 person is already in the CRM and is skipped.')
    expect(screen.getByTestId('split-suppressed')).toHaveTextContent('1 person is suppressed and is refused before any check.')
    expect(stage).toHaveBeenCalledTimes(2)

    // The choice put back, and made again: both answers are still there, nothing is asked a third time.
    await user.click(screen.getByRole('radio', { name: /Import only the 1 new address(?!es)/ }))
    expect(screen.getByTestId('people-count')).toHaveTextContent('1 person is new.')
    expect(screen.getByTestId('start-import')).toHaveTextContent('Start import (1 address)')
    await user.click(screen.getByRole('radio', { name: /Import all anyway/ }))
    expect(screen.getByTestId('people-count')).toHaveTextContent('3 people will be imported')
    expect(stage).toHaveBeenCalledTimes(2)
  })

  it('makes Start wait while Import all anyway is counted, and says so when it could not be', async () => {
    let finish: (value: EmailValidationStageResult) => void = () => {}
    stage.mockImplementation((params: { dry_run?: boolean; import_all_anyway?: boolean }) =>
      params.dry_run
        ? params.import_all_anyway
          ? new Promise<EmailValidationStageResult>((resolve) => (finish = resolve))
          : Promise.resolve(split({ total_rows: 5, new_rows: 1, already_in_job: 4 }))
        : Promise.resolve({ ...split(), dry_run: false, job_id: 'job-new', job: job({ id: 'job-new', name: 'x' }) })
    )
    renderPage()
    const user = await chooseFile()
    await screen.findByTestId('notice-already-in-job')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    await user.click(screen.getByRole('radio', { name: /Import all anyway/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeDisabled())
    expect(screen.getByTestId('start-hint')).toHaveTextContent('Counting everyone for Import all anyway.')
    // The numbers of the other choice are not left on the page as if they were this one's.
    expect(screen.queryByTestId('people-count')).not.toBeInTheDocument()

    finish(split({ total_rows: 5, new_rows: 4, already_in_job: 0, already_in_crm: 1 }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    expect(screen.getByTestId('start-import')).toHaveTextContent('Start import (4 addresses)')
  })

  it('says so, and leaves Start disabled, when Import all anyway could not be counted', async () => {
    stage.mockImplementation(async (params: { dry_run?: boolean; import_all_anyway?: boolean }) => {
      if (params.dry_run && params.import_all_anyway) throw new Error('The server did not answer')
      return split({ total_rows: 5, new_rows: 1, already_in_job: 4 })
    })
    renderPage()
    const user = await chooseFile()
    await screen.findByTestId('notice-already-in-job')

    await user.click(screen.getByRole('radio', { name: /Import all anyway/ }))
    expect(await screen.findByTestId('dry-run-all-error')).toHaveTextContent('Import all anyway could not be counted: The server did not answer')
    expect(screen.getByTestId('start-import')).toBeDisabled()
    expect(screen.getByTestId('start-hint')).toHaveTextContent('Import all anyway could not be counted.')

    // The first choice still works.
    await user.click(screen.getByRole('radio', { name: /Import only the 1 new address(?!es)/ }))
    expect(screen.queryByTestId('dry-run-all-error')).not.toBeInTheDocument()
    expect(screen.getByTestId('start-import')).toBeEnabled()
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
      }),
      split({ new_rows: 3 })
    )
    renderPage()
    const user = await chooseFile()

    const notice = await screen.findByTestId('notice-same-file')
    expect(notice).toHaveTextContent('This file was already imported')
    await waitFor(() => expect(notice).toHaveTextContent('cold-batch-3.csv has the same content as an import started on Thu 10 Dec by adrian (2,250 added to Kanga cold – Dec).'))
    // Every address is already held: nothing to start until the person says otherwise.
    await waitFor(() => expect(screen.getByTestId('start-hint')).toHaveTextContent('Nobody is left to import.'))
    expect(screen.getByTestId('start-import')).toBeDisabled()
    // With nobody left the button is just Start import, not "Start import (0 addresses)".
    expect(screen.getByTestId('start-import').textContent).toBe('Start import')
    expect(screen.getByTestId('start-hint')).toHaveTextContent(
      'Nobody is left to import. 3 addresses are already in an import. Choose Import all anyway to send them through again.'
    )

    await user.click(within(notice).getByRole('button', { name: 'Import anyway' }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    expect(screen.getByTestId('start-import')).toHaveTextContent('Start import (3 addresses)')

    await user.click(within(notice).getByRole('button', { name: 'Open that import' }))
    expect(navigate).toHaveBeenCalledWith({
      to: '/console/workspace/$workspaceId/contacts/import/jobs/$jobId',
      params: { workspaceId: 'ws1', jobId: 'earlier' }
    })
  })

  it('counts the people of earlier imports that still wait, promises no order across providers, and counts the rows that cannot be used', async () => {
    listJobs.mockResolvedValue([job({ id: 'busy', state: 'running', counts: counts({ total: 500, staged: 480, unknown_retrying: 20 }) })])
    answerStage(split({ unusable: 2 }))
    renderPage()
    await chooseFile()

    const panel = await screen.findByTestId('this-import')
    await waitFor(() =>
      expect(panel).toHaveTextContent(
        '500 people of earlier imports are still waiting. People at the same provider are checked in that order.'
      )
    )
    expect(panel).not.toHaveTextContent('are checked first')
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
    // The page of the job that was staged, not the history.
    await waitFor(() =>
      expect(navigate).toHaveBeenCalledWith({
        to: '/console/workspace/$workspaceId/contacts/import/jobs/$jobId',
        params: { workspaceId: 'ws1', jobId: 'job-new' }
      })
    )
    expect(message.success).toHaveBeenCalledWith('Import started: cold-batch-dec.csv')
  })

  it('goes to the history when the server staged nothing, because every address was already in a job', async () => {
    const dry = split({ new_rows: 0, already_in_job: 3 })
    stage.mockImplementation(async (params: { dry_run?: boolean; import_all_anyway?: boolean }) =>
      params.dry_run ? (params.import_all_anyway ? split({ new_rows: 3 }) : dry) : { ...dry, dry_run: false }
    )
    renderPage()
    const user = await chooseFileInList()

    await user.click(await screen.findByRole('radio', { name: /Import all anyway/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))

    // The dry run, the dry run with the flag, and the start.
    await waitFor(() => expect(stage).toHaveBeenCalledTimes(3))
    await waitFor(() =>
      expect(navigate).toHaveBeenCalledWith({ to: '/console/workspace/$workspaceId/contacts/import', params: { workspaceId: 'ws1' } })
    )
    expect(navigate).not.toHaveBeenCalledWith(expect.objectContaining({ to: '/console/workspace/$workspaceId/contacts/import/jobs/$jobId' }))
  })

  it('imports everything when asked to, and says so to the server', async () => {
    answerStage(split({ total_rows: 5, new_rows: 1, already_in_job: 4 }), split({ total_rows: 5, new_rows: 5 }))
    renderPage()
    const user = await chooseFileInList()
    await user.click(await screen.findByRole('radio', { name: /Import all anyway/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))

    // The dry run, the dry run with the flag, and the start.
    await waitFor(() => expect(stage).toHaveBeenCalledTimes(3))
    expect(stage.mock.calls[2][0].import_all_anyway).toBe(true)
    expect(stage.mock.calls[2][0].dry_run).toBeUndefined()
  })

  it('shows what the server said when it does not take the import, and stays on the page', async () => {
    renderPage()
    const user = await chooseFileInList()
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
    expect(blocked).toHaveTextContent('Switch it on in Email validation settings, or choose Warm / known to add the addresses without checks')
    expect(screen.getByTestId('validator-block')).toHaveTextContent('Reacher is switched off')
    expect(screen.getByTestId('start-import')).toBeDisabled()
    expect(screen.getByTestId('start-hint')).toHaveTextContent('Start unlocks as soon as the validator is on and a test succeeds.')
    // Switched off: a test cannot help, so there is none to press.
    expect(screen.queryByTestId('test-connection')).not.toBeInTheDocument()
  })

  it('blocks a cold import while the validator does not answer, and offers Test connection', async () => {
    renderPage(status({ reachable: false, last_test: { at: '2026-12-11T04:11:00Z', ok: false, error: 'Unreachable' } }))
    await chooseFile()

    const unreachableNotice = await screen.findByTestId('notice-start-blocked')
    expect(unreachableNotice).toHaveTextContent('Cold (verified) cannot start: Reacher did not answer the last test')
    // Switching on is not the advice for a test that failed: look at the address.
    expect(unreachableNotice).toHaveTextContent('Check its address in Email validation settings, or choose Warm / known to add the addresses without checks.')
    expect(unreachableNotice).not.toHaveTextContent('Switch it on')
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

    const notSetUp = await screen.findByTestId('notice-start-blocked')
    expect(notSetUp).toHaveTextContent('Cold (verified) cannot start: no email validation is set up')
    expect(notSetUp).toHaveTextContent('Set it up in Email validation settings, or choose Warm / known')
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
  it('is never blocked: Start runs the import in the page, with the file and the matches already made', async () => {
    renderPage(status({ on: false }))
    const user = await chooseFile()
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))

    expect(screen.queryByTestId('notice-start-blocked')).not.toBeInTheDocument()
    expect(screen.getByTestId('warm-note')).toHaveTextContent('with no checks')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    await user.click(screen.getByTestId('start-import'))
    await confirmDialog(user)

    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(1))
    expect(batchImport.mock.calls[0][0]).toEqual({
      workspace_id: 'ws1',
      contacts: [
        { email: 'qa+cold0001@example.test', first_name: 'Ava', last_name: 'Reed', country: 'AU' },
        { email: 'qa+cold0002@example.test', first_name: 'Noah', last_name: 'Cole', country: 'AU' },
        { email: 'qa+cold0003@example.test', first_name: 'Mia', last_name: 'Lane', country: 'NZ' }
      ],
      subscribe_to_lists: undefined
    })
    expect(screen.getByTestId('run-title')).toHaveTextContent('cold-batch-dec.csv')
    expect(screen.queryByTestId('new-import-page')).not.toBeInTheDocument()
    // Nothing is staged: warm adds the rows itself, as it always did. (The dry run made while
    // Cold was chosen stages nothing either.)
    expect(stage.mock.calls.filter(([request]) => !request.dry_run)).toHaveLength(0)
  })
})

async function chooseLists(user: ReturnType<typeof userEvent.setup>, ...labels: string[]) {
  await user.click(within(screen.getByTestId('list-select')).getByRole('combobox'))
  for (const label of labels) {
    await user.click(await screen.findByText(label, { selector: '.ant-select-item-option-content' }))
  }
  await user.keyboard('{Escape}')
}

/** Presses Start import in the confirmation that a warm import, and an import into no list, open before they start. */
async function confirmDialog(user: ReturnType<typeof userEvent.setup>) {
  const dialog = await screen.findByRole('dialog')
  // A list from the archive is sent back to the checks; adding it without is the other button.
  const go = within(dialog).queryByRole('button', { name: 'Start import' }) ?? within(dialog).getByRole('button', { name: 'Add without checking' })
  await user.click(go)
}

/** A file, with a list chosen: a cold import into a list starts without a confirmation of its own. */
async function chooseFileInList(content?: string, name?: string) {
  const user = await chooseFile(content, name)
  await chooseLists(user, 'Kanga players')
  return user
}

const FLOWS = [
  flow('Cold campaign', 'live', { event_kind: 'list.subscribed', list_id: 'list-cold' }),
  flow('Cross-sell', 'paused', { event_kind: 'list.subscribed', list_id: 'list-players' }),
  flow('Welcome draft', 'draft', { event_kind: 'list.subscribed', list_id: 'list-cold' }),
  flow('Segment flow', 'live', { event_kind: 'segment.joined', segment_id: 's1' }),
  flow('Elsewhere', 'live', { event_kind: 'list.subscribed', list_id: 'list-elsewhere' })
]

describe('NewImportPage: the flows an import starts', () => {
  it('names the live flow of a chosen list, the paused flow of another, a draft and a flow that may start', async () => {
    listFlows.mockResolvedValue({ automations: FLOWS, total: FLOWS.length, categories: [], uses_text: false })
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga cold – Dec', 'Kanga players')

    const live = await screen.findByTestId('flows-live')
    expect(live).toHaveTextContent('A live flow starts from this import')
    expect(live).toHaveTextContent('Cold campaign')
    expect(live).toHaveTextContent('Live')
    expect(live).toHaveTextContent('when someone joins Kanga cold – Dec')
    expect(live).toHaveTextContent("People join as they're checked, so people will get emails because of this import.")
    expect(live).toHaveTextContent('A flow can have its own conditions, so not everyone added will get it.')
    expect(live).not.toHaveTextContent('Cross-sell')
    // A paused flow is named apart, and says what it means for the people added now.
    expect(screen.getByTestId('flows-paused')).toHaveTextContent("Cross-sell is paused: people added now won't get it.")
    expect(screen.getByTestId('flows-drafts')).toHaveTextContent('Welcome draft is a draft: it starts nobody.')
    // A flow on a segment may start; one on a list that was not chosen is not mentioned at all.
    expect(screen.getByTestId('flows-may')).toHaveTextContent("May also start: Segment flow. Whether they start depends on who is already in the CRM and on segments, so this can't be predicted exactly.")
    expect(screen.getByTestId('flows-preview')).not.toHaveTextContent('Elsewhere')
    expect(screen.queryByTestId('flows-none')).not.toBeInTheDocument()
  })

  it('finds a flow on only one of several chosen lists', async () => {
    listFlows.mockResolvedValue({ automations: FLOWS, total: FLOWS.length, categories: [], uses_text: false })
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga players')

    // Only the paused flow of the players list; the live flow of the cold list is not this import's.
    expect(await screen.findByTestId('flows-paused')).toHaveTextContent('Cross-sell is paused')
    expect(screen.queryByTestId('flows-live')).not.toBeInTheDocument()
  })

  it('says no flow starts when nothing is triggered by these lists, never leaves it blank', async () => {
    listFlows.mockResolvedValue({ automations: [FLOWS[4]], total: 1, categories: [], uses_text: false })
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga cold – Dec')

    expect(await screen.findByTestId('flows-none')).toHaveTextContent('No flow starts from these lists.')
    expect(screen.queryByTestId('flows-failed')).not.toBeInTheDocument()
  })

  it('starts a flow triggered by a contact being created even before a list is chosen', async () => {
    listFlows.mockResolvedValue({
      automations: [flow('Welcome everyone', 'live', { event_kind: 'contact.created' })],
      total: 1,
      categories: [],
      uses_text: false
    })
    renderPage()
    await chooseFile()

    const live = await screen.findByTestId('flows-live')
    expect(live).toHaveTextContent('Welcome everyone')
    expect(live).toHaveTextContent('when a contact is created')
  })

  it('says the flows could not be loaded, never "no flow starts", and asks to confirm before Start unlocks', async () => {
    listFlows.mockRejectedValue(new Error('Insufficient permissions: read access to automations required'))
    renderPage()
    const user = await chooseFile()

    const failed = await screen.findByTestId('flows-failed')
    expect(failed).toHaveTextContent('The flows could not be loaded')
    expect(failed).toHaveTextContent('Flows may start from this import and this page cannot tell which. Check Automations before you start.')
    expect(screen.queryByTestId('flows-none')).not.toBeInTheDocument()
    expect(screen.queryByText('No flow starts from these lists.')).not.toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('start-hint')).toHaveTextContent('Confirm above that you want to start without seeing the flows.'))
    expect(screen.getByTestId('start-import')).toBeDisabled()

    await user.click(screen.getByRole('checkbox', { name: /start the import without seeing the flows/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
  })

  it('asks the server for the flows again when told to try again', async () => {
    listFlows.mockRejectedValueOnce(new Error('boom'))
    renderPage()
    await chooseFile()
    const user = userEvent.setup()
    await user.click(await within(await screen.findByTestId('flows-failed')).findByRole('button', { name: 'Try again' }))

    await waitFor(() => expect(listFlows).toHaveBeenCalledTimes(2))
    expect(await screen.findByTestId('flows-none')).toBeInTheDocument()
  })

  it('names the live flows again in a confirmation before the import starts, and starts only after it', async () => {
    listFlows.mockResolvedValue({ automations: FLOWS, total: FLOWS.length, categories: [], uses_text: false })
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga cold – Dec')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    await user.click(screen.getByTestId('start-import'))

    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByTestId('confirm-live')).toHaveTextContent('These live flows start for the people this import adds: Cold campaign. People will get emails because of it.')
    expect(within(dialog).getByTestId('confirm-may')).toHaveTextContent('May also start: Segment flow.')
    // Nothing has been staged yet: only the dry run.
    expect(stage.mock.calls.filter(([request]) => !request.dry_run)).toHaveLength(0)

    await user.click(within(dialog).getByRole('button', { name: 'Start import' }))
    await waitFor(() => expect(stage.mock.calls.filter(([request]) => !request.dry_run)).toHaveLength(1))
    expect(stage.mock.calls.find(([request]) => !request.dry_run)?.[0].subscribe_to_lists).toEqual(['list-cold'])
  })

  it('does not stop to confirm when no live flow starts', async () => {
    listFlows.mockResolvedValue({ automations: [FLOWS[1]], total: 1, categories: [], uses_text: false })
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga players')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    await user.click(screen.getByTestId('start-import'))

    await waitFor(() => expect(stage.mock.calls.filter(([request]) => !request.dry_run)).toHaveLength(1))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('says "this list" for one list and "these lists" once several are chosen, everywhere the page speaks of it', async () => {
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga cold – Dec')

    expect(screen.getByText('Contacts that pass are added to this list. Rejected addresses are not added anywhere.')).toBeInTheDocument()
    expect(screen.getByTestId('existing-contacts')).toHaveTextContent('not added to the list.')
    expect(screen.getByTestId('mode-cold')).toHaveTextContent('before they go into the list,')

    await chooseLists(user, 'Kanga players')

    expect(screen.getByText('Contacts that pass are added to these lists. Rejected addresses are not added anywhere.')).toBeInTheDocument()
    expect(screen.getByTestId('existing-contacts')).toHaveTextContent('not added to the lists.')
    expect(screen.getByTestId('existing-contacts')).toHaveTextContent('added to the lists.')
    expect(screen.getByTestId('mode-cold')).toHaveTextContent('before they go into the lists,')
    expect(screen.queryByText('Contacts that pass are added to this list. Rejected addresses are not added anywhere.')).not.toBeInTheDocument()
  })

  it('subscribes the people who pass to every chosen list in one request', async () => {
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga cold – Dec', 'Kanga players')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))

    await waitFor(() => expect(stage.mock.calls.filter(([request]) => !request.dry_run)).toHaveLength(1))
    expect(stage.mock.calls.find(([request]) => !request.dry_run)?.[0].subscribe_to_lists).toEqual(['list-cold', 'list-players'])
  })

  it('says a warm import starts the flows as the file is read, and asks to confirm too', async () => {
    listFlows.mockResolvedValue({ automations: FLOWS, total: FLOWS.length, categories: [], uses_text: false })
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga cold – Dec')
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))

    expect(await screen.findByTestId('flows-live')).toHaveTextContent('People join as the file is read')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    const dialog = await screen.findByRole('dialog')
    expect(batchImport).not.toHaveBeenCalled()
    await user.click(within(dialog).getByRole('button', { name: 'Start import' }))
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(1))
    expect(batchImport.mock.calls[0][0].subscribe_to_lists).toEqual(['list-cold'])
  })
})

const NO_FLOWS = { automations: [], total: 0, categories: [], uses_text: false }
const WITH_LIVE = { automations: FLOWS, total: FLOWS.length, categories: [], uses_text: false }
const realStarts = () => stage.mock.calls.filter(([request]) => !request.dry_run)

describe('NewImportPage: the last word reads the flows again', () => {
  it('names a flow switched on after the page was loaded, in a confirmation, before anything is staged', async () => {
    // The first answer has no live flow; by the time Start is pressed somebody has switched one on.
    listFlows.mockResolvedValueOnce(NO_FLOWS).mockResolvedValue(WITH_LIVE)
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga cold – Dec')
    expect(await screen.findByTestId('flows-none')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    await user.click(screen.getByTestId('start-import'))

    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByTestId('confirm-live')).toHaveTextContent('Cold campaign')
    expect(listFlows).toHaveBeenCalledTimes(2)
    expect(realStarts()).toHaveLength(0)

    await user.click(within(dialog).getByRole('button', { name: 'Start import' }))
    await waitFor(() => expect(realStarts()).toHaveLength(1))
  })

  it('starts without a confirmation when the fresh answer has no live flow any more', async () => {
    listFlows.mockResolvedValueOnce(WITH_LIVE).mockResolvedValue(NO_FLOWS)
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga cold – Dec')
    expect(await screen.findByTestId('flows-live')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    await user.click(screen.getByTestId('start-import'))

    await waitFor(() => expect(realStarts()).toHaveLength(1))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('shows the button as loading while the flows are read again', async () => {
    let answer: (value: unknown) => void = () => {}
    listFlows.mockResolvedValueOnce(NO_FLOWS).mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)))
    renderPage()
    const user = await chooseFileInList()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    await user.click(screen.getByTestId('start-import'))

    await waitFor(() => expect(screen.getByTestId('start-import').className).toMatch(/ant-btn-loading/))
    expect(realStarts()).toHaveLength(0)
    answer(NO_FLOWS)
    await waitFor(() => expect(realStarts()).toHaveLength(1))
  })

  it('treats a fresh read that fails as flows that could not be loaded: no start, the tick box, and only then a start', async () => {
    listFlows.mockResolvedValueOnce(NO_FLOWS).mockRejectedValue(new Error('Insufficient permissions: read access to automations required'))
    renderPage()
    const user = await chooseFileInList()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    await user.click(screen.getByTestId('start-import'))

    // Never "no flow starts": the page says it could not read them and waits for the tick box.
    const failed = await screen.findByTestId('flows-failed')
    expect(failed).toHaveTextContent('The flows could not be loaded')
    expect(screen.queryByTestId('flows-none')).not.toBeInTheDocument()
    expect(realStarts()).toHaveLength(0)
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeDisabled())

    await user.click(screen.getByRole('checkbox', { name: /start the import without seeing the flows/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))

    await waitFor(() => expect(realStarts()).toHaveLength(1))
  })
})

describe('NewImportPage: the tick box for flows that could not be read', () => {
  it('is spent once the flows have been read: a later failure asks for it again, and starts nothing', async () => {
    listFlows
      .mockRejectedValueOnce(new Error('boom'))
      .mockResolvedValueOnce(NO_FLOWS)
      .mockRejectedValue(new Error('boom again'))
    renderPage()
    const user = await chooseFile()
    const failed = await screen.findByTestId('flows-failed')
    await user.click(screen.getByRole('checkbox', { name: /start the import without seeing the flows/ }))
    expect(screen.getByRole('checkbox', { name: /start the import without seeing the flows/ })).toBeChecked()

    // A later read works: the box is gone with the failure...
    await user.click(within(failed).getByRole('button', { name: 'Try again' }))
    expect(await screen.findByTestId('flows-none')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    // ...and the next read fails: Start asks for the tick again, it does not use the old one.
    await user.click(screen.getByTestId('start-import'))
    await screen.findByTestId('flows-failed')
    expect(screen.getByRole('checkbox', { name: /start the import without seeing the flows/ })).not.toBeChecked()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeDisabled())
    expect(screen.getByTestId('start-hint')).toHaveTextContent('Confirm above that you want to start without seeing the flows.')
    expect(realStarts()).toHaveLength(0)
  })

  it('is spent by the start it allowed', async () => {
    listFlows.mockRejectedValue(new Error('boom'))
    batchImport.mockImplementation(() => new Promise(() => {}))
    renderPage()
    const user = await chooseFile()
    await screen.findByTestId('flows-failed')
    await user.click(screen.getByRole('checkbox', { name: /start the import without seeing the flows/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    // A warm import that is cancelled goes back to the page with the file, so the box can be seen.
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await user.click(screen.getByTestId('start-import'))
    await confirmDialog(user)

    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(1))
    await user.click(screen.getByTestId('cancel-import'))
    await user.click(screen.getByTestId('back-to-file'))
    await waitFor(() => expect(screen.getByRole('checkbox', { name: /start the import without seeing the flows/ })).not.toBeChecked())
  })
})

describe('NewImportPage: leaving the page', () => {
  it('closes the confirmation when the page is left, so its Start import can not stage the file afterwards', async () => {
    listFlows.mockResolvedValue(WITH_LIVE)
    const view = renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga cold – Dec')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    const dialog = await screen.findByRole('dialog')
    const ok = within(dialog).getByRole('button', { name: 'Start import' })

    // The browser's Back button: the page goes, the question must go with it.
    view.unmount()

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument(), { timeout: 5000 })
    ok.click()
    await new Promise((resolve) => setTimeout(resolve, 100))
    expect(realStarts()).toHaveLength(0)
  })

  it('makes the confirmation do nothing when it is answered after the page is gone', async () => {
    // Even a question that stays on screen (a slow close, a copy) starts nothing once the page has gone.
    let config: { onOk?: () => unknown } | undefined
    const destroy = vi.fn()
    const spy = vi.spyOn(Modal, 'confirm').mockImplementation(((given: { onOk?: () => unknown }) => {
      config = given
      return { destroy, update: vi.fn() }
    }) as never)
    try {
      listFlows.mockResolvedValue(WITH_LIVE)
      const view = renderPage()
      const user = await chooseFile()
      await chooseLists(user, 'Kanga cold – Dec')
      await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
      await user.click(screen.getByTestId('start-import'))
      await waitFor(() => expect(config).toBeDefined())

      view.unmount()
      expect(destroy).toHaveBeenCalledTimes(1)
      await config?.onOk?.()

      expect(realStarts()).toHaveLength(0)
      expect(batchImport).not.toHaveBeenCalled()
    } finally {
      spy.mockRestore()
    }
  })

  it('asks nothing and starts nothing when the page is left while the flows are being read', async () => {
    let answer: (value: unknown) => void = () => {}
    listFlows.mockResolvedValueOnce(NO_FLOWS).mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)))
    const view = renderPage()
    await chooseFile()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await userEvent.setup().click(screen.getByTestId('start-import'))
    await waitFor(() => expect(listFlows).toHaveBeenCalledTimes(2))

    view.unmount()
    answer(WITH_LIVE)
    await new Promise((resolve) => setTimeout(resolve, 100))

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(realStarts()).toHaveLength(0)
  })

  it('does not take the person to the history when the import was started and the page has gone', async () => {
    let finish: (value: unknown) => void = () => {}
    stage.mockImplementation((request: { dry_run?: boolean; name?: string }) =>
      request.dry_run ? Promise.resolve(split()) : new Promise((resolve) => (finish = resolve))
    )
    const view = renderPage()
    await chooseFileInList()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await userEvent.setup().click(screen.getByTestId('start-import'))
    await waitFor(() => expect(realStarts()).toHaveLength(1))

    view.unmount()
    finish({ ...split(), dry_run: false, job_id: 'job-new', job: job({ id: 'job-new', name: 'cold-batch-dec.csv' }) })
    await waitFor(() => expect(message.success).toHaveBeenCalledWith('Import started: cold-batch-dec.csv'))
    await new Promise((resolve) => setTimeout(resolve, 50))

    expect(navigate).not.toHaveBeenCalled()
  })
})

describe('NewImportPage: no list chosen', () => {
  it('says the people are added to the CRM only, wherever the page spoke of the list', async () => {
    renderPage()
    const user = await chooseFile()

    expect(screen.getByText('Contacts that pass are added to the CRM only, to no list. Rejected addresses are not added anywhere.')).toBeInTheDocument()
    expect(screen.queryByText(/added to this list/)).not.toBeInTheDocument()
    const existing = screen.getByTestId('existing-contacts')
    expect(existing).toHaveTextContent('They are left alone: not checked and not changed. Only new people go through the checks.')
    expect(existing).toHaveTextContent('They go through the same steps as new people and are updated from the file.')
    expect(existing).not.toHaveTextContent(/the lists?\./)
    expect(screen.getByTestId('mode-cold')).toHaveTextContent('Addresses are checked before they are added to the CRM, except at a provider whose checks are off: those people are added and marked not checked.')

    // A list is chosen: the texts are about it again.
    await chooseLists(user, 'Kanga cold – Dec')
    expect(screen.getByText('Contacts that pass are added to this list. Rejected addresses are not added anywhere.')).toBeInTheDocument()
    expect(screen.getByTestId('mode-cold')).toHaveTextContent('before they go into the list,')
  })
})

describe('NewImportPage: a double click starts one import', () => {
  it('sends one staging request when Start is clicked twice in the same tick', async () => {
    renderPage()
    await chooseFileInList()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    const button = screen.getByTestId('start-import')

    act(() => {
      button.click()
      button.click()
    })

    await waitFor(() => expect(realStarts()).toHaveLength(1))
    // Nothing else is sent after the first has finished either.
    await new Promise((resolve) => setTimeout(resolve, 100))
    expect(realStarts()).toHaveLength(1)
  })

  it('runs the warm import once when Start is clicked twice in the same tick', async () => {
    renderPage()
    const user = await chooseFile()
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    const button = screen.getByTestId('start-import')

    act(() => {
      button.click()
      button.click()
    })
    await confirmDialog(user)

    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(1))
    await new Promise((resolve) => setTimeout(resolve, 100))
    expect(batchImport).toHaveBeenCalledTimes(1)
  })

  it('shows one confirmation for two clicks, and stages once for two clicks on its Start import', async () => {
    listFlows.mockResolvedValue(WITH_LIVE)
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga cold – Dec')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    const button = screen.getByTestId('start-import')

    act(() => {
      button.click()
      button.click()
    })

    await screen.findByRole('dialog')
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    const ok = within(screen.getByRole('dialog')).getByRole('button', { name: 'Start import' })
    act(() => {
      ok.click()
      ok.click()
    })

    await waitFor(() => expect(realStarts()).toHaveLength(1))
    await new Promise((resolve) => setTimeout(resolve, 100))
    expect(realStarts()).toHaveLength(1)
  })

  it('lets Start be pressed again after the confirmation was cancelled', async () => {
    listFlows.mockResolvedValue(WITH_LIVE)
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga cold – Dec')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    await user.click(screen.getByTestId('start-import'))
    await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    await user.click(screen.getByTestId('start-import'))

    const second = await screen.findByRole('dialog')
    await user.click(within(second).getByRole('button', { name: 'Start import' }))
    await waitFor(() => expect(realStarts()).toHaveLength(1))
  })
})

describe('NewImportPage: pasted addresses', () => {
  it('keeps a mistyped first address in the list, and sends it to the dry run', async () => {
    renderPage()
    const user = userEvent.setup()
    await user.click(screen.getByText('Paste addresses'))
    await user.type(screen.getByTestId('paste-addresses'), 'qa.typo.example.test{enter}qa+b@example.test')

    await waitFor(() => expect(screen.getByTestId('paste-count')).toHaveTextContent('2 addresses read'), { timeout: 3000 })
    await waitFor(() =>
      expect(stage).toHaveBeenCalledWith(
        expect.objectContaining({ dry_run: true, contacts: [{ email: 'qa.typo.example.test' }, { email: 'qa+b@example.test' }] })
      )
    )
  })

  it('still takes a first line that names the email column as a header', async () => {
    renderPage()
    const user = userEvent.setup()
    await user.click(screen.getByText('Paste addresses'))
    await user.type(screen.getByTestId('paste-addresses'), 'E-mail{enter}qa+a@example.test{enter}qa+b@example.test')

    await waitFor(() => expect(screen.getByTestId('paste-count')).toHaveTextContent('2 addresses read'), { timeout: 3000 })
  })
})

describe('NewImportPage: people already in the CRM', () => {
  it('leaves them alone by default, says what each choice does, and sends the choice with the dry run', async () => {
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga cold – Dec')

    const choice = await screen.findByTestId('existing-contacts')
    expect(within(choice).getByRole('radio', { name: /Skip them \(recommended\)/ })).toBeChecked()
    expect(choice).toHaveTextContent('They are left alone: not checked, not changed and not added to the list. Only new people go through the checks.')
    expect(choice).toHaveTextContent('They go through the same steps as new people, are updated from the file and added to the list.')
    await waitFor(() => expect(stage).toHaveBeenCalledTimes(1))
    expect(stage.mock.calls[0][0]).toMatchObject({ dry_run: true, existing_contacts: 'skip' })
  })

  it('asks the server for the split again when the choice changes, and starts with the chosen one', async () => {
    renderPage()
    const user = await chooseFileInList()
    await waitFor(() => expect(stage).toHaveBeenCalledTimes(1))

    await user.click(screen.getByRole('radio', { name: /Update them/ }))

    await waitFor(() => expect(stage).toHaveBeenCalledTimes(2))
    expect(stage.mock.calls[1][0]).toMatchObject({ dry_run: true, existing_contacts: 'update' })
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(stage.mock.calls.filter(([request]) => !request.dry_run)).toHaveLength(1))
    expect(stage.mock.calls.find(([request]) => !request.dry_run)?.[0].existing_contacts).toBe('update')
  })

  it('shows the people already in the CRM and the suppressed ones in the split, when the server counts them', async () => {
    answerStage(split({ already_in_crm: 7, suppressed: 2 }))
    renderPage()
    const user = await chooseFile()

    const panel = await screen.findByTestId('this-import')
    // 7 of 3 rows is most of the file: the question is open, so nothing is said about skipping yet.
    await waitFor(() => expect(panel).toHaveTextContent('7 people are already in the CRM.'))
    expect(panel).not.toHaveTextContent('and are skipped')
    expect(panel).toHaveTextContent('2 people are suppressed and are refused before any check.')
    await user.click(screen.getByRole('radio', { name: /Skip them/ }))
    await waitFor(() => expect(panel).toHaveTextContent('7 people are already in the CRM and are skipped.'))
  })

  it('words the count as updated when they are updated, and says nothing when the server counts none', async () => {
    answerStage(split({ already_in_crm: 1 }))
    renderPage()
    const user = await chooseFile()
    await user.click(await screen.findByRole('radio', { name: /Update them/ }))

    await waitFor(() => expect(screen.getByTestId('split-in-crm')).toHaveTextContent('1 person is already in the CRM and is updated.'))
    expect(screen.queryByTestId('split-suppressed')).not.toBeInTheDocument()
  })

  it('offers no choice for a warm import, which keeps its behaviour', async () => {
    renderPage()
    const user = await chooseFile()
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))

    expect(screen.queryByTestId('existing-contacts')).not.toBeInTheDocument()
  })
})

describe('NewImportPage: flows on a contact being updated', () => {
  const UPDATED = {
    automations: [flow('On update', 'live', { event_kind: 'contact.updated' })],
    total: 1,
    categories: [],
    uses_text: false
  }

  it('says a flow on a contact being updated may start when the server does not count the people already in the CRM', async () => {
    listFlows.mockResolvedValue(UPDATED)
    renderPage()
    await chooseFile()

    // The default server answer has no already_in_crm: it updates existing people whatever was chosen.
    expect(await screen.findByTestId('flows-may')).toHaveTextContent('May also start: On update.')
  })

  it('says nothing about it once the server counts them and they are skipped', async () => {
    listFlows.mockResolvedValue(UPDATED)
    answerStage(split({ already_in_crm: 3 }))
    renderPage()
    await chooseFile()

    await waitFor(() => expect(screen.queryByTestId('flows-may')).not.toBeInTheDocument())
    expect(await screen.findByTestId('flows-none')).toBeInTheDocument()
  })

  it('says it again when they are to be updated', async () => {
    listFlows.mockResolvedValue(UPDATED)
    answerStage(split({ already_in_crm: 3 }))
    renderPage()
    const user = await chooseFile()
    await user.click(await screen.findByRole('radio', { name: /Update them/ }))

    expect(await screen.findByTestId('flows-may')).toHaveTextContent('May also start: On update.')
  })
})

describe('NewImportPage: nobody is left to import', () => {
  const hint = () => screen.getByTestId('start-hint')

  it('names the real reason when everybody is already in the CRM, and what can be chosen', async () => {
    answerStage(split({ total_rows: 3, new_rows: 0, already_in_crm: 3 }))
    renderPage()
    const user = await chooseFile()

    // Everybody is known, so the question comes first; the reasons are said once Skip is chosen.
    await waitFor(() => expect(hint()).toHaveTextContent('Say above whether the 3 people already in the CRM are updated or skipped.'))
    await user.click(screen.getByRole('radio', { name: /Skip them/ }))
    await waitFor(() =>
      expect(hint()).toHaveTextContent('Nobody is left to import. 3 people are already in the CRM. Choose Update them to import the people already in the CRM.')
    )
    expect(screen.getByTestId('start-import')).toBeDisabled()
    expect(hint()).not.toHaveTextContent('already in an import')
  })

  it('names the real reason when everybody is suppressed', async () => {
    answerStage(split({ total_rows: 3, new_rows: 0, suppressed: 3 }))
    renderPage()
    await chooseFile()

    await waitFor(() => expect(hint()).toHaveTextContent('Nobody is left to import. 3 people are suppressed.'))
    expect(hint()).not.toHaveTextContent('already in an import')
    expect(hint()).not.toHaveTextContent('Choose')
  })

  it('names each reason of a mix, with its number, and the choices that apply', async () => {
    answerStage(split({ total_rows: 11, new_rows: 0, already_in_job: 2, already_in_crm: 3, suppressed: 4, unusable: 1 }))
    renderPage()
    await chooseFile()

    await waitFor(() =>
      expect(hint()).toHaveTextContent(
        'Nobody is left to import. 2 addresses are already in an import. 3 people are already in the CRM. 4 people are suppressed. 1 row has no usable address. Choose Import all anyway to send them through again. Choose Update them to import the people already in the CRM.'
      )
    )
  })

  it('does not offer Update them when it is already chosen, and says no usable address when that is all', async () => {
    answerStage(split({ total_rows: 3, new_rows: 0, already_in_crm: 3 }))
    renderPage()
    const user = await chooseFile()
    await waitFor(() => expect(hint()).toHaveTextContent('Say above whether'))
    await user.click(screen.getByRole('radio', { name: /Skip them/ }))
    await waitFor(() => expect(hint()).toHaveTextContent('Choose Update them'))

    await user.click(screen.getByRole('radio', { name: /Update them/ }))
    await waitFor(() => expect(hint()).toHaveTextContent('Nobody is left to import. 3 people are already in the CRM.'))
    expect(hint()).not.toHaveTextContent('Choose Update them')
  })

  it('says the reasons that are left after Import all anyway, from its own answer', async () => {
    answerStage(
      split({ total_rows: 5, new_rows: 0, already_in_job: 5 }),
      split({ total_rows: 5, new_rows: 0, already_in_job: 0, already_in_crm: 2, suppressed: 3 })
    )
    renderPage()
    const user = await chooseFile()
    await user.click(await screen.findByRole('radio', { name: /Import all anyway/ }))

    await waitFor(() =>
      expect(hint()).toHaveTextContent('Nobody is left to import. 2 people are already in the CRM. 3 people are suppressed.')
    )
    expect(hint()).not.toHaveTextContent('already in an import')
    expect(screen.getByTestId('start-import')).toBeDisabled()
  })
})

// ---------------------------------------------------------------------------------------------
// An archive export (the CSV download of the Metabase model): matched by itself, the rest folded
// away, the values the flows need, and the people who must not be imported left out.
// ---------------------------------------------------------------------------------------------

/** The labels Kanga gives the fields the archive and the flows use. */
const ARCHIVE_LABELS = {
  custom_string_3: 'Self-excluded',
  custom_string_4: 'Marketing allowed',
  custom_string_5: 'Account disabled',
  custom_string_6: 'Archive brand',
  custom_number_6: 'Archive deposits (A$)',
  custom_number_7: 'Archive deposit count'
}

const archiveCsv = (rows: string[][]) => Papa.unparse([ARCHIVE_HEADERS, ...rows])
const started = () => stage.mock.calls.filter(([request]) => !request.dry_run).map(([request]) => request)
const dryRuns = () => stage.mock.calls.filter(([request]) => request.dry_run).map(([request]) => request)
const chosen = (header: string) =>
  screen.getByTestId(`match-row-${header}`).querySelector('.ant-select-content')?.textContent
const allCsv = (n: number) => archiveCsv(archiveRows(n))

describe('NewImportPage: an archive export is matched by itself', () => {
  it('is matched in the first drawing of the file: no column says "Not imported" and nothing asks for the file to be fixed, not for an instant', async () => {
    customLabels = ARCHIVE_LABELS
    const drawn: string[] = []
    const watch = new MutationObserver(() => {
      const email = document.querySelector('[data-testid="match-row-EmailNormalized"] .ant-select-content')?.textContent
      if (!email) return
      const line = `${email} | ${document.querySelector('[data-testid="start-hint"]')?.textContent ?? ''}`
      if (drawn[drawn.length - 1] !== line) drawn.push(line)
    })
    watch.observe(document.body, { childList: true, subtree: true, characterData: true, attributes: true })
    renderPage()
    await chooseFile(allCsv(5), 'archive.csv')
    await waitFor(() => expect(dryRuns()).toHaveLength(1))
    watch.disconnect()

    expect(drawn.length).toBeGreaterThan(0)
    expect(drawn.filter((line) => !line.startsWith('Email |'))).toEqual([])
    expect(drawn.filter((line) => line.includes('Fix the file above'))).toEqual([])
  })

  it('matches the columns the CRM has a field for, with the real column names, without a click', async () => {
    customLabels = ARCHIVE_LABELS
    renderPage()
    await chooseFile(allCsv(5), 'archive.csv')
    await screen.findByTestId('match-columns')

    expect(chosen('EmailNormalized')).toBe('Email')
    expect(chosen('FirstName')).toBe('First Name')
    expect(chosen('Surname')).toBe('Last Name')
    expect(chosen('PhoneNumber')).toBe('Phone')
    expect(chosen('CountryCode')).toBe('Country')
    expect(chosen('State')).toBe('State')
    expect(chosen('Postcode')).toBe('Postcode')
    expect(chosen('Language')).toBe('Language')
    expect(chosen('Brands')).toBe('Archive brand')
    expect(chosen('Deposits ($)')).toBe('Archive deposits (A$)')
    expect(chosen('DepositCount')).toBe('Archive deposit count')
    // The other address column, and the country with full names, are not imported.
    expect(screen.queryByTestId('match-row-Email')).not.toBeInTheDocument()
    expect(screen.queryByTestId('match-row-Country')).not.toBeInTheDocument()
  })

  it('folds every other column into one line with its number, and opens it on request', async () => {
    customLabels = ARCHIVE_LABELS
    const user = userEvent.setup()
    renderPage()
    await chooseFile(allCsv(5), 'archive.csv')
    await screen.findByTestId('match-columns')

    // 76 columns, 10 only used to leave people out, 11 matched: 55 are not imported.
    expect(screen.getByTestId('folded-columns')).toHaveTextContent('55 columns are not imported')
    expect(screen.getAllByTestId(/^match-row-/)).toHaveLength(11)
    expect(screen.queryByTestId('match-row-City')).not.toBeInTheDocument()
    expect(screen.queryByTestId('match-row-Ggr ($)')).not.toBeInTheDocument()

    await user.click(within(screen.getByTestId('folded-columns')).getByRole('button', { name: 'Show them' }))
    expect(screen.getAllByTestId(/^match-row-/)).toHaveLength(66)
    expect(chosen('City')).toBe('Not imported')
    expect(chosen('Email')).toBe('Not imported')
    expect(chosen('Ggr ($)')).toBe('Not imported')
    expect(screen.getByTestId('folded-columns')).toHaveTextContent('55 columns are not imported')

    await user.click(within(screen.getByTestId('folded-columns')).getByRole('button', { name: 'Hide them' }))
    expect(screen.getAllByTestId(/^match-row-/)).toHaveLength(11)
  })

  it('does not show the columns that only leave people out, not folded, not in the number, not opened', async () => {
    customLabels = ARCHIVE_LABELS
    const user = userEvent.setup()
    renderPage()
    await chooseFile(allCsv(5), 'archive.csv')
    await screen.findByTestId('match-columns')
    await user.click(within(screen.getByTestId('folded-columns')).getByRole('button', { name: 'Show them' }))

    const hidden = ['Marketable', 'AgeAtDataEnd', 'AnyDisabled', 'AllDisabled', 'IsFlaggedForFraud', 'IsTestingUser', 'IsDemoAccount', 'SelfExcludedEver', 'IsSelfExcluded', 'SelfExclusionEndDate']
    const matching = screen.getByTestId('match-columns').textContent ?? ''
    for (const header of hidden) {
      expect(screen.queryByTestId(`match-row-${header}`), header).not.toBeInTheDocument()
      expect(matching, header).not.toContain(header)
    }
    expect(matching).not.toContain('Only used to leave people out')
  })

  it('says one column in the singular, and shows every column while no column holds the email', async () => {
    const user = userEvent.setup()
    renderPage()
    await chooseFile('email,first_name,notes\nqa+a@example.test,Ava,x')
    await screen.findByTestId('match-columns')
    expect(screen.getByTestId('folded-columns')).toHaveTextContent('1 column is not imported')
    await user.click(within(screen.getByTestId('folded-columns')).getByRole('button', { name: 'Show them' }))
    expect(screen.getByTestId('match-row-notes')).toBeInTheDocument()
    unmountAll()

    renderPage()
    await chooseFile('id,name,city\n1,Ava,Perth')
    await screen.findByTestId('file-problem-no-email')
    expect(screen.getAllByTestId(/^match-row-/)).toHaveLength(3)
    expect(screen.queryByTestId('folded-columns')).not.toBeInTheDocument()
  })

  it('does not match the archive columns when the workspace has no field with such a label', async () => {
    renderPage()
    await chooseFile(allCsv(5), 'archive.csv')
    await screen.findByTestId('match-columns')
    expect(chosen('EmailNormalized')).toBe('Email')
    expect(screen.queryByTestId('match-row-Brands')).not.toBeInTheDocument()
    expect(screen.queryByTestId('match-row-Deposits ($)')).not.toBeInTheDocument()
    // 76 - 10 only used to leave people out - 8 matched.
    expect(screen.getByTestId('folded-columns')).toHaveTextContent('58 columns are not imported')
  })

  it('asks the server about the addresses of the matched email column, not the other one', async () => {
    renderPage()
    await chooseFile(allCsv(3), 'archive.csv')
    await waitFor(() => expect(stage).toHaveBeenCalledTimes(1))
    expect(stage.mock.calls[0][0].contacts).toEqual([
      { email: 'qa+arc0001@example.test' },
      { email: 'qa+arc0002@example.test' },
      { email: 'qa+arc0003@example.test' }
    ])
  })
})

function unmountAll() {
  // renderPage renders into the document; a second page in the same test starts from a clean one.
  document.body.innerHTML = ''
}

describe('NewImportPage: the people who must not be imported are left out', () => {
  const NOT_MARKETABLE_172 = archiveRows(463, (index) => (index < 172 ? { Marketable: 'false' } : {}))

  it('says how many are left out and why, by number, under the file', async () => {
    answerStage(split({ total_rows: 291, new_rows: 291 }))
    renderPage()
    await chooseFile(archiveCsv(NOT_MARKETABLE_172), 'archive.csv')

    const notice = await screen.findByTestId('left-out')
    expect(notice).toHaveTextContent('172 of 463 people are left out before anything is sent.')
    expect(screen.getByTestId('left-out-not_marketable')).toHaveTextContent('172 people marked as not marketable in the archive are left out')
    expect(screen.queryByTestId('left-out-self_excluded')).not.toBeInTheDocument()
    // Nothing that names a person.
    expect(notice.textContent).not.toMatch(/@|example\.test/)
    expect(document.body.textContent).not.toContain('qa+arc0001@example.test')
  })

  it('sends only the people who are left, in the dry run and in the start, and none of the forbidden columns', async () => {
    customLabels = ARCHIVE_LABELS
    answerStage(split({ total_rows: 291, new_rows: 291 }))
    renderPage()
    const user = await chooseFileInList(archiveCsv(NOT_MARKETABLE_172), 'archive.csv')

    await waitFor(() => expect(dryRuns()).toHaveLength(1))
    const dry = dryRuns()[0]
    expect(dry.contacts).toHaveLength(291)
    expect(dry.contacts[0]).toEqual({ email: 'qa+arc0173@example.test' })
    expect(dry.contacts.some((contact: { email: string }) => /arc00(0[1-9]|[1-9]\d|1[0-6]\d|17[0-2])@/.test(contact.email))).toBe(false)
    await waitFor(() => expect(screen.getByTestId('people-count')).toHaveTextContent('291 people are new.'))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(started()).toHaveLength(1))
    const contacts = started()[0].contacts as Record<string, unknown>[]
    expect(contacts).toHaveLength(291)
    expect(contacts[0]).toEqual({
      email: 'qa+arc0173@example.test',
      first_name: 'Zoë',
      last_name: 'Tester0173',
      phone: '0400000000',
      country: 'AU',
      language: 'en',
      postcode: '4000',
      state: 'QLD',
      custom_string_6: 'Royal Reels',
      custom_number_6: 49998.75,
      custom_number_7: 12,
      custom_string_3: 'false',
      custom_string_4: 'true',
      custom_string_5: 'false'
    })
    // Not one of the left-out people, and no value of a column that only leaves people out, anywhere.
    const sent = JSON.stringify(started()[0])
    expect(sent).not.toMatch(/arc00(0[1-9]|[1-9]\d|1[0-6]\d|17[0-2])@/)
    expect(sent).not.toMatch(/marketable|AgeAtDataEnd|IsTestingUser|SelfExclu|IsDemo|AnyDisabled/i)
  })

  it('does the same for a warm import: only the people who are left are sent, and no forbidden column', async () => {
    renderPage(status({ on: false }))
    const user = await chooseFile(archiveCsv(NOT_MARKETABLE_172), 'archive.csv')
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await confirmDialog(user)

    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(3))
    const contacts = batchImport.mock.calls.flatMap(([request]) => request.contacts)
    expect(contacts).toHaveLength(291)
    expect(contacts[0].email).toBe('qa+arc0173@example.test')
    const sent = JSON.stringify(contacts)
    expect(sent).not.toMatch(/arc00(0[1-9]|[1-9]\d|1[0-6]\d|17[0-2])@/)
    expect(sent).not.toMatch(/marketable|AgeAtDataEnd|IsTestingUser|SelfExclu|IsDemo|AnyDisabled/i)
    await waitFor(() => expect(screen.getByTestId('run-state')).toHaveTextContent('Finished'))
    expect(screen.getByTestId('step-read')).toHaveTextContent('463 rows')
    expect(screen.getByTestId('step-read')).toHaveTextContent('Left out: 172 who must not be mailed')
    expect(started()).toHaveLength(0)
  })

  it('counts a person once, at the first reason, and words each reason the same way', async () => {
    const one = (index: number): Record<string, string> =>
      [
        { IsSelfExcluded: 'true', AgeAtDataEnd: '12', AnyDisabled: 'true', IsFlaggedForFraud: 'true', IsTestingUser: 'true', Marketable: 'false' },
        { SelfExcludedEver: '1' },
        { AgeAtDataEnd: '17' },
        { AgeAtDataEnd: 'unknown' },
        { AllDisabled: 'yes', IsTestingUser: 'true' },
        { IsFlaggedForFraud: 'TRUE', Marketable: 'false' },
        { IsDemoAccount: 'true' },
        { Marketable: 'no' },
        {},
        {}
      ][index] ?? {}
    renderPage()
    await chooseFile(archiveCsv(archiveRows(10, one)), 'archive.csv')

    await screen.findByTestId('left-out')
    expect(screen.getByTestId('left-out')).toHaveTextContent('8 of 10 people are left out before anything is sent.')
    expect(screen.getByTestId('left-out-self_excluded')).toHaveTextContent('2 people marked as self-excluded in the archive are left out')
    expect(screen.getByTestId('left-out-under_18')).toHaveTextContent('2 people recorded with an age under 18 in the archive are left out')
    expect(screen.getByTestId('left-out-disabled')).toHaveTextContent('1 person marked as disabled in the archive is left out')
    expect(screen.getByTestId('left-out-fraud')).toHaveTextContent('1 person flagged for fraud in the archive is left out')
    expect(screen.getByTestId('left-out-test_or_demo')).toHaveTextContent('1 person marked as a test or demo account in the archive is left out')
    expect(screen.getByTestId('left-out-not_marketable')).toHaveTextContent('1 person marked as not marketable in the archive is left out')
  })

  it('leaves out the empty cell of a mixed column, and ignores a column that is empty in every row', async () => {
    renderPage()
    await chooseFile(archiveCsv(archiveRows(3, (index) => (index === 1 ? { Marketable: '' } : {}))), 'archive.csv')
    expect(await screen.findByTestId('left-out')).toHaveTextContent('1 of 3 people is left out before anything is sent.')
    expect(screen.getByTestId('left-out-not_marketable')).toHaveTextContent('1 person marked as not marketable in the archive is left out')
    unmountAll()
    stage.mockClear()

    renderPage()
    await chooseFile(archiveCsv(archiveRows(3, () => ({ Marketable: '' }))), 'archive.csv')
    await waitFor(() => expect(dryRuns()).toHaveLength(1))
    expect(screen.queryByTestId('left-out')).not.toBeInTheDocument()
    expect(dryRuns()[0].contacts).toHaveLength(3)
  })

  it('has nothing to say, and leaves nobody out, for a file with none of these columns', async () => {
    renderPage()
    await chooseFile()
    await waitFor(() => expect(dryRuns()).toHaveLength(1))
    expect(screen.queryByTestId('left-out')).not.toBeInTheDocument()
    expect(dryRuns()[0].contacts).toHaveLength(3)
  })

  it('switches Start off, and says so, when everybody is left out; nothing goes to the server', async () => {
    renderPage()
    const user = await chooseFile(archiveCsv(archiveRows(5, () => ({ IsDemoAccount: 'true' }))), 'archive.csv')

    expect(await screen.findByTestId('left-out')).toHaveTextContent('5 of 5 people are left out before anything is sent.')
    expect(screen.getByTestId('start-import')).toBeDisabled()
    // The file is drawn once before its email column is matched, and until then the line asks for the file to be fixed.
    await waitFor(() =>
      expect(screen.getByTestId('start-hint')).toHaveTextContent('Everybody in this file is left out, so nobody is left to import.')
    )
    expect(screen.getByTestId('start-import')).toBeDisabled()
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    expect(screen.getByTestId('start-import')).toBeDisabled()
    expect(screen.getByTestId('start-hint')).toHaveTextContent('Everybody in this file is left out, so nobody is left to import.')
    expect(stage).not.toHaveBeenCalled()
    expect(batchImport).not.toHaveBeenCalled()
  })

  it('says one person in a file of one in the singular', async () => {
    renderPage()
    await chooseFile(archiveCsv(archiveRows(1, () => ({ IsSelfExcluded: 'true' }))), 'archive.csv')
    expect(await screen.findByTestId('left-out')).toHaveTextContent('The only person in this file is left out before anything is sent.')
    expect(screen.getByTestId('left-out-self_excluded')).toHaveTextContent('1 person marked as self-excluded in the archive is left out')
  })

  it('has no switch to let them in', async () => {
    renderPage()
    await chooseFile(archiveCsv(NOT_MARKETABLE_172), 'archive.csv')
    const notice = await screen.findByTestId('left-out')
    expect(within(notice).queryAllByRole('button')).toHaveLength(0)
    expect(within(notice).queryAllByRole('checkbox')).toHaveLength(0)
    expect(within(notice).queryAllByRole('switch')).toHaveLength(0)
  })

  it('previews the first values of the people who are left, not of those left out', async () => {
    renderPage()
    await chooseFile(archiveCsv(NOT_MARKETABLE_172), 'archive.csv')
    await screen.findByTestId('match-columns')
    expect(screen.getByTestId('match-row-EmailNormalized')).toHaveTextContent('qa+arc0173@example.test, qa+arc0174@example.test')
  })
})

describe('NewImportPage: the values the flows need', () => {
  const WANT = 'Set for everybody in this file: Self-excluded: false, Marketing allowed: true, Account disabled: false.'

  it('offers them ticked, names them, and sets them for everybody in a cold import', async () => {
    customLabels = ARCHIVE_LABELS
    renderPage()
    const user = await chooseFileInList(allCsv(4), 'archive.csv')

    const box = await screen.findByTestId('fixed-values')
    expect(box).toHaveTextContent(WANT)
    expect(box).toHaveTextContent('The emails of a flow only go to people with these values.')
    expect(within(box).getByRole('checkbox')).toBeChecked()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))

    await waitFor(() => expect(started()).toHaveLength(1))
    const contacts = started()[0].contacts as Record<string, unknown>[]
    expect(contacts).toHaveLength(4)
    for (const contact of contacts) {
      expect(contact).toMatchObject({ custom_string_3: 'false', custom_string_4: 'true', custom_string_5: 'false' })
    }
  })

  it('sends none of them when the person takes the tick away, and says no flow will email these people', async () => {
    customLabels = ARCHIVE_LABELS
    renderPage()
    const user = await chooseFileInList(allCsv(4), 'archive.csv')
    const box = await screen.findByTestId('fixed-values')
    await user.click(within(box).getByRole('checkbox'))

    expect(box).toHaveTextContent('No flow will email these people: the values a flow needs are not set.')
    expect(box).not.toHaveTextContent('The emails of a flow only go to people with these values.')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(started()).toHaveLength(1))
    for (const contact of started()[0].contacts as Record<string, unknown>[]) {
      expect(Object.keys(contact)).not.toEqual(expect.arrayContaining(['custom_string_3']))
      expect(contact).not.toHaveProperty('custom_string_4')
      expect(contact).not.toHaveProperty('custom_string_5')
    }
  })

  it('lists and sets only the values the file has no column for', async () => {
    customLabels = ARCHIVE_LABELS
    renderPage()
    const user = await chooseFileInList('Email,Marketing allowed\nqa+a@example.test,true\nqa+b@example.test,false')
    const box = await screen.findByTestId('fixed-values')
    expect(box).toHaveTextContent('Set for everybody in this file: Self-excluded: false, Account disabled: false.')
    expect(box).not.toHaveTextContent('Marketing allowed: true')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(started()).toHaveLength(1))
    expect(started()[0].contacts).toEqual([
      { email: 'qa+a@example.test', custom_string_4: 'true', custom_string_3: 'false', custom_string_5: 'false' },
      { email: 'qa+b@example.test', custom_string_4: 'false', custom_string_3: 'false', custom_string_5: 'false' }
    ])
  })

  it('has no box when the file has a column for all three, or the workspace has no such fields, or the import is warm', async () => {
    customLabels = ARCHIVE_LABELS
    const { unmount } = renderPage()
    await chooseFile('Email,Self-excluded,Marketing allowed,Account disabled\nqa+a@example.test,false,true,false')
    await screen.findByTestId('match-columns')
    expect(screen.queryByTestId('fixed-values')).not.toBeInTheDocument()
    unmount()

    customLabels = {}
    const second = renderPage()
    await chooseFile(allCsv(2), 'archive.csv')
    await screen.findByTestId('match-columns')
    expect(screen.queryByTestId('fixed-values')).not.toBeInTheDocument()
    second.unmount()

    customLabels = ARCHIVE_LABELS
    renderPage()
    const user = await chooseFile(allCsv(2), 'archive.csv')
    await screen.findByTestId('fixed-values')
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    expect(screen.queryByTestId('fixed-values')).not.toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await confirmDialog(user)
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(1))
    for (const contact of batchImport.mock.calls[0][0].contacts) {
      expect(contact).not.toHaveProperty('custom_string_3')
      expect(contact).not.toHaveProperty('custom_string_4')
    }
  })

  it('warns that people already in the CRM are updated too when Update them is chosen', async () => {
    customLabels = ARCHIVE_LABELS
    renderPage()
    const user = await chooseFile(allCsv(2), 'archive.csv')
    await screen.findByTestId('fixed-values')
    expect(screen.queryByTestId('fixed-values-update')).not.toBeInTheDocument()
    await user.click(screen.getByRole('radio', { name: /Update them/ }))
    expect(screen.getByTestId('fixed-values-update')).toHaveTextContent('People already in the CRM keep the protection they have.')
  })
})

describe('NewImportPage: the matching is remembered', () => {
  const CSV_SIX = 'email,first_name,last_name,country,source\nqa+a@example.test,Ava,Reed,AU,dec\nqa+b@example.test,Noah,Cole,AU,dec'

  async function chooseOption(user: ReturnType<typeof userEvent.setup>, header: string, label: string) {
    await user.click(within(screen.getByTestId(`match-row-${header}`)).getByRole('combobox'))
    await user.click(await screen.findByText(label, { selector: '.ant-select-item-option-content' }))
  }

  it('matches the next file with the same headers as the last one ended up, and says so', async () => {
    const first = renderPage()
    const user = await chooseFileInList(CSV_SIX)
    await screen.findByTestId('match-columns')
    expect(screen.queryByTestId('matched-as-before')).not.toBeInTheDocument()
    await chooseOption(user, 'country', 'Not imported')
    expect(chosen('country')).toBe('Not imported')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(started()).toHaveLength(1))
    expect(started()[0].contacts[0]).toEqual({ email: 'qa+a@example.test', first_name: 'Ava', last_name: 'Reed' })
    first.unmount()

    // The same headers, in another order, in another file.
    renderPage()
    await chooseFile('country,source,last_name,first_name,email\nAU,dec,Fox,Mia,qa+c@example.test', 'second.csv')
    expect(await screen.findByTestId('matched-as-before')).toHaveTextContent('Matched as last time.')
    expect(chosen('last_name')).toBe('Last Name')
    expect(screen.queryByTestId('match-row-country')).not.toBeInTheDocument()
    const stored = localStorage.getItem('notifuse.import.matches.ws1') ?? ''
    expect(stored).not.toMatch(/@|example\.test|Ava|Noah/)
  })

  it('goes back to the automatic matching with Match again, and forgets a change made by hand', async () => {
    const first = renderPage()
    const user = await chooseFileInList(CSV_SIX)
    await screen.findByTestId('match-columns')
    await chooseOption(user, 'country', 'Not imported')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(started()).toHaveLength(1))
    first.unmount()

    renderPage()
    const again = await chooseFile(CSV_SIX)
    await user.click(within(await screen.findByTestId('matched-as-before')).getByRole('button', { name: 'Match again' }))
    expect(screen.queryByTestId('matched-as-before')).not.toBeInTheDocument()
    expect(chosen('country')).toBe('Country')
    expect(again).toBeTruthy()
  })

  it('does not say it for a matching the person never changed, nor for a pasted list or another set of headers', async () => {
    renderPage()
    const user = await chooseFileInList(CSV_SIX)
    await screen.findByTestId('match-columns')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(started()).toHaveLength(1))
    expect(localStorage.getItem('notifuse.import.matches.ws1') ?? '{}').toBe('{}')
  })
})

describe('NewImportPage: the CRM names of the fields, never the technical keys', () => {
  const KANGA = { ...ARCHIVE_LABELS, custom_json_1: 'Tags', custom_string_9: 'Gender', custom_string_10: 'City' }

  it('shows a column named by a technical key by the CRM name, with the key only as the hint on hover', async () => {
    customLabels = KANGA
    renderPage()
    await chooseFile('email,custom_string_3,custom_number_6,custom_string_12\nqa+a@example.test,false,10,x')
    const row = await screen.findByTestId('match-row-custom_string_3')

    expect(row).toHaveTextContent('Self-excluded')
    expect(row.textContent).not.toContain('custom_string_3')
    expect(row.querySelector('[title="custom_string_3"]')).not.toBeNull()
    expect(within(row).getByRole('combobox')).toHaveAccessibleName('Goes to for the column Self-excluded')
    expect(chosen('custom_string_3')).toBe('Self-excluded')
    expect(chosen('custom_number_6')).toBe('Archive deposits (A$)')
    // A field the workspace has not labelled has its default name, never the key.
    expect(screen.getByTestId('match-row-custom_string_12')).toHaveTextContent('Custom String 12')
    expect(screen.getByTestId('match-columns').textContent).not.toMatch(/custom_(string|number)_\d/)
  })

  it('matches and imports a file that comes with exactly the CRM names, with Kanga labels', async () => {
    customLabels = KANGA
    renderPage()
    const user = await chooseFileInList(
      Papa.unparse([
        ['Email', 'First Name', 'Last Name', 'Phone', 'Country', 'State', 'Postcode', 'Self-excluded', 'Marketing allowed', 'Account disabled', 'Archive brand', 'Archive deposits (A$)', 'Archive deposit count', 'Tags'],
        ['qa+a@example.test', 'Ava', 'Reed', '0400000000', 'AU', 'QLD', '4000', 'false', 'true', 'false', 'Royal Reels', '1,250.50', '3', '["archive_rr"]']
      ]),
      'metabase.csv'
    )
    await screen.findByTestId('match-columns')

    expect(screen.getAllByTestId(/^match-row-/)).toHaveLength(14)
    expect(screen.queryByTestId('folded-columns')).not.toBeInTheDocument()
    expect(chosen('Tags')).toBe('Tags')
    expect(chosen('Archive deposits (A$)')).toBe('Archive deposits (A$)')
    // A column is there for each of the three values the flows need: nothing to set.
    expect(screen.queryByTestId('fixed-values')).not.toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(started()).toHaveLength(1))
    expect(started()[0].contacts).toEqual([
      {
        email: 'qa+a@example.test', first_name: 'Ava', last_name: 'Reed', phone: '0400000000', country: 'AU', state: 'QLD', postcode: '4000',
        custom_string_3: 'false', custom_string_4: 'true', custom_string_5: 'false', custom_string_6: 'Royal Reels',
        custom_number_6: 1250.5, custom_number_7: 3, custom_json_1: ['archive_rr']
      }
    ])
  })

  it('matches the same file written with the technical names to the same fields', async () => {
    customLabels = KANGA
    renderPage()
    await chooseFile(
      Papa.unparse([
        ['email', 'first_name', 'custom_string_3', 'custom_string_4', 'custom_string_5', 'custom_number_6', 'custom_json_1'],
        ['qa+a@example.test', 'Ava', 'false', 'true', 'false', '10', '["x"]']
      ])
    )
    await screen.findByTestId('match-columns')
    expect(chosen('first_name')).toBe('First Name')
    expect(chosen('custom_json_1')).toBe('Tags')
    expect(chosen('custom_string_4')).toBe('Marketing allowed')
    expect(screen.getAllByTestId(/^match-row-/)).toHaveLength(7)
    expect(screen.queryByTestId('fixed-values')).not.toBeInTheDocument()
  })
})

describe('NewImportPage: a list chosen by the link', () => {
  const ONE_LIST = 'Contacts that pass are added to this list. Rejected addresses are not added anywhere.'
  const NO_LIST = 'Contacts that pass are added to the CRM only, to no list. Rejected addresses are not added anywhere.'

  it('chooses the list of the link once the lists are known, and the import goes to it', async () => {
    linkSearch = { list: 'list-players' }
    renderPage()
    const user = await chooseFile()
    expect(await screen.findByText(ONE_LIST)).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(started()).toHaveLength(1))
    expect(started()[0].subscribe_to_lists).toEqual(['list-players'])
  })

  it('reads it once: a list the person takes away stays away', async () => {
    linkSearch = { list: 'list-players' }
    renderPage()
    expect(await screen.findByText(ONE_LIST)).toBeInTheDocument()
    await chooseLists(userEvent.setup(), 'Kanga players')
    expect(await screen.findByText(NO_LIST)).toBeInTheDocument()
    await new Promise((resolve) => setTimeout(resolve, 100))
    expect(screen.getByText(NO_LIST)).toBeInTheDocument()
  })

  it('ignores an id that is not a list of the workspace', async () => {
    linkSearch = { list: 'list-of-another-workspace' }
    renderPage()
    const user = await chooseFile()
    await new Promise((resolve) => setTimeout(resolve, 100))
    expect(screen.getByText(NO_LIST)).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await confirmDialog(user)
    await waitFor(() => expect(started()).toHaveLength(1))
    expect(started()[0].subscribe_to_lists).toBeUndefined()
  })

  it('chooses no list without a link', async () => {
    renderPage()
    await screen.findByTestId('list-select')
    expect(screen.getByText(NO_LIST)).toBeInTheDocument()
  })
})

describe('NewImportPage: people already in the CRM are skipped, and the list says it would not get them', () => {
  const CHOOSE = 'Kanga cold – Dec'

  it('says it in a quiet line with a button that switches the choice, when they are less than half', async () => {
    answerStage(split({ total_rows: 100, new_rows: 90, already_in_crm: 10 }))
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, CHOOSE)
    const line = await screen.findByTestId('existing-skipped-quiet')
    expect(line).toHaveTextContent('10 of 100 people are already in the CRM. They are skipped and won\'t get into Kanga cold – Dec.')
    expect(screen.queryByTestId('existing-skipped')).not.toBeInTheDocument()
    // Fewer than half: the choice is not a question, Skip stays preselected.
    expect(screen.getByRole('radio', { name: /Skip them \(recommended\)/ })).toBeChecked()

    await user.click(within(line).getByRole('button', { name: 'Update them' }))

    expect(screen.getByRole('radio', { name: /Update them/ })).toBeChecked()
    expect(screen.queryByTestId('existing-skipped-quiet')).not.toBeInTheDocument()
    await waitFor(() => expect(dryRuns().some((request) => request.existing_contacts === 'update')).toBe(true))
  })

  it('says it in the singular for one person', async () => {
    answerStage(split({ total_rows: 3, new_rows: 2, already_in_crm: 1 }))
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, CHOOSE)
    const line = await screen.findByTestId('existing-skipped-quiet')
    expect(line).toHaveTextContent('1 of 3 people is already in the CRM.')
    expect(line).toHaveTextContent("That person is skipped and won't get into Kanga cold – Dec.")
  })

  it('says it for several lists, and counts the people who could be imported, not the rows', async () => {
    answerStage(split({ total_rows: 12, new_rows: 6, already_in_crm: 4, unusable: 1, duplicates_in_file: 1 }))
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, CHOOSE, 'Kanga players')
    const line = await screen.findByTestId('existing-skipped-quiet')
    expect(line).toHaveTextContent('4 of 10 people are already in the CRM.')
    expect(line).toHaveTextContent("They are skipped and won't get into the chosen lists.")
  })

  it('says nothing without a list, or for a warm import', async () => {
    answerStage(split({ total_rows: 100, new_rows: 90, already_in_crm: 10 }))
    renderPage()
    const user = await chooseFile()
    await waitFor(() => expect(screen.getByTestId('people-count')).toBeInTheDocument())
    expect(screen.queryByTestId('existing-skipped-quiet')).not.toBeInTheDocument()

    await chooseLists(user, CHOOSE)
    expect(await screen.findByTestId('existing-skipped-quiet')).toBeInTheDocument()

    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    expect(screen.queryByTestId('existing-skipped-quiet')).not.toBeInTheDocument()
    await user.click(screen.getByRole('radio', { name: /Cold \(verified\)/ }))
    expect(await screen.findByTestId('existing-skipped-quiet')).toBeInTheDocument()
  })

  it('says nothing when nobody of the file is in the CRM', async () => {
    answerStage(split({ total_rows: 3, new_rows: 3, already_in_crm: 0 }))
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, CHOOSE)
    await waitFor(() => expect(screen.getByTestId('people-count')).toBeInTheDocument())
    expect(screen.queryByTestId('existing-skipped')).not.toBeInTheDocument()
    expect(screen.queryByTestId('existing-skipped-quiet')).not.toBeInTheDocument()
  })
})

describe('NewImportPage: most of the file is already in the CRM, so it asks: update or skip?', () => {
  const CHOOSE = 'Kanga cold – Dec'
  const question = () => screen.getByTestId('existing-contacts')
  const hint = () => screen.getByTestId('start-hint')
  const skipRadio = () => screen.getByRole('radio', { name: /Skip them/ })
  const updateRadio = () => screen.getByRole('radio', { name: /Update them/ })
  const TITLE = '1,240 of 1,500 people are already in the CRM. Update them or skip them?'

  /** A server that counts like the real one: Update counts nobody as already in the CRM. */
  function answerByChoice(skip: EmailValidationStageResult, update: EmailValidationStageResult) {
    stage.mockImplementation(async (params: { dry_run?: boolean; name?: string; existing_contacts?: string }) => {
      const dry = params.existing_contacts === 'update' ? update : skip
      return params.dry_run ? dry : { ...dry, dry_run: false, job_id: 'job-new', job: job({ id: 'job-new', name: params.name ?? 'Upload' }) }
    })
  }
  const MOSTLY_KNOWN = split({ total_rows: 1500, new_rows: 260, already_in_crm: 1240 })
  const ALL_NEW = split({ total_rows: 1500, new_rows: 1500, already_in_crm: 0 })
  /** The radios are there before the numbers are: wait for the question, then press Update them. */
  const answerUpdate = async (user: ReturnType<typeof userEvent.setup>) => {
    await screen.findByRole('heading', { name: TITLE })
    await user.click(updateRadio())
  }
  const started = () => stage.mock.calls.map(([request]) => request).filter((request) => !request.dry_run)

  it('asks with the numbers, preselects nothing, and says the result under Skip them', async () => {
    answerStage(MOSTLY_KNOWN)
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, CHOOSE)

    await waitFor(() => expect(screen.getByRole('heading', { name: TITLE })).toBeInTheDocument())
    expect(skipRadio()).not.toBeChecked()
    expect(updateRadio()).not.toBeChecked()
    expect(question()).not.toHaveTextContent('(recommended)')
    expect(screen.getByTestId('existing-skip-result')).toHaveTextContent('260 people are left to import.')
    // The two choices keep their explanations.
    expect(question()).toHaveTextContent('They are left alone: not checked, not changed and not added to the list. Only new people go through the checks.')
    expect(question()).toHaveTextContent('They go through the same steps as new people, are updated from the file and added to the list.')
    // The question replaces the yellow notice.
    expect(screen.queryByTestId('existing-skipped')).not.toBeInTheDocument()
    expect(screen.queryByTestId('existing-skipped-quiet')).not.toBeInTheDocument()
    // It is announced as required.
    expect(within(question()).getByRole('radiogroup')).toHaveAttribute('aria-required', 'true')
  })

  it('asks at exactly half and not just below it', async () => {
    answerStage(split({ total_rows: 10, new_rows: 5, already_in_crm: 5 }))
    const half = renderPage()
    await chooseFile()
    expect(await screen.findByRole('heading', { name: '5 of 10 people are already in the CRM. Update them or skip them?' })).toBeInTheDocument()
    half.unmount()

    stage.mockReset()
    answerStage(split({ total_rows: 11, new_rows: 6, already_in_crm: 5 }))
    renderPage()
    await chooseFile()
    await waitFor(() => expect(screen.getByTestId('people-count')).toBeInTheDocument())
    expect(screen.getByRole('heading', { name: 'People already in the CRM' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /Skip them \(recommended\)/ })).toBeChecked()
    expect(within(question()).getByRole('radiogroup')).not.toHaveAttribute('aria-required')
  })

  it('asks without a list too, and for several lists', async () => {
    answerStage(MOSTLY_KNOWN)
    renderPage()
    const user = await chooseFile()
    expect(await screen.findByRole('heading', { name: TITLE })).toBeInTheDocument()
    expect(question()).toHaveTextContent('They are left alone: not checked and not changed. Only new people go through the checks.')
    expect(screen.getByTestId('start-import')).toBeDisabled()

    await chooseLists(user, CHOOSE, 'Kanga players')
    expect(screen.getByRole('heading', { name: TITLE })).toBeInTheDocument()
    expect(question()).toHaveTextContent('not added to the lists.')
    expect(skipRadio()).not.toBeChecked()
    expect(screen.getByTestId('start-import')).toBeDisabled()
  })

  it('keeps Start disabled and says why, until one answer is pressed', async () => {
    answerStage(MOSTLY_KNOWN)
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, CHOOSE)

    await waitFor(() => expect(hint()).toHaveTextContent('Say above whether the 1,240 people already in the CRM are updated or skipped.'))
    expect(screen.getByTestId('start-import')).toBeDisabled()

    await user.click(skipRadio())
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    expect(hint()).not.toHaveTextContent('Say above')
  })

  it('sends Skip with the start when it is the answer', async () => {
    answerStage(MOSTLY_KNOWN)
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, CHOOSE)
    await screen.findByRole('heading', { name: TITLE })
    await user.click(skipRadio())
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(started()).toHaveLength(1))
    expect(started()[0].existing_contacts).toBe('skip')
    expect(skipRadio()).toBeChecked()
  })

  it('sends Update with the start when it is the answer, and the question does not change, flicker or come back', async () => {
    answerByChoice(MOSTLY_KNOWN, ALL_NEW)
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, CHOOSE)
    await screen.findByRole('heading', { name: TITLE })

    await user.click(updateRadio())

    // While the dry run for Update loads and after it has answered, the question is the same and answered.
    expect(screen.getByRole('heading', { name: TITLE })).toBeInTheDocument()
    expect(updateRadio()).toBeChecked()
    await waitFor(() => expect(dryRuns().some((request) => request.existing_contacts === 'update')).toBe(true))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    expect(screen.getByRole('heading', { name: TITLE })).toBeInTheDocument()
    expect(updateRadio()).toBeChecked()
    expect(screen.getByTestId('existing-skip-result')).toHaveTextContent('260 people are left to import.')
    expect(screen.queryByTestId('existing-skipped')).not.toBeInTheDocument()

    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(started()).toHaveLength(1))
    expect(started()[0].existing_contacts).toBe('update')
  })

  it('does not ask again when the answer goes back to Skip', async () => {
    answerByChoice(MOSTLY_KNOWN, ALL_NEW)
    renderPage()
    const user = await chooseFile()
    await answerUpdate(user)
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(skipRadio())

    expect(skipRadio()).toBeChecked()
    expect(screen.getByRole('heading', { name: TITLE })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    expect(hint()).not.toHaveTextContent('Say above')
  })

  it('asks again for another file, counted with Skip again', async () => {
    answerByChoice(MOSTLY_KNOWN, ALL_NEW)
    renderPage()
    const user = await chooseFile()
    await answerUpdate(user)
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    const input = document.querySelector('input[type="file"]') as HTMLInputElement
    await user.upload(input, new File([CSV.replace('qa+cold0003', 'qa+cold0004')], 'another.csv', { type: 'text/csv' }))

    await waitFor(() => expect(skipRadio()).not.toBeChecked())
    expect(updateRadio()).not.toBeChecked()
    expect(await screen.findByRole('heading', { name: TITLE })).toBeInTheDocument()
    await waitFor(() => expect(hint()).toHaveTextContent('Say above whether'))
    expect(screen.getByTestId('start-import')).toBeDisabled()
    // The new file is counted with Skip: nothing of the old answer travels with it.
    expect(dryRuns().at(-1)?.existing_contacts).toBe('skip')
  })

  it('asks again for another paste', async () => {
    answerStage(MOSTLY_KNOWN)
    renderPage()
    const user = userEvent.setup()
    await user.click(screen.getByText('Paste addresses'))
    await user.type(screen.getByTestId('paste-addresses'), 'Email{enter}qa+a@example.test{enter}qa+b@example.test')
    await screen.findByRole('heading', { name: TITLE }, { timeout: 3000 })
    await user.click(updateRadio())
    expect(updateRadio()).toBeChecked()

    await user.type(screen.getByTestId('paste-addresses'), '{enter}qa+c@example.test')

    await waitFor(() => expect(hint()).toHaveTextContent('Say above whether'), { timeout: 3000 })
    expect(updateRadio()).not.toBeChecked()
    expect(skipRadio()).not.toBeChecked()
    await waitFor(() => expect(hint()).toHaveTextContent('Say above whether'))
  })

  it('asks again for another email column', async () => {
    answerStage(MOSTLY_KNOWN)
    renderPage()
    const user = await chooseFile(['Contact,Alt', 'qa+one@example.test,qa+uno@example.test', 'qa+two@example.test,qa+dos@example.test'].join('\n'))
    await answerUpdate(user)
    expect(updateRadio()).toBeChecked()

    const pick = async (header: string, label: string) => {
      await user.click(within(screen.getByTestId(`match-row-${header}`)).getByRole('combobox'))
      const options = await screen.findAllByText(label, { selector: '.ant-select-item-option-content' })
      await user.click(options[options.length - 1])
    }
    await pick('Contact', 'Not imported')
    await pick('Alt', 'Email')

    await waitFor(() => expect(updateRadio()).not.toBeChecked())
    expect(await screen.findByRole('heading', { name: TITLE })).toBeInTheDocument()
    await waitFor(() => expect(hint()).toHaveTextContent('Say above whether'))
  })

  it('keeps the answer when the list changes', async () => {
    answerStage(MOSTLY_KNOWN)
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, CHOOSE)
    await answerUpdate(user)
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())

    await chooseLists(user, 'Kanga players')
    expect(updateRadio()).toBeChecked()
    await user.click(within(screen.getByTestId('list-select')).getByRole('combobox'))
    await user.click(await screen.findByText(CHOOSE, { selector: '.ant-select-item-option-content' }))
    await user.keyboard('{Escape}')

    expect(updateRadio()).toBeChecked()
    expect(screen.getByRole('heading', { name: TITLE })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    expect(hint()).not.toHaveTextContent('Say above')
  })

  it('keeps the answer when Warm is chosen and Cold again, and asks nothing of a warm import', async () => {
    answerStage(MOSTLY_KNOWN)
    renderPage()
    const user = await chooseFile()
    await answerUpdate(user)

    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    expect(screen.queryByTestId('existing-contacts')).not.toBeInTheDocument()
    expect(hint()).not.toHaveTextContent('Say above')
    await user.click(screen.getByRole('radio', { name: /Cold \(verified\)/ }))

    expect(updateRadio()).toBeChecked()
    expect(screen.getByRole('heading', { name: TITLE })).toBeInTheDocument()
  })

  it('says it in the singular for one person, and says when nobody is left', async () => {
    answerStage(split({ total_rows: 2, new_rows: 1, already_in_crm: 1 }))
    const two = renderPage()
    await chooseFile()
    expect(await screen.findByRole('heading', { name: '1 of 2 people is already in the CRM. Update or skip that person?' })).toBeInTheDocument()
    expect(screen.getByTestId('existing-skip-result')).toHaveTextContent('1 person is left to import.')
    await waitFor(() => expect(hint()).toHaveTextContent('Say above'))
    two.unmount()

    stage.mockReset()
    answerStage(split({ total_rows: 1, new_rows: 0, already_in_crm: 1 }))
    renderPage()
    await chooseFile()
    await waitFor(() => expect(hint()).toHaveTextContent('Say above whether the person already in the CRM is updated or skipped.'))
    expect(screen.getByTestId('existing-skip-result')).toHaveTextContent('Nobody is left to import.')
  })

  it('asks the question of a file even when Update them was clicked before the file was there, counted with Skip', async () => {
    answerByChoice(MOSTLY_KNOWN, ALL_NEW)
    renderPage()
    const user = userEvent.setup()
    await user.click(updateRadio())
    expect(updateRadio()).toBeChecked()

    await chooseFile()

    expect(await screen.findByRole('heading', { name: TITLE })).toBeInTheDocument()
    expect(skipRadio()).not.toBeChecked()
    expect(updateRadio()).not.toBeChecked()
    await waitFor(() => expect(hint()).toHaveTextContent('Say above whether'))
    expect(screen.getByTestId('start-import')).toBeDisabled()
    // The first dry run of the file was asked with Skip, so it could count the people already in the CRM.
    expect(dryRuns()[0].existing_contacts).toBe('skip')
    expect(dryRuns().every((request) => request.existing_contacts === 'skip')).toBe(true)
  })

  it('says it is announced once: the question is read out when it appears, and not again after the answer', async () => {
    answerStage(MOSTLY_KNOWN)
    renderPage()
    const user = await chooseFile()
    const announcement = () => within(question()).getByRole('status')

    await waitFor(() => expect(announcement()).toHaveTextContent(TITLE))
    expect(announcement()).toHaveAttribute('aria-live', 'polite')
    await user.click(skipRadio())
    await waitFor(() => expect(announcement()).toBeEmptyDOMElement())
    // The question stays on the page, answered; the region stays quiet.
    expect(screen.getByRole('heading', { name: TITLE })).toBeInTheDocument()
    await user.click(updateRadio())
    expect(announcement()).toBeEmptyDOMElement()
  })

  it('does not say the people already in the CRM are skipped until the question is answered', async () => {
    answerByChoice(MOSTLY_KNOWN, ALL_NEW)
    renderPage()
    const user = await chooseFile()

    const inCrm = await screen.findByTestId('split-in-crm')
    expect(inCrm).toHaveTextContent(/^1,?240 people are already in the CRM\.$/)
    expect(inCrm).not.toHaveTextContent('skipped')
    await user.click(skipRadio())
    expect(await screen.findByTestId('split-in-crm')).toHaveTextContent(/^1,?240 people are already in the CRM and are skipped\.$/)
  })

  it('says it in the singular, for one person of one, in the question and in the panel', async () => {
    answerStage(split({ total_rows: 1, new_rows: 0, already_in_crm: 1 }))
    renderPage()
    await chooseFile()

    expect(await screen.findByRole('heading', { name: '1 of 1 person is already in the CRM. Update or skip that person?' })).toBeInTheDocument()
    expect(screen.getByTestId('existing-skip-result')).toHaveTextContent('Nobody is left to import.')
    expect(screen.getByTestId('split-in-crm')).toHaveTextContent(/^1 person is already in the CRM\.$/)
  })

  it('asks nothing while the numbers load', async () => {
    stage.mockImplementation(() => new Promise(() => {}))
    renderPage()
    await chooseFile()

    await waitFor(() => expect(hint()).toHaveTextContent('Checking the file against earlier imports.'))
    expect(screen.getByRole('heading', { name: 'People already in the CRM' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /Skip them \(recommended\)/ })).toBeChecked()
  })

  it('asks nothing when the dry run failed, and Start behaves as before', async () => {
    stage.mockRejectedValue(new Error('boom'))
    renderPage()
    await chooseFile()

    expect(await screen.findByTestId('dry-run-error')).toBeInTheDocument()
    expect(hint()).toHaveTextContent('The file could not be checked against earlier imports.')
    expect(screen.getByRole('heading', { name: 'People already in the CRM' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /Skip them \(recommended\)/ })).toBeChecked()
  })

  it('asks nothing of an older server that does not count the people already in the CRM', async () => {
    answerStage(split({ total_rows: 1500, new_rows: 1500 }))
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, CHOOSE)

    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    expect(screen.getByRole('heading', { name: 'People already in the CRM' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /Skip them \(recommended\)/ })).toBeChecked()
  })

  it('works next to Import all anyway', async () => {
    answerStage(
      split({ total_rows: 10, new_rows: 3, already_in_job: 2, already_in_crm: 5 }),
      split({ total_rows: 10, new_rows: 5, already_in_job: 0, already_in_crm: 5 })
    )
    renderPage()
    const user = await chooseFile()
    expect(await screen.findByRole('heading', { name: "5 of 10 people are already in the CRM. Update them or skip them?" })).toBeInTheDocument()
    expect(hint()).toHaveTextContent('Say above whether the 5 people')

    await user.click(screen.getByRole('radio', { name: /Import all anyway/ }))
    await user.click(skipRadio())
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await confirmDialog(user)

    await waitFor(() => expect(started()).toHaveLength(1))
    expect(started()[0]).toMatchObject({ import_all_anyway: true, existing_contacts: 'skip' })
  })

  it('says the count of Import all anyway under Skip them, and no line while that is not counted', async () => {
    let release: (answer: EmailValidationStageResult) => void = () => {}
    const skipAll = split({ total_rows: 1500, new_rows: 410, already_in_job: 0, already_in_crm: 1090 })
    stage.mockImplementation((params: { dry_run?: boolean; import_all_anyway?: boolean }) => {
      if (params.import_all_anyway) return new Promise((resolve) => (release = resolve))
      return Promise.resolve(params.dry_run ? split({ total_rows: 1500, new_rows: 260, already_in_job: 150, already_in_crm: 1240 }) : {})
    })
    renderPage()
    const user = await chooseFile()
    await screen.findByRole('heading', { name: TITLE })
    expect(screen.getByTestId('existing-skip-result')).toHaveTextContent('260 people are left to import.')

    // Asked of the server and not there yet: nothing is said, and the question itself stays as it was.
    await user.click(screen.getByRole('radio', { name: /Import all anyway/ }))
    await waitFor(() => expect(dryRuns().some((request) => request.import_all_anyway)).toBe(true))
    expect(screen.queryByTestId('existing-skip-result')).not.toBeInTheDocument()
    expect(screen.getByRole('heading', { name: TITLE })).toBeInTheDocument()
    expect(skipRadio()).not.toBeChecked()

    // Its answer, asked with Skip, is the count: more than without it.
    await act(async () => release(skipAll))
    expect(await screen.findByTestId('existing-skip-result')).toHaveTextContent('410 people are left to import.')
    expect(dryRuns().filter((request) => request.import_all_anyway).every((request) => request.existing_contacts === 'skip')).toBe(true)

    // Back to the first choice: the first count again, without a new question.
    await user.click(screen.getByRole('radio', { name: /Import only the 260 new/ }))
    expect(screen.getByTestId('existing-skip-result')).toHaveTextContent('260 people are left to import.')
    expect(screen.getByRole('heading', { name: TITLE })).toBeInTheDocument()
  })

  it('says no count under Skip them when Update is chosen with Import all anyway, as that answer was not asked with Skip', async () => {
    answerByChoice(
      split({ total_rows: 1500, new_rows: 260, already_in_job: 150, already_in_crm: 1240 }),
      split({ total_rows: 1500, new_rows: 1500, already_in_crm: 0 })
    )
    renderPage()
    const user = await chooseFile()
    await screen.findByRole('heading', { name: TITLE })

    await user.click(screen.getByRole('radio', { name: /Import all anyway/ }))
    await user.click(updateRadio())

    expect(updateRadio()).toBeChecked()
    expect(screen.getByRole('heading', { name: TITLE })).toBeInTheDocument()
    expect(screen.queryByTestId('existing-skip-result')).not.toBeInTheDocument()
  })
})

describe('NewImportPage: one confirmation, with the words each import needs', () => {
  const TAGGED = 'email,Tags\nqa+a@example.test,"[""archive_rr""]"\nqa+b@example.test,kanga'
  const LIVE = [flow('Cold campaign', 'live', { event_kind: 'list.subscribed', list_id: 'list-cold' })]

  it('keeps Cold (verified) chosen to begin with', async () => {
    renderPage()
    expect(screen.getByRole('radio', { name: /Cold \(verified\)/ })).toBeChecked()
    expect(screen.getByRole('radio', { name: /Warm \/ known/ })).not.toBeChecked()
  })

  it('asks before a warm import, always, and says first that nobody is checked; Start import goes on', async () => {
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga players')
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))

    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent('Start this import?')
    expect(screen.getByTestId('confirm-unchecked')).toHaveTextContent('These people are added without checking their mailboxes.')
    expect(dialog.querySelector('[data-testid]')).toBe(screen.getByTestId('confirm-unchecked'))
    expect(screen.queryByTestId('confirm-archive')).not.toBeInTheDocument()
    expect(screen.queryByTestId('confirm-no-list')).not.toBeInTheDocument()
    expect(batchImport).not.toHaveBeenCalled()

    await user.click(within(dialog).getByRole('button', { name: 'Start import' }))
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(1))
  })

  it('starts nothing when the warm confirmation is cancelled', async () => {
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga players')
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(batchImport).not.toHaveBeenCalled()
    expect(started()).toHaveLength(0)
  })

  it('asks before a cold import into no list, and says no flow that starts from a list will email these people', async () => {
    renderPage()
    const user = await chooseFile()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))

    const dialog = await screen.findByRole('dialog')
    expect(screen.getByTestId('confirm-no-list')).toHaveTextContent("No list is chosen. Flows that start from a list won't email these people.")
    expect(screen.queryByTestId('confirm-unchecked')).not.toBeInTheDocument()
    expect(started()).toHaveLength(0)
    await user.click(within(dialog).getByRole('button', { name: 'Start import' }))
    await waitFor(() => expect(started()).toHaveLength(1))
  })

  it('does not ask before a cold import into a list when no live flow starts', async () => {
    renderPage()
    const user = await chooseFile()
    await chooseLists(user, 'Kanga players')
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(started()).toHaveLength(1))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('puts the missing checks, the missing list and the flows that start in one confirmation, never two', async () => {
    listFlows.mockResolvedValue({ automations: [...LIVE, FLOWS[3]], total: 2, categories: [], uses_text: false })
    renderPage()
    const user = await chooseFile()
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))

    await screen.findByRole('dialog')
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(screen.getByTestId('confirm-unchecked')).toBeInTheDocument()
    expect(screen.getByTestId('confirm-no-list')).toBeInTheDocument()
    expect(screen.getByTestId('confirm-may')).toHaveTextContent('Segment flow')
    const order = ['confirm-unchecked', 'confirm-no-list', 'confirm-may'].map((id) => screen.getByTestId(id))
    expect(order[0].compareDocumentPosition(order[1]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(order[1].compareDocumentPosition(order[2]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('names the live flow and the missing list together for a cold import into the wrong place', async () => {
    listFlows.mockResolvedValue({ automations: [FLOWS[3]], total: 1, categories: [], uses_text: false })
    renderPage()
    const user = await chooseFile()
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await screen.findByRole('dialog')
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(screen.getByTestId('confirm-no-list')).toBeInTheDocument()
    expect(screen.getByTestId('confirm-may')).toBeInTheDocument()
  })

  it('says a list from the archive should be checked first, with the way back as the main button', async () => {
    renderPage()
    const user = await chooseFile(TAGGED, 'archive-rr.csv')
    await chooseLists(user, 'Kanga players')
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))

    const dialog = await screen.findByRole('dialog')
    expect(screen.getByTestId('confirm-archive')).toHaveTextContent('This list comes from the archive. Check the addresses first: choose Cold (verified).')
    expect(screen.getByTestId('confirm-unchecked')).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Choose Cold (verified)' })).toHaveClass('ant-btn-primary')
    expect(within(dialog).getByRole('button', { name: 'Add without checking' })).not.toHaveClass('ant-btn-primary')

    await user.click(within(dialog).getByRole('button', { name: 'Choose Cold (verified)' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(screen.getByRole('radio', { name: /Cold \(verified\)/ })).toBeChecked()
    expect(batchImport).not.toHaveBeenCalled()
  })

  it('adds a list from the archive without checking only when that button is pressed, not by Escape', async () => {
    renderPage()
    const user = await chooseFile(TAGGED, 'archive-rr.csv')
    await chooseLists(user, 'Kanga players')
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    const dialog = await screen.findByRole('dialog')
    await user.keyboard('{Escape}')
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    expect(batchImport).not.toHaveBeenCalled()

    await user.click(within(dialog).getByRole('button', { name: 'Add without checking' }))
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(1))
  })

  it('takes the 14 columns of the archive template for a list from the archive', async () => {
    customLabels = { ...ARCHIVE_LABELS, custom_json_1: 'Tags' }
    renderPage()
    const user = await chooseFile(
      Papa.unparse([
        ['Email', 'First Name', 'Last Name', 'Phone', 'Country', 'State', 'Postcode', 'Self-excluded', 'Marketing allowed', 'Account disabled', 'Archive brand', 'Archive deposits (A$)', 'Archive deposit count', 'Tags'],
        ['qa+a@example.test', 'Ava', 'Reed', '0400000000', 'AU', 'QLD', '4000', 'false', 'true', 'false', 'Royal Reels', '10', '1', '[]']
      ])
    )
    await chooseLists(user, 'Kanga players')
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await screen.findByRole('dialog')
    expect(screen.getByTestId('confirm-archive')).toBeInTheDocument()
  })

  it("says it for the archive's own export too", async () => {
    renderPage()
    const user = await chooseFile(Papa.unparse([ARCHIVE_HEADERS, ...archiveRows(2)]), 'archive.csv')
    await chooseLists(user, 'Kanga players')
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await screen.findByRole('dialog')
    expect(screen.getByTestId('confirm-archive')).toBeInTheDocument()
  })

  it('does not say it for a list that does not come from the archive, and not for a cold import', async () => {
    renderPage()
    const user = await chooseFile('email,Tags\nqa+a@example.test,kanga')
    await chooseLists(user, 'Kanga players')
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await screen.findByRole('dialog')
    expect(screen.queryByTestId('confirm-archive')).not.toBeInTheDocument()
  })
})

describe('NewImportPage: the people who must not be imported are left out by person, not by row', () => {
  const dup = 'qa+dup@example.test'

  it('leaves out every row of a person who is left out on one of them, in the dry run and in the start, and counts people', async () => {
    // The same address on the Royal Reels row (self-excluded) and on the Pokies row (not): one person, left out.
    const rows = archiveRows(4, (index) =>
      index === 0 ? { EmailNormalized: dup, Email: dup, IsSelfExcluded: 'true', PrimaryBrand: 'Royal Reels' } : index === 1 ? { EmailNormalized: dup, Email: dup, PrimaryBrand: 'Pokies' } : {}
    )
    renderPage()
    const user = await chooseFileInList(archiveCsv(rows), 'archive.csv')

    expect(await screen.findByTestId('left-out')).toHaveTextContent('1 of 3 people is left out before anything is sent.')
    expect(screen.getByTestId('left-out-self_excluded')).toHaveTextContent('1 person marked as self-excluded in the archive is left out')
    await waitFor(() => expect(dryRuns()).toHaveLength(1))
    expect(dryRuns()[0].contacts).toEqual([{ email: 'qa+arc0003@example.test' }, { email: 'qa+arc0004@example.test' }])
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await waitFor(() => expect(started()).toHaveLength(1))
    expect((started()[0].contacts as { email: string }[]).map((contact) => contact.email)).toEqual(['qa+arc0003@example.test', 'qa+arc0004@example.test'])
    expect(JSON.stringify(started()[0])).not.toContain(dup)
  })

  it('does the same for a warm import', async () => {
    const rows = archiveRows(3, (index) => (index < 2 ? { EmailNormalized: dup, Email: dup, ...(index === 1 ? { Marketable: 'false' } : {}) } : {}))
    renderPage(status({ on: false }))
    const user = await chooseFile(archiveCsv(rows), 'archive.csv')
    await user.click(screen.getByRole('radio', { name: /Warm \/ known/ }))
    await waitFor(() => expect(screen.getByTestId('start-import')).toBeEnabled())
    await user.click(screen.getByTestId('start-import'))
    await confirmDialog(user)
    await waitFor(() => expect(batchImport).toHaveBeenCalledTimes(1))
    const { contacts } = batchImport.mock.calls[0][0]
    expect(contacts).toHaveLength(1)
    expect(contacts[0].email).toBe('qa+arc0003@example.test')
  })

  it('goes by the column the person matches to Email by hand', async () => {
    renderPage()
    const user = await chooseFileInList(
      [
        'Contact,Alt,IsSelfExcluded',
        'qa+one@example.test,qa+shared@example.test,true',
        'qa+two@example.test,QA+Shared@example.test,false',
        'qa+three@example.test,qa+three-alt@example.test,false'
      ].join('\n')
    )
    // Matched to Contact by itself: the second row is its own person and goes in.
    expect(await screen.findByTestId('left-out')).toHaveTextContent('1 of 3 people is left out before anything is sent.')
    await waitFor(() => expect(dryRuns().at(-1)?.contacts).toEqual([{ email: 'qa+two@example.test' }, { email: 'qa+three@example.test' }]))

    const pick = async (header: string, label: string) => {
      await user.click(within(screen.getByTestId(`match-row-${header}`)).getByRole('combobox'))
      // The dropdown just opened is the last one in the document.
      const options = await screen.findAllByText(label, { selector: '.ant-select-item-option-content' })
      await user.click(options[options.length - 1])
    }
    await pick('Contact', 'Not imported')
    await pick('Alt', 'Email')

    // Now the two rows with the same Alt are one person, and both are left out.
    expect(await screen.findByTestId('left-out')).toHaveTextContent('1 of 2 people is left out before anything is sent.')
    await waitFor(() => expect(dryRuns().at(-1)?.contacts).toEqual([{ email: 'qa+three-alt@example.test' }]))
  })
})
