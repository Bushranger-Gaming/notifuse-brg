import { isSafeguardColumn } from './leaveOut'

/** How many files' matches a workspace keeps in this browser; the oldest go first. */
const KEPT = 30

const storageKey = (workspaceId: string) => `notifuse.import.matches.${workspaceId}`

/** What the browser holds for a workspace: the matching of each set of headers (field key -> header), the latest last. */
function read(workspaceId: string): Record<string, Record<string, string>> {
  try {
    const stored = JSON.parse(localStorage.getItem(storageKey(workspaceId)) ?? '{}')
    return stored && typeof stored === 'object' && !Array.isArray(stored) ? stored : {}
  } catch {
    return {}
  }
}

/** The same set of headers in any order is the same key. */
const setOf = (headers: readonly string[]) => JSON.stringify([...headers].sort())

function sameMatching(a: Record<string, string>, b: Record<string, string>): boolean {
  const left = Object.keys(a)
  return left.length === Object.keys(b).length && left.every((key) => a[key] === b[key])
}

/**
 * The matching the person ended with for the last file with this set of headers (order does not
 * matter), or null. Only what still holds: a field that is gone is dropped, and so is a header the
 * file does not have or a column that only leaves people out. Null too when the email is not among
 * what is left, or when it is the matching the page makes by itself.
 */
export function rememberedMatches(
  workspaceId: string,
  headers: readonly string[],
  fieldKeys: ReadonlySet<string>,
  automatic: Record<string, string>
): Record<string, string> | null {
  const stored = read(workspaceId)[setOf(headers)]
  if (!stored) return null
  const kept: Record<string, string> = {}
  for (const [key, header] of Object.entries(stored)) {
    if (typeof header === 'string' && fieldKeys.has(key) && headers.includes(header) && !isSafeguardColumn(header)) kept[key] = header
  }
  return kept.email && !sameMatching(kept, automatic) ? kept : null
}

/**
 * Remembers the matching a person ended with, for the next file with the same set of headers. Only
 * the names of headers and of fields are kept, never a value or an address. A matching that is the
 * automatic one is not kept: the page makes it again by itself.
 */
export function rememberMatches(
  workspaceId: string,
  headers: readonly string[],
  matches: Record<string, string>,
  automatic: Record<string, string>
): void {
  const all = read(workspaceId)
  const key = setOf(headers)
  delete all[key]
  const made = Object.fromEntries(Object.entries(matches).filter(([, header]) => header))
  if (!sameMatching(made, automatic)) all[key] = made
  const kept = Object.fromEntries(Object.entries(all).slice(-KEPT))
  try {
    localStorage.setItem(storageKey(workspaceId), JSON.stringify(kept))
  } catch {
    // A browser that will not store it (private mode, full): the page works as it did, the match is not remembered.
  }
}
