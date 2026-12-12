import type { Contact } from '../../services/api/contacts'
import { Languages } from '../../lib/languages'

/**
 * A number as a spreadsheet writes it: "49998.75", or "49,998.75" with its thousands commas. Commas
 * count only in well-formed groups of three ("1,5" is not 15, "1,23,456" is not a number). Null when
 * the text is not a number.
 */
export function parseAmount(text: string): number | null {
  const plain = Number(text)
  if (!isNaN(plain)) return plain
  const trimmed = text.trim()
  if (!/^-?\d{1,3}(,\d{3})+(\.\d+)?$/.test(trimmed)) return null
  return Number(trimmed.replace(/,/g, ''))
}

/** A language written out ("English") as the CRM holds it ("en"); a code is kept; anything else is null. */
function languageCode(text: string): string | null {
  const wanted = text.trim().toLowerCase()
  const found = Languages.find((language) => language.value.toLowerCase() === wanted || language.name.toLowerCase() === wanted)
  return found ? found.value : null
}

let countryNames: Map<string, string> | null = null

/** Two letters as a country code: upper case, and "UK" is the United Kingdom's GB. */
const twoLetters = (text: string) => (text.toUpperCase() === 'UK' ? 'GB' : text.toUpperCase())

/**
 * The names of countries in English, for a country written out ("Australia" -> "AU"), built the first time
 * it is asked from what the browser knows (no list in the bundle): every two-letter region that is its own
 * canonical form and has a name of its own, and the two short names people write.
 */
function countryCode(text: string): string | null {
  if (!countryNames) {
    countryNames = new Map([
      ['uk', 'GB'],
      ['usa', 'US']
    ])
    try {
      const display = new Intl.DisplayNames(['en'], { type: 'region' })
      const letters = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ'
      for (const first of letters) {
        for (const second of letters) {
          const code = first + second
          // und-DD is und-DE once canonical: such a code is not its own.
          if (Intl.getCanonicalLocales(`und-${code}`)[0] !== `und-${code}`) continue
          const name = display.of(code)
          if (name && name.toUpperCase() !== code && !countryNames.has(name.toLowerCase())) countryNames.set(name.toLowerCase(), code)
        }
      }
    } catch {
      // A browser without region names: only the two short names are known, anything else is left out.
    }
  }
  return countryNames.get(text.trim().toLowerCase()) ?? null
}

/**
 * One CSV row as a contact, through the column matches the person made (contact field -> CSV
 * column header). A column that is not in the file, or a row too short to have it, leaves the
 * field out; an empty cell is a null. An import without checks and the cold import send the same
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
          value = typeof value === 'string' && value.trim() !== '' ? parseAmount(value) : null
        } else if (contactField === 'language' && typeof value === 'string' && value.trim() !== '') {
          // The CRM holds a language as its two letters; one it cannot read is left out, not stored as typed.
          const code = languageCode(value)
          if (!code) return
          value = code
        } else if (contactField === 'country' && typeof value === 'string' && value.trim() !== '') {
          // A country is its two letters; a name written out ("Australia") is turned into them, one that cannot be read is left out.
          const code = /^[A-Za-z]{2}$/.test(value.trim()) ? twoLetters(value.trim()) : countryCode(value)
          if (!code) return
          value = code
        }

        ;(contact as Record<string, unknown>)[contactField] = value !== '' ? value : null
      }
    }
  })

  return contact
}

// A hash that runs over the text as it is read, so a file of a few hundred thousand rows is never
// joined into one string. Not a secret, only a way to tell one content from another.
function hashStream(seed: number) {
  let h1 = 0xdeadbeef ^ seed
  let h2 = 0x41c6ce57 ^ seed
  return {
    add(text: string) {
      for (let i = 0; i < text.length; i++) {
        const code = text.charCodeAt(i)
        h1 = Math.imul(h1 ^ code, 2654435761)
        h2 = Math.imul(h2 ^ code, 1597334677)
      }
    },
    done(): string {
      h1 = Math.imul(h1 ^ (h1 >>> 16), 2246822507)
      h1 ^= Math.imul(h2 ^ (h2 >>> 13), 3266489909)
      h2 = Math.imul(h2 ^ (h2 >>> 16), 2246822507)
      h2 ^= Math.imul(h1 ^ (h1 >>> 13), 3266489909)
      return (4294967296 * (2097151 & h2) + (h1 >>> 0)).toString(16)
    }
  }
}

/**
 * A fingerprint of what a file holds: its columns and every cell of every row, in order. It is
 * saved with the progress of an import to tell, later, whether a file is the same one. It is a
 * hash: the rows and the addresses in them are never kept.
 */
export function contentFingerprint(headers: readonly string[], rows: readonly (readonly unknown[])[]): string {
  const first = hashStream(0)
  const second = hashStream(0x9e3779b9)
  const feed = (text: string) => {
    first.add(text)
    second.add(text)
  }
  for (const header of headers) {
    feed(header)
    feed('\u001f')
  }
  feed('\u001d')
  for (const row of rows) {
    for (const cell of row) {
      feed(cell === null || cell === undefined ? '' : String(cell))
      feed('\u001f')
    }
    feed('\u001e')
  }
  return `${rows.length}:${first.done()}-${second.done()}`
}

/** The same ids in any order, each once. */
function sameIds(a: readonly string[], b: readonly string[]): boolean {
  const left = new Set(a)
  const right = new Set(b)
  return left.size === right.size && [...left].every((id) => right.has(id))
}

/** The matches that are made (contact field -> column), the same whatever order they were made in. */
function sameMatches(a: Record<string, string>, b: Record<string, string>): boolean {
  const clean = (matches: Record<string, string>) =>
    Object.entries(matches)
      .filter(([, column]) => Boolean(column))
      .sort(([x], [y]) => (x < y ? -1 : x > y ? 1 : 0))
  const left = clean(a)
  const right = clean(b)
  return left.length === right.length && left.every(([field, column], index) => right[index][0] === field && right[index][1] === column)
}

/**
 * Whether progress an earlier session saved is for this very import: the same content (by its
 * fingerprint; a progress saved without one is never the same), the same lists in any order and
 * the same matches. A name is not enough: every pasted list has the same name.
 */
export function progressIsForThisImport(
  saved: { fingerprint?: string; totalRows: number; selectedListIds: string[]; mappings: Record<string, string> },
  page: { fingerprint: string; totalRows: number; listIds: string[]; mappings: Record<string, string> }
): boolean {
  return (
    typeof saved.fingerprint === 'string' &&
    saved.fingerprint === page.fingerprint &&
    saved.totalRows === page.totalRows &&
    sameIds(saved.selectedListIds, page.listIds) &&
    sameMatches(saved.mappings, page.mappings)
  )
}
