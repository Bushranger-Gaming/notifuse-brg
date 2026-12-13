import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { screen, within } from '@testing-library/react'
import type { EmailValidationJobEta } from '../../../services/api/emailValidation'
import { poll, stoppedLane } from './jobFixtures'
import { env, renderPage, resetKit } from './jobPageKit'

vi.mock('@tanstack/react-router', async () => {
  const kit = await import('./jobPageMocks')
  return { useParams: () => ({ workspaceId: 'ws1', jobId: kit.env.jobId }), Link: kit.routerLink }
})
vi.mock('../../../contexts/AuthContext', async () => {
  const kit = await import('./jobPageMocks')
  return { useAuth: () => ({ workspaces: kit.workspaces }) }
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
    actOnEmailValidationJob: (...args: unknown[]) => kit.calls.act(...args)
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

beforeEach(() => resetKit())
afterEach(() => vi.useRealTimers())

// The clock of these tests is 12 Dec, 05:46 in the workspace (Brisbane, UTC+10).
const TODAY_1410 = '2026-12-12T04:10:00Z'
const MON_1410 = '2026-12-14T04:10:00Z'
const TUE_1410 = '2026-12-15T04:10:00Z'
const MAIL_BACK = { resumes_at: '2026-12-12T05:10:00Z', rest_hours: 6 } // today 15:10 in the workspace
const WEB_BACK = { resumes_at: '2026-12-13T05:10:00Z', rest_hours: 6 } // Sun 13 Dec, 15:10

/** The mail server way ends Monday, the web way Tuesday; Gmail ends this afternoon. */
const BOTH_LANES: NonNullable<EmailValidationJobEta['microsoft_lanes']> = {
  ms_mail: { pending: 80, pace_per_minute: 2, finish_at: MON_1410 },
  web: { pending: 120, pace_per_minute: 1, seconds_between_checks: 180, finish_at: TUE_1410 }
}

/** What a server of today answers: Microsoft as one group, 200 people, with the web way's pace. */
const TODAY: EmailValidationJobEta = {
  rows_ahead: 0,
  seconds_per_probe: 15,
  pending_by_group: { microsoft: 200, gmail: 300 },
  pace_per_group: { microsoft: 1, gmail: 2 },
  seconds_between_checks: { microsoft: 180 },
  groups: {
    microsoft: { pending: 200, pace_per_minute: 1, finish_at: TUE_1410 },
    gmail: { pending: 300, pace_per_minute: 2, finish_at: TODAY_1410 }
  }
}
const WITH_LANES: EmailValidationJobEta = { ...TODAY, microsoft_by_lane: { ms_mail: 80, web: 120 }, microsoft_lanes: BOTH_LANES }
const WITH_BY_LANE: EmailValidationJobEta = { ...TODAY, microsoft_by_lane: { ms_mail: 80, web: 120 } }

const MAIL = 'provider-microsoft-ms_mail'
const WEB = 'provider-microsoft-web'
const rowIds = () => screen.getAllByTestId(/^provider-/).map((row) => row.getAttribute('data-testid'))
const cells = (id: string) => within(screen.getByTestId(id)).getAllByRole('cell').map((cell) => cell.textContent)
const sentence = () => screen.getByTestId('providers-sentence')
const wayNote = () => screen.queryByTestId('providers-way-stopped')
const showed = () => screen.findByTestId('job-providers')

describe('Microsoft asked in two ways (microsoft_lanes with both)', () => {
  it('is two rows with their own people, pace and end', async () => {
    renderPage(poll({ eta: WITH_LANES }))

    await showed()
    expect(rowIds()).toEqual([WEB, MAIL, 'provider-gmail'])
    expect(screen.queryByTestId('provider-microsoft')).not.toBeInTheDocument()
    expect(screen.getByTestId(MAIL).querySelector('th')).toHaveTextContent('Microsoft, at its mail server')
    expect(cells(MAIL)).toEqual(['80', '2 a minute', 'About Mon 14 Dec, 14:10'])
    expect(screen.getByTestId(WEB).querySelector('th')).toHaveTextContent('Microsoft, through its web page')
    expect(cells(WEB)).toEqual(['120', '1 every 3 minutes', 'About Tue 15 Dec, 14:10'])
    expect(wayNote()).not.toBeInTheDocument()
  })

  it('shows the lanes own people when they do not add up to the group', async () => {
    renderPage(poll({ eta: { ...WITH_LANES, pending_by_group: { microsoft: 205, gmail: 300 } } }))

    await showed()
    expect(cells(MAIL)[0]).toBe('80')
    expect(cells(WEB)[0]).toBe('120')
  })

  it('says Stopped and when it goes on for the mail server way, from its own stop, and not for the web way', async () => {
    renderPage(poll({ eta: WITH_LANES }, { microsoft_mail_lane: stoppedLane(MAIL_BACK) }))

    await showed()
    expect(cells(MAIL)).toEqual(['80', 'Stopped', 'Goes on about today 15:10'])
    expect(cells(WEB)).toEqual(['120', '1 every 3 minutes', 'About Tue 15 Dec, 14:10'])
    // Held ones stand on top.
    expect(rowIds()).toEqual([MAIL, WEB, 'provider-gmail'])
    expect(wayNote()).not.toBeInTheDocument()
  })

  it('says Stopped for the web way from the stop Microsoft always had, and not for the mail server way', async () => {
    renderPage(poll({ eta: WITH_LANES }, { microsoft_lane: stoppedLane(WEB_BACK) }))

    await showed()
    expect(cells(WEB)).toEqual(['120', 'Stopped', 'Goes on about Sun 13 Dec, 15:10'])
    expect(cells(MAIL)).toEqual(['80', '2 a minute', 'About Mon 14 Dec, 14:10'])
    expect(rowIds()).toEqual([WEB, MAIL, 'provider-gmail'])
  })

  it('says Waits for an owner for a stop that gives no time, and stops both ways when both stopped', async () => {
    renderPage(poll({ eta: WITH_LANES }, { microsoft_mail_lane: stoppedLane(), microsoft_lane: stoppedLane(WEB_BACK) }))

    await showed()
    expect(cells(MAIL)).toEqual(['80', 'Stopped', 'Waits for an owner'])
    expect(cells(WEB)).toEqual(['120', 'Stopped', 'Goes on about Sun 13 Dec, 15:10'])
    // Both held, so the sentence is about the one provider that is checked.
    expect(sentence()).toHaveTextContent('Waiting for Gmail: 300 people, until about today 14:10.')
  })

  it('puts held ways on top, then the latest end first', async () => {
    renderPage(
      poll({
        eta: {
          ...WITH_LANES,
          pending_by_group: { microsoft: 200, gmail: 300, yahoo: 50 },
          pace_per_group: { microsoft: 1, gmail: 2, yahoo: 4 },
          groups: { ...TODAY.groups, yahoo: { pending: 50, pace_per_minute: 4, finish_at: '2026-12-14T20:00:00Z' } },
          // The mail server way ends after the web way, so it comes before it.
          microsoft_lanes: { ...BOTH_LANES, ms_mail: { ...BOTH_LANES.ms_mail!, finish_at: '2026-12-16T04:10:00Z' } }
        }
      })
    )

    await showed()
    expect(rowIds()).toEqual([MAIL, WEB, 'provider-yahoo', 'provider-gmail'])
  })

  it('names the way in the sentence: the one that ends last is the one it speaks of', async () => {
    renderPage(poll({ eta: WITH_LANES }))

    await showed()
    expect(sentence()).toHaveTextContent('Waiting for Microsoft, through its web page: 120 people, until about Tue 15 Dec, 14:10.')
  })

  it('speaks of the way that is not stopped in the sentence', async () => {
    renderPage(poll({ eta: WITH_LANES }, { microsoft_lane: stoppedLane(WEB_BACK) }))

    await showed()
    expect(sentence()).toHaveTextContent('Waiting for Microsoft, at its mail server: 80 people, until about Mon 14 Dec, 14:10.')
  })

  it('shows a way that asks nobody as Not asked, and a way without an end with a dash', async () => {
    renderPage(poll({ eta: { ...WITH_LANES, microsoft_lanes: { ...BOTH_LANES, ms_mail: { pending: 80, pace_per_minute: 0 } } } }))

    await showed()
    expect(cells(MAIL)).toEqual(['80', 'Not asked', '–'])
  })

  it('is two items on a narrow screen, with the stop of each way', async () => {
    env.narrow = true
    renderPage(poll({ eta: WITH_LANES }, { microsoft_mail_lane: stoppedLane(MAIL_BACK) }))

    const list = await screen.findByTestId('providers-list')
    expect(within(list).getAllByRole('listitem')).toHaveLength(3)
    const mail = within(list).getByTestId(MAIL)
    expect(mail).toHaveTextContent('Microsoft, at its mail server')
    expect(mail).toHaveTextContent('80 still to check')
    expect(mail).toHaveTextContent('Stopped · Goes on about today 15:10')
    const web = within(list).getByTestId(WEB)
    expect(web).toHaveTextContent('Microsoft, through its web page')
    expect(web).toHaveTextContent('1 every 3 minutes · About Tue 15 Dec, 14:10')
  })

  it('shows no pace while the validator can ask nothing, and Stopped stays', async () => {
    renderPage(poll({ eta: WITH_LANES, waiting_reason: 'validator_off' }, { on: false, microsoft_mail_lane: stoppedLane() }))

    await showed()
    expect(cells(MAIL)[1]).toBe('Stopped')
    expect(cells(WEB)[1]).toBe('–')
  })
})

describe('Microsoft asked in one way (microsoft_lanes with one)', () => {
  const MAIL_ONLY = { ...WITH_LANES, microsoft_by_lane: { ms_mail: 200 }, microsoft_lanes: { ms_mail: { pending: 200, pace_per_minute: 2, finish_at: MON_1410 } } }
  // Its own pace and end are not the group's (every 3 minutes, Tuesday), so a row that shows the group's would be wrong.
  const WEB_ONLY = {
    ...WITH_LANES,
    microsoft_by_lane: { web: 200 },
    microsoft_lanes: { web: { pending: 200, pace_per_minute: 1, seconds_between_checks: 120, finish_at: MON_1410 } }
  }

  it('is one row, Microsoft, with the numbers of the mail server way', async () => {
    renderPage(poll({ eta: MAIL_ONLY }))

    await showed()
    expect(rowIds()).toEqual(['provider-microsoft', 'provider-gmail'])
    expect(screen.getByTestId('provider-microsoft').querySelector('th')).toHaveTextContent(/^Microsoft$/)
    expect(cells('provider-microsoft')).toEqual(['200', '2 a minute', 'About Mon 14 Dec, 14:10'])
  })

  it('is one row with the numbers of the web way', async () => {
    renderPage(poll({ eta: WEB_ONLY }))

    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', '1 every 2 minutes', 'About Mon 14 Dec, 14:10'])
  })

  it("takes the way's own people, also when the group says another number", async () => {
    renderPage(poll({ eta: { ...MAIL_ONLY, pending_by_group: { microsoft: 210, gmail: 300 } } }))

    await showed()
    expect(cells('provider-microsoft')[0]).toBe('200')
  })

  it("is Stopped by that way's stop: the mail server's for the mail server way", async () => {
    renderPage(poll({ eta: MAIL_ONLY }, { microsoft_mail_lane: stoppedLane(MAIL_BACK) }))

    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', 'Stopped', 'Goes on about today 15:10'])
    expect(wayNote()).not.toBeInTheDocument()
  })

  it('is not stopped by the stop of the way it does not use', async () => {
    renderPage(poll({ eta: MAIL_ONLY }, { microsoft_lane: stoppedLane(WEB_BACK) }))

    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', '2 a minute', 'About Mon 14 Dec, 14:10'])
  })

  it("is Stopped by the web way's stop for the web way, and not by the mail server's", async () => {
    const view = renderPage(poll({ eta: WEB_ONLY }, { microsoft_lane: stoppedLane(WEB_BACK) }))
    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', 'Stopped', 'Goes on about Sun 13 Dec, 15:10'])
    view.unmount()

    renderPage(poll({ eta: WEB_ONLY }, { microsoft_mail_lane: stoppedLane(MAIL_BACK) }))
    await showed()
    expect(cells('provider-microsoft')[1]).toBe('1 every 2 minutes')
  })

  it('leaves a way out that has no people', async () => {
    renderPage(poll({ eta: { ...WITH_LANES, microsoft_lanes: { ...BOTH_LANES, ms_mail: { pending: 0, pace_per_minute: 2 } } } }))

    await showed()
    expect(rowIds()).toEqual(['provider-microsoft', 'provider-gmail'])
    expect(cells('provider-microsoft')).toEqual(['120', '1 every 3 minutes', 'About Tue 15 Dec, 14:10'])
  })
})

describe('Microsoft with only microsoft_by_lane', () => {
  it('is one row, with a dash for the pace when both ways have people, and the end of the group', async () => {
    renderPage(poll({ eta: WITH_BY_LANE }))

    await showed()
    expect(rowIds()).toEqual(['provider-microsoft', 'provider-gmail'])
    expect(cells('provider-microsoft')).toEqual(['200', '–', 'About Tue 15 Dec, 14:10'])
    expect(wayNote()).not.toBeInTheDocument()
  })

  it('takes the ways own people when they do not add up to the group', async () => {
    renderPage(poll({ eta: { ...WITH_BY_LANE, microsoft_by_lane: { ms_mail: 80, web: 125 } } }))

    await showed()
    expect(cells('provider-microsoft')[0]).toBe('205')
  })

  it('keeps the pace of the group when only one way has people, and ignores the stop of the other way', async () => {
    renderPage(poll({ eta: { ...WITH_BY_LANE, microsoft_by_lane: { ms_mail: 200 } } }, { microsoft_lane: stoppedLane(WEB_BACK) }))

    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', '1 every 3 minutes', 'About Tue 15 Dec, 14:10'])
    expect(wayNote()).not.toBeInTheDocument()
  })

  it('shows no pace when the server names both ways and one has no people, as it always does', async () => {
    // The group's pace (every 3 minutes) is the web page's. With the mail server way alone it is not true of these people.
    const view = renderPage(poll({ eta: { ...WITH_BY_LANE, microsoft_by_lane: { ms_mail: 200, web: 0 } } }))
    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', '–', 'About Tue 15 Dec, 14:10'])
    view.unmount()

    renderPage(poll({ eta: { ...WITH_BY_LANE, microsoft_by_lane: { ms_mail: 0, web: 200 } } }))
    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', '–', 'About Tue 15 Dec, 14:10'])
  })

  it('keeps the stop of the one way with people when the server names both', async () => {
    renderPage(poll({ eta: { ...WITH_BY_LANE, microsoft_by_lane: { ms_mail: 200, web: 0 } } }, { microsoft_mail_lane: stoppedLane(MAIL_BACK) }))

    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', 'Stopped', 'Goes on about today 15:10'])
  })

  it('is Stopped when every way that has people is stopped, and says when the first of them goes on', async () => {
    renderPage(poll({ eta: WITH_BY_LANE }, { microsoft_mail_lane: stoppedLane(MAIL_BACK), microsoft_lane: stoppedLane(WEB_BACK) }))

    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', 'Stopped', 'Goes on about today 15:10'])
    expect(wayNote()).not.toBeInTheDocument()
  })

  it('goes on at the first time given when the earlier stop gives none, and is Waits for an owner when none give one', async () => {
    const view = renderPage(poll({ eta: WITH_BY_LANE }, { microsoft_mail_lane: stoppedLane(MAIL_BACK), microsoft_lane: stoppedLane() }))
    await showed()
    expect(cells('provider-microsoft')[2]).toBe('Goes on about today 15:10')
    view.unmount()

    const again = renderPage(poll({ eta: WITH_BY_LANE }, { microsoft_mail_lane: stoppedLane(), microsoft_lane: stoppedLane(WEB_BACK) }))
    await showed()
    expect(cells('provider-microsoft')[2]).toBe('Goes on about Sun 13 Dec, 15:10')
    again.unmount()

    renderPage(poll({ eta: WITH_BY_LANE }, { microsoft_mail_lane: stoppedLane(), microsoft_lane: stoppedLane() }))
    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', 'Stopped', 'Waits for an owner'])
  })

  it('is Stopped when the only way with people is stopped, by that way’s stop', async () => {
    renderPage(poll({ eta: { ...WITH_BY_LANE, microsoft_by_lane: { ms_mail: 200 } } }, { microsoft_mail_lane: stoppedLane(MAIL_BACK) }))

    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', 'Stopped', 'Goes on about today 15:10'])
  })

  it('is not Stopped with one of two ways stopped, and a quiet line says who waits and when they go on', async () => {
    renderPage(poll({ eta: WITH_BY_LANE }, { microsoft_mail_lane: stoppedLane(MAIL_BACK) }))

    await showed()
    expect(cells('provider-microsoft')[1]).toBe('–')
    expect(within(screen.getByTestId('provider-microsoft')).queryByText('Stopped')).not.toBeInTheDocument()
    expect(wayNote()).toHaveTextContent(
      /^80 of the Microsoft people wait for the checks at the mail server, which stopped\. They go on about today 15:10\.$/
    )
    // It is under the table.
    const table = screen.getByTestId('providers-table')
    expect(table.compareDocumentPosition(wayNote() as HTMLElement) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('says the same for the web page', async () => {
    renderPage(poll({ eta: WITH_BY_LANE }, { microsoft_lane: stoppedLane(WEB_BACK) }))

    await showed()
    expect(wayNote()).toHaveTextContent(
      /^120 of the Microsoft people wait for the checks through the web page, which stopped\. They go on about Sun 13 Dec, 15:10\.$/
    )
  })

  it('says it in the singular, and without a time when the server gives none', async () => {
    renderPage(poll({ eta: { ...WITH_BY_LANE, microsoft_by_lane: { ms_mail: 1, web: 199 } } }, { microsoft_mail_lane: stoppedLane() }))

    await showed()
    expect(wayNote()).toHaveTextContent(/^1 of the Microsoft people waits for the checks at the mail server, which stopped\.$/)
  })

  it('says it under the list on a narrow screen', async () => {
    env.narrow = true
    renderPage(poll({ eta: WITH_BY_LANE }, { microsoft_mail_lane: stoppedLane(MAIL_BACK) }))

    const list = await screen.findByTestId('providers-list')
    expect(within(list).getByTestId('provider-microsoft')).toHaveTextContent('200 still to check')
    expect(within(list).getByTestId('provider-microsoft')).not.toHaveTextContent('Stopped')
    expect(list.compareDocumentPosition(wayNote() as HTMLElement) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('is not held in the order and the sentence while one way goes on, and the web stop alone does not hold it', async () => {
    // Gmail ends after Microsoft here, so Microsoft would stand first only as a held row.
    const later = { ...TODAY.groups, gmail: { pending: 300, pace_per_minute: 2, finish_at: '2026-12-17T04:10:00Z' } }
    renderPage(poll({ eta: { ...WITH_BY_LANE, groups: later } }, { microsoft_lane: stoppedLane(WEB_BACK) }))

    await showed()
    expect(rowIds()).toEqual(['provider-gmail', 'provider-microsoft'])
    expect(sentence()).toHaveTextContent('Waiting for Gmail: 300 people, until about Thu 17 Dec, 14:10.')
  })
})

describe('Microsoft asked a way the console has no name for (port25)', () => {
  const PORT25 = { pending: 120, pace_per_minute: 4, finish_at: MON_1410 }
  const OTHER = 'provider-microsoft-other'
  const only = (lanes: NonNullable<EmailValidationJobEta['microsoft_lanes']>): EmailValidationJobEta => ({ ...TODAY, microsoft_by_lane: undefined, microsoft_lanes: lanes })
  const text = () => document.body.textContent ?? ''

  it('is one row, Microsoft, with its numbers, when it is the only way with people', async () => {
    renderPage(poll({ eta: only({ port25: PORT25 }) }))

    await showed()
    expect(rowIds()).toEqual(['provider-microsoft', 'provider-gmail'])
    expect(screen.getByTestId('provider-microsoft').querySelector('th')).toHaveTextContent(/^Microsoft$/)
    expect(cells('provider-microsoft')).toEqual(['120', '4 a minute', 'About Mon 14 Dec, 14:10'])
    expect(text()).not.toContain('port25')
  })

  it('is a row of its own beside the web way, which goes on', async () => {
    renderPage(poll({ eta: only({ web: BOTH_LANES.web, port25: PORT25 }) }))

    await showed()
    expect(rowIds()).toHaveLength(3)
    expect(screen.getByTestId(OTHER).querySelector('th')).toHaveTextContent(/^Microsoft, checked another way$/)
    expect(cells(OTHER)).toEqual(['120', '4 a minute', 'About Mon 14 Dec, 14:10'])
    expect(cells(WEB)).toEqual(['120', '1 every 3 minutes', 'About Tue 15 Dec, 14:10'])
    expect(text()).not.toContain('port25')
  })

  it('is not stopped when the web way beside it is', async () => {
    renderPage(poll({ eta: only({ web: BOTH_LANES.web, port25: PORT25 }) }, { microsoft_lane: stoppedLane(WEB_BACK) }))

    await showed()
    expect(cells(WEB)).toEqual(['120', 'Stopped', 'Goes on about Sun 13 Dec, 15:10'])
    expect(cells(OTHER)).toEqual(['120', '4 a minute', 'About Mon 14 Dec, 14:10'])
  })

  it('is not stopped when the mail server way beside it is', async () => {
    renderPage(poll({ eta: only({ ms_mail: BOTH_LANES.ms_mail, port25: PORT25 }) }, { microsoft_mail_lane: stoppedLane(MAIL_BACK) }))

    await showed()
    expect(cells(MAIL)).toEqual(['80', 'Stopped', 'Goes on about today 15:10'])
    expect(cells(OTHER)).toEqual(['120', '4 a minute', 'About Mon 14 Dec, 14:10'])
  })

  it('is not stopped by the stops of the known ways when it is alone', async () => {
    renderPage(poll({ eta: only({ port25: PORT25 }) }, { microsoft_lane: stoppedLane(WEB_BACK), microsoft_mail_lane: stoppedLane(MAIL_BACK) }))

    await showed()
    expect(cells('provider-microsoft')).toEqual(['120', '4 a minute', 'About Mon 14 Dec, 14:10'])
  })

  it('folds several such ways into one row: people and pace added, the latest end', async () => {
    const other = { pending: 30, pace_per_minute: 1, finish_at: TUE_1410 }
    renderPage(poll({ eta: only({ port25: PORT25, smtp_b: other, empty: { pending: 0, pace_per_minute: 0 } }) }))

    await showed()
    expect(rowIds()).toEqual(['provider-microsoft', 'provider-gmail'])
    expect(cells('provider-microsoft')).toEqual(['150', '5 a minute', 'About Tue 15 Dec, 14:10'])
    expect(text()).not.toContain('smtp_b')
  })

  it('folds beside a known way into one row of its own', async () => {
    const other = { pending: 30, pace_per_minute: 1, finish_at: TUE_1410 }
    renderPage(poll({ eta: only({ web: BOTH_LANES.web, port25: PORT25, smtp_b: other }) }))

    await showed()
    expect(cells(OTHER)).toEqual(['150', '5 a minute', 'About Tue 15 Dec, 14:10'])
    expect(screen.getAllByTestId(/^provider-microsoft/)).toHaveLength(2)
  })

  it('shows its row on a narrow screen too', async () => {
    env.narrow = true
    renderPage(poll({ eta: only({ web: BOTH_LANES.web, port25: PORT25 }) }))

    const list = await screen.findByTestId('providers-list')
    expect(within(list).getByTestId(OTHER)).toHaveTextContent('Microsoft, checked another way')
    expect(within(list).getByTestId(OTHER)).toHaveTextContent('120 still to check')
  })

  it('counts its people with the others when the server only sends people by way', async () => {
    renderPage(poll({ eta: { ...TODAY, microsoft_by_lane: { web: 120, port25: 80 } } }))

    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', '–', 'About Tue 15 Dec, 14:10'])
    expect(text()).not.toContain('port25')
  })

  it('is not stopped by count either, and the stopped web way is still said', async () => {
    renderPage(poll({ eta: { ...TODAY, microsoft_by_lane: { web: 120, port25: 80 } } }, { microsoft_lane: stoppedLane(WEB_BACK) }))

    await showed()
    expect(within(screen.getByTestId('provider-microsoft')).queryByText('Stopped')).not.toBeInTheDocument()
    expect(wayNote()).toHaveTextContent(/^120 of the Microsoft people wait for the checks through the web page, which stopped\./)
  })

  it('is the only way with people by count: one row, never stopped, with the pace of the group while the map names one way', async () => {
    renderPage(poll({ eta: { ...TODAY, microsoft_by_lane: { port25: 200 } } }, { microsoft_lane: stoppedLane(WEB_BACK), microsoft_mail_lane: stoppedLane(MAIL_BACK) }))

    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', '1 every 3 minutes', 'About Tue 15 Dec, 14:10'])
  })
})

describe('a server of today, with neither microsoft_lanes nor microsoft_by_lane', () => {
  it('shows Microsoft as it did: one row with the numbers of the group', async () => {
    renderPage(poll({ eta: TODAY }))

    await showed()
    expect(rowIds()).toEqual(['provider-microsoft', 'provider-gmail'])
    expect(cells('provider-microsoft')).toEqual(['200', '1 every 3 minutes', 'About Tue 15 Dec, 14:10'])
    expect(wayNote()).not.toBeInTheDocument()
    expect(sentence()).toHaveTextContent('Waiting for Microsoft: 200 people, until about Tue 15 Dec, 14:10.')
  })

  it('is Stopped by the web way stop, as before, and ignores a stop of the mail server', async () => {
    const view = renderPage(poll({ eta: TODAY }, { microsoft_lane: stoppedLane(WEB_BACK) }))
    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', 'Stopped', 'Goes on about Sun 13 Dec, 15:10'])
    view.unmount()

    renderPage(poll({ eta: TODAY }, { microsoft_mail_lane: stoppedLane(MAIL_BACK) }))
    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', '1 every 3 minutes', 'About Tue 15 Dec, 14:10'])
    expect(wayNote()).not.toBeInTheDocument()
  })
})

describe('Microsoft paused by an owner', () => {
  it('stays Paused and waits for an owner, whatever the server sends of its ways and their stops', async () => {
    renderPage(
      poll(
        { eta: { ...WITH_LANES, pending_by_group: { gmail: 300 }, paused_by_group: { microsoft: 200 } } },
        { microsoft_mail_lane: stoppedLane(MAIL_BACK), microsoft_lane: stoppedLane(WEB_BACK) }
      )
    )

    await showed()
    expect(rowIds()).toEqual(['provider-microsoft', 'provider-gmail'])
    expect(cells('provider-microsoft')).toEqual(['200', 'Paused', 'Waits for an owner'])
    expect(sentence()).toHaveTextContent('Waiting for Gmail: 300 people, until about today 14:10.')
    expect(wayNote()).not.toBeInTheDocument()
  })

  it('stays Paused with only microsoft_by_lane sent', async () => {
    renderPage(
      poll(
        { eta: { ...WITH_BY_LANE, pending_by_group: { gmail: 300 }, paused_by_group: { microsoft: 200 } } },
        { microsoft_mail_lane: stoppedLane(MAIL_BACK) }
      )
    )

    await showed()
    expect(cells('provider-microsoft')).toEqual(['200', 'Paused', 'Waits for an owner'])
    expect(wayNote()).not.toBeInTheDocument()
  })
})
