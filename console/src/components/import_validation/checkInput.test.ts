import { describe, it, expect, vi, afterEach } from 'vitest'
import {
  MAX_FILE_BYTES,
  type CheckInput,
  fileKind,
  fileSizeText,
  hasContent,
  isProblem,
  pastedInput,
  readCheckFile,
  stripBom
} from './checkInput'

function file(name: string, content: string, type = 'text/csv') {
  return new File([content], name, { type })
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('fileKind', () => {
  it('knows a text file, an Excel sheet and anything else', () => {
    expect(fileKind('list.csv')).toBe('csv')
    expect(fileKind('list.TXT')).toBe('csv')
    expect(fileKind('list.tsv')).toBe('csv')
    expect(fileKind('list.xlsx')).toBe('excel')
    expect(fileKind('list.ods')).toBe('excel')
    expect(fileKind('list.pdf')).toBe('other')
    expect(fileKind('export', 'text/csv')).toBe('csv')
  })
})

describe('pastedInput', () => {
  it('is nothing for a box with nothing in it', () => {
    expect(pastedInput('', 'Pasted addresses')).toBeNull()
    expect(pastedInput('  \n \t\n', 'Pasted addresses')).toBeNull()
  })

  it('carries the text as it is, and tells one input from the next', () => {
    const first = pastedInput('qa+one@example.test\nqa+two@example.test', 'Pasted addresses') as CheckInput
    const second = pastedInput('qa+one@example.test\nqa+two@example.test', 'Pasted addresses') as CheckInput
    expect(first).toMatchObject({ source: 'paste', name: 'Pasted addresses', csv: 'qa+one@example.test\nqa+two@example.test' })
    expect(first.sizeBytes).toBe(39)
    expect(first.id).not.toBe(second.id)
  })
})

describe('pastedInput: the size a paste may have', () => {
  it('takes a list right up to the limit a file has', () => {
    const result = pastedInput('a'.repeat(MAX_FILE_BYTES), 'Pasted addresses')

    expect(result).not.toBeNull()
    expect(isProblem(result as NonNullable<typeof result>)).toBe(false)
  })

  it('refuses a list over the limit with the same too_big problem a file has, before anything is sent', () => {
    const result = pastedInput('a'.repeat(MAX_FILE_BYTES + 1), 'Pasted addresses')

    expect(result).toEqual({ kind: 'too_big', name: 'Pasted addresses', paste: true })
  })

  it('counts bytes, not characters: a list of two-byte letters is over the limit at half the length', () => {
    const result = pastedInput('é'.repeat(MAX_FILE_BYTES / 2 + 1), 'Pasted addresses')

    expect(result).toEqual({ kind: 'too_big', name: 'Pasted addresses', paste: true })
  })
})

describe('readCheckFile', () => {
  it('reads a CSV as text, whatever its columns', async () => {
    const result = await readCheckFile(file('judge.csv', 'email,name\nqa+one@example.test,Ava\n'))
    expect(isProblem(result)).toBe(false)
    expect(result).toMatchObject({ source: 'upload', name: 'judge.csv', csv: 'email,name\nqa+one@example.test,Ava\n' })
  })

  it('takes off a byte order mark that would stay glued to the first address', async () => {
    const result = await readCheckFile(file('judge.csv', '﻿qa+one@example.test\n'))
    expect(result).toMatchObject({ csv: 'qa+one@example.test\n' })
    expect(stripBom('﻿x')).toBe('x')
    expect(stripBom('x')).toBe('x')
  })

  it('says why a file cannot be used', async () => {
    expect(await readCheckFile(file('sheet.xlsx', 'PK'))).toEqual({ kind: 'excel', name: 'sheet.xlsx' })
    expect(await readCheckFile(file('doc.pdf', '%PDF', 'application/pdf'))).toEqual({ kind: 'not_csv', name: 'doc.pdf' })
    expect(await readCheckFile(file('empty.csv', ''))).toEqual({ kind: 'empty', name: 'empty.csv' })
    expect(await readCheckFile(file('blank.csv', '\n \n'))).toEqual({ kind: 'empty', name: 'blank.csv' })
  })

  it('refuses a file the server could not take, before reading it', async () => {
    const big = file('big.csv', 'x')
    Object.defineProperty(big, 'size', { value: MAX_FILE_BYTES + 1 })
    expect(await readCheckFile(big)).toEqual({ kind: 'too_big', name: 'big.csv' })
  })
})

describe('readCheckFile: a file the browser cannot read', () => {
  it('keeps the browser\'s own words when it gave some', async () => {
    vi.spyOn(FileReader.prototype, 'readAsText').mockImplementation(function (this: FileReader) {
      Object.defineProperty(this, 'error', { value: new Error('The file was removed') })
      this.onerror?.(new ProgressEvent('error') as ProgressEvent<FileReader>)
    })

    expect(await readCheckFile(file('gone.csv', 'x'))).toEqual({ kind: 'unreadable', name: 'gone.csv', message: 'The file was removed' })
  })

  it('leaves the message empty when the browser said none, so the page says it itself in the person\'s language', async () => {
    vi.spyOn(FileReader.prototype, 'readAsText').mockImplementation(function (this: FileReader) {
      this.onerror?.(new ProgressEvent('error') as ProgressEvent<FileReader>)
    })

    expect(await readCheckFile(file('gone.csv', 'x'))).toEqual({ kind: 'unreadable', name: 'gone.csv', message: '' })
  })

  it('leaves the message empty when what failed is not an Error at all', async () => {
    vi.spyOn(FileReader.prototype, 'readAsText').mockImplementation(() => {
      throw 'the reader gave up'
    })

    expect(await readCheckFile(file('gone.csv', 'x'))).toEqual({ kind: 'unreadable', name: 'gone.csv', message: '' })
  })
})

describe('small helpers', () => {
  it('shows a file size the way a chooser does', () => {
    expect(fileSizeText(512)).toBe('512 B')
    expect(fileSizeText(2048)).toBe('2.0 KB')
    expect(fileSizeText(4.1 * 1024 * 1024)).toBe('4.1 MB')
  })

  it('finds content', () => {
    expect(hasContent(' \n')).toBe(false)
    expect(hasContent(' a ')).toBe(true)
  })
})
