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
      'These people were already contacts. They were left alone: not checked, not changed and not added.'
    )
    expect(screen.getByTestId('suppressed-note')).toHaveTextContent(
      'These people must not be mailed again: they unsubscribed, complained or bounced. They were refused before any check.'
    )
    // Not passed, not added: those two numbers are what the probe passed and what went into the list.
    expect(stat('passed')).toHaveTextContent('40')
    expect(screen.getByTestId('summary-percent')).toHaveTextContent('40%')
    // The sums add up: staged = added + rejected + already in the CRM + suppressed.
    const parts = (await Promise.all(['passed', 'rejected', 'already-in-crm', 'suppressed'].map(number))).reduce((a, b) => a + b, 0)
    expect(await number('staged')).toBe(parts)
    expect(screen.queryByTestId('stat-not-checked')).not.toBeInTheDocument()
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

describe('the same on a running import', () => {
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

  it('tells the three kinds of skipped row apart in the feed: left alone (two reasons) and already delivered', async () => {
    renderPage(poll(), [
      feedRow({ id: 43, email: 'qa+crm1@example.test', state: 'skipped', outcome: 'skipped', result: undefined, reason_code: 'already_contact', reason: 'raw words of the server', stage: 'rules' }),
      feedRow({ id: 42, email: 'qa+sup1@example.test', state: 'skipped', outcome: 'skipped', result: undefined, reason_code: 'suppressed', reason: 'other raw words', stage: 'rules' }),
      feedRow({ id: 41, email: 'qa+del1@example.test', state: 'skipped', outcome: 'skipped', result: undefined, reason_code: undefined, reason: undefined, stage: 'rules' })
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
    // A skipped row with neither reason is an already delivered one.
    expect(rows[2]).toHaveTextContent('Skipped')
    expect(rows[2]).toHaveTextContent('Delivery history')
    expect(rows[2]).toHaveTextContent('Already delivered, passes without a probe')
    expect(rows[2]).not.toHaveTextContent('Left alone')
  })

  it('leaves them out of the Rejected filter: they are not rejected', async () => {
    const user = userEvent.setup()
    renderPage(poll(), [
      feedRow({ id: 43, email: 'qa+crm1@example.test', state: 'skipped', outcome: 'skipped', result: undefined, reason_code: 'already_contact', stage: 'rules' }),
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
