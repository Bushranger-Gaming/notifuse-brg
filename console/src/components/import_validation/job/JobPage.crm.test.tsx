import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { counts } from '../fixtures'
import { feedRow, finishedJob, poll, runningJob } from './jobFixtures'
import { filterOption, renderPage, resetKit, stat, withJob } from './jobPageKit'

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
vi.mock('../../../lib/download', async () => {
  const kit = await import('./jobPageMocks')
  return { downloadBlob: (...args: unknown[]) => kit.calls.downloadBlob(...args) }
})

beforeEach(() => {
  resetKit()
})
afterEach(() => {
  vi.useRealTimers()
})

// 100 people: 40 added, 5 rejected, 41 already contacts, 14 suppressed. PR 1 reads the two counters as apart
// from rejected, passed and added; the sums below hold on that reading.
const BOTH = counts({ total: 100, checked: 45, passed: 40, passed_safe: 40, rejected: 5, inserted: 40, already_in_crm: 41, suppressed: 14 })
const number = async (id: string) => Number((await screen.findByTestId(`stat-${id}`)).querySelector('span:nth-of-type(2)')?.textContent?.replace(/,/g, ''))

describe('people already in the CRM and people who must not be mailed, on a finished import', () => {
  it('shows each as its own number with one plain sentence, apart from added, passed and rejected', async () => {
    renderPage(withJob(finishedJob({ counts: BOTH, rejects: { invalid: 5 } })))

    expect(await screen.findByTestId('summary-heading')).toHaveTextContent('40 of 100 added to Kanga cold – Dec')
    expect(stat('already-in-crm')).toHaveTextContent('Already in CRM')
    expect(stat('already-in-crm')).toHaveTextContent('41')
    expect(stat('already-in-crm')).toHaveTextContent('Left alone')
    expect(stat('suppressed')).toHaveTextContent('Suppressed')
    expect(stat('suppressed')).toHaveTextContent('14')
    expect(stat('suppressed')).toHaveTextContent('Not to be mailed')
    expect(screen.getByTestId('already-in-crm-note')).toHaveTextContent(
      'Already in CRM: 41 people were already contacts. They were left alone: not checked, not changed and not added.'
    )
    expect(screen.getByTestId('suppressed-note')).toHaveTextContent(
      'Suppressed: 14 people must not be mailed again. They unsubscribed, complained or bounced, and were refused before any check.'
    )
    // Not passed, not added: those two numbers are what the probe passed and what went into the list.
    expect(stat('passed')).toHaveTextContent('40')
    expect(screen.getByTestId('summary-percent')).toHaveTextContent('40%')
    // The sums add up: staged = added + rejected + already in the CRM + suppressed.
    const parts = (await Promise.all(['passed', 'rejected', 'already-in-crm', 'suppressed'].map(number))).reduce((a, b) => a + b, 0)
    expect(await number('staged')).toBe(parts)
    expect(screen.queryByTestId('stat-not-checked')).not.toBeInTheDocument()
  })

  it('says how many were not asked again because of an earlier check, and nothing when there are none', async () => {
    const done = finishedJob({ counts: counts({ total: 10, passed_safe: 10, inserted: 10 }) })
    const view = renderPage(withJob({ ...done, checked_recently: 7 }))
    expect(await screen.findByTestId('checked-recently-note')).toHaveTextContent(
      'Checked less than 30 days ago: 7 people were not asked again. The earlier answer counts.'
    )
    view.unmount()
    const one = renderPage(withJob({ ...done, checked_recently: 1 }))
    expect(await screen.findByTestId('checked-recently-note')).toHaveTextContent('1 person was not asked again.')
    one.unmount()
    renderPage(withJob(done))
    await screen.findByTestId('stat-passed')
    expect(screen.queryByTestId('checked-recently-note')).not.toBeInTheDocument()
  })

  it('draws them as their own segments of the bar, which never passes its end', async () => {
    renderPage(withJob(finishedJob({ counts: BOTH, rejects: { invalid: 5 } })))

    const bar = await screen.findByTestId('progress-bar')
    expect(Array.from(bar.children).map((child) => child.getAttribute('data-segment'))).toEqual(['passed', 'alreadyInCrm', 'suppressed', 'rejected'])
    const widths = Array.from(bar.children).map((child) => parseFloat((child as HTMLElement).style.width))
    expect(widths.reduce((a, b) => a + b, 0)).toBeLessThanOrEqual(100.0001)
  })

  it('shows only the one the server sends', async () => {
    const view = renderPage(withJob(finishedJob({ counts: counts({ total: 10, passed_safe: 4, inserted: 4, already_in_crm: 6 }) })))
    expect(await screen.findByTestId('stat-already-in-crm')).toHaveTextContent('6')
    expect(screen.queryByTestId('stat-suppressed')).not.toBeInTheDocument()
    expect(screen.queryByTestId('suppressed-note')).not.toBeInTheDocument()
    view.unmount()

    renderPage(withJob(finishedJob({ counts: counts({ total: 10, passed_safe: 4, inserted: 4, suppressed: 6 }) })))
    expect(await screen.findByTestId('stat-suppressed')).toHaveTextContent('6')
    expect(screen.queryByTestId('stat-already-in-crm')).not.toBeInTheDocument()
    expect(screen.queryByTestId('already-in-crm-note')).not.toBeInTheDocument()
  })

  it('shows neither number, no sentence and no segment when the server sends neither, or sends 0', async () => {
    const view = renderPage(withJob(finishedJob()))
    await screen.findByTestId('job-page')
    for (const id of ['stat-already-in-crm', 'stat-suppressed', 'already-in-crm-note', 'suppressed-note']) {
      expect(screen.queryByTestId(id)).not.toBeInTheDocument()
    }
    view.unmount()

    renderPage(withJob(finishedJob({ counts: { ...finishedJob().counts, already_in_crm: 0, suppressed: 0 } })))
    await screen.findByTestId('job-page')
    for (const id of ['stat-already-in-crm', 'stat-suppressed', 'already-in-crm-note', 'suppressed-note']) {
      expect(screen.queryByTestId(id)).not.toBeInTheDocument()
    }
    const bar = screen.getByTestId('progress-bar')
    expect(Array.from(bar.children).map((child) => child.getAttribute('data-segment'))).toEqual(['passed', 'skipped', 'rejected'])
  })

  it('gives both reasons plain words in Rejects by reason, and its headline adds up to its list', async () => {
    renderPage(withJob(finishedJob({ counts: BOTH, rejects: { already_contact: 41, suppressed: 14, invalid: 5 } })))

    const panel = await screen.findByTestId('rejects-by-reason')
    expect(panel).toHaveTextContent('60 of 100 rejected')
    const items = within(panel).getAllByRole('listitem')
    expect(items).toHaveLength(3)
    expect(items[0]).toHaveTextContent('Already in the CRM, left alone')
    expect(items[0]).toHaveTextContent('41')
    expect(items[1]).toHaveTextContent('Not to be mailed (unsubscribed, complained or bounced)')
    expect(items[1]).toHaveTextContent('14')
    expect(items[2]).toHaveTextContent('The mailbox does not exist')
    expect(panel).not.toHaveTextContent('already_contact')
  })
})

describe('people approved but not added yet, on a running import', () => {
  // 950 people: 300 inserted, 10 approved (decided to pass, not inserted), 120 rejected, 150 already in the CRM,
  // 60 suppressed, 310 still to decide (300 staged or waiting, 10 waiting for their retry).
  const RUNNING_ALL = counts({
    total: 950,
    staged: 300,
    checked: 430,
    passed: 270,
    passed_safe: 210,
    passed_risky: 40,
    skipped_delivered: 20,
    not_checked: 40,
    rejected: 120,
    already_in_crm: 150,
    suppressed: 60,
    unknown_retrying: 10,
    approved: 10,
    inserted: 300
  })

  it('counts them as checked and passed, not as added, and says how many are not added yet', async () => {
    renderPage(poll({ counts: RUNNING_ALL }))

    // Not "Passed (inserted)": ten of the passed are not inserted yet.
    expect(await screen.findByTestId('stat-passed')).toHaveTextContent('Passed')
    expect(stat('passed')).not.toHaveTextContent('inserted')
    expect(stat('passed')).toHaveTextContent('250')
    expect(stat('passed')).toHaveTextContent('10 not added yet')
    // The server's checked (430) holds the 40 added without a check: they have their own figure beside it.
    expect(stat('checked')).toHaveTextContent('390')
    expect(stat('not-checked')).toHaveTextContent('40')
  })

  it('adds up on the page: total = checked + not checked + already in the CRM + suppressed + still waiting', async () => {
    renderPage(poll({ counts: RUNNING_ALL }))

    const number = async (id: string) => Number((await screen.findByTestId(`stat-${id}`)).querySelector('span:nth-of-type(2)')?.textContent?.replace(/,/g, ''))
    const waiting = Number(/(\d+) addresses are still waiting/.exec((await screen.findByTestId('job-estimate')).textContent ?? '')?.[1])
    expect(waiting).toBe(310)
    const sum = (await number('checked')) + (await number('not-checked')) + (await number('already-in-crm')) + (await number('suppressed')) + waiting
    expect(await number('staged')).toBe(sum)
  })

  it('keeps Passed (inserted) while nobody is waiting to be inserted, and for a finished import', async () => {
    renderPage(poll())

    expect(await screen.findByTestId('stat-passed')).toHaveTextContent('Passed (inserted)')
    expect(stat('passed')).not.toHaveTextContent('not added yet')
  })

  it('says in the cancel question that they are added as well', async () => {
    const user = userEvent.setup()
    renderPage(poll({ counts: RUNNING_ALL }))

    await user.click(await screen.findByTestId('cancel-import'))
    const dialog = screen.getByTestId('cancel-confirm')
    expect(dialog).toHaveTextContent('Everyone already added to Kanga cold – Dec (300) stays there.')
    expect(dialog).toHaveTextContent('People approved but not added yet (10) are added too.')
    expect(dialog).toHaveTextContent('Addresses not checked yet (310) are never checked.')
  })

  it('leaves the sentence out when there are none, and for a finished import there are none', async () => {
    const user = userEvent.setup()
    renderPage(poll())

    await user.click(await screen.findByTestId('cancel-import'))
    expect(screen.getByTestId('cancel-confirm')).not.toHaveTextContent('approved')
  })

  it('words the reason of a risky pass the provider gives as accepting every address', async () => {
    renderPage(poll(), [feedRow({ id: 51, email: 'qa+acc1@example.test', result: 'risky', reason_code: 'accepts_all', reason: "This mail server accepts every address, so we can't confirm the mailbox" })])

    const table = await screen.findByTestId('feed-table')
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Passed · risky')
    expect(rows[0]).toHaveTextContent('Catch-all domain, mailbox cannot be confirmed')
  })
})

describe('the same on a running import', () => {
  it('tells who is ready and joins with the others apart from who was added without a check', async () => {
    const running = poll()
    running.job = { ...running.job, ready_unchecked: 312, counts: counts({ total: 1000, staged: 540, passed_safe: 100, not_checked: 360, approved: 312, inserted: 148 }) }
    renderPage(running, [feedRow({ id: 44, email: 'qa+yahoo1@example.test', state: 'approved', outcome: 'added, not checked', result: 'not_checked', reason_code: 'not_checked', stage: 'rules' })])
    expect(await screen.findByTestId('ready-unchecked-note')).toHaveTextContent(
      'Ready, joins with the others: 312 people without a check. They join at the pace of the checked people'
    )
    expect(screen.getByTestId('not-checked-note')).toHaveTextContent('48 people were added without a check.')
    expect(screen.getByTestId('stat-not-checked')).toHaveTextContent('312 ready, not added yet')
    expect(screen.getByTestId('stat-passed')).not.toHaveTextContent('not added yet')
    expect(await screen.findByTestId('feed-table')).toHaveTextContent('Ready, joins with the others')
    await userEvent.setup().click(screen.getByTestId('cancel-import'))
    const question = await screen.findByTestId('cancel-confirm')
    expect(question).toHaveTextContent('People without a check who were ready to join (312) are not added.')
    expect(question).not.toHaveTextContent('are added too')
  })

  it('shows each as its own number with its sentence while the import runs, and leaves passed alone', async () => {
    renderPage(poll({ counts: { ...runningJob().counts, already_in_crm: 7, suppressed: 3 } }))

    expect(await screen.findByTestId('stat-already-in-crm')).toHaveTextContent('7')
    expect(screen.getByTestId('stat-suppressed')).toHaveTextContent('3')
    expect(screen.getByTestId('already-in-crm-note')).toBeInTheDocument()
    expect(screen.getByTestId('suppressed-note')).toBeInTheDocument()
    expect(stat('passed')).toHaveTextContent('1,402')
    expect(stat('rejected')).toHaveTextContent('392')
    // The running page has no sub-lines: those are for the finished summary.
    expect(screen.getByTestId('stat-already-in-crm')).not.toHaveTextContent('Left alone')
  })

  it('shows neither while the server sends neither', async () => {
    renderPage(poll())

    await screen.findByTestId('job-page')
    for (const id of ['stat-already-in-crm', 'stat-suppressed', 'already-in-crm-note', 'suppressed-note']) {
      expect(screen.queryByTestId(id)).not.toBeInTheDocument()
    }
  })

  it('tells the three kinds of row that skip the probe apart in the feed: left alone (two reasons) and already delivered', async () => {
    renderPage(poll(), [
      feedRow({ id: 43, email: 'qa+crm1@example.test', state: 'skipped', outcome: 'already in CRM', result: undefined, reason_code: 'already_contact', reason: 'raw words of the server', stage: 'rules' }),
      feedRow({ id: 42, email: 'qa+sup1@example.test', state: 'skipped', outcome: 'suppressed', result: undefined, reason_code: 'suppressed', reason: 'other raw words', stage: 'rules' }),
      feedRow({ id: 41, email: 'qa+del1@example.test', state: 'passed', outcome: 'passed', result: 'delivered', reason_code: undefined, reason: undefined, stage: 'rules' })
    ])

    const table = await screen.findByTestId('feed-table')
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(3)
    expect(rows[0]).toHaveTextContent('Left alone')
    expect(rows[0]).toHaveTextContent('Already in the CRM, left alone')
    expect(rows[0]).not.toHaveTextContent(/Skipped|Already delivered|raw words/)
    expect(rows[1]).toHaveTextContent('Left alone')
    expect(rows[1]).toHaveTextContent('Not to be mailed (unsubscribed, complained or bounced)')
    expect(rows[1]).not.toHaveTextContent(/Skipped|Already delivered|raw words/)
    // A passed row whose result is delivered is an already delivered one.
    expect(rows[2]).toHaveTextContent('Skipped')
    expect(rows[2]).toHaveTextContent('Delivery history')
    expect(rows[2]).toHaveTextContent('Already delivered, passes without a probe')
    expect(rows[2]).not.toHaveTextContent('Left alone')
  })

  it('names the earlier check as the stage of somebody who was not asked again', async () => {
    renderPage(poll(), [feedRow({ id: 43, email: 'qa+rec1@example.test', state: 'passed', outcome: 'passed', result: 'safe', reason_code: undefined, reason: undefined, stage: 'rules', detail: 'recent_check' })])
    const table = await screen.findByTestId('feed-table')
    expect(table).toHaveTextContent('Earlier check')
    expect(table).not.toHaveTextContent('Free rules')
  })

  it('leaves them out of the Rejected filter: they are not rejected', async () => {
    const user = userEvent.setup()
    renderPage(poll(), [
      feedRow({ id: 43, email: 'qa+crm1@example.test', state: 'skipped', outcome: 'already in CRM', result: undefined, reason_code: 'already_contact', stage: 'rules' }),
      feedRow({ id: 40, email: 'qa+rej1@example.test', state: 'rejected', outcome: 'rejected', result: undefined, reason_code: 'invalid', stage: 'probe' })
    ])

    await screen.findByTestId('feed-table')
    await user.click(filterOption('Rejected'))
    const rows = within(screen.getByTestId('feed-table')).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(1)
    expect(rows[0]).toHaveTextContent('qa+rej1@example.test')
  })

  it('shows skipped (already delivered) from the skipped counter alone', async () => {
    renderPage(withJob(finishedJob({ counts: counts({ total: 100, passed_safe: 30, skipped_delivered: 10, inserted: 40, rejected: 5, already_in_crm: 41, suppressed: 14 }), rejects: { invalid: 5 } })))

    expect(await screen.findByTestId('stat-skipped')).toHaveTextContent('10')
    expect(stat('skipped')).toHaveTextContent('Passed without a probe')
    expect(stat('already-in-crm')).toHaveTextContent('41')
    expect(stat('suppressed')).toHaveTextContent('14')
    expect(stat('passed')).toHaveTextContent('30')
  })

  it('words both reasons in the live feed, whatever words the server sends with them', async () => {
    renderPage(poll(), [
      feedRow({ id: 31, email: 'qa+crm1@example.test', state: 'rejected', outcome: 'rejected', result: undefined, reason_code: 'already_contact', reason: 'raw words from the server', stage: 'rules' }),
      feedRow({ id: 30, email: 'qa+sup1@example.test', state: 'rejected', outcome: 'rejected', result: undefined, reason_code: 'suppressed', reason: 'other raw words', stage: 'rules' })
    ])

    const table = await screen.findByTestId('feed-table')
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows[0]).toHaveTextContent('Already in the CRM, left alone')
    expect(rows[0]).not.toHaveTextContent('raw words')
    expect(rows[1]).toHaveTextContent('Not to be mailed (unsubscribed, complained or bounced)')
    expect(rows[1]).toHaveTextContent('Rejected')
  })
})

describe('progress counts the people left alone', () => {
  // 2,000 staged: 780 checked, 1,000 already in the CRM, 200 suppressed, 20 still waiting.
  const NEARLY_DONE = counts({
    total: 2000,
    staged: 20,
    checked: 780,
    passed: 600,
    passed_safe: 500,
    passed_risky: 80,
    skipped_delivered: 20,
    rejected: 180,
    already_in_crm: 1000,
    suppressed: 200,
    inserted: 600
  })

  it('says the same number in the heading, the percent, the bar and the announcement', async () => {
    renderPage(poll({ counts: NEARLY_DONE }))

    expect(await screen.findByTestId('summary-heading')).toHaveTextContent('1,980 of 2,000 done')
    expect(screen.getByTestId('summary-percent')).toHaveTextContent('99%')
    expect(screen.getByTestId('progress-bar')).toHaveAttribute('aria-valuenow', '99')
    expect(screen.getByTestId('progress-announce')).toHaveTextContent('99 percent done')
    // Checked is what the rules and the probe decided; the people left alone have their own figures beside it.
    expect(stat('checked')).toHaveTextContent('780')
    expect(stat('already-in-crm')).toHaveTextContent('1,000')
    expect(stat('suppressed')).toHaveTextContent('200')
  })

  it('does not read 100% while the import still runs, even when everybody is done', async () => {
    renderPage(poll({ counts: { ...NEARLY_DONE, staged: 0, rejected: 200, checked: 800 } }))

    expect(await screen.findByTestId('summary-heading')).toHaveTextContent('2,000 of 2,000 done')
    expect(screen.getByTestId('summary-percent')).toHaveTextContent('99%')
  })
})
