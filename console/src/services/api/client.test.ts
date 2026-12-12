import { describe, it, expect, vi, afterEach } from 'vitest'

// client.ts imports the router only to redirect on a 401; none of these requests get one.
vi.mock('../../router', () => ({ router: { navigate: vi.fn() } }))

import { api, ApiUnreachableError } from './client'

describe('api client, request with no response', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('reports the base URL it tried, keeping the browser message', async () => {
    window.API_ENDPOINT = 'https://old.example.com/'
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')))

    const err = await api
      .post('/api/user.signin', { email: 'root@example.com' })
      .catch((e: unknown) => e)

    expect(err).toBeInstanceOf(ApiUnreachableError)
    expect((err as ApiUnreachableError).message).toBe('Failed to fetch')
    expect((err as ApiUnreachableError).endpoint).toBe('https://old.example.com')
  })

  it('lets an aborted request through untouched', async () => {
    window.API_ENDPOINT = 'https://old.example.com'
    const abort = new DOMException('The operation was aborted.', 'AbortError')
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(abort))

    await expect(api.get('/api/user.me')).rejects.toBe(abort)
  })
})

describe('api client, file downloads by GET', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('returns the file with the name the server gave it', async () => {
    window.API_ENDPOINT = 'https://old.example.com'
    const fetchMock = vi.fn().mockResolvedValue(
      new Response('email,outcome\n', {
        status: 200,
        headers: { 'Content-Disposition': 'attachment; filename="cold-batch-report.csv"' }
      })
    )
    vi.stubGlobal('fetch', fetchMock)

    const file = await api.downloadFile('/api/emailValidation.jobReport?workspace_id=ws1&job_id=j1')

    expect(file.filename).toBe('cold-batch-report.csv')
    expect(file.blob.size).toBe('email,outcome\n'.length)
    expect(fetchMock.mock.calls[0][0]).toBe(
      'https://old.example.com/api/emailValidation.jobReport?workspace_id=ws1&job_id=j1'
    )
  })

  it('has no name when the server gave none', async () => {
    window.API_ENDPOINT = 'https://old.example.com'
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('x', { status: 200 })))

    expect((await api.downloadFile('/api/x')).filename).toBeNull()
  })

  it('throws the server error of a refused download', async () => {
    window.API_ENDPOINT = 'https://old.example.com'
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ error: 'Job not found' }), {
          status: 404,
          headers: { 'Content-Type': 'application/json' }
        })
      )
    )

    await expect(api.downloadFile('/api/x')).rejects.toMatchObject({ message: 'Job not found', status: 404 })
  })
})
