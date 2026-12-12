import type { Contact } from '../../services/api/contacts'

/**
 * One CSV row as a contact, through the column matches the person made (contact field -> CSV
 * column header). A column that is not in the file, or a row too short to have it, leaves the
 * field out; an empty cell is a null. The import drawer and the cold import send the same
 * contacts for the same file.
 */
export function mapRowToContact(
  row: unknown[],
  headers: string[],
  mappings: Record<string, string>
): Partial<Contact> {
  const contact: Partial<Contact> = {}

  // Map CSV columns to contact fields using the mappings
  Object.entries(mappings).forEach(([contactField, csvColumn]) => {
    if (csvColumn) {
      const columnIndex = headers.indexOf(csvColumn)
      if (columnIndex !== -1 && row[columnIndex] !== undefined) {
        let value = row[columnIndex]

        // Handle special field types
        if (contactField.startsWith('custom_json_') && value) {
          try {
            value = JSON.parse(String(value))
          } catch {
            // Set to null if not valid JSON
            value = null
          }
        } else if (
          (contactField === 'tracking_opens_consent' ||
            contactField === 'tracking_clicks_consent') &&
          typeof value === 'string'
        ) {
          // "Granted" and " denied " are what spreadsheets hold; an empty
          // cell stays empty and keeps the stored consent.
          value = value.trim().toLowerCase()
        } else if (contactField.startsWith('custom_number_')) {
          if (typeof value === 'string' && value.trim() !== '') {
            const numValue = Number(value)
            // Handle NaN values
            value = isNaN(numValue) ? null : numValue
          } else {
            value = null
          }
        }

        ;(contact as Record<string, unknown>)[contactField] = value !== '' ? value : null
      }
    }
  })

  return contact
}
