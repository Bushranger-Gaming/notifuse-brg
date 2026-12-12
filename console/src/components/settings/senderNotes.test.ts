import { describe, it, expect } from 'vitest'
import { senderNotesToSave } from './senderNotes'

describe('senderNotesToSave', () => {
  it('trims both texts', () => {
    expect(senderNotesToSave({ route: '  Postal ', purpose: '\nArchive  ' })).toEqual({
      route: 'Postal',
      purpose: 'Archive'
    })
  })

  it('leaves a key out when its text is empty, blank, null or missing', () => {
    expect(senderNotesToSave({ route: '', purpose: '   ' })).toEqual({})
    expect(senderNotesToSave({ route: null, purpose: undefined })).toEqual({})
    expect(senderNotesToSave({})).toEqual({})
    expect(Object.keys(senderNotesToSave({ route: 'Postal', purpose: '' }))).toEqual(['route'])
  })
})
