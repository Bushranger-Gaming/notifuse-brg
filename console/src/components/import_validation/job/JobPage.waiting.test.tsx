import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { screen, within } from '@testing-library/react'
import type { EmailValidationJobEta } from '../../../services/api/emailValidation'
import { finishedJob, poll, stoppedLane } from './jobFixtures'
import { calls, env, renderPage, resetKit } from './jobPageKit'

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

/** 1,204 people at Microsoft (one check every 3 minutes, until Tuesday), 300 at Gmail (2 a minute, until this afternoon). */
const ETA: EmailValidationJobEta = {
  rows_ahead: 0,
  seconds_per_probe: 15,
  pending_by_group: { microsoft: 1204, gmail: 300 },
  pace_per_group: { microsoft: 1, gmail: 2 },
  seconds_between_checks: { microsoft: 180 },
  groups: {
    microsoft: { pending: 1204, pace_per_minute: 1, finish_at: TUE_1410 },
    gmail: { pending: 300, pace_per_minute: 2, finish_at: TODAY_1410 }
  }
}

const rowIds = () => screen.getAllByTestId(/^provider-/).map((row) => row.getAttribute('data-testid'))
const sentence = () => screen.getByTestId('providers-sentence')

describe('the By mail provider card of a running import', () => {
  it('says who it waits for last, with the people and the time on the workspace clock', async () => {
    renderPage(poll({ eta: ETA }))

    const card = await screen.findByTestId('job-providers')
    expect(within(card).getByRole('heading', { name: 'By mail provider' })).toBeInTheDocument()
    expect(sentence()).toHaveTextContent('Waiting for Microsoft: 1,204 people, until about Tue 15 Dec, 14:10.')
  })

  it('puts the provider that ends last first, and leaves out the one nobody waits at', async () => {
    renderPage(
      poll({
        eta: {
          ...ETA,
          pending_by_group: { gmail: 300, yahoo: 50, apple: 0, microsoft: 1204 },
          pace_per_group: { gmail: 2, yahoo: 4, microsoft: 1 },
          groups: { ...ETA.groups, yahoo: { pending: 50, pace_per_minute: 4, finish_at: MON_1410 } }
        }
      })
    )

    await screen.findByTestId('job-providers')
    expect(rowIds()).toEqual(['provider-microsoft', 'provider-yahoo', 'provider-gmail'])
  })

  it('has the four columns and nothing counted as checked', async () => {
    renderPage(poll({ eta: ETA }))

    const table = await screen.findByTestId('providers-table')
    expect(within(table).getAllByRole('columnheader').map((cell) => cell.textContent)).toEqual([
      'Provider',
      'Still to check',
      'Pace',
      'Ends'
    ])
    expect(within(screen.getByTestId('job-providers')).queryByRole('progressbar')).not.toBeInTheDocument()
  })

  it("says each provider's pace and end: a slow one in minutes, a fast one a minute, today without the date", async () => {
    renderPage(poll({ eta: ETA }))

    const microsoft = await screen.findByTestId('provider-microsoft')
    expect(microsoft).toHaveTextContent('Microsoft')
    expect(microsoft).toHaveTextContent('1,204')
    expect(microsoft).toHaveTextContent('1 every 3 minutes')
    expect(microsoft).toHaveTextContent('About Tue 15 Dec, 14:10')
    const gmail = screen.getByTestId('provider-gmail')
    expect(gmail).toHaveTextContent('2 a minute')
    expect(gmail).toHaveTextContent('About today 14:10')
  })

  it.each([
    [60, '1 every minute'],
    [90, '1 every 90 seconds'],
    [600, '1 every 10 minutes']
  ])('words a slow pace of %s seconds between checks', async (seconds, words) => {
    renderPage(poll({ eta: { ...ETA, seconds_between_checks: { microsoft: seconds } } }))

    expect(await screen.findByTestId('provider-microsoft')).toHaveTextContent(words)
  })

  it('says one person in the singular, and names a single provider', async () => {
    renderPage(poll({ eta: { ...ETA, pending_by_group: { microsoft: 1 } } }))

    await screen.findByTestId('job-providers')
    expect(rowIds()).toEqual(['provider-microsoft'])
    expect(sentence()).toHaveTextContent('Waiting for Microsoft: 1 person, until about Tue 15 Dec, 14:10.')
  })

  it('leaves the time out when the server gives none for the provider', async () => {
    renderPage(poll({ eta: { ...ETA, groups: undefined } }))

    await screen.findByTestId('job-providers')
    expect(sentence()).toHaveTextContent(/^Waiting for Microsoft: 1,204 people\.$/)
  })

  it('counts a group the console does not know together with the others', async () => {
    renderPage(
      poll({
        eta: {
          ...ETA,
          pending_by_group: { gmail: 300, other: 10, proton: 5 },
          pace_per_group: { gmail: 2, other: 1, proton: 1 },
          seconds_between_checks: {},
          groups: { gmail: { pending: 300, pace_per_minute: 2, finish_at: TODAY_1410 } }
        }
      })
    )

    await screen.findByTestId('job-providers')
    expect(rowIds()).toEqual(['provider-gmail', 'provider-other'])
    const other = screen.getByTestId('provider-other')
    expect(other).toHaveTextContent('Other providers')
    expect(other).toHaveTextContent('15')
    expect(screen.queryByTestId('provider-proton')).not.toBeInTheDocument()
  })

  it('says the slow providers once: in the card, not in a line above it', async () => {
    renderPage(poll({ eta: ETA }))

    await screen.findByTestId('job-providers')
    expect(screen.queryByTestId('slow-microsoft')).not.toBeInTheDocument()
    expect(screen.queryByText(/is asked slowly/)).not.toBeInTheDocument()
  })

  it('sits under the summary', async () => {
    renderPage(poll({ eta: ETA }))

    const card = await screen.findByTestId('job-providers')
    const summary = screen.getByTestId('job-summary')
    expect(summary.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })
})

describe('a provider an owner paused, in the card', () => {
  const PAUSED = { ...ETA, paused_by_group: { yahoo: 800 } }

  it('comes first and is red, and the sentence is about the one that is checked', async () => {
    renderPage(poll({ eta: PAUSED }))

    await screen.findByTestId('job-providers')
    expect(rowIds()).toEqual(['provider-yahoo', 'provider-microsoft', 'provider-gmail'])
    const yahoo = screen.getByTestId('provider-yahoo')
    expect(yahoo).toHaveTextContent('Waits for an owner')
    expect(within(yahoo).getByText('Paused').className).toContain('text-[#cf1322]')
    expect(within(screen.getByTestId('provider-gmail')).queryByText('Paused')).not.toBeInTheDocument()
    // The line above the summary says it is paused; the card does not say it again.
    expect(sentence()).toHaveTextContent('Waiting for Microsoft: 1,204 people, until about Tue 15 Dec, 14:10.')
    expect(sentence()).not.toHaveTextContent(/paused/i)
  })

  it('leaves a paused Microsoft out of the sentence too', async () => {
    renderPage(poll({ eta: { ...PAUSED, pending_by_group: { gmail: 300 }, paused_by_group: { microsoft: 1 } } }))

    await screen.findByTestId('job-providers')
    expect(rowIds()).toEqual(['provider-microsoft', 'provider-gmail'])
    expect(sentence()).toHaveTextContent('Waiting for Gmail: 300 people, until about today 14:10.')
  })

  it('has no sentence when every provider that waits is paused', async () => {
    renderPage(poll({ eta: { ...ETA, pending_by_group: {}, paused_by_group: { yahoo: 800, microsoft: 3 } } }))

    await screen.findByTestId('job-providers')
    expect(rowIds()).toEqual(['provider-yahoo', 'provider-microsoft'])
    expect(screen.queryByTestId('providers-sentence')).not.toBeInTheDocument()
  })
})

describe('the card while the Microsoft checks are stopped', () => {
  it('says Stopped for Microsoft, keeps the stop notice and speaks of the others in the sentence', async () => {
    renderPage(poll({ eta: ETA }, { microsoft_lane: stoppedLane() }))

    await screen.findByTestId('notice-microsoft-stopped')
    const microsoft = screen.getByTestId('provider-microsoft')
    expect(within(microsoft).getByText('Stopped')).toBeInTheDocument()
    expect(microsoft).not.toHaveTextContent('About')
    expect(microsoft).toHaveTextContent('Waits for an owner')
    expect(rowIds()).toEqual(['provider-microsoft', 'provider-gmail'])
    expect(screen.getByTestId('provider-gmail')).toHaveTextContent('About today 14:10')
    expect(sentence()).toHaveTextContent('Waiting for Gmail: 300 people, until about today 14:10.')
  })

  it('has no sentence when only Microsoft waits', async () => {
    renderPage(poll({ eta: { ...ETA, pending_by_group: { microsoft: 1204 } } }, { microsoft_lane: stoppedLane() }))

    await screen.findByTestId('notice-microsoft-stopped')
    expect(rowIds()).toEqual(['provider-microsoft'])
    expect(screen.queryByTestId('providers-sentence')).not.toBeInTheDocument()
  })

  it('does not stop a Microsoft nobody waits at', async () => {
    renderPage(poll({ eta: { ...ETA, pending_by_group: { gmail: 300 } } }, { microsoft_lane: stoppedLane() }))

    await screen.findByTestId('job-providers')
    expect(rowIds()).toEqual(['provider-gmail'])
    expect(sentence()).toHaveTextContent('Waiting for Gmail: 300 people, until about today 14:10.')
  })

  describe('that go on by themselves', () => {
    const RESUMES = { resumes_at: '2026-12-16T11:25:00Z', rest_hours: 6 }

    it('says when in the last cell, on the workspace clock', async () => {
      renderPage(poll({ eta: ETA }, { microsoft_lane: stoppedLane(RESUMES) }))

      await screen.findByTestId('notice-microsoft-stopped')
      const microsoft = screen.getByTestId('provider-microsoft')
      expect(within(microsoft).getByText('Stopped')).toBeInTheDocument()
      expect(microsoft).toHaveTextContent('Goes on about Wed 16 Dec, 21:25')
      expect(microsoft).not.toHaveTextContent('Waits for an owner')
    })

    it('keeps "Waits for an owner" when the server sends no time', async () => {
      renderPage(poll({ eta: ETA }, { microsoft_lane: stoppedLane({ rest_hours: 6 }) }))

      await screen.findByTestId('notice-microsoft-stopped')
      const microsoft = screen.getByTestId('provider-microsoft')
      expect(microsoft).toHaveTextContent('Waits for an owner')
      expect(microsoft).not.toHaveTextContent('Goes on')
    })

    it('keeps "Waits for an owner" when an owner paused Microsoft too', async () => {
      renderPage(
        poll(
          { eta: { ...ETA, pending_by_group: { gmail: 300 }, paused_by_group: { microsoft: 1204 } } },
          { microsoft_lane: stoppedLane(RESUMES) }
        )
      )

      await screen.findByTestId('job-providers')
      const microsoft = screen.getByTestId('provider-microsoft')
      expect(within(microsoft).getByText('Paused')).toBeInTheDocument()
      expect(microsoft).toHaveTextContent('Waits for an owner')
      expect(microsoft).not.toHaveTextContent('Goes on')
    })
  })
})

describe('the people at providers whose checks are off', () => {
  const SAID = /need no mailbox check: the checks of their provider are off\./

  it('are said in one quiet line under the table', async () => {
    renderPage(poll({ eta: { ...ETA, no_check: 12 } }))

    const card = await screen.findByTestId('job-providers')
    const line = within(card).getByTestId('providers-no-check')
    expect(line).toHaveTextContent('12 more people need no mailbox check: the checks of their provider are off.')
    const table = within(card).getByTestId('providers-table')
    expect(table.compareDocumentPosition(line) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('are said in the singular for one person, with a thousands separator above 999', async () => {
    const view = renderPage(poll({ eta: { ...ETA, no_check: 1 } }))
    expect(await screen.findByTestId('providers-no-check')).toHaveTextContent(
      '1 more person needs no mailbox check: the checks of their provider are off.'
    )
    view.unmount()

    calls.getJob.mockReset()
    renderPage(poll({ eta: { ...ETA, no_check: 1500 } }))
    expect(await screen.findByTestId('providers-no-check')).toHaveTextContent('1,500 more people need')
  })

  it('are said under the list on a narrow screen', async () => {
    env.narrow = true
    renderPage(poll({ eta: { ...ETA, no_check: 12 } }))

    const card = await screen.findByTestId('job-providers')
    const line = within(card).getByTestId('providers-no-check')
    const list = within(card).getByTestId('providers-list')
    expect(list.compareDocumentPosition(line) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('are not said when there are none, or the server sends no number', async () => {
    renderPage(poll({ eta: { ...ETA, no_check: 0 } }))
    await screen.findByTestId('job-providers')
    expect(screen.queryByText(SAID)).not.toBeInTheDocument()
  })

  it('are said alone, without a card, when nobody else waits for a check', async () => {
    renderPage(poll({ eta: { ...ETA, pending_by_group: {}, no_check: 12 } }))

    expect(await screen.findByTestId('providers-no-check')).toHaveTextContent('12 more people need no mailbox check')
    expect(screen.queryByTestId('job-providers')).not.toBeInTheDocument()
  })

  it('are not said for an import that is over', async () => {
    renderPage({ job: finishedJob({ eta: { ...ETA, no_check: 12 } }), validator: poll().validator })

    await screen.findByTestId('job-page')
    expect(screen.queryByText(SAID)).not.toBeInTheDocument()
  })
})

describe('the pace while the validator can ask nothing', () => {
  const SLOW_AND_FAST = { eta: ETA }

  it('is a dash for each provider that is checked, and Paused and Stopped stay', async () => {
    renderPage(
      poll(
        { waiting_reason: 'validator_off', eta: { ...ETA, paused_by_group: { yahoo: 800 } } },
        { on: false, microsoft_lane: stoppedLane() }
      )
    )

    await screen.findByTestId('job-providers')
    expect(within(screen.getByTestId('provider-gmail')).queryByText(/a minute/)).not.toBeInTheDocument()
    const cells = (id: string) => within(screen.getByTestId(id)).getAllByRole('cell').map((cell) => cell.textContent)
    expect(cells('provider-gmail')[1]).toBe('–')
    expect(cells('provider-yahoo')[1]).toBe('Paused')
    expect(cells('provider-microsoft')[1]).toBe('Stopped')
  })

  it.each<[string, Partial<EmailValidationJob>, object]>([
    ['the job waits because the validator is off', { waiting_reason: 'validator_off' as const }, {}],
    ['the validator does not answer', { waiting_reason: 'validator_unreachable' as const }, {}],
    ["the checker's address is on a block list", { waiting_reason: 'probe_ip_listed' as const }, {}],
    ['the validator is switched off', {}, { on: false }],
    ['the validator is not set up', {}, { configured: false }]
  ])('shows no pace when %s', async (_name, job, validator) => {
    renderPage(poll({ ...SLOW_AND_FAST, ...job }, validator))

    const microsoft = await screen.findByTestId('provider-microsoft')
    expect(microsoft).not.toHaveTextContent('every 3 minutes')
    expect(screen.getByTestId('provider-gmail')).not.toHaveTextContent('2 a minute')
    expect(within(microsoft).getAllByRole('cell')[1]).toHaveTextContent('–')
  })

  it('is a dash in the phone list too, before the end', async () => {
    env.narrow = true
    renderPage(poll({ eta: ETA, waiting_reason: 'validator_off' }, { on: false, microsoft_lane: stoppedLane() }))

    const list = await screen.findByTestId('providers-list')
    expect(within(list).getByTestId('provider-gmail')).toHaveTextContent(/–( · About today 14:10)?$/)
    expect(within(list).getByTestId('provider-gmail')).not.toHaveTextContent('a minute')
    expect(within(list).getByTestId('provider-microsoft')).toHaveTextContent('Stopped · Waits for an owner')
  })

  it('keeps the pace when the validator is answering but the job waits for another reason', async () => {
    renderPage(poll({ eta: ETA, waiting_reason: 'daily_cap' }))

    expect(await screen.findByTestId('provider-gmail')).toHaveTextContent('2 a minute')
  })
})

describe('no card for a paused import', () => {
  it('even if an estimate came with it', async () => {
    const view = renderPage(poll({ eta: ETA }))
    await screen.findByTestId('job-providers')
    view.unmount()

    calls.getJob.mockReset()
    renderPage(poll({ state: 'paused', waiting_reason: 'paused', eta: { ...ETA, no_check: 3 } }))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('job-providers')).not.toBeInTheDocument()
    expect(screen.queryByTestId('providers-no-check')).not.toBeInTheDocument()
  })
})

describe('no card', () => {
  /** The same page with people waiting does have the card: a card that never comes would pass every test below. */
  async function controlHasCard() {
    const view = renderPage(poll({ eta: ETA }))
    await screen.findByTestId('job-providers')
    view.unmount()
    calls.getJob.mockReset()
  }

  it('when nobody waits for a check', async () => {
    await controlHasCard()
    const view = renderPage(poll({ eta: { ...ETA, pending_by_group: {} } }))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('job-providers')).not.toBeInTheDocument()
    view.unmount()

    calls.getJob.mockReset()
    renderPage(poll({ eta: { ...ETA, pending_by_group: { microsoft: 0, gmail: 0 } } }))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('job-providers')).not.toBeInTheDocument()
  })

  it('when the job ended', async () => {
    await controlHasCard()
    renderPage({ job: finishedJob({ eta: ETA }), validator: poll().validator })

    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('job-providers')).not.toBeInTheDocument()
  })

  it('when the server does not send pending_by_group', async () => {
    await controlHasCard()
    const { pending_by_group: _pending, ...without } = ETA
    void _pending
    const view = renderPage(poll({ eta: without }))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('job-providers')).not.toBeInTheDocument()
    view.unmount()

    // Not even for people an owner paused: without the map the page does not know who else waits.
    calls.getJob.mockReset()
    renderPage(poll({ eta: { ...without, paused_by_group: { yahoo: 800 } } }))
    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('job-providers')).not.toBeInTheDocument()
  })

  it('when the server sends no eta at all', async () => {
    await controlHasCard()
    renderPage(poll({ eta: undefined }))

    await screen.findByTestId('job-page')
    expect(screen.queryByTestId('job-providers')).not.toBeInTheDocument()
  })
})

describe('the card on a narrow screen', () => {
  it('is a list, not a table, with the same words', async () => {
    env.narrow = true
    renderPage(poll({ eta: ETA }, { microsoft_lane: stoppedLane() }))

    const list = await screen.findByTestId('providers-list')
    expect(screen.queryByTestId('providers-table')).not.toBeInTheDocument()
    expect(within(list).getAllByRole('listitem')).toHaveLength(2)
    const microsoft = within(list).getByTestId('provider-microsoft')
    expect(microsoft).toHaveTextContent('1,204 still to check')
    expect(microsoft).toHaveTextContent('Stopped · Waits for an owner')
    expect(within(list).getByTestId('provider-gmail')).toHaveTextContent('2 a minute · About today 14:10')
  })
})
