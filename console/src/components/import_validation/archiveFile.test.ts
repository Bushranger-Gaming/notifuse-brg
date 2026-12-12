import { describe, it, expect } from 'vitest'
import { isArchiveFile } from './archiveFile'
import { ARCHIVE_HEADERS, archiveRows } from './archiveExport'

const file = (headers: string[], ...rows: string[][]) => ({ headers, rows })

describe('isArchiveFile', () => {
  it('knows a tags column with a tag that starts with archive_ or ends with _archive, in any way a tag is written', () => {
    for (const tags of ['archive_rr', 'ARCHIVE_TP', 'tp_archive', 'rr_archive', '["archive_rr"]', '["kanga","archive_tp"]', 'kanga, archive_rr', 'kanga;tp_archive', 'a|b|archive_x', ' archive_rr ', "['archive_rr']"]) {
      expect(isArchiveFile(file(['email', 'Tags'], ['qa+a@example.test', tags])), tags).toBe(true)
    }
  })

  it('looks in every row of the tags column, whatever the name is written like', () => {
    expect(isArchiveFile(file(['email', 'tags'], ['qa+a@example.test', 'kanga'], ['qa+b@example.test', 'archive_rr']))).toBe(true)
    expect(isArchiveFile(file(['email', 'TAGS'], ['qa+a@example.test', 'archive_rr']))).toBe(true)
  })

  it('does not take other tags, the word archive inside a tag, or a column that is not tags', () => {
    for (const tags of ['kanga', 'archived', 'my_archive_list', 'archive', 'rearchive_x', '', '[]']) {
      expect(isArchiveFile(file(['email', 'Tags'], ['qa+a@example.test', tags])), tags).toBe(false)
    }
    expect(isArchiveFile(file(['email', 'source'], ['qa+a@example.test', 'archive_rr']))).toBe(false)
    expect(isArchiveFile(file(['email'], ['qa+a@example.test']))).toBe(false)
  })

  it('knows the 14 columns of the template, whatever their order and spelling', () => {
    const template = ['Email', 'First Name', 'Last Name', 'Phone', 'Country', 'State', 'Postcode', 'Self-excluded', 'Marketing allowed', 'Account disabled', 'Archive brand', 'Archive deposits (A$)', 'Archive deposit count', 'Tags']
    expect(isArchiveFile(file(template, template.map(() => 'x')))).toBe(true)
    expect(isArchiveFile(file([...template].reverse().map((name) => name.toLowerCase()), template.map(() => 'x')))).toBe(true)
    expect(isArchiveFile(file(template.slice(1), template.slice(1).map(() => 'x')))).toBe(false)
    expect(isArchiveFile(file([...template.slice(0, 13), 'Notes'], template.map(() => 'x')))).toBe(false)
  })

  it('knows the archive\'s own export, whichever of its columns are hidden', () => {
    for (const column of ['AgeAtDataEnd', 'BalanceAtDataEnd ($)', 'SelfExcludedEver', 'OnBothBrands']) {
      expect(isArchiveFile(file(['EmailNormalized', column], ['qa+a@example.test', 'x'])), column).toBe(true)
    }
    expect(isArchiveFile(file(['Email', 'PrimaryBrand', 'DepositCount'], ['qa+a@example.test', 'x', '1']))).toBe(true)
    expect(isArchiveFile(file(['Email', 'Brands', 'Deposit count'], ['qa+a@example.test', 'x', '1']))).toBe(true)
    expect(isArchiveFile(file(['EmailNormalized', 'FirstName', 'Surname', 'Marketable'], ['qa+a@example.test', 'Ava', 'Reed', 'true']))).toBe(false)
    expect(isArchiveFile(file(['Email', 'Brands'], ['qa+a@example.test', 'x']))).toBe(false)
    expect(isArchiveFile(file(['Email', 'DepositCount'], ['qa+a@example.test', '1']))).toBe(false)
    expect(isArchiveFile({ headers: ARCHIVE_HEADERS, rows: archiveRows(2) })).toBe(true)
  })
})
