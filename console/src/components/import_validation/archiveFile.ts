import { normalizeHeader } from './headerNames'
import type { ImportFile } from './importFile'

/** The columns of the archive's CSV template, as the page compares names. */
const TEMPLATE_COLUMNS = [
  'Email', 'First Name', 'Last Name', 'Phone', 'Country', 'State', 'Postcode', 'Self-excluded', 'Marketing allowed',
  'Account disabled', 'Archive brand', 'Archive deposits (A$)', 'Archive deposit count', 'Tags'
].map(normalizeHeader)

/** A tag that names the archive: it starts with "archive_" or ends with "_archive". */
const isArchiveTag = (tag: string) => tag.startsWith('archive_') || tag.endsWith('_archive')

/**
 * Whether a file is a list from the archive: a tags column with a tag that names the archive ("archive_rr",
 * "tp_archive"), as plain text, a list or JSON, or all the columns of the archive's template.
 */
export function isArchiveFile(file: Pick<ImportFile, 'headers' | 'rows'>): boolean {
  const names = file.headers.map(normalizeHeader)
  if (TEMPLATE_COLUMNS.every((column) => names.includes(column))) return true
  const tags = names.flatMap((name, index) => (name === 'tags' ? [index] : []))
  return file.rows.some((row) =>
    tags.some((index) =>
      (row[index] ?? '')
        .toLowerCase()
        .split(/[\s,;|"'[\]]+/)
        .some(isArchiveTag)
    )
  )
}
