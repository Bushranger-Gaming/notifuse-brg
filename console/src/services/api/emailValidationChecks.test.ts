import { describe, it, expect, vi, beforeEach } from 'vitest'

// The router graph would come in through ./client otherwise; the call is what is under test.
vi.mock('./client', () => ({
  api: { post: vi.fn(), get: vi.fn(), downloadFile: vi.fn() }
}))

import { api } from './client'
import { listEmailValidationJobs } from './emailValidation'
import { restartEmailValidationMicrosoftLane } from './emailValidationJob'
import { checkEmailList, getEmailValidationTotals, listEmailValidationJobRows } from './emailValidationChecks'

describe('the calls of Check a list and Validation status', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('posts a pasted list or a CSV to the check route, dry run included', async () => {
    const answer = { dry_run: true, new_rows: 3 }
    vi.mocked(api.post).mockResolvedValue(answer)

    await expect(checkEmailList({ workspace_id: 'ws1', csv: 'a@example.test\nb@example.test', dry_run: true })).resolves.toBe(answer)
    expect(api.post).toHaveBeenCalledWith('/api/emailValidation.check', {
      workspace_id: 'ws1',
      csv: 'a@example.test\nb@example.test',
      dry_run: true
    })
  })

  it('names the one way of the Microsoft checks it starts again', async () => {
    vi.mocked(api.post).mockResolvedValue({ success: true })

    await restartEmailValidationMicrosoftLane('ws1', 'web', 'Microsoft answers again')
    expect(api.post).toHaveBeenCalledWith('/api/emailValidation.restartMicrosoftLane', {
      workspace_id: 'ws1',
      lane: 'web',
      reason: 'Microsoft answers again'
    })
  })

  it('pages the rows with the cursor, the size and the states it was asked for', async () => {
    vi.mocked(api.get).mockResolvedValue({ rows: [{ id: 5 }], next_after_id: 5 })

    await expect(
      listEmailValidationJobRows('ws1', 'j1', { afterId: 200, limit: 100, states: ['passed', 'approved'] })
    ).resolves.toEqual({ rows: [{ id: 5 }], next_after_id: 5 })
    expect(api.get).toHaveBeenCalledWith(
      '/api/emailValidation.jobRows?workspace_id=ws1&job_id=j1&after_id=200&limit=100&state=passed%2Capproved'
    )
  })

  it('narrows the rows to results as well, for the groups the states cannot tell apart', async () => {
    vi.mocked(api.get).mockResolvedValue({ rows: [], next_after_id: 0 })

    await listEmailValidationJobRows('ws1', 'j1', { states: ['passed'], results: ['safe', 'risky', 'delivered'] })
    expect(api.get).toHaveBeenLastCalledWith(
      '/api/emailValidation.jobRows?workspace_id=ws1&job_id=j1&state=passed&result=safe%2Crisky%2Cdelivered'
    )
    await listEmailValidationJobRows('ws1', 'j1', { results: ['not_checked'] })
    expect(api.get).toHaveBeenLastCalledWith('/api/emailValidation.jobRows?workspace_id=ws1&job_id=j1&result=not_checked')
  })

  it('asks for the first page without a cursor or a filter, and takes a missing answer as no rows', async () => {
    vi.mocked(api.get).mockResolvedValue({})

    await expect(listEmailValidationJobRows('ws1', 'j1')).resolves.toEqual({ rows: [], next_after_id: 0 })
    expect(api.get).toHaveBeenCalledWith('/api/emailValidation.jobRows?workspace_id=ws1&job_id=j1')
  })

  it('reads the earlier checks as a history of kind check', async () => {
    vi.mocked(api.get).mockResolvedValue({ jobs: [{ id: 'c1' }] })

    await expect(listEmailValidationJobs('ws1', { kind: 'check', limit: 50 })).resolves.toEqual([{ id: 'c1' }])
    expect(api.get).toHaveBeenCalledWith('/api/emailValidation.jobs?workspace_id=ws1&kind=check&limit=50')
  })

  it('reads the totals of the days it was asked for, or the server default', async () => {
    const totals = { days: 30, passed: 1 }
    vi.mocked(api.get).mockResolvedValue(totals)

    await expect(getEmailValidationTotals('ws1', 30)).resolves.toBe(totals)
    expect(api.get).toHaveBeenCalledWith('/api/emailValidation.totals?workspace_id=ws1&days=30')
    await getEmailValidationTotals('ws1')
    expect(api.get).toHaveBeenLastCalledWith('/api/emailValidation.totals?workspace_id=ws1')
  })
})
