import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { EmailValidationJobEta } from '../../../services/api/emailValidation'
import { poll, stoppedLane } from './jobFixtures'
import { calls, renderPage, resetKit } from './jobPageKit'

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

// The clock of these tests is 12 Dec, 05:46 in the workspace (Brisbane, UTC+10).
const MON_0840 = '2026-12-13T22:40:00Z' // Mon 14 Dec, 08:40 in the workspace
const MAIL_STOP = { resumes_at: MON_0840, rest_hours: 12 }
const FINISH = '2026-12-12T22:00:00Z' // Sun 13 Dec, 08:00

/** What a server of today answers: Microsoft as one group, 200 people; Gmail 300. */
const TODAY: EmailValidationJobEta = {
  rows_ahead: 0,
  seconds_per_probe: 15,
  next_start_at: '2026-12-12T19:47:00Z',
  finish_at: FINISH,
  pending_by_group: { microsoft: 200, gmail: 300 }
}
const lanes = (mail: number, web: number): NonNullable<EmailValidationJobEta['microsoft_lanes']> => ({
  ...(mail > 0 ? { ms_mail: { pending: mail, pace_per_minute: 2 } } : {}),
  ...(web > 0 ? { web: { pending: web, pace_per_minute: 1 } } : {})
})
/** Both ways in use: 80 at the mail server, 120 through the web page. */
const BOTH: EmailValidationJobEta = { ...TODAY, microsoft_by_lane: { ms_mail: 80, web: 120 }, microsoft_lanes: lanes(80, 120) }
const BOTH_BY_LANE: EmailValidationJobEta = { ...TODAY, microsoft_by_lane: { ms_mail: 80, web: 120 } }

const webStop = () => stoppedLane({ resumes_at: '2026-12-13T05:10:00Z', rest_hours: 6 })
const web = () => screen.queryByTestId('notice-microsoft-stopped')
const mail = () => screen.queryByTestId('notice-microsoft-mail-stopped')
const ready = () => screen.findByTestId('job-summary')

beforeEach(() => {
  resetKit()
  calls.getMembers.mockResolvedValue({
    members: [
      { user_id: 'user-owner', role: 'owner' },
      { user_id: 'user-other', role: 'member' }
    ]
  })
})
afterEach(() => {
  vi.useRealTimers()
})

describe('the web way stopped while the mail server way goes on', () => {
  it('counts the people of the web way, and speaks of the web page in title and text', async () => {
    renderPage(poll({ eta: BOTH }, { microsoft_lane: webStop() }))

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('The Microsoft checks through the web page stopped')
    expect(notice).toHaveTextContent('120 people of this import are waiting for the Microsoft checks through the web page.')
    expect(notice).not.toHaveTextContent('200')
    expect(notice).toHaveTextContent("The other providers and the checks at Microsoft's mail server go on.")
    expect(notice).toHaveTextContent(
      '4 of the last 22 Microsoft checks through the web page got no answer. The Microsoft checks through the web page stopped themselves on Sat 12 Dec, 04:30 (Australia/Brisbane).'
    )
    expect(notice).toHaveTextContent('Nobody is lost or rejected because of this.')
    expect(notice).not.toHaveTextContent('The other providers go on.')
    // The button is the web way's, and is still there.
    expect(await screen.findByTestId('restart-microsoft')).toBeInTheDocument()
    expect(mail()).not.toBeInTheDocument()
  })

  it('counts the same from a server that only sends the people of each way, and says one person with the singular', async () => {
    renderPage(poll({ eta: { ...TODAY, microsoft_by_lane: { ms_mail: 80, web: 1 } } }, { microsoft_lane: webStop() }))

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('1 person of this import is waiting for the Microsoft checks through the web page.')
    expect(notice).toHaveTextContent("The other providers and the checks at Microsoft's mail server go on.")
    expect(notice).toHaveTextContent('The Microsoft checks through the web page stopped')
  })

  it('does not say that the mail server goes on when the job waits for another reason', async () => {
    renderPage(poll({ eta: BOTH, waiting_reason: 'daily_cap' }, { microsoft_lane: webStop() }))

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('The Microsoft checks through the web page stopped')
    expect(notice).not.toHaveTextContent('go on.')
  })

  it('keeps the old words when nobody waits at the mail server', async () => {
    renderPage(poll({ eta: { ...TODAY, microsoft_lanes: lanes(0, 200), microsoft_by_lane: { web: 200 } } }, { microsoft_lane: webStop() }))

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('The Microsoft checks stopped')
    expect(notice).not.toHaveTextContent('through the web page')
    expect(notice).toHaveTextContent('200 people of this import are waiting for Microsoft.')
    expect(notice).toHaveTextContent('The other providers go on.')
    expect(notice).toHaveTextContent('4 of the last 22 Microsoft checks got no answer. The Microsoft checks stopped themselves on')
  })

  it('with both ways stopped, speaks of the web page and starts only that way', async () => {
    const user = userEvent.setup()
    calls.restart.mockResolvedValue({ success: true })
    renderPage(poll({ eta: BOTH }, { microsoft_lane: webStop(), microsoft_mail_lane: stoppedLane(MAIL_STOP) }))

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('The Microsoft checks through the web page stopped')
    expect(notice).toHaveTextContent('120 people of this import are waiting for the Microsoft checks through the web page.')
    expect(notice).toHaveTextContent('The other providers go on.')
    expect(notice).not.toHaveTextContent('mail server')

    await user.click(await screen.findByTestId('restart-microsoft'))
    await user.type(screen.getByTestId('restart-reason'), 'Microsoft answers again')
    await user.click(screen.getByTestId('restart-confirm'))
    // Without the way the server would also end the rest of the mail server's checks.
    expect(calls.restart).toHaveBeenCalledWith('ws1', 'web', 'Microsoft answers again')
  })
})

describe('the notice of the web way only shows where the web way has people', () => {
  it('is not shown for an import whose Microsoft people all go by the mail server', async () => {
    for (const eta of [
      { ...TODAY, microsoft_lanes: lanes(200, 0), microsoft_by_lane: { ms_mail: 200 } },
      { ...TODAY, microsoft_by_lane: { ms_mail: 200 } },
      { ...TODAY, microsoft_lanes: lanes(200, 0) }
    ]) {
      calls.getJob.mockReset()
      const view = renderPage(poll({ eta }, { microsoft_lane: webStop() }))
      await ready()
      expect(web()).not.toBeInTheDocument()
      expect(calls.getMembers).not.toHaveBeenCalled()
      view.unmount()
    }
  })

  it('reads a lanes object without the web way as no people, and prefers it to the by-lane counts', async () => {
    renderPage(poll({ eta: { ...TODAY, microsoft_lanes: lanes(200, 0), microsoft_by_lane: { ms_mail: 80, web: 120 } } }, { microsoft_lane: webStop() }))

    await ready()
    expect(web()).not.toBeInTheDocument()
  })

  it('is not shown for the web way when the server says everything left is stopped but the people are at the mail server', async () => {
    renderPage(
      poll(
        { eta: { ...TODAY, pending_by_group: { microsoft: 200 }, microsoft_lanes: lanes(200, 0) }, waiting_reason: 'microsoft_stopped' },
        { microsoft_lane: webStop(), microsoft_mail_lane: stoppedLane(MAIL_STOP) }
      )
    )

    await ready()
    expect(web()).not.toBeInTheDocument()
    expect(screen.queryByText(/Everything left to check is Microsoft's/)).not.toBeInTheDocument()
  })

  it('is shown when every way with people is stopped and the web way has people', async () => {
    renderPage(
      poll(
        { eta: { ...BOTH, pending_by_group: { microsoft: 200 } }, waiting_reason: 'microsoft_stopped' },
        { microsoft_lane: webStop(), microsoft_mail_lane: stoppedLane(MAIL_STOP) }
      )
    )

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('120 people of this import are waiting for the Microsoft checks through the web page.')
    expect(notice).toHaveTextContent("Everything left to check is Microsoft's, so the import waits.")
    // One notice says it; the mail server's stop is on the card.
    expect(mail()).not.toBeInTheDocument()
  })
})

describe('the mail server way stopped, with nobody else going on', () => {
  const only = (
    eta: EmailValidationJobEta = { ...TODAY, pending_by_group: { microsoft: 80 }, microsoft_lanes: lanes(80, 0), microsoft_by_lane: { ms_mail: 80 } }
  ) => poll({ eta, waiting_reason: 'microsoft_stopped' }, { microsoft_mail_lane: stoppedLane(MAIL_STOP) })

  it('has a notice of its own, with the people, the time and no button', async () => {
    renderPage(only())

    const notice = await screen.findByTestId('notice-microsoft-mail-stopped')
    expect(notice).toHaveTextContent("The checks at Microsoft's mail server stopped")
    expect(notice).toHaveTextContent('80 people of this import are waiting for them. They go on by themselves on Mon 14 Dec, 08:40 (Australia/Brisbane).')
    expect(notice).toHaveTextContent('Nobody is lost or rejected because of this.')
    expect(within(notice).queryByRole('button')).not.toBeInTheDocument()
    expect(screen.queryByTestId('restart-microsoft')).not.toBeInTheDocument()
    expect(web()).not.toBeInTheDocument()
    expect(screen.queryByText(/web page stopped/)).not.toBeInTheDocument()
    expect(calls.getMembers).not.toHaveBeenCalled()
  })

  it('says one person with the singular, and leaves out the time when the server gives none', async () => {
    renderPage(
      poll(
        {
          eta: { ...TODAY, pending_by_group: { microsoft: 1 }, microsoft_by_lane: { ms_mail: 1 } },
          waiting_reason: 'microsoft_stopped'
        },
        { microsoft_mail_lane: stoppedLane() }
      )
    )

    const notice = await screen.findByTestId('notice-microsoft-mail-stopped')
    expect(notice).toHaveTextContent('1 person of this import is waiting for them.')
    expect(notice).not.toHaveTextContent('go on by themselves')
    expect(notice).toHaveTextContent('Nobody is lost or rejected because of this.')
  })

  it('is there too when the web way is in the estimate with no people', async () => {
    renderPage(only({ ...TODAY, pending_by_group: { microsoft: 80 }, microsoft_lanes: { ...lanes(80, 0), web: { pending: 0, pace_per_minute: 0 } } }))

    expect(await screen.findByTestId('notice-microsoft-mail-stopped')).toBeInTheDocument()
    expect(web()).not.toBeInTheDocument()
  })

  it('is there for a server that only sends the people of each way', async () => {
    renderPage(only({ ...TODAY, pending_by_group: { microsoft: 80 }, microsoft_by_lane: { ms_mail: 80 } }))

    expect(await screen.findByTestId('notice-microsoft-mail-stopped')).toHaveTextContent('80 people of this import')
  })

  it('is not there while other providers go on, or when only the web way has people', async () => {
    const view = renderPage(poll({ eta: BOTH_BY_LANE }, { microsoft_mail_lane: stoppedLane(MAIL_STOP) }))
    await ready()
    expect(mail()).not.toBeInTheDocument()
    expect(web()).not.toBeInTheDocument()
    view.unmount()

    calls.getJob.mockReset()
    renderPage(
      poll(
        { eta: { ...TODAY, microsoft_by_lane: { web: 200 } }, waiting_reason: 'microsoft_stopped' },
        { microsoft_mail_lane: stoppedLane(MAIL_STOP) }
      )
    )
    await ready()
    expect(mail()).not.toBeInTheDocument()
  })

  it('is not there once the mail server way goes on again', async () => {
    renderPage(
      poll(
        { eta: { ...TODAY, pending_by_group: { microsoft: 80 }, microsoft_lanes: lanes(80, 0) }, waiting_reason: 'microsoft_stopped' },
        { microsoft_mail_lane: { stopped: false } }
      )
    )

    await ready()
    expect(mail()).not.toBeInTheDocument()
  })
})

describe('the times of the summary, for both ways', () => {
  const estimate = () => screen.getByTestId('job-estimate')

  it('says the web way is left out while the mail server way goes on', async () => {
    renderPage(poll({ eta: BOTH }, { microsoft_lane: webStop() }))

    await screen.findByTestId('notice-microsoft-stopped')
    expect(estimate()).toHaveTextContent(
      'Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane), not counting the Microsoft checks through the web page.'
    )
    expect(estimate()).not.toHaveTextContent('other providers')
  })

  it('says the mail server way is left out while the web way goes on, and has no notice for it', async () => {
    renderPage(poll({ eta: BOTH }, { microsoft_mail_lane: stoppedLane(MAIL_STOP) }))

    await ready()
    expect(estimate()).toHaveTextContent(
      "Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane), not counting the checks at Microsoft's mail server."
    )
    expect(estimate()).not.toHaveTextContent('other providers')
    expect(mail()).not.toBeInTheDocument()
  })

  it('says other providers only when no Microsoft way goes on', async () => {
    renderPage(poll({ eta: BOTH }, { microsoft_lane: webStop(), microsoft_mail_lane: stoppedLane(MAIL_STOP) }))

    await ready()
    expect(estimate()).toHaveTextContent('Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane) for the other providers.')
  })

  it('says other providers only when the mail server way is stopped and the web way has no people', async () => {
    renderPage(poll({ eta: { ...TODAY, microsoft_lanes: lanes(80, 0) } }, { microsoft_mail_lane: stoppedLane(MAIL_STOP) }))

    await ready()
    expect(estimate()).toHaveTextContent('Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane) for the other providers.')
  })

  it('says nothing is left out when no way is stopped, or a stopped way holds nobody', async () => {
    const view = renderPage(poll({ eta: BOTH }))
    await ready()
    expect(estimate()).toHaveTextContent('Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane).')
    expect(estimate()).not.toHaveTextContent('not counting')
    view.unmount()

    calls.getJob.mockReset()
    renderPage(poll({ eta: { ...TODAY, microsoft_lanes: lanes(200, 0) } }, { microsoft_lane: webStop() }))
    await ready()
    expect(estimate()).toHaveTextContent('Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane).')
    expect(estimate()).not.toHaveTextContent('other providers')
  })

  it('says the next check the same way while the job waits', async () => {
    renderPage(poll({ eta: BOTH, waiting_reason: 'queued' }, { microsoft_lane: webStop() }))

    await screen.findByTestId('notice-microsoft-stopped')
    expect(screen.getByTestId('job-summary')).toHaveTextContent(
      'The next check can start at Sun 13 Dec, 05:47 (Australia/Brisbane), not counting the Microsoft checks through the web page.'
    )
  })
})

describe('the notice of the web stop says what goes on, and only what has people', () => {
  const sentenceOf = async () => (await screen.findByTestId('notice-microsoft-stopped')).textContent ?? ''
  // The web way is stopped. Gmail has people unless the test takes them out.
  const eta = (pending: Record<string, number>, lanesOf = lanes(80, 120)): EmailValidationJobEta => ({
    ...TODAY,
    pending_by_group: pending,
    microsoft_lanes: lanesOf,
    microsoft_by_lane: undefined
  })

  it('names the other providers and the mail server when both go on', async () => {
    renderPage(poll({ eta: eta({ microsoft: 200, gmail: 300 }) }, { microsoft_lane: webStop() }))

    expect(await sentenceOf()).toContain("The other providers and the checks at Microsoft's mail server go on.")
  })

  it('names only the mail server when no other provider has people', async () => {
    renderPage(poll({ eta: eta({ microsoft: 200 }) }, { microsoft_lane: webStop() }))

    const text = await sentenceOf()
    expect(text).toContain("The checks at Microsoft's mail server go on.")
    expect(text).not.toContain('other providers')
  })

  it('names only the other providers when nobody waits at the mail server', async () => {
    renderPage(poll({ eta: eta({ microsoft: 200, gmail: 300 }, lanes(0, 200)) }, { microsoft_lane: webStop() }))

    const text = await sentenceOf()
    expect(text).toContain('The other providers go on.')
    expect(text).not.toContain('mail server')
  })

  it('names nothing when neither the mail server nor another provider has people', async () => {
    renderPage(poll({ eta: eta({ microsoft: 200 }, lanes(0, 200)) }, { microsoft_lane: webStop() }))

    const text = await sentenceOf()
    expect(text).not.toContain('go on.')
    expect(text).not.toContain('other providers')
    expect(text).toContain('200 people of this import are waiting for Microsoft.')
    expect(text).toContain('Nobody is lost or rejected because of this.')
  })

  it('counts a group with no people as no group, and Microsoft itself as none of the others', async () => {
    renderPage(poll({ eta: eta({ microsoft: 200, gmail: 0, yahoo: 0 }, lanes(0, 200)) }, { microsoft_lane: webStop() }))

    expect(await sentenceOf()).not.toContain('go on.')
  })

  it('counts a group the console has no name for as another provider', async () => {
    renderPage(poll({ eta: eta({ microsoft: 200, fastmail: 5 }, lanes(0, 200)) }, { microsoft_lane: webStop() }))

    expect(await sentenceOf()).toContain('The other providers go on.')
  })

  it('keeps the words of today when the server does not say who waits (no pending_by_group)', async () => {
    const old: EmailValidationJobEta = { ...TODAY, pending_by_group: undefined, microsoft_lanes: lanes(0, 200) }
    const view = renderPage(poll({ eta: old }, { microsoft_lane: webStop() }))
    expect(await sentenceOf()).toContain('The other providers go on.')
    view.unmount()

    calls.getJob.mockReset()
    renderPage(poll({ eta: { ...old, microsoft_lanes: lanes(80, 120) } }, { microsoft_lane: webStop() }))
    expect(await sentenceOf()).toContain("The other providers and the checks at Microsoft's mail server go on.")
  })
})

describe('a way of Microsoft under a name the console has no name for (port25)', () => {
  const port25 = (pending: number) => ({ port25: { pending, pace_per_minute: 4, finish_at: FINISH } })
  const withPort25 = (lanesOf: NonNullable<EmailValidationJobEta['microsoft_lanes']>, pending: Record<string, number> = { microsoft: 200, gmail: 300 }): EmailValidationJobEta => ({
    ...TODAY,
    pending_by_group: pending,
    microsoft_by_lane: undefined,
    microsoft_lanes: lanesOf
  })
  const estimate = () => screen.getByTestId('job-estimate')

  it('beside the web way stopped: the notice speaks of the web page, counts its people, and does not name the mail server', async () => {
    renderPage(poll({ eta: withPort25({ ...lanes(0, 120), ...port25(80) }) }, { microsoft_lane: webStop() }))

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('The Microsoft checks through the web page stopped')
    expect(notice).toHaveTextContent('120 people of this import are waiting for the Microsoft checks through the web page.')
    expect(notice).toHaveTextContent('The other providers go on.')
    expect(notice).not.toHaveTextContent('mail server')
    expect(notice).not.toHaveTextContent('port25')
    expect(estimate()).toHaveTextContent('Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane), not counting the Microsoft checks through the web page.')
  })

  it('beside the web way stopped, with nobody else: the notice says no provider goes on, and not that Microsoft stopped', async () => {
    renderPage(poll({ eta: withPort25({ ...lanes(0, 120), ...port25(80) }, { microsoft: 200 }) }, { microsoft_lane: webStop() }))

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('The Microsoft checks through the web page stopped')
    expect(notice).not.toHaveTextContent('go on.')
    expect(notice).not.toHaveTextContent('mail server')
  })

  it('beside the web way stopped, the same from a server that only sends people by way', async () => {
    const eta: EmailValidationJobEta = { ...TODAY, microsoft_by_lane: { ms_mail: 0, web: 120, port25: 80 } }
    renderPage(poll({ eta }, { microsoft_lane: webStop() }))

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('The Microsoft checks through the web page stopped')
    expect(notice).toHaveTextContent('120 people of this import are waiting for the Microsoft checks through the web page.')
    expect(notice).not.toHaveTextContent('mail server')
    expect(estimate()).toHaveTextContent('not counting the Microsoft checks through the web page.')
  })

  it('beside the mail server way stopped: the times leave out the mail server and the people of the other way are not left out', async () => {
    renderPage(poll({ eta: withPort25({ ms_mail: { pending: 80, pace_per_minute: 2 }, ...port25(120) }) }, { microsoft_mail_lane: stoppedLane(MAIL_STOP) }))

    await ready()
    expect(estimate()).toHaveTextContent(
      "Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane), not counting the checks at Microsoft's mail server."
    )
    expect(estimate()).not.toHaveTextContent('other providers')
  })

  it('beside the mail server way stopped, and the server says everything left waits: no notice says the mail server alone holds the job', async () => {
    renderPage(
      poll(
        { eta: withPort25({ ms_mail: { pending: 80, pace_per_minute: 2 }, ...port25(120) }, { microsoft: 200 }), waiting_reason: 'microsoft_stopped' },
        { microsoft_mail_lane: stoppedLane(MAIL_STOP) }
      )
    )

    await ready()
    expect(mail()).not.toBeInTheDocument()
    expect(web()).not.toBeInTheDocument()
  })

  it('beside the web way running and the mail server way stopped: the web page is not said to be left out', async () => {
    renderPage(poll({ eta: withPort25({ ...lanes(80, 60), ...port25(60) }) }, { microsoft_mail_lane: stoppedLane(MAIL_STOP) }))

    await ready()
    expect(estimate()).toHaveTextContent("not counting the checks at Microsoft's mail server.")
    expect(web()).not.toBeInTheDocument()
  })

  it('beside both known ways stopped: the times stand for the other providers, and no way is said to go on', async () => {
    renderPage(poll({ eta: withPort25({ ...lanes(80, 60), ...port25(60) }) }, { microsoft_lane: webStop(), microsoft_mail_lane: stoppedLane(MAIL_STOP) }))

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).not.toHaveTextContent('mail server')
    expect(estimate()).toHaveTextContent('Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane) for the other providers.')
  })

  it('alone, with the known ways stopped but without people: no notice and nothing left out', async () => {
    renderPage(poll({ eta: withPort25(port25(200)) }, { microsoft_lane: webStop(), microsoft_mail_lane: stoppedLane(MAIL_STOP) }))

    await ready()
    expect(web()).not.toBeInTheDocument()
    expect(mail()).not.toBeInTheDocument()
    expect(estimate()).toHaveTextContent('Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane).')
    expect(estimate()).not.toHaveTextContent('not counting')
    expect(estimate()).not.toHaveTextContent('other providers')
  })
})

describe('a server of today, which tells no ways', () => {
  it('changes nothing: the web notice counts the whole group, and its words are the old ones', async () => {
    renderPage(poll({ eta: TODAY }, { microsoft_lane: webStop(), microsoft_mail_lane: stoppedLane(MAIL_STOP) }))

    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('The Microsoft checks stopped')
    expect(notice).toHaveTextContent('4 of the last 22 Microsoft checks got no answer. The Microsoft checks stopped themselves on')
    expect(notice).toHaveTextContent('200 people of this import are waiting for Microsoft.')
    expect(notice).toHaveTextContent('The other providers go on.')
    expect(notice).not.toHaveTextContent('web page')
    expect(mail()).not.toBeInTheDocument()
    expect(screen.getByTestId('job-estimate')).toHaveTextContent('Expected to finish by Sun 13 Dec, 08:00 (Australia/Brisbane) for the other providers.')
  })

  it('shows the web notice for microsoft_stopped as it did, and no notice for a mail stop it cannot count', async () => {
    const eta = { ...TODAY, pending_by_group: { microsoft: 200 } }
    const view = renderPage(poll({ eta, waiting_reason: 'microsoft_stopped' }, { microsoft_lane: webStop() }))
    const notice = await screen.findByTestId('notice-microsoft-stopped')
    expect(notice).toHaveTextContent('200 people of this import are waiting for Microsoft.')
    expect(notice).toHaveTextContent("Everything left to check is Microsoft's, so the import waits.")
    expect(notice).toHaveTextContent('The Microsoft checks stopped')
    view.unmount()

    calls.getJob.mockReset()
    renderPage(poll({ eta, waiting_reason: 'microsoft_stopped' }, { microsoft_mail_lane: stoppedLane(MAIL_STOP) }))
    // As before: the reason alone shows the web notice; there is no count of the mail server's people.
    expect(await screen.findByTestId('notice-microsoft-stopped')).toBeInTheDocument()
    expect(mail()).not.toBeInTheDocument()
  })

  it('shows nothing for a web stop that holds nobody of the import', async () => {
    renderPage(poll({ eta: { ...TODAY, pending_by_group: { gmail: 300 } } }, { microsoft_lane: webStop() }))

    await ready()
    expect(web()).not.toBeInTheDocument()
  })
})
