import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ApiError } from '../../../services/api/errors'
import { counts } from '../fixtures'
import { feedRow, feedRows, poll, runningJob, stoppedByOthers, stoppedByOutlook, stoppedLane } from './jobFixtures'
import { calls, env, renderPage, resetKit } from './jobPageKit'

vi.mock('@tanstack/react-router', async () => {
  const kit = await import('./jobPageMocks')
  return { useParams: () => ({ workspaceId: 'ws1', jobId: kit.env.jobId }), Link: kit.routerLink }
})
vi.mock('../../../contexts/AuthContext', async () => {
  const kit = await import('./jobPageMocks')
  return { useAuth: () => ({ workspaces: kit.workspaces, user: kit.env.user }) }
})
vi.mock('../../../services/api/auth', async () => (await import('./jobPageMocks')).authApiMock)
vi.mock('../../../services/api/workspace', async () => (await import('./jobPageMocks')).workspaceApiMock)
vi.mock('../../../hooks/useIsNarrow', async () => {
  const kit = await import('./jobPageMocks')
  return { useIsNarrow: () => kit.env.narrow }
})
vi.mock('../../../services/api/emailValidationJob', async () => {
  const kit = await import('./jobPageMocks')
  return {
    getEmailValidationJob: (...args: unknown[]) => kit.calls.getJob(...args),
    getEmailValidationFeed: (...args: unknown[]) => kit.calls.getFeed(...args),
    actOnEmailValidationJob: (...args: unknown[]) => kit.calls.act(...args),
    restartEmailValidationMicrosoftLane: (...args: unknown[]) => kit.calls.restart(...args)
  }
})
vi.mock('../../../services/api/emailValidation', async () => {
  const kit = await import('./jobPageMocks')
  return {
    listEmailValidationJobs: vi.fn(),
    getEmailValidationStatus: vi.fn(),
    downloadEmailValidationReport: (...args: unknown[]) => kit.calls.downloadReport(...args),
    testEmailValidationConnection: (...args: unknown[]) => kit.calls.testConnection(...args)
  }
})
vi.mock('../../../services/api/list', async () => {
  const kit = await import('./jobPageMocks')
  return { listsApi: { list: async () => ({ lists: kit.lists }) } }
})
vi.mock('../../../lib/download', async () => {
  const kit = await import('./jobPageMocks')
  return { downloadBlob: (...args: unknown[]) => kit.calls.downloadBlob(...args) }
})

const REASON = 'Microsoft answers again, checked by hand'

/** The addresses of the job still to ask: 840 of them Microsoft's, 1,200 Gmail's. */
const ETA = {
  rows_ahead: 0,
  seconds_per_probe: 15,
  next_start_at: '2026-12-11T19:47:00Z',
  finish_at: '2026-12-12T22:00:00Z',
  pending_by_group: { microsoft: 840, gmail: 1200 }
}

/** A running import whose Microsoft checks are stopped while the other providers go on. */
const stopped = (jobOverrides = {}, validatorOverrides = {}) =>
  poll({ eta: ETA, ...jobOverrides }, { microsoft_lane: stoppedLane(), ...validatorOverrides })

/** The same import after an owner started the Microsoft checks again. */
const restarted = (laneOverrides = {}) =>
  poll(
    { eta: ETA },
    {
      microsoft_lane: stoppedLane({
        stopped: false,
        restarted_at: '2026-12-11T19:50:00Z',
        restarted_by: 'owner@example.test',
        restart_reason: REASON,
        ...laneOverrides
      })
    }
  )

const members = (role: string) => ({
  members: [
    { user_id: 'user-owner', role },
    { user_id: 'user-other', role: 'member' }
  ]
})

beforeEach(() => {
  resetKit()
  calls.getMembers.mockResolvedValue(members('owner'))
})
afterEach(() => {
  vi.useRealTimers()
})

describe('the Microsoft checks stopped, while the other providers go on', () => {
  it('says since when, how many got no answer, how many people wait, and that nobody is lost', async () => {
    renderPage(stopped())

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('The Microsoft checks stopped')
    expect(notice).toHaveTextContent(
      '4 of the last 22 Microsoft checks got no answer. The Microsoft checks stopped themselves on Sat 12 Dec, 04:30 (Australia/Brisbane).'
    )
    expect(notice).toHaveTextContent('840 people of this import are waiting for Microsoft.')
    expect(notice).toHaveTextContent('The other providers go on.')
    expect(notice).toHaveTextContent('Nobody is lost or rejected because of this.')
    expect(notice).toHaveTextContent('The checks stay stopped until a workspace owner starts them again.')
    // The server's English sentence is data for other readers: the page words it itself.
    expect(notice).not.toHaveTextContent('4 of the last 22 checks got no answer')
  })

  it('says when the checks go on by themselves, and not while an owner has paused Microsoft too', async () => {
    const resting = () => {
      const poll = stopped()
      poll.validator.microsoft_lane = { ...poll.validator.microsoft_lane!, resumes_at: '2026-12-13T22:40:00Z', rest_hours: 12 }
      return poll
    }
    const first = renderPage(resting())
    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('The checks go on by themselves on Mon 14 Dec, 08:40 (Australia/Brisbane).')
    expect(notice).not.toHaveTextContent('until a workspace owner starts them again')
    first.unmount()

    const paused = resting()
    paused.job.eta = { ...paused.job.eta!, paused_by_group: { microsoft: 840 } }
    renderPage(paused)
    expect(await screen.findByTestId('notice-microsoft-stopped')).toHaveTextContent(
      'Microsoft is also paused in the settings, so the checks go on only after a workspace owner ends that pause.'
    )
    expect(screen.getByTestId('notice-microsoft-stopped')).not.toHaveTextContent('by themselves')
  })

  it('says that they went on by themselves after the rest', async () => {
    const poll = stopped()
    poll.validator.microsoft_lane = { stopped: false, restarted_at: '2026-12-13T22:40:00Z', restarted_by: 'automatic' }
    renderPage(poll)
    expect(await screen.findByTestId('microsoft-restarted')).toHaveTextContent(
      'The Microsoft checks went on by themselves on Mon 14 Dec, 08:40 (Australia/Brisbane).'
    )
    expect(screen.queryByTestId('notice-microsoft-stopped')).not.toBeInTheDocument()
  })

  it('says the other providers go on only while they do: not when the job waits for another reason', async () => {
    const { unmount } = renderPage(stopped())
    expect(await screen.findByTestId('notice-microsoft-stopped')).toHaveTextContent('The other providers go on.')
    unmount()

    for (const reason of ['daily_cap', 'queued', 'validator_off', 'validator_unreachable', 'waiting_for_retry']) {
      calls.getJob.mockReset()
      const view = renderPage(stopped({ waiting_reason: reason }))
      const notice = await screen.findByTestId('notice-microsoft-stopped')
      expect(notice).toHaveTextContent('4 of the last 22 Microsoft checks got no answer.')
      expect(notice).toHaveTextContent('840 people of this import are waiting for Microsoft.')
      expect(notice, reason).not.toHaveTextContent('The other providers go on.')
      view.unmount()
    }

    // A paused job checks nobody either.
    calls.getJob.mockReset()
    renderPage(stopped({ state: 'paused', waiting_reason: 'paused' }))
    expect(await screen.findByTestId('notice-microsoft-stopped')).not.toHaveTextContent('The other providers go on.')
  })

  it('keeps the job running, and its finish time says it is for the other providers', async () => {
    renderPage(stopped())

    await screen.findByTestId('notice-microsoft-stopped')
    expect(screen.getByTestId('job-state')).toHaveTextContent('Running')
    expect(screen.getByTestId('job-estimate')).toHaveTextContent(
      'Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane) for the other providers.'
    )
  })

  it('says one person with the singular', async () => {
    renderPage(stopped({ eta: { ...ETA, pending_by_group: { microsoft: 1, gmail: 5 } } }))

    expect(await screen.findByTestId('notice-microsoft-stopped')).toHaveTextContent(
      '1 person of this import is waiting for Microsoft.'
    )
  })

  it('tells nothing of a stop that holds nobody of this import', async () => {
    renderPage(stopped({ eta: { ...ETA, pending_by_group: { gmail: 1200 } } }))

    expect(await screen.findByTestId('job-summary')).toBeInTheDocument()
    expect(screen.queryByTestId('notice-microsoft-stopped')).not.toBeInTheDocument()
    expect(screen.queryByText(/for the other providers/)).not.toBeInTheDocument()
    expect(calls.getMembers).not.toHaveBeenCalled()
  })

  it('says nothing for Microsoft checks that never stopped, and does not ask who the owner is', async () => {
    renderPage(poll({ eta: ETA }))

    expect(await screen.findByTestId('job-summary')).toBeInTheDocument()
    expect(screen.queryByTestId('notice-microsoft-stopped')).not.toBeInTheDocument()
    expect(screen.queryByTestId('microsoft-restarted')).not.toBeInTheDocument()
    expect(calls.getMembers).not.toHaveBeenCalled()
  })

  it('names only the group that stopped them, with its count and its limit: outlook.com', async () => {
    renderPage(stopped({}, { microsoft_lane: stoppedByOutlook() }))

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent(
      '16 of the last 30 checks at outlook.com got no answer (the limit is 15). The Microsoft checks stopped themselves on Sat 12 Dec, 04:30 (Australia/Brisbane).'
    )
    // The other group is fine and is not mentioned, with none of its figures.
    expect(notice).not.toHaveTextContent('other Microsoft domains')
    expect(notice).not.toHaveTextContent('the limit is 5')
    expect(notice).not.toHaveTextContent('1 of the last 30')
  })

  it('names only the group that stopped them, with its count and its limit: the other Microsoft domains', async () => {
    renderPage(stopped({}, { microsoft_lane: stoppedByOthers() }))

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent(
      '6 of the last 30 checks at the other Microsoft domains got no answer (the limit is 5). The Microsoft checks stopped themselves on Sat 12 Dec, 04:30 (Australia/Brisbane).'
    )
    expect(notice).not.toHaveTextContent('outlook.com')
    expect(notice).not.toHaveTextContent('the limit is 15')
    expect(notice).not.toHaveTextContent('2 of the last 30')
  })

  it('names outlook.com for a stop by window B, and the other Microsoft domains for a stop by window A, whichever the numbers', async () => {
    // The two windows with the same numbers: only the name of the window that stopped it tells them apart.
    const window = { silent: 7, of: 30, max: 5 }
    const { unmount } = renderPage(
      stopped({}, { microsoft_lane: stoppedByOutlook({ silent: 7, window_a: window, window_b: window }) })
    )
    expect(await screen.findByTestId('notice-microsoft-stopped')).toHaveTextContent(
      '7 of the last 30 checks at outlook.com got no answer (the limit is 5).'
    )
    unmount()

    calls.getJob.mockReset()
    renderPage(stopped({}, { microsoft_lane: stoppedByOthers({ silent: 7, window_a: window, window_b: window }) }))
    expect(await screen.findByTestId('notice-microsoft-stopped')).toHaveTextContent(
      '7 of the last 30 checks at the other Microsoft domains got no answer (the limit is 5).'
    )
  })

  it('falls back to the plain count when the server names a window without its limit', async () => {
    renderPage(stopped({}, { microsoft_lane: stoppedByOutlook({ window_b: { silent: 16, of: 30 } as never }) }))

    expect(await screen.findByTestId('notice-microsoft-stopped')).toHaveTextContent(
      '16 of the last 30 Microsoft checks got no answer. The Microsoft checks stopped themselves'
    )
  })

  it('words a stop whose counts the server did not send without the numbers', async () => {
    renderPage(stopped({}, { microsoft_lane: { stopped: true } }))

    expect(await screen.findByTestId('notice-microsoft-stopped')).toHaveTextContent(
      'Too many Microsoft checks got no answer. The Microsoft checks stopped themselves.'
    )
  })
})

describe('only Microsoft is left', () => {
  const onlyMicrosoft = () =>
    stopped({
      waiting_reason: 'microsoft_stopped',
      // With only Microsoft left the server gives no time.
      eta: { rows_ahead: 0, seconds_per_probe: 15, pending_by_group: { microsoft: 840 } },
      counts: counts({ total: 5000, staged: 840, checked: 4160, passed: 3500, passed_safe: 3400, passed_risky: 100, rejected: 660, inserted: 3500 })
    })

  it('shows it as waiting for Microsoft, with one notice, no time and no other providers', async () => {
    renderPage(onlyMicrosoft())

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(screen.getByTestId('job-state')).toHaveTextContent('Waiting: Microsoft stopped')
    expect(notice).toHaveTextContent("Everything left to check is Microsoft's, so the import waits.")
    expect(notice).not.toHaveTextContent('The other providers go on.')
    expect(screen.queryByTestId('notice-waiting')).not.toBeInTheDocument()
    expect(screen.queryByText(/Expected to finish/)).not.toBeInTheDocument()
    expect(screen.queryByText(/The next check/)).not.toBeInTheDocument()
  })

  it('still tells the stop when the server leaves its details out', async () => {
    renderPage(poll({ waiting_reason: 'microsoft_stopped', eta: { rows_ahead: 0, seconds_per_probe: 15 } }))

    expect(await screen.findByTestId('notice-microsoft-stopped')).toHaveTextContent(
      'Too many Microsoft checks got no answer. The Microsoft checks stopped themselves.'
    )
  })
})

describe('a check says "check", not "import"', () => {
  it('words the stop of the Microsoft checks for a check', async () => {
    renderPage(stopped({ kind: 'check', eta: { ...ETA, pending_by_group: { microsoft: 1, gmail: 5 } } }))
    expect(await screen.findByTestId('notice-microsoft-stopped')).toHaveTextContent(
      '1 person of this check is waiting for Microsoft.'
    )
    expect(screen.getByTestId('notice-microsoft-stopped')).not.toHaveTextContent('import')
  })

  it('says the check waits when only Microsoft is left', async () => {
    renderPage(
      stopped({
        kind: 'check',
        waiting_reason: 'microsoft_stopped',
        eta: { rows_ahead: 0, seconds_per_probe: 15, pending_by_group: { microsoft: 840 } }
      })
    )
    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('840 people of this check are waiting for Microsoft.')
    expect(notice).toHaveTextContent("Everything left to check is Microsoft's, so the check waits.")
    expect(notice).not.toHaveTextContent('import')
  })

  it('says the check goes on by itself when the validator is taken off a block list', async () => {
    renderPage(poll({ kind: 'check', waiting_reason: 'probe_ip_listed' }, { hold: 'probe_ip_listed' }))
    const notice = await screen.findByTestId('notice-probe-ip-listed')
    expect(notice).toHaveTextContent('The check goes on by itself when it is taken off.')
    expect(notice).not.toHaveTextContent('import')
  })

  it('says a check waits while no server that is on can check and one of them rests, and that nobody is rejected for it', async () => {
    renderPage(poll({ kind: 'check', waiting_reason: 'port_25_stalls' }))
    const notice = await screen.findByTestId('notice-port-25-stalls')
    expect(notice).toHaveTextContent("Waiting: the checker's servers are resting")
    expect(notice).toHaveTextContent('at least one of them rests because it got no answer in time from the mail servers')
    expect(notice).toHaveTextContent('Nobody is rejected because of it.')
    expect(notice).toHaveTextContent('The results so far stay.')
    expect(notice).not.toHaveTextContent('import')
  })

  it('says the people of an import stay while the servers rest', async () => {
    renderPage(poll({ kind: 'upload', waiting_reason: 'port_25_stalls' }))
    expect(await screen.findByTestId('notice-port-25-stalls')).toHaveTextContent('The people already added stay in the list.')
  })

  it('keeps the words of an import for an import', async () => {
    renderPage(poll({ kind: 'upload', waiting_reason: 'probe_ip_listed' }, { hold: 'probe_ip_listed' }))
    expect(await screen.findByTestId('notice-probe-ip-listed')).toHaveTextContent('The import goes on by itself when it is taken off.')
  })

  it('says nothing of an import in the other two reasons', async () => {
    const { unmount } = renderPage(poll({ kind: 'check', waiting_reason: 'waiting_for_retry' }))
    expect(await screen.findByTestId('notice-waiting-for-retry')).not.toHaveTextContent('import')
    unmount()
    calls.getJob.mockReset()
    renderPage(poll({ kind: 'check', waiting_reason: 'control_inbox_failed' }, { hold: 'control_inbox_failed' }))
    expect(await screen.findByTestId('notice-control-inbox-failed')).not.toHaveTextContent('import')
  })

  it('words a paused check, a validator that is off and one that does not answer for a check, and keeps the test button', async () => {
    const cases: Array<[string, Record<string, unknown>, Record<string, unknown>, string, string, string]> = [
      ['notice-paused', { state: 'paused', waiting_reason: 'paused' }, {}, 'Nothing is checked until you resume. The results so far stay.', 'Nothing is checked until you resume. The people already added stay in the list.', ''],
      ['notice-validator-off', { waiting_reason: 'validator_off' }, {}, 'The check goes on by itself when it is.', 'The import goes on by itself when it is.', ''],
      [
        'notice-validator-unreachable',
        { waiting_reason: 'validator_unreachable' },
        { reachable: false },
        'The check goes on by itself as soon as the validator answers. The results so far stay.',
        'The import goes on by itself as soon as the validator answers. The people already added stay in the list.',
        'test-connection'
      ],
      [
        'notice-validator-unreachable',
        { waiting_reason: 'validator_unreachable' },
        { blocked: 'the probe answered by a verification method that was not chosen; run Test connection to clear this' },
        'Nothing is asked until a test of the connection passes. The results so far stay.',
        'Nothing is asked until a test of the connection passes. The people already added stay in the list.',
        'test-connection'
      ]
    ]
    for (const [testId, job, validatorOverrides, forCheck, forImport, button] of cases) {
      calls.getJob.mockReset()
      let view = renderPage(poll({ kind: 'check', ...job }, validatorOverrides))
      let notice = await screen.findByTestId(testId)
      expect(notice).toHaveTextContent(forCheck)
      expect(notice).not.toHaveTextContent(forImport)
      expect(notice).not.toHaveTextContent('added')
      if (button) expect(within(notice).getByTestId(button)).toBeInTheDocument()
      view.unmount()

      calls.getJob.mockReset()
      view = renderPage(poll({ kind: 'upload', ...job }, validatorOverrides))
      notice = await screen.findByTestId(testId)
      expect(notice).toHaveTextContent(forImport)
      if (button) expect(within(notice).getByTestId(button)).toBeInTheDocument()
      view.unmount()
    }
  })

  it('words the providers that are not trusted the same for both', async () => {
    renderPage(poll({ kind: 'check', eta: ETA }, { brakes: [{ provider_group: 'gmail', invalid: 21, of: 50 }] }))
    expect(await screen.findByTestId('notice-brakes')).not.toHaveTextContent('import')
  })
})

describe('who may start the Microsoft checks again', () => {
  it('gives a workspace owner the button', async () => {
    renderPage(stopped())

    const button = await screen.findByTestId('restart-microsoft')
    expect(button).toHaveTextContent('Start the Microsoft checks again')
    expect(calls.getMembers).toHaveBeenCalledWith('ws1')
  })

  it('gives a member who is not an owner the sentence and no button', async () => {
    calls.getMembers.mockResolvedValue(members('member'))
    renderPage(stopped())

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    await waitFor(() => expect(calls.getMembers).toHaveBeenCalled())
    expect(notice).toHaveTextContent('until a workspace owner starts them again')
    expect(screen.queryByTestId('restart-microsoft')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Microsoft/ })).not.toBeInTheDocument()
  })

  it('gives a user who is not in the list of members no button', async () => {
    env.user = { id: 'user-stranger', email: 'stranger@example.test' }
    renderPage(stopped())

    await screen.findByTestId('notice-microsoft-stopped')
    await waitFor(() => expect(calls.getMembers).toHaveBeenCalled())
    expect(screen.queryByTestId('restart-microsoft')).not.toBeInTheDocument()
  })

  it('gives no button when the members cannot be read', async () => {
    calls.getMembers.mockRejectedValue(new Error('The server did not answer'))
    renderPage(stopped())

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    await waitFor(() => expect(calls.getMembers).toHaveBeenCalled())
    expect(notice).toHaveTextContent('until a workspace owner starts them again')
    expect(screen.queryByTestId('restart-microsoft')).not.toBeInTheDocument()
  })

  it('shows no button while it is not known yet, and then the right one', async () => {
    let answer: (value: unknown) => void = () => {}
    calls.getMembers.mockReturnValue(new Promise((resolve) => (answer = resolve)))
    renderPage(stopped())

    await screen.findByTestId('notice-microsoft-stopped')
    expect(screen.queryByTestId('restart-microsoft')).not.toBeInTheDocument()
    answer(members('owner'))
    expect(await screen.findByTestId('restart-microsoft')).toBeInTheDocument()
  })

  it('treats the platform admin as an owner without asking for the members', async () => {
    env.user = { id: 'user-root', email: 'root@example.test' }
    renderPage(stopped())

    expect(await screen.findByTestId('restart-microsoft')).toBeInTheDocument()
    expect(calls.getMembers).not.toHaveBeenCalled()
  })
})

describe('starting the Microsoft checks again', () => {
  it('asks for a reason of at least ten characters, with the focus in the field', async () => {
    const user = userEvent.setup()
    renderPage(stopped())

    const button = await screen.findByTestId('restart-microsoft')
    expect(button).toHaveAttribute('aria-expanded', 'false')
    await user.click(button)

    const panel = screen.getByTestId('restart-panel')
    expect(button).toHaveAttribute('aria-expanded', 'true')
    expect(panel).toHaveAccessibleName('Start the Microsoft checks again?')
    expect(panel).toHaveAccessibleDescription(/The checks go on from where they stopped/)
    expect(panel).toHaveTextContent('If Microsoft still does not answer, they stop again.')
    const field = screen.getByLabelText('Why are you starting them again?')
    expect(field).toHaveFocus()
    expect(screen.getByTestId('restart-hint')).toHaveTextContent('At least 10 characters. It is kept with the stop. 0 so far.')
    expect(screen.getByTestId('restart-confirm')).toBeDisabled()

    await user.type(field, 'too short')
    expect(screen.getByTestId('restart-hint')).toHaveTextContent('9 so far.')
    expect(screen.getByTestId('restart-confirm')).toBeDisabled()
    await user.type(field, '!')
    expect(screen.getByTestId('restart-hint')).toHaveTextContent('10 so far.')
    expect(screen.getByTestId('restart-confirm')).toBeEnabled()
    expect(calls.restart).not.toHaveBeenCalled()
  })

  it('does not count the spaces around the reason', async () => {
    const user = userEvent.setup()
    renderPage(stopped())

    await user.click(await screen.findByTestId('restart-microsoft'))
    await user.type(screen.getByTestId('restart-reason'), '      short      ')
    expect(screen.getByTestId('restart-hint')).toHaveTextContent('5 so far.')
    expect(screen.getByTestId('restart-confirm')).toBeDisabled()
  })

  it('closes with Escape and puts the focus back on the button', async () => {
    const user = userEvent.setup()
    renderPage(stopped())

    const button = await screen.findByTestId('restart-microsoft')
    await user.click(button)
    expect(screen.getByTestId('restart-reason')).toHaveFocus()
    await user.keyboard('{Escape}')

    expect(screen.queryByTestId('restart-panel')).not.toBeInTheDocument()
    expect(button).toHaveFocus()
    expect(calls.restart).not.toHaveBeenCalled()
  })

  it('closes with "Keep them stopped" and puts the focus back on the button', async () => {
    const user = userEvent.setup()
    renderPage(stopped())

    const button = await screen.findByTestId('restart-microsoft')
    await user.click(button)
    await user.click(screen.getByTestId('restart-keep'))

    expect(screen.queryByTestId('restart-panel')).not.toBeInTheDocument()
    expect(button).toHaveFocus()
    expect(calls.restart).not.toHaveBeenCalled()
  })

  it('starts them once with the reason, however many times the button is pressed, and then tells who did it', async () => {
    const user = userEvent.setup()
    let release: (value: { success: boolean }) => void = () => {}
    calls.restart.mockReturnValue(new Promise((resolve) => (release = resolve)))
    renderPage(stopped())

    await user.click(await screen.findByTestId('restart-microsoft'))
    await user.click(screen.getByTestId('restart-reason'))
    await user.paste(`  ${REASON}  `)
    const confirm = screen.getByTestId('restart-confirm')
    await user.dblClick(confirm)
    await user.click(confirm)

    expect(calls.restart).toHaveBeenCalledTimes(1)
    expect(calls.restart).toHaveBeenCalledWith('ws1', 'web', REASON)
    // The job is read again once the server said yes; the answer now carries who and when.
    calls.getJob.mockResolvedValue(restarted())
    release({ success: true })

    const line = await screen.findByTestId('microsoft-restarted')
    expect(screen.queryByTestId('notice-microsoft-stopped')).not.toBeInTheDocument()
    expect(line).toHaveTextContent('The Microsoft checks were started again by owner on Sat 12 Dec, 05:50 (Australia/Brisbane).')
    expect(line).toHaveTextContent(`Reason given: ${REASON}`)
    // The button is gone with the notice: the focus is on the line, not lost on the page.
    await waitFor(() => expect(line).toHaveFocus())
    expect(calls.restart).toHaveBeenCalledTimes(1)
  })

  it('says a stop that the server refuses with a short reason in plain words and keeps the panel', async () => {
    const user = userEvent.setup()
    calls.restart.mockRejectedValue(new ApiError('a reason of at least 10 characters is required', 400))
    renderPage(stopped())

    await user.click(await screen.findByTestId('restart-microsoft'))
    await user.click(screen.getByTestId('restart-reason'))
    await user.paste(REASON)
    await user.click(screen.getByTestId('restart-confirm'))

    expect(await screen.findByTestId('restart-error')).toHaveTextContent('The reason needs at least 10 characters.')
    expect(screen.getByTestId('restart-panel')).toBeInTheDocument()
    expect(screen.getByTestId('restart-confirm')).toBeEnabled()
    expect(screen.getByTestId('restart-reason')).toHaveValue(REASON)
  })

  it('says it in plain words when the server says only an owner may (403), and lets the owner try again', async () => {
    const user = userEvent.setup()
    calls.restart.mockRejectedValueOnce(new ApiError('only a workspace owner can start the Microsoft lane again', 403))
    renderPage(stopped())

    await user.click(await screen.findByTestId('restart-microsoft'))
    await user.click(screen.getByTestId('restart-reason'))
    await user.paste(REASON)
    await user.click(screen.getByTestId('restart-confirm'))
    expect(await screen.findByTestId('restart-error')).toHaveTextContent(
      'Only a workspace owner can start the Microsoft checks again.'
    )

    calls.restart.mockResolvedValue({ success: true })
    calls.getJob.mockResolvedValue(restarted())
    await user.click(screen.getByTestId('restart-confirm'))
    expect(await screen.findByTestId('microsoft-restarted')).toBeInTheDocument()
    expect(calls.restart).toHaveBeenCalledTimes(2)
  })

  it('reads the job again and closes the question when the server says they are not stopped (409)', async () => {
    const user = userEvent.setup()
    calls.restart.mockRejectedValue(new ApiError('the Microsoft lane is not stopped', 409))
    renderPage(stopped())

    await user.click(await screen.findByTestId('restart-microsoft'))
    await user.click(screen.getByTestId('restart-reason'))
    await user.paste(REASON)
    const reads = calls.getJob.mock.calls.length
    // Somebody else started them a moment ago: the new read says who.
    calls.getJob.mockResolvedValue(restarted({ restarted_by: 'tony@example.test', restart_reason: 'Tony started them from his phone' }))
    await user.click(screen.getByTestId('restart-confirm'))

    const line = await screen.findByTestId('microsoft-restarted')
    expect(calls.getJob.mock.calls.length).toBeGreaterThan(reads)
    expect(line).toHaveTextContent('started again by tony')
    expect(line).toHaveTextContent('Reason given: Tony started them from his phone')
    expect(screen.queryByTestId('restart-panel')).not.toBeInTheDocument()
    expect(screen.queryByTestId('notice-microsoft-stopped')).not.toBeInTheDocument()
  })

  it('shows what the server said when it fails some other way, and keeps what was typed', async () => {
    const user = userEvent.setup()
    calls.restart.mockRejectedValue(new ApiError('internal error', 500))
    renderPage(stopped())

    await user.click(await screen.findByTestId('restart-microsoft'))
    await user.click(screen.getByTestId('restart-reason'))
    await user.paste(REASON)
    await user.click(screen.getByTestId('restart-confirm'))

    expect(await screen.findByTestId('restart-error')).toHaveTextContent('internal error')
    expect(screen.getByTestId('restart-reason')).toHaveValue(REASON)
    expect(screen.getByTestId('notice-microsoft-stopped')).toBeInTheDocument()
  })
})

describe('after the Microsoft checks were started again', () => {
  it('shows one quiet line with who, when and why, and no notice', async () => {
    renderPage(restarted())

    const line = await screen.findByTestId('microsoft-restarted')
    expect(line).toHaveTextContent(
      `The Microsoft checks were started again by owner on Sat 12 Dec, 05:50 (Australia/Brisbane). Reason given: ${REASON}`
    )
    expect(screen.queryByTestId('notice-microsoft-stopped')).not.toBeInTheDocument()
    expect(screen.queryByTestId('restart-microsoft')).not.toBeInTheDocument()
    expect(screen.queryByText(/for the other providers/)).not.toBeInTheDocument()
  })

  it('leaves the name out when the account has no email (a user id)', async () => {
    renderPage(restarted({ restarted_by: '7c1e9a40-0000-4000-8000-000000000001' }))

    const line = await screen.findByTestId('microsoft-restarted')
    expect(line).toHaveTextContent('The Microsoft checks were started again on Sat 12 Dec, 05:50 (Australia/Brisbane).')
    expect(line).not.toHaveTextContent('started again by')
    expect(line).not.toHaveTextContent('7c1e9a40')
  })

  it('leaves the reason sentence out when there is none', async () => {
    renderPage(restarted({ restart_reason: undefined }))

    const line = await screen.findByTestId('microsoft-restarted')
    expect(line).not.toHaveTextContent('Reason given')
  })

  it('shows no line when nobody of this import waits for Microsoft any more', async () => {
    renderPage(poll({ eta: { ...ETA, pending_by_group: { gmail: 1200 } } }, restarted().validator))

    expect(await screen.findByTestId('job-summary')).toBeInTheDocument()
    expect(screen.queryByTestId('microsoft-restarted')).not.toBeInTheDocument()
  })

  it('shows no line for a finished import', async () => {
    renderPage(poll({ state: 'finished', finished_at: '2026-12-11T19:40:00Z', eta: ETA }, restarted().validator))

    expect(await screen.findByTestId('job-summary')).toBeInTheDocument()
    expect(screen.queryByTestId('microsoft-restarted')).not.toBeInTheDocument()
    expect(screen.queryByTestId('job-notices')).not.toBeInTheDocument()
  })
})

describe('the other reasons a running import waits', () => {
  it('says the validator is on a block list, in plain words, with its chip', async () => {
    renderPage(poll({ waiting_reason: 'probe_ip_listed', eta: { rows_ahead: 0, seconds_per_probe: 15 } }, { hold: 'probe_ip_listed' }))

    const notice = await screen.findByTestId('notice-probe-ip-listed')
    expect(notice).toHaveTextContent("Waiting: the validator's server is on a block list")
    expect(notice).toHaveTextContent('nothing new is asked while it stays there')
    expect(notice).toHaveTextContent('Nobody is rejected because of it.')
    expect(screen.getByTestId('job-state')).toHaveTextContent('Waiting: validator on a block list')
    expect(screen.queryByTestId('notice-waiting')).not.toBeInTheDocument()
  })

  it('says our own test address failed, and when it is tried again', async () => {
    renderPage(
      poll(
        { waiting_reason: 'control_inbox_failed', eta: { rows_ahead: 0, seconds_per_probe: 15 } },
        { hold: 'control_inbox_failed', hold_until: '2026-12-11T19:51:00Z' }
      )
    )

    const notice = await screen.findByTestId('notice-control-inbox-failed')
    expect(notice).toHaveTextContent('Waiting: the validator failed our own test address')
    expect(notice).toHaveTextContent('Nothing new is asked until it passes.')
    expect(notice).toHaveTextContent('It is tried again at Sat 12 Dec, 05:51 (Australia/Brisbane).')
    expect(screen.getByTestId('job-state')).toHaveTextContent('Waiting: validator test failed')
  })

  it('says our own test address failed without a time when the server gives none', async () => {
    renderPage(poll({ waiting_reason: 'control_inbox_failed' }, { hold: 'control_inbox_failed' }))

    expect(await screen.findByTestId('notice-control-inbox-failed')).toHaveTextContent('It is tried again soon.')
  })

  it('does not use the time of a hold the job is not waiting for', async () => {
    renderPage(poll({ waiting_reason: 'probe_ip_listed' }, { hold: 'probe_ip_listed', hold_until: '2026-12-11T19:51:00Z' }))

    const notice = await screen.findByTestId('notice-probe-ip-listed')
    expect(notice).not.toHaveTextContent('Sat 12 Dec, 05:51')
  })

  it('says every address left waits for its turn, and when the server says the next one is asked', async () => {
    renderPage(
      poll({
        waiting_reason: 'waiting_for_retry',
        eta: { rows_ahead: 0, seconds_per_probe: 15, next_start_at: '2026-12-12T00:15:00Z' }
      })
    )

    const notice = await screen.findByTestId('notice-waiting-for-retry')
    expect(notice).toHaveTextContent('Waiting for the next try')
    expect(notice).toHaveTextContent('a second try, or an answer we doubted and ask again later. Nothing is lost.')
    expect(notice).toHaveTextContent('The next one is asked at Sat 12 Dec, 10:15 (Australia/Brisbane).')
    expect(screen.getByTestId('job-state')).toHaveTextContent('Waiting for the next try')
    // Said once, in the notice.
    expect(screen.queryByText(/The next check can start at/)).not.toBeInTheDocument()
  })

  it('says the wait for a retry without a time when the server gives none', async () => {
    renderPage(poll({ waiting_reason: 'waiting_for_retry', eta: { rows_ahead: 0, seconds_per_probe: 15 } }))

    const notice = await screen.findByTestId('notice-waiting-for-retry')
    expect(notice).not.toHaveTextContent('The next one is asked')
  })

  it('says the worker stopped on purpose, with the server\'s words behind Details, and offers the test', async () => {
    renderPage(
      poll(
        { waiting_reason: 'validator_unreachable', eta: { rows_ahead: 0, seconds_per_probe: 15 } },
        {
          reachable: true,
          blocked: 'the probe answered by a verification method that was not chosen; run Test connection to clear this'
        }
      )
    )

    const notice = await screen.findByTestId('notice-validator-unreachable')
    expect(notice).toHaveTextContent('The validator answered by a method other than the one chosen in its settings.')
    expect(notice).toHaveTextContent('Nothing is asked until a test of the connection passes.')
    expect(notice).not.toHaveTextContent('The import goes on by itself as soon as the validator answers')
    expect(within(notice).getByTestId('validator-details')).toHaveTextContent('run Test connection to clear this')
    expect(within(notice).getByTestId('test-connection')).toBeInTheDocument()
  })

  it('still shows a reason it does not know as plain waiting', async () => {
    renderPage(poll({ waiting_reason: 'something_new' }))

    expect(await screen.findByTestId('notice-waiting')).toHaveTextContent('The server reports this import as waiting.')
    expect(screen.getByTestId('job-state')).toHaveTextContent('Waiting')
  })
})

describe('providers whose answers are not trusted for now', () => {
  const brakes = [
    { provider_group: 'gmail', invalid: 21, of: 50, since: '2026-12-11T19:30:00Z' },
    { provider_group: 'microsoft', invalid: 12, of: 25 },
    { provider_group: 'other', invalid: 9, of: 20 }
  ]

  it('names each provider with its own count, in one notice, and says what happens to those addresses', async () => {
    renderPage(poll({ eta: ETA }, { brakes }))

    const notice = await screen.findByTestId('notice-brakes')
    expect(notice).toHaveTextContent('Some answers are not trusted for now')
    expect(within(notice).getByTestId('brake-gmail')).toHaveTextContent(
      '21 of the last 50 Gmail answers said invalid. We have not trusted them since Sat 12 Dec, 05:30 (Australia/Brisbane).'
    )
    expect(within(notice).getByTestId('brake-microsoft')).toHaveTextContent('12 of the last 25 Microsoft answers said invalid.')
    expect(within(notice).getByTestId('brake-microsoft')).not.toHaveTextContent('We have not trusted')
    expect(within(notice).getByTestId('brake-other')).toHaveTextContent('9 of the last 20 answers for other providers said invalid.')
    expect(notice).toHaveTextContent(
      "That is more than is normal, so we don't trust them now: these addresses are asked again later, and nobody is rejected on them alone."
    )
    expect(screen.getAllByTestId('notice-brakes')).toHaveLength(1)
  })

  it('shows nothing when the list is empty or missing', async () => {
    const { unmount } = renderPage(poll({ eta: ETA }, { brakes: [] }))
    expect(await screen.findByTestId('job-summary')).toBeInTheDocument()
    expect(screen.queryByTestId('notice-brakes')).not.toBeInTheDocument()
    unmount()

    calls.getJob.mockReset()
    renderPage(poll({ eta: ETA }, { brakes: null }))
    expect(await screen.findByTestId('job-summary')).toBeInTheDocument()
    expect(screen.queryByTestId('notice-brakes')).not.toBeInTheDocument()
  })

  it('shows together with a stop of the Microsoft checks, each as its own notice', async () => {
    renderPage(stopped({}, { brakes: [brakes[0]] }))

    expect(await screen.findByTestId('notice-microsoft-stopped')).toBeInTheDocument()
    expect(screen.getByTestId('notice-brakes')).toBeInTheDocument()
  })
})

describe('the newer reasons an address is rejected', () => {
  const rejectedRow = (id: number, reason_code: string) =>
    feedRow({ id, email: `qa+${id}@example.test`, state: 'rejected', outcome: 'rejected', result: undefined, reason_code, reason: reason_code })

  it('words them in Rejects by reason, and says which can be uploaded again', async () => {
    renderPage(
      poll({
        counts: runningJob().counts,
        rejects: { no_answer: 30, insert_failed: 2, in_doubt: 12 }
      })
    )

    const section = await screen.findByTestId('rejects-by-reason')
    expect(within(section).getByTestId('reject-no_answer')).toHaveTextContent('No answer, asked twice')
    expect(within(section).getByTestId('reject-insert_failed')).toHaveTextContent('The CRM could not save this contact')
    const doubt = within(section).getByTestId('reject-in_doubt')
    expect(doubt).toHaveTextContent('The validator said invalid, but we could not confirm it')
    expect(doubt).toHaveTextContent('can be uploaded again')
    expect(within(section).getByTestId('reject-no_answer')).not.toHaveTextContent('can be uploaded again')
  })

  it('words them in the live feed', async () => {
    renderPage(poll(), [rejectedRow(21, 'no_answer'), rejectedRow(22, 'insert_failed'), rejectedRow(23, 'in_doubt'), ...feedRows()])

    const table = await screen.findByTestId('feed-table')
    expect(within(table).getByText('No answer, asked twice')).toBeInTheDocument()
    expect(within(table).getByText('The CRM could not save this contact')).toBeInTheDocument()
    expect(within(table).getByText('The validator said invalid, but we could not confirm it')).toBeInTheDocument()
  })
})

describe('the words of a row that nobody was asked about', () => {
  const addedRow = (id: number, outcome: 'added, not checked' | 'not checked') =>
    feedRow({ id, email: `qa+${id}@example.test`, state: 'passed', outcome, result: 'not_checked', reason_code: 'not_checked' })

  it('says "Added, not checked" in an upload and "Not checked" in a check, which adds nobody', async () => {
    renderPage(poll(), [addedRow(31, 'added, not checked')])
    const upload = await screen.findByTestId('feed-table')
    expect(within(upload).getByText('Added, not checked')).toBeInTheDocument()
  })

  it('says "Not checked" for the same address in a check', async () => {
    renderPage(poll({ kind: 'check' }), [addedRow(32, 'not checked')])
    const table = await screen.findByTestId('feed-table')
    expect(within(table).getByText('Not checked')).toBeInTheDocument()
    expect(within(table).queryByText('Added, not checked')).not.toBeInTheDocument()
  })

  it('gives the reason in the words of the kind: a check adds nobody, an upload adds them', async () => {
    const { unmount } = renderPage(poll({ kind: 'check' }), [addedRow(33, 'not checked')])
    const check = await screen.findByTestId('feed-table')
    expect(within(check).getByText('No mailbox check was made')).toBeInTheDocument()
    expect(within(check).queryByText('Added without a mailbox check')).not.toBeInTheDocument()
    unmount()

    calls.getJob.mockReset()
    renderPage(poll({ kind: 'upload' }), [addedRow(34, 'added, not checked')])
    const upload = await screen.findByTestId('feed-table')
    expect(within(upload).getByText('Added without a mailbox check')).toBeInTheDocument()
  })
})
