import { afterEach, describe, it, expect } from 'vitest'
import { i18n } from '@lingui/core'
import { ContactsTableSchema } from './table_schemas'

// "Risky, not yet validated" is a segment on the address check result.
describe('contacts table schema: the address check', () => {
  const fields = ContactsTableSchema.fields

  it('offers the four check fields with their types', () => {
    expect(fields.email_check_status?.type).toBe('string')
    expect(fields.email_check_reason?.type).toBe('string')
    expect(fields.email_check_source?.type).toBe('string')
    expect(fields.email_check_at?.type).toBe('time')
  })

  it('offers the four statuses as the values of email_check_status', () => {
    expect(fields.email_check_status?.options?.map((option) => option.value)).toEqual([
      'valid',
      'risky',
      'invalid',
      'unchecked'
    ])
  })
})

// The schema is built when the module loads, before any catalogue is active, so its texts are
// rendered at the moment a consumer reads them: the language the console is in decides.
describe('contacts table schema: the address check texts follow the active language', () => {
  const fields = ContactsTableSchema.fields

  afterEach(() => {
    i18n.activate('en')
  })

  it('reads in English when English is active', () => {
    expect(fields.email_check_status?.title).toBe('Email Check Status')
    expect(fields.email_check_status?.description).toBe(
      'Result of the last check of the email address'
    )
    expect(fields.email_check_at?.title).toBe('Email Check At')
  })

  it('reads in the active language, read after the language changed', () => {
    i18n.load('fr', {
      'Email Check Status': "Statut de la vérification de l'e-mail",
      'Email Check Reason': "Motif de la vérification de l'e-mail",
      'Email Check Source': "Source de la vérification de l'e-mail",
      'Email Check At': "Date de la vérification de l'e-mail",
      'Result of the last check of the email address':
        "Résultat de la dernière vérification de l'adresse e-mail",
      'When the email address was last checked':
        "Date de la dernière vérification de l'adresse e-mail",
      Valid: 'Valide',
      Risky: 'À risque',
      Invalid: 'Invalide',
      Unchecked: 'Non vérifiée'
    })
    i18n.activate('fr')

    expect(fields.email_check_status?.title).toBe("Statut de la vérification de l'e-mail")
    expect(fields.email_check_reason?.title).toBe("Motif de la vérification de l'e-mail")
    expect(fields.email_check_source?.title).toBe("Source de la vérification de l'e-mail")
    expect(fields.email_check_at?.title).toBe("Date de la vérification de l'e-mail")
    expect(fields.email_check_status?.description).toBe(
      "Résultat de la dernière vérification de l'adresse e-mail"
    )
    expect(fields.email_check_at?.description).toBe(
      "Date de la dernière vérification de l'adresse e-mail"
    )
    // The values stay what the API stores; only the labels are words.
    expect(fields.email_check_status?.options).toEqual([
      { value: 'valid', label: 'Valide' },
      { value: 'risky', label: 'À risque' },
      { value: 'invalid', label: 'Invalide' },
      { value: 'unchecked', label: 'Non vérifiée' }
    ])
    // The field names are identifiers and are never translated.
    expect(fields.email_check_status?.name).toBe('email_check_status')
  })
})
