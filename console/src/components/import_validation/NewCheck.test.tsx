import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, fireEvent, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { message } from 'antd'
import { NewCheck } from './NewCheck'
import { status } from './fixtures'
import { checkJob, stageResult } from './checkFixtures'
import type { EmailValidationStatusBlock } from '../../services/api/emailValidation'

const check = vi.fn()
const getStatus = vi.fn()
const onOpen = vi.fn()

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children: React.ReactNode }) => <a href="/settings">{children}</a>
}))
vi.mock('../../contexts/AuthContext', () => ({
  useAuth: () => ({ workspaces: [{ id: 'ws1', settings: { timezone: 'Australia/Brisbane' } }] })
}))
vi.mock('../../services/api/emailValidation', () => ({
  getEmailValidationStatus: (...args: unknown[]) => getStatus(...args),
  listEmailValidationJobs: vi.fn()
}))
vi.mock('../../services/api/emailValidationChecks', () => ({
  checkEmailList: (...args: unknown[]) => check(...args)
}))
vi.mock('../../services/api/list', () => ({ listsApi: { list: vi.fn() } }))

const LIST = ['qa+one@example.test', 'qa+two@example.test', 'qa+three@example.test'].join('\n')

function renderCheck(validator: EmailValidationStatusBlock | Error = status()) {
  if (validator instanceof Error) getStatus.mockRejectedValue(validator)
  else getStatus.mockResolvedValue(validator)
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <NewCheck workspaceId="ws1" onOpen={onOpen} />
    </QueryClientProvider>
  )
}

/** Pastes a list and waits for the dry run to have answered. */
async function paste(text = LIST) {
  fireEvent.change(screen.getByRole('textbox', { name: 'Addresses' }), { target: { value: text } })
  await screen.findByTestId('check-new-count', undefined, { timeout: 4000 })
}

beforeEach(() => {
  check.mockReset()
  getStatus.mockReset()
  onOpen.mockReset()
  vi.mocked(message.success).mockClear()
})

describe('NewCheck: a pasted list that is too big', () => {
  it('is refused before anything is sent, with words that fit a paste, and cannot start', async () => {
    renderCheck()
    await screen.findByText('On and answering')
    fireEvent.change(screen.getByRole('textbox', { name: 'Addresses' }), { target: { value: 'a'.repeat(30 * 1024 * 1024 + 1) } })

    const box = await screen.findByTestId('check-problem-too-big', undefined, { timeout: 4000 })
    expect(box).toHaveTextContent('This list is too big')
    expect(box).toHaveTextContent('The pasted list is over 30 MB. Split the list and check the parts one by one.')
    expect(screen.getByTestId('start-check')).toBeDisabled()
    expect(screen.getByTestId('start-check-hint')).toHaveTextContent('Fix the list above to start.')
    expect(screen.getByTestId('check-split')).toHaveTextContent('Nothing read yet.')
    expect(check).not.toHaveBeenCalled()
  })

  it('reads the list again once it is short enough', async () => {
    check.mockResolvedValue(stageResult({ new_rows: 3, duplicates_in_file: 0, total_rows: 3 }))
    renderCheck()
    await screen.findByText('On and answering')
    fireEvent.change(screen.getByRole('textbox', { name: 'Addresses' }), { target: { value: 'a'.repeat(30 * 1024 * 1024 + 1) } })
    await screen.findByTestId('check-problem-too-big', undefined, { timeout: 4000 })

    fireEvent.change(screen.getByRole('textbox', { name: 'Addresses' }), { target: { value: LIST } })

    await screen.findByTestId('check-new-count', undefined, { timeout: 4000 })
    expect(screen.queryByTestId('check-problem-too-big')).not.toBeInTheDocument()
    expect(screen.getByTestId('start-check')).toBeEnabled()
  })
})

describe('NewCheck: the form before anything is read', () => {
  it('says plainly that nothing is added to any contact list, and cannot start yet', async () => {
    renderCheck()

    expect(screen.getByText(/Nothing is added to any contact list\./)).toBeInTheDocument()
    expect(screen.getByTestId('notice-nothing-added')).toHaveTextContent('Nothing is added to any contact list')
    expect(screen.getByTestId('start-check')).toBeDisabled()
    expect(screen.getByTestId('start-check-hint')).toHaveTextContent('Paste addresses or choose a file to start.')
    expect(screen.getByTestId('check-split')).toHaveTextContent('Nothing read yet.')
    // Pasting is the first way in, with a labelled box.
    expect(screen.getByRole('textbox', { name: 'Addresses' })).toHaveAttribute('placeholder', 'One address per line')
    await screen.findByText('On and answering')
  })

  it('asks the server nothing before there is a list', async () => {
    renderCheck()
    await screen.findByText('On and answering')

    expect(check).not.toHaveBeenCalled()
  })
})

describe('NewCheck: a pasted list', () => {
  it('asks the server for the split as a dry run, which stages nothing, and says how many addresses go into the check', async () => {
    check.mockResolvedValue(stageResult({ new_rows: 8, duplicates_in_file: 0, total_rows: 8 }))
    renderCheck()
    await paste()

    expect(check).toHaveBeenCalledTimes(1)
    expect(check).toHaveBeenCalledWith({ workspace_id: 'ws1', csv: LIST, dry_run: true })
    expect(screen.getByTestId('check-new-count')).toHaveTextContent('8 addresses go into this check')
    expect(screen.getByTestId('start-check')).toBeEnabled()
    expect(screen.getByTestId('start-check')).toHaveTextContent('Start check (8 addresses)')
  })

  it('says how many are repeated in the list and how many lines are left out', async () => {
    check.mockResolvedValue(stageResult({ new_rows: 7, duplicates_in_file: 2, unusable: 1 }))
    renderCheck()
    await paste()

    const split = screen.getByTestId('check-split')
    expect(split).toHaveTextContent('2 addresses are repeated in your list and are checked once.')
    expect(split).toHaveTextContent('1 line has no address and is left out.')
  })

  it('counts the people the server leaves alone in the dry run: on the suppression list, already contacts', async () => {
    check.mockResolvedValue(stageResult({ new_rows: 6, total_rows: 9, suppressed: 2, already_in_crm: 1 }))
    renderCheck()
    await paste()

    const split = screen.getByTestId('check-split')
    // Only the 6 are checked; the others are left alone and said so.
    expect(screen.getByTestId('check-new-count')).toHaveTextContent('6 addresses go into this check')
    expect(screen.getByTestId('check-suppressed')).toHaveTextContent('2 people are suppressed and are refused before any check.')
    expect(screen.getByTestId('check-already-in-crm')).toHaveTextContent('1 person is already in the CRM and is skipped.')
    expect(split).toBeInTheDocument()
    expect(screen.getByTestId('start-check')).toHaveTextContent('Start check (6 addresses)')
  })

  it('says nothing about people left alone when there are none', async () => {
    check.mockResolvedValue(stageResult({ new_rows: 8, total_rows: 8 }))
    renderCheck()
    await paste()

    expect(screen.queryByTestId('check-suppressed')).not.toBeInTheDocument()
    expect(screen.queryByTestId('check-already-in-crm')).not.toBeInTheDocument()
  })

  it('still starts a check of a list whose addresses are all left alone: the report says who and why', async () => {
    check.mockResolvedValue(stageResult({ new_rows: 0, total_rows: 3, suppressed: 3 }))
    renderCheck()
    await paste()

    expect(screen.getByTestId('check-new-count')).toHaveTextContent('0 addresses go into this check')
    expect(screen.getByTestId('check-suppressed')).toHaveTextContent('3 people are suppressed and are refused before any check.')
    expect(screen.getByTestId('start-check')).toBeEnabled()
    expect(screen.getByTestId('start-check')).toHaveTextContent('Start check')
  })

  it('says that Yahoo and Microsoft start with their checks off and that people at a provider with its checks off end as not checked, without a number per provider', async () => {
    check.mockResolvedValue(stageResult({ new_rows: 8, total_rows: 8 }))
    renderCheck()
    await paste()

    const note = screen.getByTestId('check-not-checked-note')
    expect(note).toHaveTextContent('Yahoo and Microsoft start with their checks off. At a provider whose checks are off, addresses end as "Not checked", neither passed nor rejected.')
    // Yahoo can be switched on in the settings: the note says where they start, not that they can never be checked.
    expect(note).not.toHaveTextContent('cannot be checked')
    // The count says what goes into the check, never that all of it will be checked.
    expect(screen.getByTestId('check-new-count').textContent).not.toMatch(/will be checked/)
    expect(note.textContent).not.toMatch(/\d/)
  })

  it('says nothing about not-checked people when no address goes into the check', async () => {
    check.mockResolvedValue(stageResult({ new_rows: 0, total_rows: 2, suppressed: 2 }))
    renderCheck()
    await paste()

    expect(screen.queryByTestId('check-not-checked-note')).not.toBeInTheDocument()
  })

  it('cannot start when nothing can be staged, and names the lines with no usable address', async () => {
    check.mockResolvedValue(stageResult({ new_rows: 0, total_rows: 0, duplicates_in_file: 0, unusable: 3 }))
    renderCheck()
    await paste()

    expect(screen.getByTestId('start-check')).toBeDisabled()
    expect(screen.getByTestId('start-check-hint')).toHaveTextContent('Nothing to check: 3 lines have no usable address.')
  })

  it('names each reason when there are several, in one sentence', async () => {
    check.mockResolvedValue(stageResult({ new_rows: 0, total_rows: 1, unusable: 1, duplicates_in_file: 2 }))
    renderCheck()
    await paste()

    expect(screen.getByTestId('start-check-hint')).toHaveTextContent('Nothing to check: 1 line has no usable address and 2 lines repeat earlier ones.')
  })

  it('falls back to a plain sentence when the dry run names no reason', async () => {
    check.mockResolvedValue(stageResult({ new_rows: 0, total_rows: 0, duplicates_in_file: 0, unusable: 0 }))
    renderCheck()
    await paste()

    expect(screen.getByTestId('start-check-hint')).toHaveTextContent('There is no new address to check.')
  })

  it('says why the list could not be read, with the server words, and cannot start', async () => {
    check.mockRejectedValue(new Error('a request carries at most 250000 addresses'))
    renderCheck()
    fireEvent.change(screen.getByRole('textbox', { name: 'Addresses' }), { target: { value: LIST } })

    const error = await screen.findByTestId('check-dry-run-error', undefined, { timeout: 4000 })
    expect(error).toHaveTextContent('The list could not be read: a request carries at most 250000 addresses')
    expect(screen.getByTestId('start-check')).toBeDisabled()
  })

  it('goes back to nothing read when the box is emptied', async () => {
    check.mockResolvedValue(stageResult())
    renderCheck()
    await paste()

    fireEvent.change(screen.getByRole('textbox', { name: 'Addresses' }), { target: { value: '' } })
    await waitFor(() => expect(screen.getByTestId('check-split')).toHaveTextContent('Nothing read yet.'), { timeout: 4000 })
    expect(screen.getByTestId('start-check')).toBeDisabled()
  })
})

describe('NewCheck: an uploaded file', () => {
  async function chooseFile(file: File) {
    await userEvent.click(screen.getByText('Upload CSV'))
    const input = document.querySelector('input[type=file]') as HTMLInputElement
    await userEvent.upload(input, file)
  }

  it('reads a CSV, shows its name and size, and sends its text for the dry run', async () => {
    check.mockResolvedValue(stageResult({ new_rows: 3, duplicates_in_file: 0 }))
    renderCheck()
    const text = 'email,name\nqa+one@example.test,Ava\nqa+two@example.test,Noah\nqa+three@example.test,Mia\n'
    await chooseFile(new File([text], 'judge-leads-dec.csv', { type: 'text/csv' }))

    const chosen = await screen.findByTestId('check-file-chosen')
    expect(chosen).toHaveTextContent('judge-leads-dec.csv')
    await screen.findByTestId('check-new-count', undefined, { timeout: 4000 })
    expect(check).toHaveBeenCalledWith({ workspace_id: 'ws1', csv: text, dry_run: true })
    expect(screen.getByRole('button', { name: 'Replace file' })).toBeInTheDocument()
  })

  it('says what to do about an Excel file, and cannot start', async () => {
    renderCheck()
    await chooseFile(new File(['PK'], 'judge.xlsx', { type: 'application/vnd.ms-excel' }))

    expect(await screen.findByTestId('check-problem-excel')).toHaveTextContent('judge.xlsx is an Excel file. Save it as CSV')
    expect(screen.getByTestId('start-check')).toBeDisabled()
    expect(screen.getByTestId('start-check-hint')).toHaveTextContent('Fix the file above to start.')
    expect(check).not.toHaveBeenCalled()
  })

  it('says a file the browser could not read is unreadable, in the page\'s own words when the browser gave none', async () => {
    vi.spyOn(FileReader.prototype, 'readAsText').mockImplementation(function (this: FileReader) {
      this.onerror?.(new ProgressEvent('error') as ProgressEvent<FileReader>)
    })
    renderCheck()
    await chooseFile(new File(['x'], 'gone.csv', { type: 'text/csv' }))

    const box = await screen.findByTestId('check-problem-unreadable')
    expect(box).toHaveTextContent('This file could not be read')
    // Nothing in English that the person's language does not have: only the title, which is translated.
    expect(box.querySelectorAll('p')).toHaveLength(0)
    expect(check).not.toHaveBeenCalled()
    vi.restoreAllMocks()
  })

  it('says a file with no addresses is empty', async () => {
    renderCheck()
    await chooseFile(new File(['\n \n'], 'blank.csv', { type: 'text/csv' }))

    expect(await screen.findByTestId('check-problem-empty')).toHaveTextContent('This file has no addresses')
    expect(check).not.toHaveBeenCalled()
  })

  it('says a file that is not a CSV is not one', async () => {
    renderCheck()
    await chooseFile(new File(['%PDF'], 'list.pdf', { type: 'application/pdf' }))

    expect(await screen.findByTestId('check-problem-not-csv')).toHaveTextContent('list.pdf is not a CSV file')
  })
})

describe('NewCheck: the validator', () => {
  it.each([
    ['switched off', status({ on: false }), 'Switched off'],
    ['not set up', status({ configured: false, on: false }), 'Not set up']
  ])('warns when it is %s that nothing moves, not even the free rules, and still lets a check start: it waits', async (_name, block, title) => {
    check.mockResolvedValue(stageResult())
    renderCheck(block)
    await screen.findByText(title)
    await paste()

    const notice = screen.getByTestId('notice-check-validator')
    expect(notice).toHaveTextContent('Nothing is checked while the validator is switched off or not set up, not even by the free rules.')
    expect(notice).not.toHaveTextContent('The free rules still decide what they can')
    expect(screen.getByTestId('start-check')).toBeEnabled()
    expect(screen.getByRole('link', { name: /Email validation settings/ })).toBeInTheDocument()
  })

  it('warns when it is not answering that the free rules still decide what they can, and still lets a check start', async () => {
    check.mockResolvedValue(stageResult())
    renderCheck(status({ reachable: false, reachable_error: 'the probe could not be reached' }))
    await screen.findByText('Not answering')
    await paste()

    expect(screen.getByTestId('notice-check-validator')).toHaveTextContent('The free rules still decide what they can. A mailbox check waits')
    expect(screen.getByTestId('start-check')).toBeEnabled()
  })

  it('says why it is not answering in plain words, with the server words behind Details', async () => {
    const raw = 'the probe could not be reached: dial tcp: lookup validator.invalid on 127.0.0.11:53: no such host'
    renderCheck(status({ reachable: false, reachable_error: raw }))

    const block = await screen.findByTestId('check-validator')
    await screen.findByText("The validator's address can't be reached")
    const details = within(block).getByTestId('check-validator-details')
    expect(details.tagName).toBe('DETAILS')
    expect(details).toHaveTextContent(raw)
    // Outside Details the page never shows what the resolver said.
    const clone = block.cloneNode(true) as HTMLElement
    clone.querySelectorAll('details').forEach((node) => node.remove())
    expect(clone.textContent).not.toContain('dial tcp')
    expect(clone.textContent).not.toContain('no such host')
  })

  it('says a refused token as a refusal', async () => {
    renderCheck(status({ reachable: false, reachable_error: 'Access token rejected' }))

    expect(await screen.findByText('The validator refused the access token')).toBeInTheDocument()
  })

  it('says validator in its titles and sentences, never checker or Reacher', async () => {
    renderCheck(status({ on: false }))

    await screen.findByText('Switched off')
    const panel = screen.getByTestId('check-panel').textContent ?? ''
    expect(panel).toContain('The validator is not available now')
    expect(panel).not.toMatch(/checker|Reacher/i)
  })

  it('shows no warning when it is on and answering', async () => {
    renderCheck()

    await screen.findByText('On and answering')
    expect(screen.queryByTestId('notice-check-validator')).not.toBeInTheDocument()
  })

  it('says its status could not be read, and does not block the check', async () => {
    check.mockResolvedValue(stageResult())
    renderCheck(new Error('Failed to fetch'))
    await screen.findByText("The validator's status could not be read")
    await paste()

    expect(screen.queryByTestId('notice-check-validator')).not.toBeInTheDocument()
    expect(screen.getByTestId('start-check')).toBeEnabled()
  })
})

describe('NewCheck: starting', () => {
  it('stages the list for real, without the dry run, and opens the check it started', async () => {
    check.mockResolvedValueOnce(stageResult({ new_rows: 3, duplicates_in_file: 0 }))
    check.mockResolvedValueOnce({ ...stageResult({ dry_run: false }), job_id: 'check-new', job: checkJob({ id: 'check-new', name: 'Check 2026-12-12 11:02' }) })
    renderCheck()
    await paste()

    await userEvent.click(screen.getByTestId('start-check'))

    await waitFor(() => expect(onOpen).toHaveBeenCalledWith('check-new'))
    expect(check).toHaveBeenLastCalledWith({ workspace_id: 'ws1', name: undefined, csv: LIST })
    expect(message.success).toHaveBeenCalledWith('Check started: Check 2026-12-12 11:02')
  })

  it('names the check as the person typed, or else after the file', async () => {
    check.mockResolvedValue({ ...stageResult({ dry_run: false }), job_id: 'check-new', job: checkJob({ id: 'check-new' }) })
    renderCheck()
    await paste()
    await userEvent.type(screen.getByLabelText('Name (optional)'), '  Judge leads, December  ')

    await userEvent.click(screen.getByTestId('start-check'))

    await waitFor(() => expect(onOpen).toHaveBeenCalled())
    expect(check).toHaveBeenLastCalledWith({ workspace_id: 'ws1', name: 'Judge leads, December', csv: LIST })
  })

  it('says so, and stays, when the server does not accept the check', async () => {
    check.mockResolvedValueOnce(stageResult())
    check.mockRejectedValueOnce(new Error('You do not have access to this workspace'))
    renderCheck()
    await paste()

    await userEvent.click(screen.getByTestId('start-check'))

    const alert = await screen.findByText('The check could not be started')
    expect(alert).toBeInTheDocument()
    expect(screen.getByText('You do not have access to this workspace')).toBeInTheDocument()
    expect(onOpen).not.toHaveBeenCalled()
    expect(screen.getByTestId('start-check')).toBeEnabled()
  })

  it('starts one check when Start is pressed twice in the same tick', async () => {
    check.mockResolvedValueOnce(stageResult({ new_rows: 3, duplicates_in_file: 0 }))
    check.mockImplementation(
      () => new Promise((resolve) => setTimeout(() => resolve({ ...stageResult({ dry_run: false }), job_id: 'check-new', job: checkJob({ id: 'check-new' }) }), 50))
    )
    renderCheck()
    await paste()
    const button = screen.getByTestId('start-check')

    // Both clicks land before React has drawn the loading state.
    fireEvent.click(button)
    fireEvent.click(button)

    await waitFor(() => expect(onOpen).toHaveBeenCalledTimes(1))
    const starts = check.mock.calls.filter(([request]) => !(request as { dry_run?: boolean }).dry_run)
    expect(starts).toHaveLength(1)
  })

  it('lets Start be pressed again after the server refused the check', async () => {
    check.mockResolvedValueOnce(stageResult())
    check.mockRejectedValueOnce(new Error('You do not have access to this workspace'))
    check.mockResolvedValueOnce({ ...stageResult({ dry_run: false }), job_id: 'check-new', job: checkJob({ id: 'check-new' }) })
    renderCheck()
    await paste()

    await userEvent.click(screen.getByTestId('start-check'))
    await screen.findByText('You do not have access to this workspace')
    await userEvent.click(screen.getByTestId('start-check'))

    await waitFor(() => expect(onOpen).toHaveBeenCalledWith('check-new'))
  })

  it('says so when the server staged nothing', async () => {
    check.mockResolvedValueOnce(stageResult())
    check.mockResolvedValueOnce({ ...stageResult({ dry_run: false }), job_id: undefined })
    renderCheck()
    await paste()

    await userEvent.click(screen.getByTestId('start-check'))

    expect(await screen.findByText('There was no address to check.')).toBeInTheDocument()
    expect(onOpen).not.toHaveBeenCalled()
  })
})
