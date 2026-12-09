import { describe, it, expect, vi, beforeEach } from 'vitest'
import { api } from './client'
import { getAutomationsSummary } from './messages_history'

// The service module imports the api client, which pulls in the router.
vi.mock('./client', () => ({
  api: { post: vi.fn(), get: vi.fn() }
}))

beforeEach(() => {
  vi.mocked(api.get).mockReset()
})

describe('getAutomationsSummary', () => {
  it('asks the summary endpoint for the whole workspace, without a range by default', async () => {
    const answer = { automations: [{ automation_id: 'auto-1', stats: { total_sent: 3 } }] }
    vi.mocked(api.get).mockResolvedValue(answer)

    const result = await getAutomationsSummary('ws 1')

    expect(vi.mocked(api.get)).toHaveBeenCalledTimes(1)
    expect(vi.mocked(api.get)).toHaveBeenCalledWith('/api/messages.automationsSummary?workspace_id=ws+1')
    expect(result).toEqual(answer)
  })

  it('passes the from and to bounds when given', async () => {
    vi.mocked(api.get).mockResolvedValue({ automations: [] })

    await getAutomationsSummary('ws-1', '2026-12-02T00:00:00.000Z', '2026-12-15T23:59:59.999Z')

    expect(vi.mocked(api.get)).toHaveBeenCalledWith(
      '/api/messages.automationsSummary?workspace_id=ws-1&from=2026-12-02T00%3A00%3A00.000Z&to=2026-12-15T23%3A59%3A59.999Z'
    )
  })

  it('lets the error of the server through', async () => {
    vi.mocked(api.get).mockRejectedValue(new Error('Insufficient permissions'))

    await expect(getAutomationsSummary('ws-1')).rejects.toThrow('Insufficient permissions')
  })
})
