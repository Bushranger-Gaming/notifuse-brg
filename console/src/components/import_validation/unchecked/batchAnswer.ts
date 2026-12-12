import type { BatchImportContactsResponse, Contact } from '../../../services/api/contacts'
import { toFailedEmailRows, type FailedEmailRow, type ImportCounts } from '../../contacts/failedEmails'
import type { ImportErrorDetail } from '../../contacts/importResume'

/** The kinds of failure of a row the address rules did not refuse. The first two are codes the server uses too. */
export const FAILED_REASON = {
  /** A value of the row cannot be read or is not allowed. */
  contact: 'invalid_contact',
  /** The row was read and could not be stored. */
  save: 'insert_failed',
  /** The whole request was refused or got no answer: the reason is said in the words that came with it. */
  batch: 'batch_failed'
} as const

/** One batch as it was sent: the contacts, and the line of the file each is on. */
export interface SentBatch {
  contacts: Partial<Contact>[]
  lines: number[]
}

export interface BatchOutcome {
  counts: ImportCounts
  rejected: FailedEmailRow[]
  errors: ImportErrorDetail[]
}

/** Every row of a batch that failed as a whole, with the reason. */
export function failedBatch(sent: SentBatch, reason: string): BatchOutcome {
  return {
    counts: { imported: 0, rejected: 0, failed: sent.contacts.length },
    rejected: [],
    errors: sent.contacts.map((contact, index) => ({
      line: sent.lines[index],
      email: contact.email ?? '',
      error: reason,
      code: FAILED_REASON.batch
    }))
  }
}

/** The words of a row the server could not import, without the place in the request they start with. */
const PREFIX = /^(invalid contact|failed to upsert contact) at index (\d+): /

/**
 * What the server answered to a batch: how many rows were added or updated, which the address rules
 * refused, and which failed, each with its line in the file.
 */
export function readAnswer(answer: BatchImportContactsResponse, sent: SentBatch): BatchOutcome {
  if (answer.error) return failedBatch(sent, answer.error)
  const rejected = toFailedEmailRows(answer.rejected ?? [], sent.lines)
  const indexByEmail = new Map<string, number>()
  sent.contacts.forEach((contact, index) => {
    const key = String(contact.email).trim().toLowerCase()
    if (!indexByEmail.has(key)) indexByEmail.set(key, index)
  })
  const errors: ImportErrorDetail[] = []
  let imported = 0
  for (const operation of answer.operations ?? []) {
    if (operation.action !== 'error') {
      imported++
      continue
    }
    // The place in the request names the row for certain: an answer about a row that could not be read has no address.
    const text = operation.error ?? ''
    const named = PREFIX.exec(text)
    const index = named ? Number(named[2]) : indexByEmail.get((operation.email || '').trim().toLowerCase())
    const contact = index === undefined ? undefined : sent.contacts[index]
    const words = text.replace(PREFIX, '')
    errors.push({
      line: index === undefined ? sent.lines[0] : (sent.lines[index] ?? sent.lines[0]),
      email: contact?.email || operation.email || '',
      // The server empties a row with a value it cannot read, and then misses its address.
      error: contact?.email && words === 'email is required' ? 'a value in this row could not be read' : words || 'unknown error',
      code: named?.[1] === 'invalid contact' ? FAILED_REASON.contact : FAILED_REASON.save
    })
  }
  return { counts: { imported, rejected: rejected.length, failed: errors.length }, rejected, errors }
}

/** Every row that was not added, refused or failed, in the order of the file: what is listed and downloaded. */
export function notAddedRows(rejected: readonly FailedEmailRow[], errors: readonly ImportErrorDetail[]): FailedEmailRow[] {
  return [
    ...rejected,
    ...errors.map((error) => ({
      row: error.line,
      email: error.email,
      reason: error.error,
      suggestion: '',
      reason_code: error.code ?? FAILED_REASON.save
    }))
  ].sort((a, b) => a.row - b.row)
}
