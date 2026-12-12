import { describe, it, expect, vi, beforeEach } from 'vitest'

// The router graph would come in through ./client otherwise; the call is what is under test.
vi.mock('./client', () => ({
  api: { post: vi.fn() }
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
