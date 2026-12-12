import { describe, it, expect, vi } from 'vitest'
import { readFileSync } from 'fs'
import { resolve } from 'path'

// The router graph would come in through ./client otherwise; only the module's surface is read.
vi.mock('../../services/api/client', () => ({
  api: { post: vi.fn(), get: vi.fn() }
}))

import * as emailValidationApi from '../../services/api/emailValidation'

const SECRET_AGAIN = 'The address changed: enter the access secret again'
const LOCALES = ['ca', 'de', 'en', 'es', 'fr', 'it', 'ja', 'pt-BR']

// The import screens' API files belong to Build B: this screen only needs what the trunk has.
describe("the integration screen leaves the import screens' API files alone", () => {
  it("emailValidation.ts holds the trunk's functions and nothing of the verified upload", () => {
    expect(Object.keys(emailValidationApi).sort()).toEqual([
      'testEmailValidationConnection',
      'validationTestVerdict'
    ])
  })

  it("contacts.ts does not import the verified upload's types", () => {
    const source = readFileSync(resolve(__dirname, '../../services/api/contacts.ts'), 'utf8')
    expect(source).not.toContain("from './emailValidation'")
    expect(source).not.toContain('verified_name')
  })
})

describe('the one string this screen needs is in every language', () => {
  const entryOf = (locale: string) => {
    const po = readFileSync(resolve(__dirname, `../../i18n/locales/${locale}.po`), 'utf8')
    const match = po.match(new RegExp(`msgid "${SECRET_AGAIN}"\\nmsgstr "([^"]*)"`))
    return match ? match[1] : undefined
  }

  it.each(LOCALES)('%s has it, translated', (locale) => {
    const translated = entryOf(locale)
    expect(translated).toBeTruthy()
    if (locale !== 'en') expect(translated).not.toBe(SECRET_AGAIN)
  })
})
