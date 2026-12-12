import { describe, it, expect, vi, beforeEach } from 'vitest'

// The router graph would come in through ./client otherwise; the request is what is under test.
vi.mock('./client', () => ({ api: { post: vi.fn() } }))

import { api } from './client'
import { contactsApi } from './contacts'

const stageResult = {
  dry_run: true,
  content_hash: 'abc',
  total_rows: 2,
  new_rows: 2,
  already_in_job: 0,
  duplicates_in_file: 0,
  unusable: 0
}

describe('contactsApi.stageVerifiedImport', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('asks contacts.import for the verified mode, and a dry run stages nothing', async () => {
    vi.mocked(api.post).mockResolvedValue({ operations: [], rejected: [], verified: stageResult })

    const result = await contactsApi.stageVerifiedImport({
      workspace_id: 'ws1',
      contacts: [{ email: 'qa+a@example.test' }],
      dry_run: true
    })

    expect(result).toBe(stageResult)
    expect(api.post).toHaveBeenCalledWith('/api/contacts.import', {
      workspace_id: 'ws1',
      contacts: [{ email: 'qa+a@example.test' }],
      subscribe_to_lists: undefined,
      email_check: 'verified',
      verified_name: undefined,
      dry_run: true,
      import_all_anyway: undefined,
      existing_contacts: undefined
    })
  })

  it('names the job, subscribes the passes to the lists and says when everything is wanted anyway', async () => {
    vi.mocked(api.post).mockResolvedValue({ operations: [], rejected: [], verified: { ...stageResult, dry_run: false, job_id: 'j1' } })

    await contactsApi.stageVerifiedImport({
      workspace_id: 'ws1',
      contacts: [{ email: 'qa+a@example.test', first_name: 'Ava' }],
      subscribe_to_lists: ['list-1'],
      name: 'cold-batch-dec.csv',
      import_all_anyway: true
    })

    expect(vi.mocked(api.post).mock.calls[0][1]).toMatchObject({
      subscribe_to_lists: ['list-1'],
      verified_name: 'cold-batch-dec.csv',
      import_all_anyway: true,
      dry_run: undefined
    })
  })

  it('sends what to do with people already in the CRM, so a server that knows the field acts on it', async () => {
    vi.mocked(api.post).mockResolvedValue({ operations: [], rejected: [], verified: stageResult })

    await contactsApi.stageVerifiedImport({ workspace_id: 'ws1', contacts: [{ email: 'qa+a@example.test' }], existing_contacts: 'update' })

    expect(vi.mocked(api.post).mock.calls[0][1]).toMatchObject({ existing_contacts: 'update' })
  })

  it('fails loudly when the server answers without the job, as a server that predates the mode would', async () => {
    vi.mocked(api.post).mockResolvedValue({ operations: [], rejected: [] })

    await expect(
      contactsApi.stageVerifiedImport({ workspace_id: 'ws1', contacts: [{ email: 'qa+a@example.test' }] })
    ).rejects.toThrow('The server did not answer with a verified import')
  })

  it('hands a refusal to the caller as it came', async () => {
    const refusal = new Error('a request carries at most 250000 addresses')
    vi.mocked(api.post).mockRejectedValue(refusal)

    await expect(
      contactsApi.stageVerifiedImport({ workspace_id: 'ws1', contacts: [] })
    ).rejects.toBe(refusal)
  })
})
