import { describe, expect, it, vi } from 'vitest'
import { ApiError } from '../services/api/errors'
import { createUnderFreeId, newListId } from './generatedIds'

describe('newListId', () => {
  // The server's rule (internal/domain/list.go): letters and digits, 32 at most
  it.each(['VIP members', 'Depósitos à partir de 10k', 'ลูกค้า', '!!!', 'A'.repeat(200)])(
    'gives an id the server accepts for %s',
    (name) => expect(newListId(name)).toMatch(/^[a-z0-9]{1,32}$/)
  )

  it('starts with the name and differs for the same name', () => {
    const ids = new Set(Array.from({ length: 20 }, () => newListId('VIP members')))
    expect([...ids].every((id) => id.startsWith('vipmembers'))).toBe(true)
    expect(ids.size).toBe(20)
  })
})

describe('createUnderFreeId', () => {
  const taken = new ApiError('Template id already exists', 400, {})
  const deleted = new ApiError('Template id belongs to a deleted template and cannot be reused: …', 400, {})

  it('keeps the id from the name when it is free', async () => {
    const create = vi.fn().mockResolvedValue('ok')
    await expect(createUnderFreeId('welcome', 32, create)).resolves.toBe('ok')
    expect(create.mock.calls).toEqual([['welcome']])
  })

  it('counts on past ids that are taken, also by a deleted template, within the length allowed', async () => {
    const create = vi.fn().mockRejectedValueOnce(taken).mockRejectedValueOnce(deleted).mockResolvedValue('ok')
    await createUnderFreeId('a'.repeat(32), 32, create)
    expect(create.mock.calls.map(([id]) => id)).toEqual(['a'.repeat(32), `${'a'.repeat(30)}-2`, `${'a'.repeat(30)}-3`])
  })

  it('passes any other error on at once', async () => {
    const create = vi.fn().mockRejectedValue(new ApiError('Failed to create template', 500, {}))
    await expect(createUnderFreeId('welcome', 32, create)).rejects.toThrow('Failed to create template')
    expect(create).toHaveBeenCalledTimes(1)
  })
})
