import { describe, it, expect } from 'vitest'
import { LEFT_OUT_REASONS, isLeaveOutColumn, isSafeguardColumn, leaveOut, type LeftOutReason } from './leaveOut'
import { ARCHIVE_HEADERS, ARCHIVE_KEEPS, archiveRows } from './archiveExport'

const TRUE_WORDS = ['true', 'TRUE', 'True', ' true ', '1', 'yes', 'YES', ' Yes ', ' t r u e ']
const FALSE_WORDS = ['false', 'FALSE', 'False', ' false ', '0', 'no', 'NO', ' No ']
// Nothing a person can leave in: not a word for true or false, and an empty cell.
const NEITHER = ['', ' ', 'maybe', 'null', '2', '-1', 'y', 'n', 'f', 't', 'truee', 'falsey']

/** A file of the leave-out columns only, one person per value, in the order given. */
function oneColumn(header: string, values: string[]) {
  const headers = ['email', header]
  const rows = values.map((value, index) => [`qa+p${index}@example.test`, value])
  return leaveOut(headers, rows)
}

/** What every flag column leaves out (anything but false) and what Marketable leaves out (anything but true). */
const FLAGS = ['AnyDisabled', 'AllDisabled', 'IsFlaggedForFraud', 'IsTestingUser', 'IsDemoAccount', 'SelfExcludedEver', 'IsSelfExcluded']

describe('leaveOut: the flag columns leave out anything but false', () => {
  it.each(FLAGS)('%s keeps false in every spelling and leaves out true, an empty cell and anything else', (header) => {
    // One real value in the column, so that it is not an empty column; the rest are the people tested.
    const kept = oneColumn(header, FALSE_WORDS)
    expect(kept.total).toBe(0)
    expect(kept.rows).toHaveLength(FALSE_WORDS.length)

    for (const word of [...TRUE_WORDS, ...NEITHER]) {
      const result = oneColumn(header, ['false', word])
      expect(result.total, `${header} = "${word}"`).toBe(1)
      expect(result.rows, `${header} = "${word}"`).toEqual([['qa+p0@example.test', 'false']])
    }
  })
})

describe('leaveOut: Marketable leaves out anything but true', () => {
  it('keeps true in every spelling', () => {
    const result = oneColumn('Marketable', TRUE_WORDS)
    expect(result.total).toBe(0)
    expect(result.rows).toHaveLength(TRUE_WORDS.length)
  })

  it('leaves out false in every spelling, an empty cell and anything else', () => {
    for (const word of [...FALSE_WORDS, ...NEITHER]) {
      const result = oneColumn('Marketable', ['true', word])
      expect(result.total, `Marketable = "${word}"`).toBe(1)
      expect(result.counts.not_marketable, `Marketable = "${word}"`).toBe(1)
      expect(result.rows).toEqual([['qa+p0@example.test', 'true']])
    }
  })
})

describe('leaveOut: the age', () => {
  it('leaves out a number under 18 and what is no number, and keeps 18 and over and an empty cell', () => {
    const result = oneColumn('AgeAtDataEnd', ['17', '18', '34', '0', '-4', '17.9', '18.0', '', ' 21 ', 'abc', '17 years', 'NaN', '1e3', '1,8', '12/05/1990'])
    const left = result.rows.map((row) => row[1])
    expect(left).toEqual(['18', '34', '18.0', '', ' 21 '])
    expect(result.counts.under_18).toBe(10)
    expect(result.total).toBe(10)
  })
})

describe('leaveOut: the names of the columns', () => {
  it('knows each column however its name is written, with a unit in brackets or not', () => {
    for (const header of ['Marketable', 'marketable', 'MARKETABLE', 'Marketable ($)', ' Marketable ', 'Marketable (2)']) {
      expect(isLeaveOutColumn(header), header).toBe(true)
    }
    for (const header of ['Is Self Excluded', 'is_self_excluded', 'is-self-excluded', 'IsSelfExcluded', 'is.self.excluded', 'Self Excluded Ever', 'AGE AT DATA END (years)', 'Any_Disabled', 'All Disabled', 'Is Flagged For Fraud', 'Is Testing User', 'Is Demo Account']) {
      expect(isLeaveOutColumn(header), header).toBe(true)
    }
    for (const header of ['SelfExclusionEndDate', 'BonusIneligible', 'EmailConfirmed', 'Self-excluded', 'Marketing allowed', 'Account disabled', 'Age', 'DateOfBirth', 'Email']) {
      expect(isLeaveOutColumn(header), header).toBe(false)
    }
  })

  it('keeps the end date of a self-exclusion out of the matching too, though it leaves nobody out by itself', () => {
    expect(isSafeguardColumn('SelfExclusionEndDate')).toBe(true)
    expect(isSafeguardColumn('Self Exclusion End Date')).toBe(true)
    expect(isLeaveOutColumn('SelfExclusionEndDate')).toBe(false)
    expect(isSafeguardColumn('Marketable')).toBe(true)
    expect(isSafeguardColumn('Email')).toBe(false)
    const result = leaveOut(['email', 'SelfExclusionEndDate'], [['qa+a@example.test', '2027-01-01'], ['qa+b@example.test', '']])
    expect(result.total).toBe(0)
  })

  it('leaves people out by the name of a column in any spelling', () => {
    const result = leaveOut(['email', 'IS_SELF_EXCLUDED'], [['qa+a@example.test', 'true'], ['qa+b@example.test', 'false']])
    expect(result.rows).toEqual([['qa+b@example.test', 'false']])
    expect(result.counts.self_excluded).toBe(1)
  })

  it('reads every column of the file that has such a name, each on its own', () => {
    const result = leaveOut(['email', 'IsSelfExcluded', 'isselfexcluded (2)'], [
      ['qa+a@example.test', 'false', 'false'],
      ['qa+b@example.test', 'false', 'true'],
      ['qa+c@example.test', 'true', 'false']
    ])
    expect(result.rows).toEqual([['qa+a@example.test', 'false', 'false']])
    expect(result.counts.self_excluded).toBe(2)
  })
})

describe('leaveOut: a column that is empty in every row', () => {
  it('is ignored: nobody is left out for a column the file does not fill', () => {
    for (const header of [...FLAGS, 'Marketable', 'AgeAtDataEnd']) {
      const result = leaveOut(['email', header], [['qa+a@example.test', ''], ['qa+b@example.test', '  '], ['qa+c@example.test', '']])
      expect(result.total, header).toBe(0)
      expect(result.rows, header).toHaveLength(3)
    }
  })

  it('is ignored when the rows are shorter than the header, and a file with no rows leaves nobody out', () => {
    expect(leaveOut(['email', 'Marketable'], [['qa+a@example.test'], ['qa+b@example.test']]).total).toBe(0)
    expect(leaveOut(['email', 'Marketable'], []).total).toBe(0)
  })

  it('leaves out an empty cell once any other row has a value: a mixed column does not give a pass', () => {
    const result = leaveOut(['email', 'Marketable'], [['qa+a@example.test', 'true'], ['qa+b@example.test', ''], ['qa+c@example.test']])
    expect(result.rows).toEqual([['qa+a@example.test', 'true']])
    expect(result.counts.not_marketable).toBe(2)
  })

  it('does not let one empty column hide another that is filled', () => {
    const result = leaveOut(['email', 'AnyDisabled', 'Marketable'], [['qa+a@example.test', '', 'false'], ['qa+b@example.test', '', 'true']])
    expect(result.rows).toEqual([['qa+b@example.test', '', 'true']])
    expect(result.counts.not_marketable).toBe(1)
  })
})

describe('leaveOut: nobody is counted twice, and the first reason in the order is the one counted', () => {
  it('has the reasons in the order: excluded themselves, under 18, disabled, fraud, test or demo, not marketable', () => {
    expect([...LEFT_OUT_REASONS]).toEqual(['self_excluded', 'under_18', 'disabled', 'fraud', 'test_or_demo', 'not_marketable'])
  })

  // The columns in the file are in a different order from the reasons, on purpose.
  const HEADERS = ['email', 'Marketable', 'IsDemoAccount', 'IsTestingUser', 'IsFlaggedForFraud', 'AllDisabled', 'AnyDisabled', 'AgeAtDataEnd', 'IsSelfExcluded', 'SelfExcludedEver']
  const CLEAN = ['true', 'false', 'false', 'false', 'false', 'false', '30', 'false', 'false']
  const row = (email: string, set: Record<number, string>) => [email, ...CLEAN.map((value, index) => set[index] ?? value)]

  it('counts a person with every reason once, at the first', () => {
    const everything = row('qa+all@example.test', { 0: 'false', 1: 'true', 2: 'true', 3: 'true', 4: 'true', 5: 'true', 6: '5', 7: 'true', 8: 'true' })
    const result = leaveOut(HEADERS, [everything])
    expect(result.counts).toEqual({ self_excluded: 1, under_18: 0, disabled: 0, fraud: 0, test_or_demo: 0, not_marketable: 0 })
    expect(result.total).toBe(1)
    expect(result.rows).toEqual([])
  })

  it('goes down the order: each person is counted at the first reason that applies to them', () => {
    const people = [
      row('qa+1@example.test', { 7: 'true', 6: '5', 0: 'false' }), // self-excluded + under 18 + not marketable -> self-excluded
      row('qa+2@example.test', { 8: 'true' }), // the other self-exclusion column
      row('qa+3@example.test', { 6: '5', 4: 'true', 1: 'true' }), // under 18 + fraud + demo -> under 18
      row('qa+4@example.test', { 5: 'true', 3: 'true', 0: 'false' }), // disabled + test + not marketable -> disabled
      row('qa+5@example.test', { 4: 'true' }), // all disabled only -> disabled
      row('qa+6@example.test', { 3: 'true', 2: 'true', 0: 'false' }), // fraud + test + not marketable -> fraud
      row('qa+7@example.test', { 1: 'true', 0: 'false' }), // demo + not marketable -> test or demo
      row('qa+8@example.test', { 2: 'true' }), // testing user -> test or demo
      row('qa+9@example.test', { 0: 'false' }), // not marketable only
      row('qa+10@example.test', {}), // clean
      row('qa+11@example.test', { 0: '' }) // empty Marketable cell in a mixed column -> not marketable
    ]
    const result = leaveOut(HEADERS, people)
    expect(result.counts).toEqual({ self_excluded: 2, under_18: 1, disabled: 2, fraud: 1, test_or_demo: 2, not_marketable: 2 })
    expect(result.total).toBe(10)
    expect(result.rows.map((kept) => kept[0])).toEqual(['qa+10@example.test'])
    expect(Object.values(result.counts).reduce((sum, n) => sum + n, 0)).toBe(result.total)
  })
})

describe('leaveOut: the archive export, with its real column names', () => {
  it('leaves the file as it is when nobody is to be left out, and gives back the same rows', () => {
    const rows = archiveRows(5)
    const result = leaveOut(ARCHIVE_HEADERS, rows)
    expect(result.total).toBe(0)
    expect(result.rows).toBe(rows)
  })

  it('leaves out the people each of the nine columns names, and nobody else', () => {
    const wrong: Record<string, string> = {
      Marketable: 'false',
      AgeAtDataEnd: '16',
      AnyDisabled: 'TRUE',
      AllDisabled: '1',
      IsFlaggedForFraud: 'yes',
      IsTestingUser: 'true',
      IsDemoAccount: 'true',
      SelfExcludedEver: 'true',
      IsSelfExcluded: 'true'
    }
    const columns = Object.keys(ARCHIVE_KEEPS)
    // Person 0 is clean; person i (1..9) is wrong in one column only.
    const rows = archiveRows(columns.length + 1, (index) => (index === 0 ? {} : { [columns[index - 1]]: wrong[columns[index - 1]] }))
    const result = leaveOut(ARCHIVE_HEADERS, rows)
    expect(result.total).toBe(columns.length)
    expect(result.rows).toHaveLength(1)
    expect(result.rows[0][ARCHIVE_HEADERS.indexOf('EmailNormalized')]).toBe('qa+arc0001@example.test')
    expect(result.counts).toEqual({ self_excluded: 2, under_18: 1, disabled: 2, fraud: 1, test_or_demo: 2, not_marketable: 1 })
  })

  it('counts 172 of 463 when 172 are not marketable, and returns only the others', () => {
    const rows = archiveRows(463, (index) => (index % 463 < 172 ? { Marketable: 'false' } : {}))
    const result = leaveOut(ARCHIVE_HEADERS, rows)
    expect(result.total).toBe(172)
    expect(result.counts.not_marketable).toBe(172)
    expect(result.rows).toHaveLength(291)
    expect(result.rows.every((row) => row[ARCHIVE_HEADERS.indexOf('Marketable')] === 'true')).toBe(true)
  })

  it('reads a file of 24,500 people at once', () => {
    const rows = archiveRows(24500, (index) => (index % 7 === 0 ? { IsTestingUser: 'true' } : {}))
    const started = performance.now()
    const result = leaveOut(ARCHIVE_HEADERS, rows)
    expect(performance.now() - started).toBeLessThan(500)
    expect(result.total).toBe(3500)
    expect(result.rows).toHaveLength(21000)
  })

  it('does not change the rows it was given and gives back the same people, not copies of their cells', () => {
    const rows = archiveRows(4, (index) => (index === 1 ? { Marketable: 'false' } : {}))
    const before = JSON.stringify(rows)
    const result = leaveOut(ARCHIVE_HEADERS, rows)
    expect(JSON.stringify(rows)).toBe(before)
    expect(result.rows[0]).toBe(rows[0])
  })

  it('names no one: the answer is numbers and the people that are left, nothing about who was left out', () => {
    const rows = archiveRows(3, (index) => (index === 0 ? { Marketable: 'false' } : {}))
    const result = leaveOut(ARCHIVE_HEADERS, rows)
    expect(Object.keys(result).sort()).toEqual(['counts', 'everybody', 'rows', 'total'])
    const reasons: LeftOutReason[] = Object.keys(result.counts) as LeftOutReason[]
    expect(reasons.every((reason) => typeof result.counts[reason] === 'number')).toBe(true)
  })
})

describe('leaveOut: a person is one person, however many rows they are in', () => {
  const HEADERS = ['Email', 'Brand', 'IsSelfExcluded', 'Marketable', 'IsTestingUser']
  const row = (email: string, brand: string, excluded: string, marketable = 'true', testing = 'false') => [email, brand, excluded, marketable, testing]
  const royal = row('qa+a@example.test', 'Royal Reels', 'true')
  const pokies = row('qa+a@example.test', 'Pokies', 'false')
  const other = row('qa+b@example.test', 'Pokies', 'false')

  it('leaves out the other row of a person who is left out on one of their rows, in both orders', () => {
    for (const rows of [[royal, pokies, other], [pokies, royal, other], [other, pokies, royal], [other, royal, pokies]]) {
      const result = leaveOut(HEADERS, rows)
      expect(result.rows, rows.map((r) => r[1] + r[2]).join()).toEqual([other])
      expect(result.counts.self_excluded).toBe(1)
      expect(result.total).toBe(1)
      expect(result.everybody).toBe(2)
    }
  })

  it('counts X and Y as people: a person in two rows is one in both numbers', () => {
    const result = leaveOut(HEADERS, [royal, pokies, other, row('qa+c@example.test', 'Pokies', 'false')])
    expect(result.total).toBe(1)
    expect(result.everybody).toBe(3)
    expect(Object.values(result.counts).reduce((sum, n) => sum + n, 0)).toBe(result.total)
  })

  it('compares the address trimmed and in lower case, and does not mix up two addresses', () => {
    const result = leaveOut(HEADERS, [royal, row('  QA+A@Example.TEST ', 'Pokies', 'false'), row('qa+ab@example.test', 'Pokies', 'false')])
    expect(result.rows).toEqual([row('qa+ab@example.test', 'Pokies', 'false')])
    expect(result.everybody).toBe(2)
    expect(leaveOut(HEADERS, [pokies, row('Qa+A@example.test', 'Royal Reels', 'true')]).rows).toEqual([])
  })

  it('counts a person once, at the first reason in the order among their rows, whichever row comes first', () => {
    const notMarketable = row('qa+a@example.test', 'Royal Reels', 'false', 'false')
    const testing = row('qa+a@example.test', 'Pokies', 'false', 'true', 'true')
    for (const rows of [[notMarketable, testing], [testing, notMarketable]]) {
      const result = leaveOut(HEADERS, rows)
      expect(result.rows).toEqual([])
      expect(result.counts).toEqual({ self_excluded: 0, under_18: 0, disabled: 0, fraud: 0, test_or_demo: 1, not_marketable: 0 })
      expect(result.total).toBe(1)
      expect(result.everybody).toBe(1)
    }
    // Self-excluded on one row, not marketable on the other: self-excluded comes first.
    expect(leaveOut(HEADERS, [notMarketable, royal]).counts.self_excluded).toBe(1)
    expect(leaveOut(HEADERS, [notMarketable, royal]).counts.not_marketable).toBe(0)
  })

  it('goes by the column the person matched to Email, changed by hand to any column', () => {
    const headers = ['Contact', 'Alt', 'IsSelfExcluded']
    const rows = [
      ['qa+one@example.test', 'qa+shared@example.test', 'true'],
      ['qa+two@example.test', 'QA+Shared@example.test', 'false'],
      ['qa+three@example.test', 'qa+three-alt@example.test', 'false']
    ]
    // Matched to Contact: the two rows are two people.
    expect(leaveOut(headers, rows, ['Contact']).rows).toEqual(rows.slice(1))
    // Changed by hand to Alt: they are one person, and both are left out.
    const byHand = leaveOut(headers, rows, ['Alt'])
    expect(byHand.rows).toEqual([rows[2]])
    expect(byHand.total).toBe(1)
    expect(byHand.everybody).toBe(2)
  })

  it('goes by the columns named EmailNormalized and Email too, whichever column is matched, and through a chain of rows', () => {
    const headers = ['EmailNormalized', 'Email', 'Contact', 'IsSelfExcluded']
    const rows = [
      ['a1@example.test', 'E1@example.test', 'c1@example.test', 'true'],
      ['a2@example.test', 'e1@example.test', 'c2@example.test', 'false'], // the Email of the first
      ['A2@example.test', 'e3@example.test', 'c3@example.test', 'false'], // the EmailNormalized of the second
      ['a4@example.test', 'e4@example.test', 'c4@example.test', 'false']
    ]
    for (const matched of [[], ['Contact'], ['Email'], ['EmailNormalized']]) {
      const result = leaveOut(headers, rows, matched)
      expect(result.rows, matched.join()).toEqual([rows[3]])
      expect(result.total).toBe(1)
      expect(result.everybody).toBe(2)
    }
  })

  it('goes by its own row for a row without an address', () => {
    const rows = [row('', 'Royal Reels', 'true'), row('  ', 'Pokies', 'false'), row('', 'Pokies', 'false')]
    const result = leaveOut(HEADERS, rows)
    expect(result.rows).toEqual([rows[1], rows[2]])
    expect(result.total).toBe(1)
    expect(result.everybody).toBe(3)
  })

  it('has everybody as the rows when no column can leave anybody out', () => {
    const rows = [['qa+a@example.test'], ['qa+a@example.test'], ['qa+b@example.test']]
    const result = leaveOut(['Email'], rows)
    expect(result.total).toBe(0)
    expect(result.rows).toBe(rows)
  })

  it('reads a file of 24,500 rows, every person twice, in about a second', () => {
    const rows = archiveRows(24500, (index) => {
      const person = Math.floor(index / 2)
      const address = `qa+arc${String(person).padStart(5, '0')}@example.test`
      // Every seventh person is self-excluded on one of their two rows only.
      return { EmailNormalized: address, Email: address, ...(person % 7 === 0 && index % 2 === 0 ? { IsSelfExcluded: 'true' } : {}) }
    })
    const started = performance.now()
    const result = leaveOut(ARCHIVE_HEADERS, rows, ['EmailNormalized'])
    expect(performance.now() - started).toBeLessThan(1000)
    expect(result.everybody).toBe(12250)
    expect(result.total).toBe(1750)
    expect(result.rows).toHaveLength(24500 - 3500)
  })
})
