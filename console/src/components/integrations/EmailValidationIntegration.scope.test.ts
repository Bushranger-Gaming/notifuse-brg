import { describe, it, expect } from 'vitest'
import { readFileSync } from 'fs'
import { resolve } from 'path'

const SECRET_AGAIN = 'The address changed: enter the access secret again'
const LOCALES = ['ca', 'de', 'en', 'es', 'fr', 'it', 'ja', 'pt-BR']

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
