// Search-param coercion shared by the list pages' route schemas (broadcasts, templates,
// lists, transactional notifications).
//
// The router parses every query value as JSON when it can, so a hand-written or shared
// link such as ?q=2024 or ?tags=2024 arrives as the number 2024, not the string "2024".
// A string-only check would silently drop it, and the shared view would open unfiltered.
// What the router itself writes is unaffected (it quotes a string that would parse as
// something else).

// One param as text: a string, or a number or boolean the router parsed out of one.
const asText = (value: unknown): string | undefined => {
  if (typeof value === 'string') return value
  if (typeof value === 'number' && Number.isFinite(value)) return String(value)
  if (typeof value === 'boolean') return String(value)
  return undefined
}

// Coerce a query param to a clean string or undefined so a hand-written or shared URL can
// never feed anything else into a page. The first value wins when it is repeated.
export const listPageText = (value: unknown): string | undefined => {
  const text = asText(Array.isArray(value) ? value[0] : value)
  if (text === undefined) return undefined
  const trimmed = text.trim()
  return trimmed === '' ? undefined : trimmed
}

// Coerce a query param to a clean tag list: repeated values or a single value, trimmed,
// empties dropped, undefined when nothing is left.
export const listPageTags = (value: unknown): string[] | undefined => {
  const values = Array.isArray(value) ? value : value === undefined || value === null ? [] : [value]
  const cleaned = values
    .map(asText)
    .filter((v): v is string => v !== undefined && v.trim() !== '')
    .map((v) => v.trim())
  return cleaned.length > 0 ? cleaned : undefined
}
