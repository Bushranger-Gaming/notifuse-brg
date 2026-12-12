import { describe, it, expect } from 'vitest'
import {
  addressesOf,
  autoMapColumns,
  buildImportFile,
  fileKind,
  findEmailColumn,
  firstValues,
  formatFileSize,
  hasHeaderRow,
  isEmailColumnWord,
  parseCsvFile,
  parsePastedAddresses
} from './importFile'
import { ARCHIVE_HEADERS, archiveRows } from './archiveExport'

const FIELDS = [
  { key: 'email', label: 'Email', required: true },
  { key: 'first_name', label: 'First Name' },
  { key: 'last_name', label: 'Last Name' },
  { key: 'country', label: 'Country' }
]

const info = { name: 'list.csv', source: 'upload' as const, sizeBytes: 100 }

describe('fileKind', () => {
  it('tells a CSV from a spreadsheet and from something else', () => {
    expect(fileKind('cold-batch.csv')).toBe('csv')
    expect(fileKind('COLD.CSV')).toBe('csv')
    expect(fileKind('list.txt')).toBe('csv')
    expect(fileKind('cold-batch.xlsx')).toBe('excel')
    expect(fileKind('cold-batch.xls')).toBe('excel')
    expect(fileKind('photo.png')).toBe('other')
    expect(fileKind('export', 'text/csv')).toBe('csv')
  })
})

describe('hasHeaderRow', () => {
  it('is a header unless a cell of the first row is an address', () => {
    expect(hasHeaderRow(['email', 'first_name'])).toBe(true)
    expect(hasHeaderRow(['qa+one@example.test', 'Ava'])).toBe(false)
  })
})

describe('buildImportFile', () => {
  it('takes the first row as the header and the rest as rows', () => {
    const file = buildImportFile([['email', 'first_name'], ['a@example.test', 'Ava'], ['b@example.test', 'Noah']], info)
    expect(file?.headers).toEqual(['email', 'first_name'])
    expect(file?.rows).toHaveLength(2)
    expect(file?.headerRowFound).toBe(true)
  })

  it('names the columns of a file with no header row, and keeps its first row as data', () => {
    const file = buildImportFile([['a@example.test', 'Ava'], ['b@example.test', 'Noah']], info)
    expect(file?.headers).toEqual(['Column 1', 'Column 2'])
    expect(file?.rows).toHaveLength(2)
    expect(file?.headerRowFound).toBe(false)
  })

  it('numbers a header that appears twice, so two columns are never one match', () => {
    const file = buildImportFile([['email', 'name', 'name'], ['a@example.test', 'x', 'y']], info)
    expect(file?.headers).toEqual(['email', 'name', 'name (2)'])
  })

  it('drops blank rows and has nothing for a file with none left', () => {
    expect(buildImportFile([['', ''], [' ']], info)).toBeNull()
    expect(buildImportFile([['email'], ['a@example.test'], ['']], info)?.rows).toHaveLength(1)
  })

  it('gives each read its own id', () => {
    const a = buildImportFile([['email'], ['a@example.test']], info)
    const b = buildImportFile([['email'], ['a@example.test']], info)
    expect(a?.id).not.toBe(b?.id)
  })
})

describe('parsePastedAddresses', () => {
  it('reads one address per line, whatever the line ends in', () => {
    const file = parsePastedAddresses('a@example.test\r\nb@example.test\n\n c@example.test ', 'Pasted')
    expect(file?.headers).toEqual(['email'])
    expect(file?.rows).toEqual([['a@example.test'], ['b@example.test'], ['c@example.test']])
    expect(file?.source).toBe('paste')
  })

  it('takes the first cell of a pasted spreadsheet row', () => {
    const file = parsePastedAddresses('a@example.test,Ava\nb@example.test\tNoah', 'Pasted')
    expect(file?.rows).toEqual([['a@example.test'], ['b@example.test']])
  })

  it('takes a first line that names an email column as the header, whichever way it is written', () => {
    for (const header of ['email', 'Email', 'E-mail', 'e-mail address', 'Email Address', 'email_address', ' EMAIL ']) {
      const file = parsePastedAddresses(`${header}\na@example.test\nb@example.test`, 'Pasted')
      expect(file?.rows, header).toEqual([['a@example.test'], ['b@example.test']])
      expect(file?.headers).toEqual(['email'])
    }
  })

  it('keeps a first line that is not such a word as an address, a mistyped one included, for the server to reject with a reason', () => {
    const file = parsePastedAddresses('qa.typo.example.test\nb@example.test', 'Pasted')
    expect(file?.rows).toEqual([['qa.typo.example.test'], ['b@example.test']])
    expect(file?.headers).toEqual(['email'])
    // One word that is no email column word is a row too, not a header.
    expect(parsePastedAddresses('contacts\na@example.test', 'Pasted')?.rows).toEqual([['contacts'], ['a@example.test']])
  })

  it('has nothing for a header with no addresses under it', () => {
    expect(parsePastedAddresses('email', 'Pasted')).toBeNull()
  })

  it('has nothing for empty text', () => {
    expect(parsePastedAddresses('  \n ', 'Pasted')).toBeNull()
  })
})

describe('isEmailColumnWord', () => {
  it('knows the words for an email column and nothing that looks like an address', () => {
    expect(isEmailColumnWord('Email')).toBe(true)
    expect(isEmailColumnWord('e-mail')).toBe(true)
    expect(isEmailColumnWord('qa.typo.example.test')).toBe(false)
    expect(isEmailColumnWord('first_name')).toBe(false)
  })
})

describe('autoMapColumns', () => {
  it('matches a column named like a field or like its label', () => {
    const file = buildImportFile(
      [['email', 'First Name', 'last_name', 'country', 'notes'], ['a@example.test', 'Ava', 'Reed', 'AU', 'x']],
      info
    )!
    expect(autoMapColumns(file, FIELDS)).toEqual({
      email: 'email',
      first_name: 'First Name',
      last_name: 'last_name',
      country: 'country'
    })
  })

  it('finds the email column by what it holds when no header says so', () => {
    const file = buildImportFile(
      [['id', 'contact', 'first_name'], ['1', 'a@example.test', 'Ava'], ['2', 'b@example.test', 'Noah']],
      info
    )!
    expect(autoMapColumns(file, FIELDS)).toEqual({ email: 'contact', first_name: 'first_name' })
  })

  it('leaves email out when no column holds addresses', () => {
    const file = buildImportFile([['id', 'name'], ['1', 'Ava'], ['2', 'Noah']], info)!
    expect(autoMapColumns(file, FIELDS).email).toBeUndefined()
    expect(findEmailColumn(file)).toBeNull()
  })
})

/** The workspace's fields as the page lists them: the standard ones, and the archive's three as Kanga labels them. */
const WORKSPACE_FIELDS = [
  { key: 'email', label: 'Email', required: true },
  { key: 'external_id', label: 'External ID' },
  { key: 'first_name', label: 'First Name' },
  { key: 'last_name', label: 'Last Name' },
  { key: 'phone', label: 'Phone' },
  { key: 'country', label: 'Country' },
  { key: 'timezone', label: 'Timezone' },
  { key: 'language', label: 'Language' },
  { key: 'postcode', label: 'Postcode' },
  { key: 'state', label: 'State' },
  { key: 'custom_string_3', label: 'Self-excluded' },
  { key: 'custom_string_4', label: 'Marketing allowed' },
  { key: 'custom_string_5', label: 'Account disabled' },
  { key: 'custom_string_6', label: 'Archive brand' },
  { key: 'custom_number_6', label: 'Archive deposits (A$)' },
  { key: 'custom_number_7', label: 'Archive deposit count' }
]

function matchOf(headers: string[], fields = WORKSPACE_FIELDS) {
  return autoMapColumns({ headers, rows: [['qa+one@example.test', ...headers.slice(1).map(() => 'x')]] }, fields)
}

describe('autoMapColumns: the archive export', () => {
  it('matches the columns of the 76 headers by itself and leaves the rest alone', () => {
    const file = { headers: ARCHIVE_HEADERS, rows: archiveRows(3) }
    expect(autoMapColumns(file, WORKSPACE_FIELDS)).toEqual({
      email: 'EmailNormalized',
      first_name: 'FirstName',
      last_name: 'Surname',
      phone: 'PhoneNumber',
      country: 'CountryCode',
      language: 'Language',
      postcode: 'Postcode',
      state: 'State',
      custom_string_6: 'Brands',
      custom_number_6: 'Deposits ($)',
      custom_number_7: 'DepositCount'
    })
  })

  it('takes EmailNormalized when the file has it and Email too, and Email alone when that is all there is', () => {
    expect(matchOf(['Email', 'EmailNormalized']).email).toBe('EmailNormalized')
    expect(matchOf(['EmailNormalized', 'Email']).email).toBe('EmailNormalized')
    expect(Object.values(matchOf(['EmailNormalized', 'Email']))).not.toContain('Email')
    expect(matchOf(['Email', 'FirstName']).email).toBe('Email')
  })

  it('takes CountryCode over a column Country with full names, and Country when it is alone', () => {
    expect(matchOf(['Email', 'Country', 'CountryCode']).country).toBe('CountryCode')
    expect(Object.values(matchOf(['Email', 'Country', 'CountryCode']))).not.toContain('Country')
    expect(matchOf(['Email', 'Country']).country).toBe('Country')
  })

  it('takes Brands for the archive brand, else PrimaryBrand', () => {
    expect(matchOf(['Email', 'PrimaryBrand', 'Brands']).custom_string_6).toBe('Brands')
    expect(matchOf(['Email', 'PrimaryBrand']).custom_string_6).toBe('PrimaryBrand')
    expect(Object.values(matchOf(['Email', 'PrimaryBrand', 'Brands']))).not.toContain('PrimaryBrand')
  })

  it('compares names without capitals, spaces, underscores, hyphens, dots and a unit in brackets', () => {
    expect(matchOf(['Email', 'Deposits (A$)', 'Deposit_Count']).custom_number_6).toBe('Deposits (A$)')
    expect(matchOf(['Email', 'Deposits (A$)', 'Deposit_Count']).custom_number_7).toBe('Deposit_Count')
    expect(matchOf(['Email', 'DEPOSITS (AUD)']).custom_number_6).toBe('DEPOSITS (AUD)')
    expect(matchOf(['Email', 'deposits']).custom_number_6).toBe('deposits')
    expect(matchOf(['E-mail', 'first.name', 'LAST NAME', 'Post-code', 'Zip']).email).toBe('E-mail')
    expect(matchOf(['E-mail', 'first.name', 'LAST NAME', 'Post-code', 'Zip'])).toMatchObject({
      first_name: 'first.name',
      last_name: 'LAST NAME',
      postcode: 'Post-code'
    })
    expect(matchOf(['Email', 'Zip']).postcode).toBe('Zip')
    expect(matchOf(['Email', 'Mobile']).phone).toBe('Mobile')
  })

  it('keeps what matched before: a column named like the field or its label wins over another name', () => {
    expect(matchOf(['Email', 'Phone', 'PhoneNumber', 'Mobile']).phone).toBe('Phone')
    expect(matchOf(['Email', 'Surname', 'last_name']).last_name).toBe('last_name')
    expect(matchOf(['Email', 'First Name']).first_name).toBe('First Name')
  })

  it('never fills one field from two columns, nor takes one column twice', () => {
    const matched = matchOf(['Email', 'Phone', 'PhoneNumber', 'Mobile'])
    expect(Object.values(matched).filter((header) => header !== 'Email')).toEqual(['Phone'])
  })

  it('does not match the archive columns in a workspace that has no such labels', () => {
    const plain = WORKSPACE_FIELDS.filter((field) => !field.label.startsWith('Archive'))
    expect(matchOf(['Email', 'Brands', 'Deposits ($)', 'DepositCount'], plain)).toEqual({ email: 'Email' })
  })

  it('never matches personal data, balances, ids, self-exclusion or the leave-out flags, whatever a field is labelled', () => {
    const labelled = ['Gender', 'Date of birth', 'Age', 'Balance', 'Payment methods', 'User ID', 'Marketable', 'Is self excluded', 'Any disabled', 'Is testing user'].map(
      (label, index) => ({ key: `custom_string_${index + 8}`, label })
    )
    const headers = ['Email', 'Gender', 'DateOfBirth', 'AgeAtDataEnd', 'BalanceAtDataEnd ($)', 'Rr PaymentMethods', 'Rr UserId', 'Marketable', 'IsSelfExcluded', 'AnyDisabled', 'IsTestingUser']
    expect(matchOf(headers, [...WORKSPACE_FIELDS, ...labelled])).toEqual({ email: 'Email' })
    // A field labelled "Gender" is not filled from a column Gender either; a column named like a field that is not on the list is matched.
    expect(matchOf(['Email', 'Gender'], [...WORKSPACE_FIELDS, { key: 'custom_string_9', label: 'Gender' }])).toEqual({ email: 'Email' })
    expect(matchOf(['Email', 'Self-excluded'], WORKSPACE_FIELDS)).toMatchObject({ custom_string_3: 'Self-excluded' })
  })

  it('does not change what a file with a header row of today matches', () => {
    const file = buildImportFile(
      [['email', 'First Name', 'last_name', 'country', 'notes'], ['a@example.test', 'Ava', 'Reed', 'AU', 'x']],
      info
    )!
    expect(autoMapColumns(file, FIELDS)).toEqual({ email: 'email', first_name: 'First Name', last_name: 'last_name', country: 'country' })
  })
})

/** Kanga's labels for the fields of a Metabase file (batch1/labels.json), and the fields the page lists with them. */
const KANGA_FIELDS = [
  { key: 'email', label: 'Email', required: true },
  { key: 'first_name', label: 'First Name' },
  { key: 'last_name', label: 'Last Name' },
  { key: 'phone', label: 'Phone' },
  { key: 'country', label: 'Country' },
  { key: 'state', label: 'State' },
  { key: 'postcode', label: 'Postcode' },
  { key: 'custom_string_3', label: 'Self-excluded' },
  { key: 'custom_string_4', label: 'Marketing allowed' },
  { key: 'custom_string_5', label: 'Account disabled' },
  { key: 'custom_string_6', label: 'Archive brand' },
  { key: 'custom_string_9', label: 'Gender' },
  { key: 'custom_string_10', label: 'City' },
  { key: 'custom_number_6', label: 'Archive deposits (A$)' },
  { key: 'custom_number_7', label: 'Archive deposit count' },
  { key: 'custom_datetime_6', label: 'Date of birth' },
  { key: 'custom_json_1', label: 'Tags' }
]
const METABASE_NAMES = ['Email', 'First Name', 'Last Name', 'Phone', 'Country', 'State', 'Postcode', 'Self-excluded', 'Marketing allowed', 'Account disabled', 'Archive brand', 'Archive deposits (A$)', 'Archive deposit count', 'Tags']
const TECHNICAL_NAMES = ['email', 'first_name', 'last_name', 'phone', 'country', 'state', 'postcode', 'custom_string_3', 'custom_string_4', 'custom_string_5', 'custom_string_6', 'custom_number_6', 'custom_number_7', 'custom_json_1']
const KANGA_MATCH = {
  email: 0, first_name: 1, last_name: 2, phone: 3, country: 4, state: 5, postcode: 6, custom_string_3: 7, custom_string_4: 8,
  custom_string_5: 9, custom_string_6: 10, custom_number_6: 11, custom_number_7: 12, custom_json_1: 13
}

describe('autoMapColumns: the CRM names of the fields, and their technical names', () => {
  it('matches a file that comes with the CRM names, with Kanga labels', () => {
    const matched = matchOf(METABASE_NAMES, KANGA_FIELDS)
    expect(matched).toEqual(Object.fromEntries(Object.entries(KANGA_MATCH).map(([key, at]) => [key, METABASE_NAMES[at]])))
  })

  it('matches a file that comes with the technical names, to the same fields', () => {
    const matched = matchOf(TECHNICAL_NAMES, KANGA_FIELDS)
    expect(matched).toEqual(Object.fromEntries(Object.entries(KANGA_MATCH).map(([key, at]) => [key, TECHNICAL_NAMES[at]])))
    expect(matchOf(TECHNICAL_NAMES.map((name) => name.toUpperCase()), KANGA_FIELDS)).toHaveProperty('custom_string_3', 'CUSTOM_STRING_3')
  })

  it('matches the English names and the technical names when the console speaks another language', () => {
    const german = [
      { key: 'email', label: 'E-Mail', required: true },
      { key: 'first_name', label: 'Vorname' },
      { key: 'last_name', label: 'Nachname' },
      { key: 'phone', label: 'Telefon' },
      { key: 'country', label: 'Land' },
      { key: 'custom_string_8', label: 'Custom String 8' }
    ]
    expect(matchOf(['Email', 'First Name', 'Last Name', 'Phone', 'Country'], german)).toEqual({
      email: 'Email', first_name: 'First Name', last_name: 'Last Name', phone: 'Phone', country: 'Country'
    })
    expect(matchOf(['E-Mail', 'Vorname', 'Nachname', 'Telefon', 'Land'], german)).toEqual({
      email: 'E-Mail', first_name: 'Vorname', last_name: 'Nachname', phone: 'Telefon', country: 'Land'
    })
    expect(matchOf(['email', 'first_name', 'custom_string_8'], german)).toEqual({ email: 'email', first_name: 'first_name', custom_string_8: 'custom_string_8' })
    // A field the workspace has not labelled is "Custom String 8" in English.
    expect(matchOf(['Email', 'Custom String 8'], german).custom_string_8).toBe('Custom String 8')
  })

  it('still never matches personal data by itself, whatever Kanga calls the field', () => {
    expect(matchOf(['Email', 'Gender', 'Date of birth', 'City'], KANGA_FIELDS)).toEqual({ email: 'Email', custom_string_10: 'City' })
  })
})

describe('column previews', () => {
  const file = buildImportFile(
    [['email', 'country'], ['a@example.test', ''], ['b@example.test', 'AU'], ['c@example.test', 'NZ']],
    info
  )!

  it('shows the first values that are not empty', () => {
    expect(firstValues(file, 'email', 2)).toEqual(['a@example.test', 'b@example.test'])
    expect(firstValues(file, 'country', 2)).toEqual(['AU', 'NZ'])
    expect(firstValues(file, 'missing')).toEqual([])
  })

  it('lists the addresses of the email column for the dry run', () => {
    expect(addressesOf(file, 'email')).toEqual(['a@example.test', 'b@example.test', 'c@example.test'])
    expect(addressesOf(file, 'missing')).toEqual([])
  })
})

describe('formatFileSize', () => {
  it('reads like a file chooser', () => {
    expect(formatFileSize(512)).toBe('512 B')
    expect(formatFileSize(2048)).toBe('2.0 KB')
    expect(formatFileSize(4.1 * 1024 * 1024)).toBe('4.1 MB')
  })
})

describe('parseCsvFile', () => {
  it('reads a CSV file into a header and rows', async () => {
    const result = await parseCsvFile(
      new File(['email,first_name\na@example.test,Ava\nb@example.test,Noah\n'], 'cold.csv', { type: 'text/csv' })
    )
    expect('headers' in result && result.headers).toEqual(['email', 'first_name'])
    expect('rows' in result && result.rows).toHaveLength(2)
  })

  it('says a file with nothing in it is empty', async () => {
    expect(await parseCsvFile(new File([''], 'empty.csv', { type: 'text/csv' }))).toEqual({
      kind: 'empty',
      name: 'empty.csv'
    })
  })

  it('refuses an Excel file and any other file, by name, without reading it', async () => {
    expect(await parseCsvFile(new File(['x'], 'cold-batch.xlsx'))).toEqual({ kind: 'excel', name: 'cold-batch.xlsx' })
    expect(await parseCsvFile(new File(['x'], 'photo.png', { type: 'image/png' }))).toEqual({
      kind: 'not_csv',
      name: 'photo.png'
    })
  })
})
