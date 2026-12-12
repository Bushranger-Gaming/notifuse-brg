import { describe, it, expect, vi, beforeEach } from 'vitest'

// The router graph would come in through ./client otherwise; the call is what is under test.
vi.mock('./client', () => ({
  api: { post: vi.fn(), get: vi.fn(), downloadFile: vi.fn() }
}))

import { api } from './client'
import { testEmailValidationConnection, type TestEmailValidationResult } from './emailValidation'

describe('testEmailValidationConnection', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('posts the request as it is to the server route and returns the answer', async () => {
    const answer: TestEmailValidationResult = {
      reachable: true,
      status: 'safe',
      reacher_version: '0.11.2',
      duration_ms: 1200,
      test_address: 'qa@example.com'
    }
    vi.mocked(api.post).mockResolvedValue(answer)
    const request = {
      workspace_id: 'ws1',
      integration_id: 'int1',
      endpoint_url: 'https://probe.example.com'
    }

    await expect(testEmailValidationConnection(request)).resolves.toBe(answer)

    expect(api.post).toHaveBeenCalledTimes(1)
    expect(api.post).toHaveBeenCalledWith('/api/emailValidation.testConnection', request)
  })

  it('hands a failure of the request itself to the caller instead of turning it into a result', async () => {
    // A refused token is a 200 with reachable: false; a rejection here means the call never
    // produced an answer (no network, a session that ended, a refused route).
    const failure = new Error('Failed to fetch')
    vi.mocked(api.post).mockRejectedValue(failure)

    await expect(testEmailValidationConnection({ workspace_id: 'ws1' })).rejects.toBe(failure)
  })
})

describe('the history and the validator status', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('reads the status block of the workspace', async () => {
    const block = { configured: true, on: true, reachable: true, dnsbl: [], timezone: 'Australia/Brisbane' }
    vi.mocked(api.get).mockResolvedValue(block)
    const { getEmailValidationStatus } = await import('./emailValidation')

    await expect(getEmailValidationStatus('ws 1')).resolves.toBe(block)
    expect(api.get).toHaveBeenCalledWith('/api/emailValidation.status?workspace_id=ws+1')
  })

  it('reads the uploads of the workspace, newest first, as the server serves them', async () => {
    vi.mocked(api.get).mockResolvedValue({ jobs: [{ id: 'j1' }, { id: 'j2' }] })
    const { listEmailValidationJobs } = await import('./emailValidation')

    await expect(listEmailValidationJobs('ws1', { kind: 'upload', limit: 50 })).resolves.toEqual([{ id: 'j1' }, { id: 'j2' }])
    expect(api.get).toHaveBeenCalledWith('/api/emailValidation.jobs?workspace_id=ws1&kind=upload&limit=50')
  })

  it('has no jobs for an answer with none, never a failure', async () => {
    vi.mocked(api.get).mockResolvedValue({})
    const { listEmailValidationJobs } = await import('./emailValidation')

    await expect(listEmailValidationJobs('ws1')).resolves.toEqual([])
    expect(api.get).toHaveBeenCalledWith('/api/emailValidation.jobs?workspace_id=ws1')
  })

  it('downloads the report of a job', async () => {
    const file = { blob: new Blob(['x']), filename: 'report.csv' }
    vi.mocked(api.downloadFile).mockResolvedValue(file)
    const { downloadEmailValidationReport } = await import('./emailValidation')

    await expect(downloadEmailValidationReport('ws1', 'job-1')).resolves.toBe(file)
    expect(api.downloadFile).toHaveBeenCalledWith('/api/emailValidation.jobReport?workspace_id=ws1&job_id=job-1')
  })
})
